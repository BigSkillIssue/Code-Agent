package hostworker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// servicePath is the PATH of every service and migration: the release's own virtualenv first.
const servicePath = "/app/.venv/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// appNetwork is the app's own network: its services and its database, nothing else.
func appNetwork(app string, env host.Environment) string {
	return "forge-" + app + "-" + string(env)
}

// serviceContainer is a service container's name.
func serviceContainer(app string, env host.Environment, service string, release int) string {
	return fmt.Sprintf("forge-%s-%s-%s-r%d", app, env, service, release)
}

// orZero is a release number for a result, 0 for none.
func orZero(n *int) int64 {
	if n == nil {
		return 0
	}
	return int64(*n)
}

// splitFields are the words docker printed, one name or id each.
func splitFields(text string) []string { return strings.Fields(text) }

// release builds and starts a release and switches to it only when every service is healthy; a release
// that does not get healthy is removed and the one before keeps running.
func (r *HostRunner) release(ctx context.Context, jobID string, plan *host.DeployPlan, source string, values map[string]string) (host.JobResult, error) {
	state, err := r.State(plan.App, plan.Environment)
	if err != nil {
		return host.JobResult{}, err
	}
	releaseDir, failed, err := r.prepare(ctx, jobID, plan, source)
	if err != nil || failed != nil {
		return orFailed(failed), err
	}
	url, err := r.databaseURL(ctx, plan)
	if err != nil {
		return host.JobResult{}, err
	}
	if err := r.ensureFiles(ctx, jobID, plan); err != nil {
		return host.JobResult{}, err
	}
	started, err := r.startRelease(ctx, plan, releaseDir, url, values)
	if err != nil {
		return host.JobResult{}, err
	}
	if unhealthy := unhealthyNames(started); len(unhealthy) > 0 {
		return r.removeUnhealthy(ctx, state, started, unhealthy)
	}
	if err := r.keepPlan(plan); err != nil {
		return host.JobResult{}, err
	}
	if err := r.switchTo(ctx, plan, state); err != nil {
		return host.JobResult{}, err
	}
	return host.JobResult{OK: true, Release: int64(plan.Release), Services: started}, nil
}

// orFailed is a failed build's result, or the zero result.
func orFailed(failed *host.JobResult) host.JobResult {
	if failed == nil {
		return host.JobResult{}
	}
	return *failed
}

// unhealthyNames are the services that did not get healthy.
func unhealthyNames(started []host.ServiceState) []string {
	var names []string
	for _, s := range started {
		if !s.Healthy {
			names = append(names, s.Name)
		}
	}
	return names
}

// removeUnhealthy removes a release that did not get healthy and says why, with the end of its logs.
func (r *HostRunner) removeUnhealthy(ctx context.Context, state AppState, started []host.ServiceState, unhealthy []string) (host.JobResult, error) {
	names := make([]string, 0, len(started))
	for _, s := range started {
		names = append(names, s.Container)
	}
	if err := r.remove(ctx, names); err != nil {
		return host.JobResult{}, err
	}
	tail, err := r.failedLogs(ctx, started)
	if err != nil {
		return host.JobResult{}, err
	}
	return host.JobResult{
		OK: false, Release: orZero(state.Live), RolledBack: state.Live != nil, LogTail: tail,
		Error: strings.Join(unhealthy, ", ") + " did not get healthy; the release was removed",
	}, nil
}

