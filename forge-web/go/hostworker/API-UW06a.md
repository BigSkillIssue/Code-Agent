# hostworker: the API the UW06a tests use

Written by the test porter of UW06a before the code exists. It adds to `API.md` (UW05), which stays valid.
Port note: `docs/umbau/uw06-port-note.md`; its *Entscheidungen der Orchestrierung* come first. The tests in
`package hostworker_test` use the exported names below; `export_test.go` (`package hostworker`) hands the
unexported ones listed under *Internal* to them, so those names and signatures are fixed too. Python:
`forge-web/packages/hostworker/src/forge_hostworker/{runner,docker,build,postgres,storage,migrate,lifecycle}.py`.

## iface.go (added)

```go
// DockerStream runs `docker <args>` with stdout going, byte for byte, to w; stderr is the result's Err
// (ring buffer). Out stays "". pg_dump and tar need it.
type DockerStream interface {
    RunOut(ctx context.Context, w io.Writer, args ...string) (DockerResult, error)
}
// DockerWithStream is what the runner needs: both. DockerCLI and the tests' stand-in are one.
type DockerWithStream interface { Docker; DockerStream }
```
`PlaceholderRunner` may stay (UW05 tests use it).

## docker.go

```go
const TailChars = 20_000 // DockerResult.Tail, in characters (runes)
// Tail: "\n".join of Out and Err, each right-trimmed of white space, empty ones left out; the last
// TailChars runes.
func (r DockerResult) Tail() string

type DockerCLI struct{ Binary string }
func NewDockerCLI(binary string) *DockerCLI
// Run: Binary with args, no shell, stdin empty (nil), the worker's environment passed on. stdout and stderr
// each kept in a ring buffer of the last 64 KiB (65536 bytes), cut at a rune boundary (valid UTF-8 when what
// was printed is). The child gets its own process group (Setpgid); when ctx ends the whole group gets
// SIGKILL, WaitDelay 5 s, and the result is ctx.Err() (errors.Is Canceled / DeadlineExceeded). A program
// that cannot start is an error; a non-zero exit is DockerResult{Code} with a nil error.
func (d *DockerCLI) Run(ctx context.Context, args ...string) (DockerResult, error)
func (d *DockerCLI) RunOut(ctx context.Context, w io.Writer, args ...string) (DockerResult, error)

// HostError is an expected failure with a hint (Python's HostError). Returned as *HostError.
type HostError struct{ Msg, HintText string }
func (e *HostError) Error() string // Msg
func (e *HostError) Hint() string  // HintText
```
Files: `docker.go`, `docker_unix.go` (Setpgid, kill -pgid), `docker_other.go`.

## docker_flags.go

