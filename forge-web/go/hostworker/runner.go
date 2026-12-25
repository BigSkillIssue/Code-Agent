package hostworker

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// dockerWait is how long a docker command may take unless its caller says otherwise (Python's default).
const dockerWait = 600 * time.Second

// changeWait is how long the edge may take after a job that changed what runs.
const changeWait = 5 * time.Minute

// AppState says which releases of an app are live and kept (state.json, as the Python worker wrote it).
type AppState struct {
	Live     *int `json:"live"`
	Previous *int `json:"previous"`
}

// HostRunner runs the jobs of one host: every app's service in a hardened gVisor container on the app's
// own network, its build in a throwaway one, one PostgreSQL per app. An app is <Data>/apps/<app>-<env>.
type HostRunner struct {
	Docker DockerWithStream
	Data   string   // <data>
	User   string   // "uid:gid" the containers run as
	Owner  *UserIDs // the host ids of User that release folders go to; nil: nothing to hand over
	// Health checks a service's URL; nil: HTTPHealth. HealthTimeout is its time; 0: HealthTimeout.
	Health        func(ctx context.Context, url string, timeout time.Duration) bool
	HealthTimeout time.Duration
	OnChange      func(ctx context.Context) // after a change of what runs (the edge reloads); nil: none
	Disk          DiskFunc                  // Usage's disk; nil: DiskUsage

	mu    sync.Mutex
	gates map[string]chan struct{} // one lock per <app>-<env>, and the build network's
}

// NewHostRunner is a runner of d on the data folder data, with the defaults: DefaultUser, HTTPHealth and
// HealthTimeout.
func NewHostRunner(d DockerWithStream, data string) *HostRunner {
	return &HostRunner{Docker: d, Data: data, User: DefaultUser(), Health: HTTPHealth, HealthTimeout: HealthTimeout}
}

// Folder is an app's folder on the host.
func (r *HostRunner) Folder(app string, env host.Environment) string {
	return filepath.Join(r.Data, "apps", app+"-"+string(env))
}