// prepare unpacks and builds the release once per release and source: a migrate job builds it and the
// release job after it uses that build. A failed build is the second value.
func (r *HostRunner) prepare(ctx context.Context, jobID string, plan *host.DeployPlan, source string) (string, *host.JobResult, error) {
	folder := r.Folder(plan.App, plan.Environment)
	releaseDir := filepath.Join(folder, "releases", strconv.Itoa(plan.Release))
	marker := filepath.Join(folder, "plans", strconv.Itoa(plan.Release)+".built")
	digest, err := fileDigest(source)
	if err != nil {
		return "", nil, err
	}
	if kept, err := os.ReadFile(marker); err == nil && string(kept) == digest {
		return releaseDir, nil, nil
	}
	if err := r.unpackRelease(source, folder, marker, releaseDir); err != nil {
		return "", nil, err
	}
	if err := r.ensureBuildNetwork(ctx); err != nil {
		return "", nil, err
	}
	service, output, err := r.buildRelease(ctx, jobID, plan, releaseDir)
	if err != nil {
		return "", nil, err
	}
	if service != nil {
		state, err := r.State(plan.App, plan.Environment)
		if err != nil {
			return "", nil, err
		}
		return "", &host.JobResult{OK: false, Release: orZero(state.Live), LogTail: output.Tail(),
			Error: "the build of " + service.Name + " failed"}, nil
	}
	return releaseDir, nil, writeAtomic(marker, []byte(digest))
}

// unpackRelease empties the release's folder and unpacks the source into it, handed to the containers' user.
func (r *HostRunner) unpackRelease(source, folder, marker, releaseDir string) error {
	if err := privateDir(folder); err != nil {
		return err
	}
	if err := removeIfThere(marker); err != nil {
		return err
	}
	if err := os.RemoveAll(releaseDir); err != nil {
		return err
	}
	if err := unpack(source, releaseDir); err != nil {
		return err
	}
	if r.Owner != nil {
		return handOver(releaseDir, *r.Owner)
	}
	return nil
}

// databaseURL makes the app's network and starts its database; the database's URL ("" without one).
func (r *HostRunner) databaseURL(ctx context.Context, plan *host.DeployPlan) (string, error) {
	network, err := r.ensureNetwork(ctx, plan)
	if err != nil || !plan.Database {
		return "", err
	}
	return r.ensureDatabase(ctx, plan, network)
}

// ensureNetwork makes the app's network once.
func (r *HostRunner) ensureNetwork(ctx context.Context, plan *host.DeployPlan) (string, error) {
	name := appNetwork(plan.App, plan.Environment)
	found, err := r.docker(ctx, "network", "inspect", name)
	if err != nil || found.Code == 0 {
		return name, err
	}
	made, err := r.docker(ctx, "network", "create", "--driver", "bridge", "--label", "forge.app="+plan.App, name)
	if err != nil {
		return "", err
	}
	if made.Code != 0 {
		return "", &HostError{Msg: "the app's network could not be made: " + lastRunes(made.Tail(), 300),
			HintText: "see the Docker daemon's log"}
	}
	return name, nil
}

// serviceEnv is a service's environment: its settings, PORT, PATH and HOME, the database's URL and the
// secrets it names (one it names that was not sent is left out).
func serviceEnv(service host.ServicePlan, url string, values map[string]string) map[string]string {
	env := map[string]string{}
	for key, value := range service.Env {
		env[key] = value
	}
	env["PORT"], env["PATH"], env["HOME"] = strconv.Itoa(service.Port), servicePath, "/tmp"
	if url != "" {
		env["DATABASE_URL"] = url
	}
	for _, name := range service.Secrets {
		if value, ok := values[name]; ok {
			env[name] = value
		}
	}
	return env
}

// startRelease starts every service of the release, one after the other, and checks its health.
func (r *HostRunner) startRelease(ctx context.Context, plan *host.DeployPlan, releaseDir, url string, values map[string]string) ([]host.ServiceState, error) {
	var states []host.ServiceState
	for _, service := range plan.Services {
		name := serviceContainer(plan.App, plan.Environment, service.Name, plan.Release)
		if !plainFolder(releaseDir, mountedFolder(service)...) {
			return nil, unmountable(service.Name)
		}
		if _, err := r.docker(ctx, "rm", "-f", name); err != nil {
			return nil, err
		}
		var started DockerResult
		err := withEnvFile(r.Data, serviceEnv(service, url, values), func(envFile string) error {
			var err error
			started, err = r.docker(ctx, runArgs(plan, service, releaseDir, name, envFile, r.User)...)
			return err
		})
		if err != nil {
			return nil, err
		}
		healthy := false
		if started.Code == 0 {
			if healthy, err = r.healthy(ctx, plan, service, name); err != nil {
				return nil, err
			}
		}
		states = append(states, host.ServiceState{Name: service.Name, Container: name, Healthy: healthy})
	}
	return states, nil
}

