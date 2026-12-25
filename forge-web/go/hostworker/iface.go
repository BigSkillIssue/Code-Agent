package hostworker

import (
	"context"
	"errors"
	"io"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// Runner runs an app's job (UW06 brings the gVisor runner). source is the packed source's path ("" when the
// kind has none); values are the opened secrets (empty map when the kind has none). An error becomes
// "the host could not run the job: <err>".
type Runner interface {
	Run(ctx context.Context, job host.HostJob, source string, values map[string]string) (host.JobResult, error)
	Usage(ctx context.Context) (host.HostUsage, error)
}

// errNoApps is why the placeholder runs no app: the gVisor runner is not ported yet.
var errNoApps = errors.New("this host worker cannot run apps yet")

// PlaceholderRunner is what the UW05 program runs apps jobs with: Run returns the error
// "this host worker cannot run apps yet", so the server still hears back about every job it handed out.
// Usage is Meter.Usage when Meter is set; without one it reports no apps and, when DataDir is set, the
// free disk of the data folder, as metrics.usage does. The zero value is usable.
type PlaceholderRunner struct {
	Meter   *Meter
	DataDir string   // "": no disk in the report
	Disk    DiskFunc // nil: DiskUsage
}

// Run refuses every job, since this worker has no runner yet.
func (p PlaceholderRunner) Run(context.Context, host.HostJob, string, map[string]string) (host.JobResult, error) {
	return host.JobResult{}, errNoApps
}

// Usage measures through the Meter, or reports the data folder's free disk without one.
func (p PlaceholderRunner) Usage(ctx context.Context) (host.HostUsage, error) {
	if p.Meter != nil {
		return p.Meter.Usage(ctx)
	}
	usage := host.HostUsage{Apps: []host.AppUsage{}}
	if p.DataDir == "" {
		return usage, nil
	}
	free, err := (&Meter{DataDir: p.DataDir, Disk: p.Disk}).freeGB()
	if err != nil {
		return host.HostUsage{}, err
	}
	usage.DiskFreeGB = free
	return usage, nil
}

// MeshSync keeps the WireGuard mesh in step (UW07). Called after every successful poll, before the job of
// that answer starts, with the answer's mesh_revision. nil: no mesh. An error is only logged.
type MeshSync interface {
	Sync(ctx context.Context, api *API, revision int64) error
}

// Preflight checks the host before `run` serves (UW06: Docker, gVisor, the containers' owner). nil: no
// checks. An error that also has `Hint() string` is printed as "error: <err>\nhint: <hint>".
type Preflight func(ctx context.Context) error

// Exec runs a command with stdin and returns its stdout; the error says why it failed (wg, in UW05).
type Exec func(ctx context.Context, argv []string, stdin string) (string, error)

// DiskFunc reports a file system's free and total bytes for a path on it.
type DiskFunc func(path string) (free, total uint64, err error)

// Docker runs `docker <args>`; UW06 brings the real one, the tests a fake. An error means docker did not
// run at all; a command that ran and failed is a DockerResult with its exit code.
type Docker interface {
	Run(ctx context.Context, args ...string) (DockerResult, error)
}

// DockerStream runs `docker <args>` with stdout going, byte for byte, to w; stderr is the result's Err (the
// end of it) and Out stays "". pg_dump and tar need it: their output is binary and can be large.
type DockerStream interface {
	RunOut(ctx context.Context, w io.Writer, args ...string) (DockerResult, error)
}

// DockerWithStream is what the runner needs: both ways of running docker. DockerCLI is one.
type DockerWithStream interface {
	Docker
	DockerStream
}

// DockerResult is how one docker command ended: its exit code and what it printed.
type DockerResult struct {
	Code int
	Out  string
	Err  string
}
