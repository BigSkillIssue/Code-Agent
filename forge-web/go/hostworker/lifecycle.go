package hostworker

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// The end of the logs a job shows (lifecycle.py's LOG_LINES, runner.py's logs).
const (
	logLines       = "200"
	failedLogLines = "100"
	logChars       = 20_000
)

// domainsFile is where an app's own domains are kept, in its folder; the edge reads it.
const domainsFile = "domains.json"

// noLiveRelease is the answer for an app that has nothing to start or show here.
const noLiveRelease = "the app has no live release on this host"

// stop stops every container of the app; they stay on the host, and a release or start runs them again.
// The database has no forge.env label, so it keeps running.
func (r *HostRunner) stop(ctx context.Context, app string, env host.Environment) (host.JobResult, error) {
	listed, err := r.docker(ctx, "ps", "-q", "--filter", "label=forge.app="+app, "--filter", "label=forge.env="+string(env))
	if err != nil {
		return host.JobResult{}, err
	}
	if ids := splitFields(listed.Out); len(ids) > 0 {
		if _, err := r.docker(ctx, append([]string{"stop"}, ids...)...); err != nil {
			return host.JobResult{}, err
		}
	}
	state, err := r.State(app, env)
	if err != nil {
		return host.JobResult{}, err
	}
	return host.JobResult{OK: true, Release: orZero(state.Live)}, nil
}

// containers are the service containers of one release.
func (r *HostRunner) containers(ctx context.Context, app string, env host.Environment, release int) ([]string, error) {
	listed, err := r.docker(ctx, "ps", "-a", "--format", "{{.Names}}", "--filter", "label=forge.app="+app,
		"--filter", "label=forge.env="+string(env), "--filter", "label=forge.release="+strconv.Itoa(release))
	if err != nil {
		return nil, err
	}
	if listed.Code != 0 { // "none" would let their folders be emptied under them
		return nil, &HostError{Msg: "the app's containers could not be listed: " + lastRunes(listed.Tail(), 300),
			HintText: "see the Docker daemon's log"}
	}
	return splitFields(listed.Out), nil
}

// liveContainers are the containers of the live release (none without one).
func (r *HostRunner) liveContainers(ctx context.Context, app string, env host.Environment) (*int, []string, error) {
	state, err := r.State(app, env)
	if err != nil || state.Live == nil {
		return nil, nil, err
	}
	names, err := r.containers(ctx, app, env, *state.Live)
	return state.Live, names, err
}

// stopRelease stops a release's containers but keeps them: a rollback starts them again.
func (r *HostRunner) stopRelease(ctx context.Context, app string, env host.Environment, release int) error {
	names, err := r.containers(ctx, app, env, release)
	if err != nil || len(names) == 0 {
		return err
	}
	stopped, err := r.docker(ctx, append([]string{"stop"}, names...)...)
	if err == nil && stopped.Code != 0 {
		return &HostError{Msg: "the containers could not be stopped: " + lastRunes(stopped.Tail(), 300),
			HintText: "see the Docker daemon's log"}
	}
	return err
}

// dropRelease removes a release's containers, its build marker, its folder and its plan. The marker goes before the
// folder, or a half-removed folder could pass for a complete build.
func (r *HostRunner) dropRelease(ctx context.Context, app string, env host.Environment, release int) error {
	names, err := r.containers(ctx, app, env, release)
	if err != nil {
		return err
	}
	if err := r.remove(ctx, names); err != nil {
		return err
	}
	if err := removeIfThere(r.markerPath(app, env, release)); err != nil {
		return err
	}
	if err := os.RemoveAll(r.releaseDir(app, env, release)); err != nil {
		return err
	}
	return removeIfThere(r.planPath(app, env, release))
}

// remove removes containers; one that is not there is no error.
func (r *HostRunner) remove(ctx context.Context, names []string) error {
	if len(names) == 0 {
		return nil
	}
	removed, err := r.docker(ctx, append([]string{"rm", "-f"}, names...)...)
	if err != nil || removed.Code == 0 || onlyMissing(removed.Err) {
		return err
	}
	return &HostError{Msg: "the containers could not be removed: " + lastRunes(removed.Tail(), 300),
		HintText: "see the Docker daemon's log"}
}

// onlyMissing says whether docker complained about nothing but containers that are not there.
func onlyMissing(complaints string) bool {
	lines := strings.Split(strings.TrimSpace(complaints), "\n")
	return !slices.ContainsFunc(lines, func(line string) bool {
		return !strings.Contains(strings.ToLower(line), "no such container")
	})
}

// failedLogs is the end of the logs of the services that did not get healthy.
func (r *HostRunner) failedLogs(ctx context.Context, started []host.ServiceState) (string, error) {
	var parts []string
	for _, s := range started {
		if s.Healthy {
			continue
		}
		found, err := r.docker(ctx, "logs", "--tail", failedLogLines, s.Container)
		if err != nil {
			return "", err
		}
		parts = append(parts, "--- "+s.Name+"\n"+lastRunes(found.Tail(), 4000))
	}
	return lastRunes(strings.Join(parts, "\n"), logChars), nil
}

