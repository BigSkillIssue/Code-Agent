package hostworker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// takeBackWait is how long removing or stopping a release that did not go live may take, and switchWait how long
// the switch to one that did: Docker gives each container 10 s to stop.
const (
	takeBackWait = 2 * time.Minute
	switchWait   = 2 * time.Minute
)

// release builds and starts a release and switches to it only when every service is healthy; a release
// that does not get healthy is removed and the one before keeps running.
func (r *HostRunner) release(ctx context.Context, jobID string, plan *host.DeployPlan, source string, values map[string]string) (host.JobResult, error) {
	state, err := r.State(plan.App, plan.Environment)
	if err != nil {
		return host.JobResult{}, err
	}
	if is(state.Live, plan.Release) {
		_, built, err := r.builtFrom(plan, source)
		if err != nil {
			return host.JobResult{}, err
		}
		if built {
			return r.liveAgain(ctx, plan)
		}
	}
	releaseDir, failed, err := r.prepare(ctx, jobID, plan, source)
	if err != nil || failed != nil {
		return orFailed(failed), err
	}
	if err := checkLinks(plan, releaseDir); err != nil {
		return host.JobResult{}, err
	}
	url, err := r.databaseURL(ctx, plan)
	if err != nil {
		return host.JobResult{}, err
	}
	if err := r.ensureFiles(ctx, jobID, plan); err != nil {
		return host.JobResult{}, err
	}
	return r.goLive(ctx, plan, state, releaseDir, url, values)
}

// goLive starts a prepared release and makes it the live one. Whatever ends that before every service is healthy
// removes the release's containers again: they would restart for ever, and nobody would look for them.
func (r *HostRunner) goLive(ctx context.Context, plan *host.DeployPlan, state AppState, releaseDir, url string, values map[string]string) (host.JobResult, error) {
	started, err := r.startRelease(ctx, plan, releaseDir, url, values)
	if unhealthy := unhealthyNames(started); err == nil && len(unhealthy) > 0 {
		return r.removeUnhealthy(ctx, plan, state, started, unhealthy)
	}
	if err == nil {
		err = r.keepPlan(plan)
	}
	note := ""
	if err == nil {
		note, err = r.switchTo(ctx, plan.App, plan.Environment, plan.Release, state)
	}
	if err != nil {
		return host.JobResult{}, andThen(err, r.takeBack(ctx, plan))
	}
	return host.JobResult{OK: true, Release: int64(plan.Release), Services: started, LogTail: note}, nil
}

// andThen is err with what went wrong while cleaning up after it. Only err's kind counts for the job's answer.
func andThen(err, after error) error {
	if after == nil {
		return err
	}
	return fmt.Errorf("%w; and then: %s", err, after.Error())
}

// is says whether a release of the state is this one.
func is(release *int, n int) bool { return release != nil && *release == n }

// orZero is a release number for a result, 0 for none.
func orZero(n *int) int64 {
	if n == nil {
		return 0
	}
	return int64(*n)
}

// splitFields are the words docker printed, one name or id each.
func splitFields(text string) []string { return strings.Fields(text) }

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

// removeUnhealthy removes a release that did not get healthy and says why, with the end of its logs, which go with
// the containers. A job that ends while the logs are read still has the release removed.
func (r *HostRunner) removeUnhealthy(ctx context.Context, plan *host.DeployPlan, state AppState, started []host.ServiceState, unhealthy []string) (host.JobResult, error) {
	tail, err := r.failedLogs(ctx, started)
	removed := r.takeBack(ctx, plan)
	if err != nil {
		return host.JobResult{}, andThen(err, removed)
	}
	if removed != nil {
		tail = lastRunes(tail+"\n--- its containers were not removed\n"+removed.Error(), logChars)
	}
	return host.JobResult{
		OK: false, Release: orZero(state.Live), RolledBack: state.Live != nil, LogTail: tail,
		Error: strings.Join(unhealthy, ", ") + " did not get healthy; the release was removed",
	}, nil
}

// takeBack removes every container a release may have, by name: one whose `docker run` was cut off is among them.
func (r *HostRunner) takeBack(ctx context.Context, plan *host.DeployPlan) error {
	fresh, cancel := afterJob(ctx, takeBackWait)
	defer cancel()
	names := make([]string, 0, len(plan.Services))
	for _, service := range plan.Services {
		names = append(names, serviceContainer(plan.App, plan.Environment, service.Name, plan.Release))
	}
	return r.remove(fresh, names)
}

