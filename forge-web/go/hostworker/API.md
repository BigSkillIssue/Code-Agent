# hostworker: the API the UW05 tests use

Written by the test porter of UW05 before the code exists (docs/UMBAU.md, phase 1). The tests in this folder
(`package hostworker_test`) and in `cmd/forge-hostworker` (`package main`) use exactly what is listed here. The
porter may add unexported helpers and more files, but not change these names, types or texts without the
orchestrator. Python: `forge-web/packages/hostworker/src/forge_hostworker/`. Wire types come only from
`wire/host` (UW03), sealing from `crypto` (UW04, imported as `fwcrypto`).

Proposed files (port note, section 6): `api.go`, `client.go`, `poll.go`, `job.go`, `roles.go`, `blobs.go`,
`metrics.go`, `downloads.go`, `join.go`, `doctor.go`, `iface.go`, `disk_linux.go`, `disk_other.go`; each under
500 lines.

## Interfaces and function types (`iface.go`)

```go
// Runner runs an app's job (UW06 brings the gVisor runner). source is the packed source's path ("" when the
// kind has none); values are the opened secrets (empty map when the kind has none). An error becomes
// "the host could not run the job: <err>".
type Runner interface {
    Run(ctx context.Context, job host.HostJob, source string, values map[string]string) (host.JobResult, error)
    Usage(ctx context.Context) (host.HostUsage, error)
}

// PlaceholderRunner is what the UW05 program runs apps jobs with: Run returns the error
// "this host worker cannot run apps yet" (so the result says
// "the host could not run the job: this host worker cannot run apps yet"); Usage is Meter.Usage when Meter
// is set, else an empty HostUsage. The zero value is usable.
type PlaceholderRunner struct{ Meter *Meter }

// MeshSync keeps the WireGuard mesh in step (UW07). Called after every successful poll, before the job of
// that answer starts, with the answer's mesh_revision. nil: no mesh. An error is only logged.
type MeshSync interface {
    Sync(ctx context.Context, api *API, revision int64) error
}

// Preflight checks the host before `run` serves (UW06: Docker, gVisor, the containers' owner). nil: no checks.
// An error that also has `Hint() string` is printed as "error: <err>\nhint: <hint>".
type Preflight func(ctx context.Context) error

// Exec runs a command with stdin and returns its stdout; the error says why it failed (wg, in UW05).
type Exec func(ctx context.Context, argv []string, stdin string) (string, error)

// DiskFunc reports a file system's free and total bytes for a path on it.
type DiskFunc func(path string) (free, total uint64, err error)

// DiskUsage is the real DiskFunc: unix.Statfs in disk_linux.go; disk_other.go is a stub that builds on
// darwin and windows (the tests always inject a DiskFunc).
func DiskUsage(path string) (free, total uint64, err error)

// Docker runs `docker <args>`; UW06 brings the real one, the tests a fake.
type Docker interface {
    Run(ctx context.Context, args ...string) (DockerResult, error)
}
type DockerResult struct {
    Code int
    Out  string
    Err  string
}
```

## API (`api.go`)

```go
// API is one Forge Web server as the worker reaches it.
type API struct {
    Server  string       // Forge Web's URL; a trailing "/" is dropped before paths are added
    Token   string       // "Authorization: Bearer <Token>" on every request; "" sends none (the join)
    Version string       // "X-Forge-Host-Worker" on every request and PollRequest.version, cut to 40 characters
    HTTP    *http.Client // nil: a client without an overall timeout; per-call deadlines (port note, section 5)
}
```

## Client (`client.go`, `poll.go`, `job.go`, `roles.go`)