// healthy says whether the service answers its health path on the app's network.
func (r *HostRunner) healthy(ctx context.Context, plan *host.DeployPlan, service host.ServicePlan, name string) (bool, error) {
	template := `{{(index .NetworkSettings.Networks "` + appNetwork(plan.App, plan.Environment) + `").IPAddress}}`
	found, err := r.docker(ctx, "inspect", "-f", template, name)
	if err != nil {
		return false, err
	}
	address := strings.TrimSpace(found.Out)
	if found.Code != 0 || address == "" {
		return false, nil
	}
	check, timeout := r.Health, r.HealthTimeout
	if check == nil {
		check = HTTPHealth
	}
	if timeout <= 0 {
		timeout = HealthTimeout
	}
	ok := check(ctx, fmt.Sprintf("http://%s:%d%s", address, service.Port, service.Health), timeout)
	return ok, ctx.Err()
}

// switchTo makes the new release live, stops the one before it and drops the one before that.
func (r *HostRunner) switchTo(ctx context.Context, plan *host.DeployPlan, state AppState) error {
	old := state.Previous
	release := plan.Release
	if state.Live != nil && *state.Live != release {
		if err := r.stopRelease(ctx, plan.App, plan.Environment, *state.Live); err != nil {
			return err
		}
		state.Previous = state.Live
	}
	state.Live = &release
	if err := r.save(plan.App, plan.Environment, state); err != nil {
		return err
	}
	if old != nil && *old != release && (state.Previous == nil || *old != *state.Previous) {
		return r.dropRelease(ctx, plan.App, plan.Environment, *old)
	}
	return nil
}

// rollback starts the previous release again; the live one stops only when the previous one is healthy.
func (r *HostRunner) rollback(ctx context.Context, app string, env host.Environment) (host.JobResult, error) {
	state, err := r.State(app, env)
	if err != nil {
		return host.JobResult{}, err
	}
	plan, err := r.savedPlan(app, env, state.Previous)
	if err != nil || state.Live == nil || plan == nil {
		return host.JobResult{OK: false, Release: orZero(state.Live), Error: "there is no previous release"}, err
	}
	services, err := r.restart(ctx, plan)
	if err != nil {
		return host.JobResult{}, err
	}
	if len(unhealthyNames(services)) > 0 {
		err := r.stopRelease(ctx, app, env, plan.Release)
		return host.JobResult{OK: false, Release: int64(*state.Live), Services: services,
			Error: "the previous release did not get healthy; the live one stays"}, err
	}
	if err := r.stopRelease(ctx, app, env, *state.Live); err != nil {
		return host.JobResult{}, err
	}
	previous := plan.Release
	state.Live, state.Previous = &previous, state.Live
	if err := r.save(app, env, state); err != nil {
		return host.JobResult{}, err
	}
	return host.JobResult{OK: true, Release: int64(plan.Release), Services: services, RolledBack: true}, nil
}

// restart starts a kept release's containers one by one and checks each one's health.
func (r *HostRunner) restart(ctx context.Context, plan *host.DeployPlan) ([]host.ServiceState, error) {
	var services []host.ServiceState
	for _, service := range plan.Services {
		name := serviceContainer(plan.App, plan.Environment, service.Name, plan.Release)
		started, err := r.docker(ctx, "start", name)
		if err != nil {
			return nil, err
		}
		healthy := false
		if started.Code == 0 {
			if healthy, err = r.healthy(ctx, plan, service, name); err != nil {
				return nil, err
			}
		}
		services = append(services, host.ServiceState{Name: service.Name, Container: name, Healthy: healthy})
	}
	return services, nil
}