// releaseDir is a release's folder, which its containers mount.
func (r *HostRunner) releaseDir(app string, env host.Environment, release int) string {
	return filepath.Join(r.Folder(app, env), "releases", strconv.Itoa(release))
}

// markerPath is the file that says which source a release was built from; it is there only for a complete build.
func (r *HostRunner) markerPath(app string, env host.Environment, release int) string {
	return filepath.Join(r.Folder(app, env), "plans", strconv.Itoa(release)+".built")
}

// builtFrom is the source's digest, and whether the plan's release is there, built from that source.
func (r *HostRunner) builtFrom(plan *host.DeployPlan, source string) (digest string, built bool, err error) {
	digest, err = fileDigest(source)
	if err != nil {
		return "", false, err
	}
	kept, err := os.ReadFile(r.markerPath(plan.App, plan.Environment, plan.Release))
	return digest, err == nil && string(kept) == digest, nil // a marker that cannot be read counts as none
}

// prepare unpacks and builds the release once per release and source: a migrate job builds it and the
// release job after it uses that build. A failed build is the second value.
func (r *HostRunner) prepare(ctx context.Context, jobID string, plan *host.DeployPlan, source string) (string, *host.JobResult, error) {
	releaseDir := r.releaseDir(plan.App, plan.Environment, plan.Release)
	digest, built, err := r.builtFrom(plan, source)
	if err != nil || built {
		return releaseDir, nil, err
	}
	state, err := r.State(plan.App, plan.Environment)
	if err != nil {
		return "", nil, err
	}
	if err := r.clearRelease(ctx, plan, state); err != nil {
		return "", nil, err
	}
	if err := r.unpackFor(ctx, source, releaseDir); err != nil {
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
		return "", &host.JobResult{OK: false, Release: orZero(state.Live), LogTail: output.Tail(),
			Error: "the build of " + service.Name + " failed"}, nil
	}
	return releaseDir, nil, writeAtomic(r.markerPath(plan.App, plan.Environment, plan.Release), []byte(digest))
}

// clearRelease removes what an earlier try of this release left, containers first: they mount the folder. A
// release that is live or kept for a rollback is refused instead, since its containers would lose their files.
func (r *HostRunner) clearRelease(ctx context.Context, plan *host.DeployPlan, state AppState) error {
	if is(state.Live, plan.Release) || is(state.Previous, plan.Release) {
		return &HostError{Msg: "release " + strconv.Itoa(plan.Release) + " is in use and was built from another source",
			HintText: "deploy again to get a new release number"}
	}
	if err := privateDir(r.Folder(plan.App, plan.Environment)); err != nil {
		return err
	}
	return r.dropRelease(ctx, plan.App, plan.Environment, plan.Release)
}

// checkLinks refuses a release with a link where a service's folder is mounted, before anything of it starts.
func checkLinks(plan *host.DeployPlan, releaseDir string) error {
	for _, service := range plan.Services {
		if !plainFolder(releaseDir, mountedFolder(service)...) {
			return unmountable(service.Name)
		}
	}
	return nil
}

// startRelease starts every service of the release, one after the other, and checks its health.
func (r *HostRunner) startRelease(ctx context.Context, plan *host.DeployPlan, releaseDir, url string, values map[string]string) ([]host.ServiceState, error) {
	return eachService(plan, func(service host.ServicePlan, name string) (bool, error) {
		if _, err := r.docker(ctx, "rm", "-f", name); err != nil {
			return false, err
		}
		var started DockerResult
		err := withEnvFile(r.Data, serviceEnv(service, url, values), func(envFile string) error {
			var err error
			started, err = r.docker(ctx, runArgs(plan, service, releaseDir, name, envFile, r.User, r.Data)...)
			return err
		})
		if err != nil || started.Code != 0 {
			return false, err
		}
		return r.healthy(ctx, plan, service, name)
	})
}

// eachService calls start for the services of a release in order; how each one ended.
func eachService(plan *host.DeployPlan, start func(service host.ServicePlan, name string) (healthy bool, err error)) ([]host.ServiceState, error) {
	var states []host.ServiceState
	for _, service := range plan.Services {
		name := serviceContainer(plan.App, plan.Environment, service.Name, plan.Release)
		healthy, err := start(service, name)
		if err != nil {
			return nil, err
		}
		states = append(states, host.ServiceState{Name: service.Name, Container: name, Healthy: healthy})
	}
	return states, nil
}