// State is which releases of an app are live and kept; an app without state.json has none.
func (r *HostRunner) State(app string, env host.Environment) (AppState, error) {
	var state AppState
	data, err := os.ReadFile(filepath.Join(r.Folder(app, env), "state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	return state, json.Unmarshal(data, &state)
}

// save remembers which releases are live and kept.
func (r *HostRunner) save(app string, env host.Environment, state AppState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(r.Folder(app, env), "state.json"), data)
}

// Usage is what the apps on this host use now, measured through Docker and the data folder.
func (r *HostRunner) Usage(ctx context.Context) (host.HostUsage, error) {
	return (&Meter{Docker: r.Docker, DataDir: r.Data, Disk: r.Disk}).Usage(ctx)
}

// Run runs one job. Expected failures are a JobResult with ok false (a *HostError keeps its hint); Run
// returns an error only when ctx ends (also while it waits for the app's lock) or when something unexpected
// broke. gVisor is checked before every job, not once: a runtime that went away must stop the next job.
func (r *HostRunner) Run(ctx context.Context, job host.HostJob, source string, values map[string]string) (host.JobResult, error) {
	started := time.Now()
	result, err := r.run(ctx, job, source, values)
	if err != nil {
		return host.JobResult{}, err
	}
	if result.OK && changesWhatRuns(job.Kind) && r.OnChange != nil {
		// The job may have ended in the meantime; the edge must still hear of what runs now.
		fresh, cancel := afterJob(ctx, changeWait)
		defer cancel()
		r.OnChange(fresh)
	}
	result.Seconds = math.Round(time.Since(started).Seconds()*10) / 10
	return result, nil
}

// changesWhatRuns says whether a job of this kind changes what the edge serves.
func changesWhatRuns(kind host.JobKind) bool {
	switch kind {
	case host.Release, host.Rollback, host.Stop, host.Start, host.Delete, host.Domains:
		return true
	}
	return false
}

// run checks gVisor and the job, takes the app's lock and runs the job's own work.
func (r *HostRunner) run(ctx context.Context, job host.HostJob, source string, values map[string]string) (host.JobResult, error) {
	if err := RequireRunsc(ctx, r.Docker); err != nil {
		return failure(ctx, err)
	}
	if refusal := refuse(job, source, values); refusal != nil {
		return failure(ctx, refusal)
	}
	if job.Kind != host.Logs { // logs only reads, and may watch a release that takes long
		unlock, err := acquire(ctx, r.gate(lockName(job)))
		if err != nil {
			return host.JobResult{}, err
		}
		defer unlock()
	}
	result, err := r.dispatch(ctx, job, source, values)
	if ctx.Err() != nil {
		r.removeThrowaways(ctx, job.ID)
	}
	if err != nil {
		return failure(ctx, err)
	}
	return result, nil
}

// failure turns an error into the job's answer: a cut-off job stays an error, an expected failure becomes
// a result, anything else is returned for the client to report.
func failure(ctx context.Context, err error) (host.JobResult, error) {
	if ctx.Err() != nil {
		return host.JobResult{}, ctx.Err()
	}
	var hostErr *HostError
	if errors.As(err, &hostErr) {
		return host.JobResult{OK: false, Error: hostErr.Msg, Hint: hostErr.HintText}, nil
	}
	var sourceErr *SourceError
	if errors.As(err, &sourceErr) {
		return host.JobResult{OK: false, Error: "the source was refused: " + sourceErr.Reason}, nil
	}
	return host.JobResult{}, err
}

// lockName is the lock a job takes: its app in its environment (the plan's, when it carries one).
func lockName(job host.HostJob) string {
	if job.Plan != nil {
		return job.Plan.App + "-" + string(job.Plan.Environment)
	}
	return job.App + "-" + string(job.Environment)
}

// dispatch runs the job's own work. Every kind is named: Python's dispatch fell through to stop, which
// stopped an app for a kind it did not know.
func (r *HostRunner) dispatch(ctx context.Context, job host.HostJob, source string, values map[string]string) (host.JobResult, error) {
	switch job.Kind {
	case host.Release:
		return r.release(ctx, job.ID, job.Plan, source, values)
	case host.Migrate:
		return r.migrate(ctx, job.ID, job.Plan, source)
	case host.Backup:
		return r.backup(ctx, job.App, job.Environment)
	case host.Rollback:
		return r.rollback(ctx, job.App, job.Environment)
	case host.Stop:
		return r.stop(ctx, job.App, job.Environment)
	case host.Start:
		return r.startLive(ctx, job.App, job.Environment)
	case host.Logs:
		return r.liveLogs(ctx, job.App, job.Environment)
	case host.Delete:
		return r.deleteApp(ctx, job.App, job.Environment)
	case host.Domains:
		return r.setDomains(job.App, job.Environment, job.Domains)
	case host.Check:
		return r.check(ctx, job.ID, job.Plan, source)
	case host.Archive:
		return r.archive(ctx, job, values)
	case host.RestoreDrill:
		return r.restoreDrill(ctx, job, source, values)
	case host.SQL:
		return r.sql(ctx, job)
	case host.Android:
		return r.android(ctx, job, source)
	}
	return host.JobResult{OK: false, Error: "this host worker cannot run " + string(job.Kind) + " jobs"}, nil
}

// known says whether dispatch runs this kind.
func known(kind host.JobKind) bool {
	switch kind {
	case host.Release, host.Migrate, host.Backup, host.Rollback, host.Stop, host.Start, host.Logs, host.Delete, host.Domains,
		host.Check, host.Archive, host.RestoreDrill, host.SQL, host.Android:
		return true
	}
	return false
}

// refuse is why a job is not run at all (nil: it is): a kind this worker does not run, a missing plan,
// source, query or build, or a plan that asks for more than the server may (see checkPlan).
func refuse(job host.HostJob, source string, values map[string]string) error {
	kind := string(job.Kind)
	switch {
	case !known(job.Kind):
		return &HostError{Msg: "this host worker cannot run " + kind + " jobs"}
	case (job.Kind.Planned() && job.Plan == nil) || (job.Kind.WithSource() && source == ""):
		return &HostError{Msg: "the " + kind + " job came without its plan or source"}
	case job.Kind == host.SQL && job.SQL == nil:
		return &HostError{Msg: "the sql job came without its query"}
	case job.Kind == host.Android && job.Android == nil:
		return &HostError{Msg: "the android job came without its build"}
	case job.Plan != nil && job.Kind.Planned():
		return checkPlan(job.Plan, values)
	}
	return nil
}

// checkPlan refuses what Python let through by chance: a build network other than forge-build (builds
// must stay behind the firewall's rules), a root or output Docker would read as more than a path, a service
// name that another environment's containers could have, and an env value that would add a line to an env file.
// The errors name keys, never values.
func checkPlan(plan *host.DeployPlan, values map[string]string) error {
	if plan.BuildImageNetwork != buildNetwork {
		return &HostError{Msg: "the plan names another build network"}
	}
	for _, service := range plan.Services {
		if strings.HasPrefix(service.Name, "staging-") || strings.HasPrefix(service.Name, "production-") {
			// forge-<app>-staging-<service> would be the name of a service of the app <app>-staging, too.
			return &HostError{Msg: "the service name " + service.Name + " is reserved",
				HintText: "a service name must not start with staging- or production-"}
		}
		if !mountable(service.Root) || !mountable(service.Output) {
			return unmountable(service.Name)
		}
		env := map[string]string{}
		for key, value := range service.Env {
			env[key] = value
		}
		for _, name := range service.Secrets {
			if value, ok := values[name]; ok {
				env[name] = value
			}
		}
		if err := checkEnv(env); err != nil {
			return err
		}
	}
	return nil
}

// gate is the lock of this name, made on first use.
func (r *HostRunner) gate(name string) chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.gates == nil {
		r.gates = map[string]chan struct{}{}
	}
	g, ok := r.gates[name]
	if !ok {
		g = make(chan struct{}, 1)
		r.gates[name] = g
	}
	return g
}

// acquire takes a lock, or gives up when ctx ends; the wait counts towards the job's time.
func acquire(ctx context.Context, gate chan struct{}) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case gate <- struct{}{}:
		return func() { <-gate }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// docker runs a docker command under Python's default time limit.
func (r *HostRunner) docker(ctx context.Context, args ...string) (DockerResult, error) {
	return dockerFor(ctx, r.Docker, dockerWait, args...)
}