```go
func RequireRunsc(ctx context.Context, d Docker) error            // `info --format {{json .Runtimes}}`, 60 s
func UsesUserns(ctx context.Context, d Docker) (bool, error)      // `info --format {{json .SecurityOptions}}` holds "name=userns"
func MappedID(containerID int, subids, name string) (int, error)  // start+id of the line `name:start:count` with id < count
type UserIDs struct{ UID, GID int } // host ids (Owner is metrics.go's function)
// ContainerOwner: not root and userns -> *HostError; not root -> nil, nil; root without userns -> the ids of
// user ("uid:gid"); root with userns -> MappedID of both from <etc>/subuid and <etc>/subgid ("dockremap").
func ContainerOwner(ctx context.Context, d Docker, user string, root bool, etc string) (*UserIDs, error)
func DefaultUser() string // "1000:1000" for root (and where there are no uids), else "<uid>:<gid>"
// HostPreflight is `run`'s check (cli.py serve): RequireRunsc, then ContainerOwner(r.Docker, r.User, root,
// etc); on success it sets r.Owner. (The type Preflight is taken, hence the name.)
func HostPreflight(r *HostRunner, root bool, etc string) Preflight
```
Texts (Python's, word for word): see docker.py; `Docker does not answer: <Tail, last 300>` / hint `start
Docker, and add the worker's user to the docker group`; `gVisor (runsc) is not a Docker runtime on this
host` / hint ``install gVisor and register it (`sudo runsc install`, then restart Docker); see
docs/EINRICHTUNG.md §11``; `Docker remaps users (userns-remap), so the worker must run as root` / hint
`start it with deploy/host/forge-host-worker.service`; `/etc/subuid or /etc/subgid has no range for
<name>` / hint `set "userns-remap": "default" in /etc/docker/daemon.json and restart Docker`.

## runner.go, release.go, lifecycle.go

```go
const HealthTimeout = 120 * time.Second
type AppState struct {
    Live     *int `json:"live"`
    Previous *int `json:"previous"`
}
type HostRunner struct {
    Docker        DockerWithStream
    Data          string        // <data>; an app is <Data>/apps/<app>-<env>
    User          string        // "uid:gid" the containers run as
    Owner         *UserIDs        // nil: nothing to hand over
    Health        func(ctx context.Context, url string, timeout time.Duration) bool // nil: HTTPHealth
    HealthTimeout time.Duration
    OnChange      func(ctx context.Context) // after an ok release, rollback, stop, start, delete, domains; nil: none
    Disk          DiskFunc      // Usage's disk; nil: DiskUsage
}
// NewHostRunner: User DefaultUser(), Health HTTPHealth, HealthTimeout HealthTimeout.
func NewHostRunner(d DockerWithStream, data string) *HostRunner
func (r *HostRunner) Run(ctx context.Context, job host.HostJob, source string, values map[string]string) (host.JobResult, error)
func (r *HostRunner) Usage(ctx context.Context) (host.HostUsage, error) // Meter{r.Docker, r.Data, r.Disk}
func (r *HostRunner) Folder(app string, env host.Environment) string    // <Data>/apps/<app>-<env>
func (r *HostRunner) State(app string, env host.Environment) (AppState, error) // missing state.json: {}
// HTTPHealth: GET url until a status < 500 (3xx counts: no redirects followed), no proxy, 5 s per
// request, 1 s between requests, false after timeout or when ctx ends.
func HTTPHealth(ctx context.Context, url string, timeout time.Duration) bool
// CleanUp (decision 10): removes <data>/tmp, checks, drills, android and archives entirely and
// crypto.RemoveStaleParts(<data>/outgoing); everything else stays. Missing folders are no error.
func CleanUp(data string) error
// SavedDomains: the list domains.json holds (strings only); [] (not nil) when missing or broken.
func SavedDomains(folder string) []string
// SourceError: the packed source cannot be unpacked safely; Run reports "the source was refused: <Reason>".
type SourceError struct{ Reason string }
func (e *SourceError) Error() string // Reason
```

`Run`: `RequireRunsc` before every job (no cache), then an explicit switch over the 14 kinds. Errors are
`JobResult{OK:false, Error, Hint}` (a `*HostError` keeps its hint); Run returns an `error` only when ctx ends
(also while it waits for the app's lock) or on a bug. `Seconds` rounded to one decimal.

| Case | JobResult.Error |
| --- | --- |
| planned kind without plan, or kind with source and `source == ""` | `the <kind> job came without its plan or source` |
| check, archive, restore_drill, sql, android (UW06b) | `this host worker cannot run <kind> jobs yet` |
| blob kinds and unknown kinds | `this host worker cannot run <kind> jobs` |
| `plan.build_image_network != "forge-build"` (decision 5) | `the plan names another build network` |
| service root or output with `:`, `,` or a control character (decision 6) | `the service <name> has a root or output Docker cannot mount` |
| env value (plan env, DATABASE_URL, secret) with `\n`, `\r` or NUL (decision 6) | `the value of <KEY> holds a line break or a NUL` |

None of these stops the app (Python's dispatch fell through to `stop`). The texts of runner.py, migrate.py,
postgres.py, storage.py and lifecycle.py stay word for word.

Lock (decision 9): one per `<app>-<env>` over the whole job, except `logs`; waiting counts towards ctx. A
host-wide lock around `ensureBuildNetwork`.

Throwaway containers (decision 7): build, migrate, the files' chown and the throwaway database get
`--label forge.job=<job id>` as their last label, right before the image; argv is otherwise Python's.
When ctx ends, with a fresh context (30 s): `ps -aq --filter label=forge.job=<id>`, then `rm -f <names...>`
(none listed: no rm).

Files (decision 11): `state.json`, `plans/<n>.json`, `plans/<n>.built`, `domains.json`, `db.json` and the
dumps are 0600; `apps/<app>-<env>`, `plans`, `tmp` and `backups` are 0700. Env files (also the database's)
are `<Data>/tmp/<16 hex>.env`, made with O_EXCL and 0600, one `KEY=VALUE\n` line per key in sorted order,
removed right after the `docker run`. `--cpus` is Python's `str(float)`: `1.0`, `0.25`, `2.0`.

## Internal (export_test.go)

```go
func dockerFor(ctx context.Context, d Docker, timeout time.Duration, args ...string) (DockerResult, error)
// only the child deadline ran out: DockerResult{Code:124, Err:"docker <args[0]> took longer than <%.0f s>s"}, nil
// the parent ctx ended: ctx.Err()
func writeAtomic(path string, data []byte) error             // temp + Sync + Rename, 0600, folders 0700; a link at path is replaced, not followed
func writeEnvFile(path string, env map[string]string) error  // O_WRONLY|O_CREATE|O_EXCL, 0600; bad value: nothing written, error names only the key
func unpack(archive, target string) error                    // errors are *SourceError
func fileDigest(path string) (string, error)                 // lower-case SHA-256 hex
func handOver(folder string, owner UserIDs) error              // Lchown of folder and everything below (no-op on Windows)
func waitReady(ctx context.Context, d Docker, name string, timeout time.Duration) error
func (r *HostRunner) throwawayDatabase(ctx context.Context, jobID, name, network, app string, mounts []string) (string, error)
```

`unpack` refuses, with these texts: symlink, hardlink, char/block device, FIFO -> `<name>: links and devices
are not unpacked`; absolute, `..` segment or any `\` -> `<name>: leaves the release's folder`; a declared or
counted size over 2 GiB in sum -> `the source is larger than 2 GB`; more than 100 000 entries -> `the source
has more than 100000 entries`; a name longer than 4096 bytes -> `the source has a path longer than 4096
characters`. Regular files get Python's `filter="data"` mode: `mode & 0o755`, no x bits when the owner has
none, then `| 0o600`; folders get the default mode (no setuid, setgid, sticky, g+w, o+w).

Database: `throwawayDatabase` -> `run -d --name <name> ... --tmpfs /var/lib/postgresql/data [-v mount]...
--env-file <Data>/tmp/<hex>.env --label forge.app=<app> --label forge.role=database --label
forge.job=<jobID> postgres:16`, 512m; text `the check's database could not start: <Tail, last 500>`.

## cmd/forge-hostworker

```go
type env struct {
    ... // as in UW05
    // host makes the real Docker side of `run` from --docker and --data: the preflight
    // (HostPreflight(r, os.Geteuid() == 0, "/etc")) and the runner r (NewHostRunner(NewDockerCLI(program), data)).
    // When set, it replaces preflight and runner. osEnv: set; the tests: nil, or their own.
    host func(program, data string) (hostworker.Preflight, hostworker.Runner)
}
```
`run` calls `hostworker.CleanUp(<data>)` after the preflight and before serving (an error is logged).