```go
const (
    NotApps    = "this host does not have the apps role, so it runs no apps"
    NotStorage = "this host does not have the storage role, so it keeps no blobs"
)

type Client struct {
    API        *API
    Key        [32]byte      // the host's X25519 private key; the secrets are sealed to it
    Runner     Runner
    DataDir    string        // uploads wait in <DataDir>/outgoing/<job id>.fbk (archive) and .aab (android)
    Slots      int           // 1..8
    Blobs      *BlobStore    // the storage role's
    Mesh       MeshSync      // nil: none
    Devices    bool          // --devices (the device loop itself is UW07)
    UsageEvery time.Duration // the usage loop's interval
    Sleep      func(ctx context.Context, d time.Duration) // every wait: backoff and the usage interval;
                                                          // returns early when ctx ends. nil: a timer
    Log        *slog.Logger  // nil: slog.Default()
}

// NewClient: Slots 2, UsageEvery 300 s, Blobs NewBlobStore(<dataDir>/blobs), no Mesh, no Devices.
func NewClient(api *API, key [32]byte, runner Runner, dataDir string) *Client

// Serve asks for jobs until ctx ends, then cancels the running jobs and the role loops, waits for them and
// returns nil. A failed poll (any status >= 400, 401 included; a broken or invalid answer; no answer) is
// logged ("asking the server for work failed: ...") and waits 1, 2, 4 ... at most 60 s, back to 1 s after
// a good answer. With every slot busy it does not poll until a job ends. The role loops start once, after
// the first answer that names roles. Every job gets a result, also when it fails.
func (c *Client) Serve(ctx context.Context) error

// Poll is one long poll (POST /api/host/poll, JSON PollRequest{free_slots: max(Slots-running, 1), version,
// running: the running job ids, sorted, [] and never null}). It keeps the answer's roles and mesh revision
// and returns its job (nil: none). Any status >= 400, a broken answer or an invalid job is an error.
func (c *Client) Poll(ctx context.Context) (*host.HostJob, error)

// Roles are the roles of the last answer (an answer without roles: [apps]; unknown roles left out).
func (c *Client) Roles() []host.Role

// Secrets fetches GET /api/host/jobs/{id}/secrets and opens the box with Key. A box that does not open
// wraps crypto.ErrSealed; JSON that is not an object of strings is the error
// "the secrets are not names and values".
func (c *Client) Secrets(ctx context.Context, jobID string) (map[string]string, error)

// Report sends POST /api/host/jobs/{id}/result. Any 2xx is fine; 409 is nil (logged:
// "the server no longer waits for job <id>"); any other status >= 400 is an error.
func (c *Client) Report(ctx context.Context, jobID string, result host.JobResult) error
```

Results of jobs (client.py `handle`, `handle_blob`):

| Case | JobResult |
| --- | --- |
| blob job without the storage role | `ok:false, error: NotStorage` |
| other job without the apps role | `ok:false, error: NotApps` (the runner is not called) |
| `Runner.Run` (or a blob job) over `timeout_s` | `ok:false, error:"the job took longer than its time limit"` |
| source, secrets, runner or upload fails | `ok:false, error:"the host could not run the job: <err>"` |
| a blob job fails (HTTP status, I/O) | `ok:false, error:"the node could not run the job: <err>"` |

Error, hint and log tail are cut to their wire limits (2000, 2000, 20000 characters) before sending, so the
server never refuses a result with 422. Only `Runner.Run` (and the blob job) is under `timeout_s`; downloads
and uploads have their own deadlines (600 s, 3600 s). The source is fetched (GET .../source) into
`os.MkdirTemp("", "forge-host-*")/source.tar.gz`, removed after the job. Archive jobs upload
`<DataDir>/outgoing/<id>.fbk` to POST .../archive, android jobs `<id>.aab` to POST .../artifact, both
`Content-Type: application/octet-stream`, only after an ok result; the file is removed after the upload
whether it worked or not.

Role loops: apps -> report `Runner.Usage` to POST /api/host/metrics every `UsageEvery` (failures only logged:
"reporting what the apps use failed: ..."); storage without apps -> report
`HostUsage{apps: [], disk_free_gb: Blobs.Room()/1e9}`; other roles log "this host's roles <a, b> have nothing
to run yet"; `Devices` without apps logs "--devices needs the apps role; no emulators run on this host".

## BlobStore (`blobs.go`)

```go
type BlobStore struct {
    Root     string   // <data>/blobs; a blob is <Root>/<owner>/<id> (0600, folders 0700)
    KeepFree float64  // share of the disk that stays free
    MaxBytes int64    // 0: no quota beyond KeepFree
    Disk     DiskFunc // nil: DiskUsage
}
func NewBlobStore(root string) *BlobStore // KeepFree 0.10, MaxBytes 0

func (b *BlobStore) Used() (int64, error)   // bytes of all files below Root (0 when Root is missing)
func (b *BlobStore) Room() (int64, error)   // free - total*KeepFree, at most MaxBytes-Used with a quota, never < 0
func (b *BlobStore) Path(ref host.BlobRef) (string, error) // error unless owner ^[a-z0-9][a-z0-9-]{0,63}$ and id ^[0-9a-f]{32}$

// Run runs a blob job; a job without a blob is JobResult{ok:false, error:"the job names no blob"}.
func (b *BlobStore) Run(ctx context.Context, api *API, job host.HostJob) (host.JobResult, error)
func (b *BlobStore) Put(ctx context.Context, api *API, ref host.BlobRef) (host.JobResult, error)
func (b *BlobStore) Get(ctx context.Context, api *API, ref host.BlobRef) (host.JobResult, error)
func (b *BlobStore) Delete(ref host.BlobRef) (host.JobResult, error)

// RemoveBlobParts removes <root>/*/<32 hex>.part, the leftovers of a put that was cut short (run calls it at
// its start); nothing else is touched. A missing root is no error.
func RemoveBlobParts(root string) error
```

