# UW08 API the tests are written against

The tests in this folder (`*_test.go`, package `winworker_test`) and in `cmd/forge-winworker/cmd_test.go`
(package `main`) use exactly the names below. Python names in brackets. Files: as in the port note, section 5
(`source.go`, `jobs.go`, `runner.go`, `proc_windows.go`/`proc_other.go`, `sandbox.go`, `sandbox_script.go`,
`device.go`, `device_client.go`, `client.go`, `service_windows.go`/`service_other.go`, `scripts/*.ps1`).
Wire types only from `wire/win` and `wire/devicewire`; `win.ReleaseFiles` lives in `wire/win` (`release.go`).

## wire/win

```go
type ReleaseFile struct{ Name string; Required bool }
func ReleaseFiles(packID, version string) []ReleaseFile // [release_files], in Python's order
```

## Constants and variables

```go
const (
    SourceFile = "source.tar.gz" // [SOURCE]
    AppZip     = "app.zip"       // [APP_ZIP]
    UploadZip  = "upload.zip"    // [UPLOAD]
    MaxUnpacked int64 = 4 << 30  // bytes of a commit or a published app, unpacked
    MaxEntries        = 200_000  // entries of a packed commit (new in Go, decision 7)
    MaxIcon     int64 = 1 << 20
    MaxOutput         = 2_000_000 // characters of a command's output kept
    TailChars         = 20_000    // characters of output in log_tail [tail]
    MaxScreen   int64 = 6 << 20   // bytes of one screenshot
    TokenEnv          = "WIN_WORKER_TOKEN"
    SandboxJob        = `C:\job`
    SandboxTools      = `C:\forge-tools`
    DefaultMemoryMB   = 8192
    VelopackHint      = "is vpk installed on this machine (`dotnet tool install -g vpk`)? Does the app call VelopackApp.Build().Run() first (`forge app new` does)?"
    SigningLog        = "(the signing machine keeps its log)"
)
var Quiet = map[string]string{"DOTNET_CLI_TELEMETRY_OPTOUT": "1", "DOTNET_NOLOGO": "1", "KIOTA_TUTORIAL_ENABLED": "false"}
var DefaultLauncher = []string{"WindowsSandbox.exe"}
var SandboxProcesses = []string{"WindowsSandboxRemoteSession.exe", "WindowsSandboxClient.exe", "WindowsSandbox.exe"}
var DefaultStops [][]string // {"taskkill", "/F", "/IM", p} for each of SandboxProcesses, in order
var DeviceScript string     // //go:embed scripts/device.ps1, byte for byte the Python device_script.SCRIPT
```

## Source (`source.go`)

```go
type SourceError struct{ Message string } // Error() == Message; returned as *SourceError
func Unpack(archive, target string) error // = UnpackLimited(archive, target, MaxUnpacked, MaxEntries)
func UnpackLimited(archive, target string, maxBytes int64, maxEntries int) error
func AssemblyName(project string) (string, error)
func Counted(results string) (passed, failed int64, err error) // *.trx directly in results
func Tail(output string) string                               // last TailChars runes
func SafeParts(name string) ([]string, error)                  // parts after "app/"
func ZipApp(publish, icon, target string) (int64, error)       // icon "" = none; ZIP's size
func UnzipApp(archive, publish, icon string) (string, error)   // icon path, or "" without one
func ZipRelease(release string, names []string, target string) (int64, error)
```

