# API UW07b: the host's Android device

What the tests fix. `devicesession`: see the package head in `devicesession/doc_test.go`.

```go
type DeviceDocker interface { // UW06a's DockerWithStream satisfies it
	Docker
	RunOut(ctx context.Context, w io.Writer, args ...string) (DockerResult, error)
}
type AndroidHost struct {
	Docker       DeviceDocker
	Data, User   string // the data folder; "uid:gid" the containers run as
	KVM          string // "": /dev/kvm
	Unpack       func(ctx context.Context, archive, target string) error
	HandOver     func(folder string) error // nil: nothing to hand over
	BuildNetwork func(ctx context.Context) error
}
func NewAndroidDevice(host AndroidHost, offer devicewire.DeviceOffer) *AndroidDevice // Start, Act, Close
type Element struct { Kind, Text, Name, Ident string; X, Y, W, H int; Clickable bool } // Line(), Center()
func Elements(xmlText string) []Element
func FindElement(items []Element, target string) (Element, bool)
func TypedText(text string) string
func PNGSize(data []byte) (width, height int) // 0, 0: no PNG, or over 20000

// Client: nil means none, with the warning "--devices: this worker runs no emulators yet"
MakeDevice func(offer devicewire.DeviceOffer) devicesession.Device
```

`Client.Serve` runs `devicesession.Client{Prefix: "/api/host/devices", Work: DataDir}` with `Devices`, the apps
role and `MakeDevice`; it waits for its end. Requests go through `API`, without redirects.
`winworker` keeps `type Device = devicesession.Device` and `type DeviceProblem = devicesession.Problem`, so its tests
do not change.

## Rules

- Time runs on timers and contexts only (`testing/synctest`). Limits: build 1800 s, emulator 120, `wait-for-device`
  600, install 300, UI dump 30, every other call 60. A call over its limit counts as code 124 with
  `docker <args[0]> took longer than <n>s`.
- Files: `<Data>/devices/<id>/{src,apk}`. The APK is taken only as a regular file below real folders, at most 2 GiB;
  the container's user can read it (folder 0755, file 0644).
- `Close`: `rm -f <name>` with a context of its own (60 s), then the files, also when docker fails; that is an error.
- Screenshot and UI dump go through `RunOut` into a buffer with a limit (6,000,000 bytes; the dump at least 1 MB, less
  than 64 MB). Do not embed `bytes.Buffer` in it: `ReadFrom` and `WriteString` would go past the limit.

## Different from Python

- `--label forge.job=<id>` is the last label of both containers. A build that failed, timed out or was cut off is
  removed by this label with a fresh context.
- Image names that are options or hold spaces, package names that are not plain, unknown keys and NUL are refused.
- An empty target finds nothing (Python: the first element).

## When merging with UW06a

`Unpack`, `HandOver`, `BuildNetwork` and the time limits become UW06a's `unpack`, `handOver`, `buildNetwork`,
`dockerFor`/`dockerOutFor` and `(DockerResult).Tail`: do not define these names here. `cmd/forge-hostworker` sets
`MakeDevice` only then. `CleanUp(data)` removes only files, `<Data>/devices` too; the containers of a crash are removed by
`(*HostRunner).CleanUp` (API-UW06a.md, *Round 1* and *Fix round*).