Texts (blobs.py): `put` kept already with the same SHA-256 -> ok without a download; `size > Room()` ->
`error:"no room for the blob on this node", hint:"free disk space or give the node a larger quota"`; GET
/api/host/blob/{id} into `<id>.part` (0600) -> more bytes than `size`: `"the blob is larger than announced"`;
other size or SHA-256: `"the blob arrived changed or cut off"`; `.part` never stays. HTTP status >= 400 on
the GET is an error (not a JobResult). `get`: missing file -> `"the blob is not on this node"`; PUT
/api/host/blob/{id} (`application/octet-stream`) answered >= 400 -> `"Forge Web refused the blob (<code>)"`.
`delete`: always ok. A bad owner or id is an error (or a JobResult with ok false) and no request.

## Metrics (`metrics.go`)

```go
func Megabytes(text string) float64               // "1.2kB", "3.4MiB", "0B" -> MB; anything else 0
func Owner(name, app, env string) (string, string, bool) // labels, or the name forge-<app>-<env>-db

type Meter struct {
    Docker  Docker
    DataDir string
    Disk    DiskFunc // nil: DiskUsage
}
// Usage: `docker ps -a --filter label=forge.app --format <5 tab-separated columns>` (roles check, build and
// migrate skipped), `docker stats --no-stream --format {{json .}} <running...>` (left out when none runs),
// `docker system df -v --format {{json .Volumes}}`; volumes forge-<app>-<env>-files and
// forge-<app>-<env>-db-data plus <DataDir>/apps/<app>-<env>; disk_free_gb = free/1e9 rounded to 2 places.
func (m *Meter) Usage(ctx context.Context) (host.HostUsage, error)
```

## Downloads (`downloads.go`)

```go
const (
    DownloadsRoot = "/var/lib/caddy/forge-downloads"
    Manifest      = ".files.json" // {name: SHA-256 upper case}
)
type Downloads struct {
    API  *API
    Root string
    Log  *slog.Logger // nil: slog.Default()
}
func NewDownloads(api *API, root string) *Downloads
func (d *Downloads) Folder(app string) string            // <Root>/<app>/windows
func (d *Downloads) Offered(app string) (string, bool)   // the folder, when it holds a manifest
// Sync: GET /api/host/downloads (an error for status >= 400 or an invalid list), then every app: nothing when
// the manifest equals the list, else fetch into <Root>/<app>/.windows.new (files 0644, folders 0755, 600 s
// per file), check size and SHA-256 (compared in upper case), write the manifest, swap via .windows.old. A
// failed app keeps its old folder, leaves no .windows.new, is logged ("the downloads of <app> stay as they
// were: ...") and does not stop the others. Folders under Root of apps that offer nothing are removed;
// files there are left.
func (d *Downloads) Sync(ctx context.Context) error
```

## Join and keys (`join.go`)

```go
const (
    KeyFile   = "host.key" // 32 raw bytes, 0600
    TokenFile = "token"    // the token and "\n", 0600
    WGKeyFile = "wg.key"   // `wg genkey`'s output and "\n", 0600
)
type JoinOptions struct {
    API      *API   // Server, Version, HTTP (Token is not sent)
    Code     string
    Data     string
    Endpoint string // "": none (null in the request)
    Exec     Exec   // runs wg; nil: WireGuardExec(30 * time.Second)
}
// Join, in Python's order: code must start "fjn_"; DATA/token must not exist; EnsureKey; wg.key made once
// with `wg genkey`, then `wg pubkey` with the key on stdin; the request is validated (a bad endpoint fails
// here with the wire's text); POST /api/host/join (no Authorization, X-Forge-Host-Worker, JSON JoinRequest,
// endpoint null when ""); a status other than 200 writes no token; the answer's token goes to DATA/token.
func Join(ctx context.Context, o JoinOptions) (host.JoinAnswer, error)

// WireGuardExec runs wg from PATH with this timeout.
func WireGuardExec(timeout time.Duration) Exec
func EnsureKey(data string) ([32]byte, error) // made once (folder created, file 0600)
func LoadKey(path string) ([32]byte, error)
// ReadToken: the trimmed content of tokenFile (or <data>/token when tokenFile is ""), and when that is
// missing or empty the trimmed getenv("FORGE_HOST_TOKEN"). No prefix check.
func ReadToken(tokenFile, data string, getenv func(string) string) string
```

Join errors, word for word (the program prints `error: <text>` and exits 2):