// planPath is where a release's plan is kept.
func (r *HostRunner) planPath(app string, env host.Environment, release int) string {
	return filepath.Join(r.Folder(app, env), "plans", strconv.Itoa(release)+".json")
}

// savedPlan is the plan a release was started with (kept for rollbacks); nil when there is none.
func (r *HostRunner) savedPlan(app string, env host.Environment, release *int) (*host.DeployPlan, error) {
	if release == nil {
		return nil, nil
	}
	data, err := os.ReadFile(r.planPath(app, env, *release))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var plan host.DeployPlan
	if err := json.Unmarshal(data, &plan); err != nil {
		return nil, err
	}
	return &plan, nil
}

// keepPlan keeps a release's plan next to it.
func (r *HostRunner) keepPlan(plan *host.DeployPlan) error {
	data, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	return writeAtomic(r.planPath(plan.App, plan.Environment, plan.Release), data)
}

// HTTPHealth says whether url answers below 500 (a redirect counts and is not followed) within timeout,
// asked every second, 5 s per request, without a proxy; false when the time is up or ctx ends.
func HTTPHealth(ctx context.Context, url string, timeout time.Duration) bool {
	client := &http.Client{
		Timeout:       5 * time.Second,
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	deadline := time.Now().Add(timeout)
	for {
		if answered(ctx, client, url) {
			return true
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Second):
		}
	}
}

// answered says whether one GET of url answered below 500; the body is closed unread.
func answered(ctx context.Context, client *http.Client, url string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode < http.StatusInternalServerError
}

// mountedFolder is the part of the release a service's container mounts: its root, or a static service's
// build output.
func mountedFolder(service host.ServicePlan) []string {
	if service.Runtime == host.Static {
		return []string{service.Root, service.Output}
	}
	return []string{service.Root}
}

// runArgs is `docker run` for one service: gVisor, read-only, no capabilities, the app's limits and
// network, its environment from envFile, and the labels the edge and the runner find it by.
func runArgs(plan *host.DeployPlan, service host.ServicePlan, releaseDir, name, envFile, user string) []string {
	folder := filepath.Join(append([]string{releaseDir}, mountedFolder(service)...)...)
	mount := []string{"-v", folder + ":/app:ro", "-w", "/app"}
	if service.Runtime == host.Static { // the runtime image serves /srv; the build's output is it
		mount = []string{"-v", folder + ":/srv:ro"}
	}
	route := ""
	if service.Route != nil {
		route = *service.Route
	}
	args := []string{"run", "-d", "--name", name}
	args = append(args, hardened(user)...)
	args = append(args, "--read-only", "--tmpfs", "/tmp:rw,size=256m", "--restart", "unless-stopped",
		"--network", appNetwork(plan.App, plan.Environment))
	args = append(args, limitArgs(plan.Limits)...)
	args = append(args, "--env-file", envFile)
	args = append(args, mount...)
	args = append(args, filesMount(plan, service.Runtime)...)
	args = append(args, "--label", "forge.app="+plan.App, "--label", "forge.env="+string(plan.Environment),
		"--label", "forge.release="+strconv.Itoa(plan.Release), "--label", "forge.service="+service.Name,
		"--label", "forge.port="+strconv.Itoa(service.Port), "--label", "forge.route="+route, service.Image)
	return append(args, service.Command...)
}

// limitArgs are an app's limits as docker run flags.
func limitArgs(limits host.Limits) []string {
	return []string{"--memory", strconv.Itoa(limits.MemoryMB) + "m", "--cpus", pyFloat(limits.CPUs),
		"--pids-limit", strconv.Itoa(limits.PIDs)}
}

// pyFloat is Python's str(float) for the numbers a plan holds: "1.0", "0.25", "2.0".
func pyFloat(f float64) string {
	text := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.ContainsAny(text, ".eEnN") {
		text += ".0"
	}
	return text
}