// startLive starts the live release's containers again (after a suspension).
func (r *HostRunner) startLive(ctx context.Context, app string, env host.Environment) (host.JobResult, error) {
	live, names, err := r.liveContainers(ctx, app, env)
	if err != nil {
		return host.JobResult{}, err
	}
	if len(names) == 0 {
		return host.JobResult{OK: false, Error: noLiveRelease}, nil
	}
	plan, err := r.savedPlan(app, env, live)
	if err != nil {
		return host.JobResult{}, err
	}
	if plan != nil {
		if err := checkLinks(plan, r.releaseDir(app, env, plan.Release)); err != nil {
			return host.JobResult{}, err
		}
	}
	started, err := r.docker(ctx, append([]string{"start"}, names...)...)
	if err != nil {
		return host.JobResult{}, err
	}
	if started.Code != 0 {
		return host.JobResult{OK: false, Release: orZero(live), Error: "the app could not start", LogTail: started.Tail()}, nil
	}
	return host.JobResult{OK: true, Release: orZero(live)}, nil
}

// liveLogs is the end of the live release's logs, service by service.
func (r *HostRunner) liveLogs(ctx context.Context, app string, env host.Environment) (host.JobResult, error) {
	live, names, err := r.liveContainers(ctx, app, env)
	if err != nil {
		return host.JobResult{}, err
	}
	var parts []string
	for _, name := range names {
		found, err := r.docker(ctx, "logs", "--tail", logLines, name)
		if err != nil {
			return host.JobResult{}, err
		}
		parts = append(parts, "--- "+name+"\n"+lastRunes(found.Tail(), 6000))
	}
	result := host.JobResult{OK: len(names) > 0, Release: orZero(live), LogTail: lastRunes(strings.Join(parts, "\n"), logChars)}
	if !result.OK {
		result.Error = noLiveRelease
	}
	return result, nil
}

// deleteApp removes everything of the app here: its containers, network, database and volumes, and its
// folder (releases, state, the database password, the dumps). The edge then drops it.
func (r *HostRunner) deleteApp(ctx context.Context, app string, env host.Environment) (host.JobResult, error) {
	database, list := dbContainer(app, env), r.listApp(app, env)
	labelled, err := r.docker(ctx, list...)
	if err != nil {
		return host.JobResult{}, err
	}
	for _, call := range [][]string{
		append(append([]string{"rm", "-f"}, splitFields(labelled.Out)...), database),
		{"network", "rm", appNetwork(app, env)},
		{"volume", "rm", "-f", filesVolume(app, env), database + "-data"},
	} {
		if _, err := r.docker(ctx, call...); err != nil {
			return host.JobResult{}, err
		}
	}
	if err := os.RemoveAll(r.Folder(app, env)); err != nil {
		return host.JobResult{}, err
	}
	left, err := r.docker(ctx, list...)
	if err != nil {
		return host.JobResult{}, err
	}
	gone, err := r.docker(ctx, "volume", "inspect", filesVolume(app, env))
	if err != nil {
		return host.JobResult{}, err
	}
	if strings.TrimSpace(left.Out) != "" || gone.Code == 0 {
		return host.JobResult{OK: false, Error: "parts of the app could not be removed", LogTail: lastRunes(left.Out, 2000)}, nil
	}
	return host.JobResult{OK: true}, nil
}

// listApp is `docker ps` of every container of the app in this environment, by id.
func (r *HostRunner) listApp(app string, env host.Environment) []string {
	return []string{"ps", "-a", "-q", "--filter", "label=forge.app=" + app, "--filter", "label=forge.env=" + string(env)}
}

// setDomains keeps the app's own domains (each verified by Forge Web); they replace the ones before. The
// file is a sorted JSON list written as Python's json.dumps wrote it.
func (r *HostRunner) setDomains(app string, env host.Environment, domains []string) (host.JobResult, error) {
	unique := slices.Compact(slices.Sorted(slices.Values(domains)))
	quoted := make([]string, 0, len(unique))
	for _, domain := range unique {
		text, err := json.Marshal(domain)
		if err != nil {
			return host.JobResult{}, err
		}
		quoted = append(quoted, string(text))
	}
	text := "[" + strings.Join(quoted, ", ") + "]"
	if err := writeAtomic(filepath.Join(r.Folder(app, env), domainsFile), []byte(text)); err != nil {
		return host.JobResult{}, err
	}
	return host.JobResult{OK: true}, nil
}

// SavedDomains are the app's own domains as the domains job kept them in folder: the strings of the list
// domains.json holds, [] (never nil) when it is missing or broken.
func SavedDomains(folder string) []string {
	domains := []string{}
	data, err := os.ReadFile(filepath.Join(folder, domainsFile))
	if err != nil {
		return domains
	}
	var found []any
	if json.Unmarshal(data, &found) != nil {
		return domains
	}
	for _, item := range found {
		if domain, ok := item.(string); ok {
			domains = append(domains, domain)
		}
	}
	return domains
}