| Case | Text |
| --- | --- |
| code without `fjn_` | `a join code starts with fjn_; an admin makes one in Forge Web` |
| token exists | `<data>/token exists: this host has joined (remove it to join again)` (`filepath.Join`) |
| wg missing (WireGuardExec) | `` `wg` is missing; install wireguard-tools `` |
| wg over its time (WireGuardExec) | `` `wg genkey` did not finish `` (argv joined by spaces) |
| wg exit != 0 (WireGuardExec) | `` `wg genkey` failed: <stderr trimmed, first 500 characters> `` |
| pubkey not a 32-byte base64 key | `` `wg pubkey` printed no key `` |
| an error of Exec | its text, unchanged |
| no answer | `Forge Web did not answer: <err>` |
| status != 200 | `Forge Web refused (<code>): <JSON detail if a string, else the body; first 500 characters>` |

## Doctor (`doctor.go`; the Docker, gVisor, Caddy and firewall checks come with UW06/UW07)

```go
const MinFreeGB = 10
type Check struct{ Name, Detail, Fix string; OK bool }
// DataChecks: "host key", "token" (file, or a non-empty FORGE_HOST_TOKEN), "disk" (free GiB >= minFreeGB).
func DataChecks(data string, minFreeGB float64, getenv func(string) string, disk DiskFunc) []Check
// Report: one line per check, "ok   <name>: <detail>" or "FAIL <name>: <detail>", and below a failed one
// with a fix "     fix: <fix>"; lines joined by "\n", no final newline.
func Report(checks []Check) string
```

Texts: host key `there is a host key` / `no host key`, fix `forge-host-worker keygen --data <data>`; token
`there is a host token` / `no host token`, fix `make one in Forge Web (Admin, Hosting) and save it as
<data>/token`; disk `<free GiB, %.0f> GB free`, fix `free at least <minFreeGB, %g> GB`.

## The program (`cmd/forge-hostworker`, package main)

```go
const progName = "forge-host-worker" // every text; the folder keeps its name
var version = "0.0.0-dev"            // -ldflags "-X main.version=..."

// env is everything the program takes from outside, so the tests can set it.
type env struct {
    ctx       context.Context     // the program's life: run stops when it ends (as on SIGINT/SIGTERM)
    getenv    func(string) string // FORGE_HOST_TOKEN is the only variable read
    exec      hostworker.Exec     // wg
    preflight hostworker.Preflight
    runner    hostworker.Runner   // apps jobs: hostworker.PlaceholderRunner in UW05
    disk      hostworker.DiskFunc // blobs' room and doctor's disk check
}
func osEnv() env // the real one: signal context, os.Getenv, WireGuardExec(30 s), no preflight, placeholder, DiskUsage
func runIn(e env, args []string, stdout, stderr io.Writer) int
func run(args []string, stdout, stderr io.Writer) int // runIn(osEnv(), ...)
```

Commands: `join --server --code --data [--endpoint]`, `keygen --data`, `doctor --data [--docker] [--test-image]`,
`firewall [--apply] [--allow ADDR]...` (UW07), `run --server --data [--token-file] [--slots 2] [--devices]
[--docker docker] [--blob-quota-gb 0] [--apps-domain --legal-base] [--caddy-data] [--downloads] [--wg-config]`.
`--version` (top level): `forge-host-worker <version>\n`, exit 0. `--help` anywhere: exit 0. No or an unknown
command, a missing required flag, a `--server` that `wire.ServerURLProblem` refuses (`join` and `run`: https, or
http to this machine; UW09a), `--slots` outside 1..8, or `--apps-domain` without `--legal-base` (or the
other way round): exit 2. An error prints exactly `error: <text>\n` to stderr, nothing before it, exit 2.

- join: success prints `joined as <name> (<host_id>), roles: <a, b>; next: forge-host-worker run --server
  <server as given> --data <data as given>\n`, exit 0.
- keygen: `made <data>/host.key; register this public key in Forge Web: <b64>\n` or, when it exists,
  `<data>/host.key exists; its public key: <b64>\n`; exit 0.
- doctor: prints `Report(...)` and "\n"; exit 0 when every check is ok, else 1.
- run: token (`ReadToken`) must start with `fhw_`, else
  `error: no host token (it starts with fhw); make one in Forge Web's admin pages and put it into --token-file or FORGE_HOST_TOKEN`;
  then `<data>/host.key` must exist, else ``error: no host key; run `forge-host-worker keygen --data ...` first``;
  then `preflight`; then `RemoveBlobParts(<data>/blobs)`; then the client serves until `ctx` ends: exit 0.
  `--blob-quota-gb` sets `MaxBytes = gb * 1e9`.