- `UnpackLimited`: tar.gz; only regular files and folders (links, hard links, devices, FIFOs: refused); names
  are cleaned (`./a` is `a`, `./` is skipped) and then must be `filepath.IsLocal` and pass the `SafeParts` part
  rules (no `\`, `:`, reserved names, part ending in space or dot); files `0644`, folders `0755` (no
  set-uid, no group/other write). Every failure is a `*SourceError` starting with
  `the packed commit cannot be unpacked: `; over the limits it goes on `it is larger than <maxBytes> bytes`
  or `it has more than <maxEntries> entries` (entries count files and folders).
- `AssemblyName` error: `windows/App/App.csproj needs an <AssemblyName> of letters and digits`.
- `SafeParts` error: `the published app has a file outside its folder: <name, at most 200 bytes>`.
- `UnzipApp`: the declared sizes are summed entry by entry, each before it is read; over `MaxUnpacked`:
  `the published app is larger than a pack job takes`; a bad ZIP: `the published app cannot be unpacked: …`;
  the entry `icon.ico` up to `MaxIcon` goes to `icon`, a bigger one counts as an entry outside `app/`.
- `ZipApp`: deflate, entries `app/<rel with />` in walk order, links skipped, then `icon.ico`.
  `ZipRelease`: stored, flat, in the order of `names`.

## Jobs (`jobs.go`)

```go
type Run func(ctx context.Context, argv []string, cwd string) (code int, output string, err error)
func BuildJob(ctx context.Context, folder string, params win.BuildParams, run Run) (win.JobResult, error)
func PackJob(ctx context.Context, folder string, params win.PackParams, run Run, signTemplate string) (win.JobResult, error)
func Velopack(ctx context.Context, folder, publish, icon string, params win.PackParams, run Run, sign string) (win.JobResult, error)
```

Expected failures are `JobResult{OK: false, …}` with a nil error; the error is for what Python raises (a
command that cannot start, a broken TRX file). Paths in argv are `filepath.Join(folder, …)`, project paths
`filepath.FromSlash("windows/…")`; the commands and texts are those of `build.py`.

## Runners (`runner.go`, `proc_*.go`)

```go
type Runner interface {
    Prepare(ctx context.Context, jobID string) (string, error) // <work>/jobs/<id>, fresh and empty
    Run(ctx context.Context, argv []string, cwd string) (int, string, error)
    Remove(folder string) error
}
func JobEnvironment(environ []string) []string // environ without TokenEnv (any case) plus Quiet, no duplicate names
type DirectRunner struct{ Work string }
func NewDirectRunner(work string) *DirectRunner
```

`Run`: stdout and stderr into one buffer, last `MaxOutput` runes, invalid UTF-8 replaced as Python's
`decode("utf-8", "replace")` does (`\xff\xfe` gives two U+FFFD; `strings.ToValidUTF8` gives one); env
`JobEnvironment(os.Environ())`; the error is non-nil only when the command cannot start or `ctx` ends; then the
whole process tree is ended (Windows: job object, else process group) and the error wraps `ctx.Err()`; `Run`
returns even when a grandchild holds the output pipe (`WaitDelay`).

## Windows Sandbox (`sandbox.go`, `sandbox_script.go`)

```go
func ToolFolders(lookPath func(string) (string, error)) []string // dirs of dotnet, vpk (links resolved), no duplicates
func Inside(value, job string) string
func WsbConfig(job string, tools []string, nonce string, memoryMB int) string // [config], one line
func SandboxRequest(argv []string, cwd, job string, tools []string) []byte  // [request], JSON
func SandboxScript(nonce string) string // Python's SCRIPT.format(nonce=nonce), placeholder @@NONCE@@ in the embed
func LinksIn(folder string) ([]string, error) // symlinks and junctions (and other non-plain entries), never followed

type SandboxRunner struct {
    Work         string
    Launcher     []string      // DefaultLauncher; the .wsb path is appended
    Stops        [][]string    // DefaultStops; run after every command, with the worker's own environment
    Tools        []string      // ToolFolders(exec.LookPath)
    MemoryMB     int           // DefaultMemoryMB
    StartTimeout time.Duration // 300 s
    Poll         time.Duration // 500 ms; also the pause after .exit appears
    // unexported: the one-sandbox lock
}
func NewSandboxRunner(work string) *SandboxRunner // always use it: it makes the lock
func (s *SandboxRunner) Prepare(ctx context.Context, jobID string) (string, error)
func (s *SandboxRunner) Run(ctx context.Context, argv []string, cwd string) (int, string, error)
func (s *SandboxRunner) Remove(folder string) error
func (s *SandboxRunner) Acquire(ctx context.Context) error // the machine's one sandbox
func (s *SandboxRunner) Release()
func (s *SandboxRunner) Locked() bool
func (s *SandboxRunner) Stop() // runs Stops, errors ignored
```

The job's folder is `<Work>/jobs/<first part of cwd below it>`, built from `Work` (not with links resolved, as in
Python's `job_of`). `Run` writes `<job>/.sandbox/<nonce>.{json,ps1 (UTF-8 BOM),wsb}`, waits for the lock (`ctx` ending meanwhile:
returns `ctx.Err()` without launching), launches `Launcher + wsb` with `JobEnvironment(os.Environ())`, polls for
`.exit`; texts and results as in `sandbox.py` (`Windows Sandbox did not start (is the Windows Sandbox feature
on?)`, `Windows Sandbox cannot be started here: <err>`, `the command made links in the job's folder, which are
refused: <up to 5 relative paths>`; all with code 1 and a nil error). When `ctx` ends while waiting, `Stops`
still run and the launcher is reaped (10 s, then killed); the error wraps `ctx.Err()`. Output: BOM stripped,
invalid UTF-8 replaced; exit text trimmed, an optionally negative integer, else 1.

## Device sessions (`device.go`, `device_client.go`)

```go
type DeviceProblem struct{ Message, Hint string } // Error() == Message; returned as *DeviceProblem
func DeviceConfig(folder string, tools []string, memoryMB int) string // [device_config]
func PlainFile(path string, limit int64) ([]byte, bool) // at most limit+1 bytes; false for links, junctions, non-regular

type WindowsDevice struct {
    AnswerTimeout time.Duration // 60 s per action
    Poll          time.Duration // 200 ms
    // unexported
}
func NewWindowsDevice(sandbox *SandboxRunner, offer devicewire.DeviceOffer) *WindowsDevice
func (d *WindowsDevice) Folder() string  // <work>/devices/<id>
func (d *WindowsDevice) Control() string // Folder()/.device
func (d *WindowsDevice) Start(ctx context.Context, source string) (devicewire.DeviceAnswer, error)
func (d *WindowsDevice) Act(ctx context.Context, action devicewire.DeviceAction) (devicewire.DeviceAnswer, error)
func (d *WindowsDevice) Close() error

type Device interface {
    Start(ctx context.Context, source string) (devicewire.DeviceAnswer, error)
    Act(ctx context.Context, action devicewire.DeviceAction) (devicewire.DeviceAnswer, error)
    Close() error
}
type DeviceMaker func(sandbox *SandboxRunner, offer devicewire.DeviceOffer) Device
type DeviceClient struct{ /* unexported */ }
func NewDeviceClient(server, token string, sandbox *SandboxRunner, opts Options) *DeviceClient
func (d *DeviceClient) Serve(ctx context.Context) error                      // nil once ctx is done
func (d *DeviceClient) Run(ctx context.Context, offer devicewire.DeviceOffer) // one session [run]
```

`req-<seq>.json` holds the action without its nil fields (Python `exclude_none`). Texts as in
`windows_device.py` and `device_client.py`; an unexpected error ends the session with
`the device stopped: <err>` cut to 500 bytes. The source goes to `<sandbox.Work>/devices/<id>.tar.gz` and is
deleted after the session.

## Client (`client.go`)

```go
type Options struct {
    Slots        int          // 1 when 0
    SignTemplate string       // a signing machine
    Devices      bool         // device sessions wanted
    HTTP         *http.Client // nil: own client, 90 s per call (connect 30 s), 3600 s for the upload
    Version      string       // X-Forge-Win-Worker header and PollRequest.version
    Backoff      time.Duration // first pause after network trouble, 1 s when 0; doubles
    MaxBackoff   time.Duration // 60 s when 0
    Logger       *slog.Logger // nil: slog.Default()
    MakeDevice   DeviceMaker  // nil: NewWindowsDevice
}
func NewClient(server, token string, runner Runner, opts Options) *Client // server without trailing "/"
func (c *Client) Devices() bool                       // Devices && runner is *SandboxRunner && no SignTemplate
func (c *Client) Refusal(offer win.JobOffer) string   // "" when it takes the job
func (c *Client) Handle(ctx context.Context, offer win.JobOffer) // fetch, run (TimeoutS), upload, report, remove
func (c *Client) Serve(ctx context.Context) error     // jobs (and device sessions) until ctx is done; then nil
```

Every call carries `Authorization: Bearer <token>` and `X-Forge-Win-Worker: <Version>`. A poll is sent only while
a slot is free (`free_slots = Slots - busy`) and is given up when `ctx` ends; HTTP errors, a status other than
200 and answers that do not decode or validate back off (`Backoff`, doubled up to `MaxBackoff`, reset after a
good poll). `Serve` cancels the running jobs when `ctx` ends and waits for them.

## Service (`service_windows.go`, Windows only)

```go
const ServiceName = "ForgeWinWorker"
type Service struct {
    Run      func(ctx context.Context) error // the worker
    StopWait time.Duration                   // how long Stop/Shutdown wait for Run (default 15 s)
}
func (s *Service) Execute(args []string, r <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32)
```

Status order: `StartPending`, `Running` (accepts `Stop|Shutdown`), on Stop or Shutdown `StopPending`, then
`Stopped`; `Interrogate` answers with the current status. Returns `(false, 0)` after a stop, `(false, 1)` when
`Run` ended with an error by itself.

## Command (`cmd/forge-winworker`, package main)

```go
const progName = "forge-win-worker" // decision 2; --version prints "forge-win-worker <version>"
var lookPath = exec.LookPath        // tests swap these two
var goos = runtime.GOOS
func run(args []string, stdout, stderr io.Writer) int // logs (slog text) go to stderr
func modeProblem(direct bool, signTemplate string, sandbox bool, slots int) string
func readToken(path string) (string, error) // removes WIN_WORKER_TOKEN from the process (os.Unsetenv)
func checkSetup(goos string, lookPath func(string) (string, error), sign bool) []string
```

Commands: `check [--sign]`; `run --server URL [--token-file F] [--sandbox|--direct|--sign-template T] [--slots 1|2]
[--devices] [--work DIR]`; `service install <run's options> [--account NAME]`, `service uninstall`. Exit 2 for
wrong options, a `--server` that `wire.ServerURLProblem` refuses (https, or http to this machine; UW09a; `run` and
`service install`, before anything else), a mode problem, no token, an unreadable token file, `--devices` without `--sandbox`, and
`service install` with `--sandbox` or `--devices` (`Windows Sandbox needs a signed-in session: run the worker as
a task at sign-in, not as a service`) or without `--token-file`. Those two `service install` checks come before
anything that needs Windows.

## Review round 1 (tests: `review_test.go`, `review_internal_test.go`, `review_windows_test.go`, `cmd/forge-winworker/review_test.go`)

1. `SandboxRunner.Run` runs `Stops` and reaps the launcher *before* it reads `.exit` and `.out`. `readTail(path string,
   limit int64) (string, error)` opens the file, then compares `file.Stat()` with the earlier `os.Lstat` through
   `os.SameFile` and refuses anything else (a link, a swapped file).
2. `WindowsDevice.Act` and `Close` check `Control()` with `os.Lstat` and `reparsePoint` before every write; a link
   or junction ends the session with a `*DeviceProblem`, and nothing is written outside the session's folder.
3. `UnzipApp` takes at most `MaxEntries` entries: `the published app cannot be unpacked: it has more than <n> entries`
   (a `*SourceError`).
4. `Counted` reads only `*.trx` entries that are regular files (no links, no folders).
5. `cmd`: `accountProblem(account string) string` refuses `LocalSystem`, `.\LocalSystem` and `NT AUTHORITY\SYSTEM`
   (any case) with a text that names `LocalSystem`; `service install --account …` prints it and exits 2 before
   anything that needs Windows.
6. Work folder of the service, plain parts without Windows:
   ```go
   func WorkFolderSDDL(accountSID string) string // "O:BAG:BAD:P(A;OICI;FA;;;BA)(A;OICI;FA;;;<accountSID>)"
   func WorkOwnerProblem(work, ownerSID, accountSID string) string // "" for the account or Administrators (S-1-5-32-544)
   ```
   The refusal names the folder, its owner and `--work`. `InstallService` (Windows) creates the folder with that
   SDDL and refuses an existing one whose owner `WorkOwnerProblem` refuses. The help of `--sign-template` (`run -h`,
   `service install -h`) says it holds no secrets: a certificate from the certificate store, never `/p`.
7. `badPart` also reserves `COM¹`–`COM³`, `LPT¹`–`LPT³` (U+00B9, U+00B2, U+00B3), `CONIN$` and `CONOUT$`, with an
   extension too, in any case.
