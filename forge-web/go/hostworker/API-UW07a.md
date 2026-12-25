# hostworker: the API the UW07a tests use

Written by the test porter of UW07a before the code exists. It adds to `API.md`, `API-UW06a.md` and
`API-UW06b.md`. Port note: `docs/umbau/uw07-port-note.md` (its *Entscheidungen der Orchestrierung* come first).
Python: `forge_hostworker/{edge,firewall,mesh,mesh_wire,doctor,cli}.py`; its texts stay word for word. Vectors
(`forge-web/contracts/vectors/`): `caddy.json`, `app_host.json`, `firewall.json`, `wg_quick.json`.

## wire/host

```go
const ( MeshPrefixBits = 24; MeshListenPort = 51820; MeshInterface = "forge0" )
func AppHost(app string, env Environment, appsDomain string) string // no checks, as Python's app_host
```

## command.go

```go
// Command runs argv with stdin (no shell): the exit code and stdout. 127: no such program, 124: it took too
// long or ctx ended (never 0). stderr is dropped: wg prints a bad key there.
type Command func(ctx context.Context, argv []string, stdin string) (code int, out string)
// RunCommand is the real one: 60 s, its own process group, killed as a whole (as DockerCLI does); argv is
// not started when ctx has ended. stdout is complete, not a tail: `wg-quick strip` has up to 254 peers.
func RunCommand(ctx context.Context, argv []string, stdin string) (int, string)
```

## edge_config.go

```go
const (
    AskPort    = 47201
    CaddyAdmin = "http://127.0.0.1:2019"
    CaddyData  = "/var/lib/caddy/.local/share/caddy"
    EdgeEvery  = 60 * time.Second
)
type Upstream struct{ Route, Address string } // Address: ip:port
type LiveApp struct {
    App         string
    Environment host.Environment
    Host        string
    Upstreams   []Upstream // the longest route first
    Domains     []string   // the customer's own
    Downloads   string     // "" or the folder of the Windows app's files
}
// CaddyConfig is the whole JSON for POST /load. It checks everything itself and returns nil and an error
// (one line) instead of a configuration with a value that is not what it says it is:
//   App: a slug (^[a-z][a-z0-9-]{0,39}$); Host and Domains: plain domains, except that Host may lie under an
//   apps domain of one label; Route: ^/[A-Za-z0-9/_-]*$; Address: netip.ParseAddrPort without a zone;
//   Downloads: no "{", "}" or control character ({...} is a Caddy placeholder, which reads files and the
//   environment).
// legalBase: url.Parse; http or https, a host, no user info, no "{", "}", white space or control character; a
// missing port is added to `dial` (also for IPv6), the Host header stays as written.
func CaddyConfig(apps []LiveApp, legalBase string, askPort int) ([]byte, error)
```
`"admin": {"listen": "127.0.0.1:2019"}` is fixed, whatever `Edge.Admin` says.

## edge.go, edge_certs.go

```go
type LiveSource interface { LiveApps(ctx context.Context) ([]LiveApp, error) }
type Edge struct {
    Source       LiveSource
    AppsDomain   string
    LegalBase    string
    Admin        string       // CaddyAdmin
    AskPort      int          // what the configuration names; AskPort
    Data         string       // the worker's data folder: apps/ and edge-domains.json
    Certificates string       // Caddy's storage; "": no certificates are removed
    Downloads    *Downloads   // nil: none
    HTTP         *http.Client // nil: its own: 30 s, no proxy
    Every        time.Duration // EdgeEvery
    Sleep        func(ctx context.Context, d time.Duration) // nil: a timer
    Log          *slog.Logger // nil: slog.Default()
}
// NewEdge sets the defaults above; an error for a legalBase CaddyConfig refuses or an apps domain that is
// not labels of [a-z0-9-] with dots (dots at the ends and capitals are fine, as in AppHost).
func NewEdge(source LiveSource, appsDomain, legalBase string) (*Edge, error)
func (e *Edge) Refresh(ctx context.Context) ([]LiveApp, error)
func (e *Edge) Changed(ctx context.Context)   // Refresh; an error is logged. HostRunner.OnChange
func (e *Edge) KeepFresh(ctx context.Context) // Changed at once and every Every, until ctx ends
func (e *Edge) Allowed(domain string) bool
func (e *Edge) AskHandler() http.Handler
func (e *Edge) ServeAsk(ctx context.Context, l net.Listener) error // until ctx ends (nil); closes l
```
- `Refresh`: `Downloads.Sync` (an error is only logged: `the downloads could not be brought up to date: ...`),
  `LiveApps`, `POST <Admin>/load` (`application/json`), then the hosts of `Allowed`, then the certificates. An
  app `CaddyConfig` would refuse is left out and logged; the others are served. An error leaves Caddy, the hosts
  and the certificates as they are. Any status but 2xx is an error (redirects are not followed); it names the
  status and at most the first 500 characters of the answer, never the configuration.
- One refresh at a time: a job's `Changed` and the tick must not overtake each other, or an old list is loaded
  last. Waiting for the turn ends with ctx.
- Texts: `the edge could not reach Caddy: ...` when Caddy does not answer or refuses. On purpose unlike Python,
  no error ends `KeepFresh` (decision 2).
- Ask: 200 only for `GET /ask?domain=X` with `Allowed(X)` (X without dots at the ends, lower case; the first
  `domain`), else 404; empty body, `Content-Length: 0`, `Connection: close`, 5 s to read a request.
- Certificates, after each successful load, only through `os.Root` of `Certificates` (a storage that is a link
  is refused, no link below it is followed): `certificates/<issuer>/<name>` goes when name is
  `<app>[.staging].<apps domain>` and `<Data>/apps/<app>-<env>` is not a folder, or when name was an own domain
  in `<Data>/edge-domains.json` and no app's `SavedDomains` holds it now. A recorded name that is no single plain
  domain removes nothing. The record is a sorted JSON list written with `writeAtomic`. Trouble is only logged.

## live.go

```go
// LiveReleases are the live apps of the runner's data folder.
type LiveReleases struct {
    Runner     *HostRunner
    AppsDomain string
    Downloads  *Downloads   // nil: none
    Log        *slog.Logger // nil: slog.Default()
}
func (l *LiveReleases) LiveApps(ctx context.Context) ([]LiveApp, error)
```
Folders `<Data>/apps/<app>-<env>` in name order (split at the last `-`). docker, per live app: `container inspect
-f {{.State.Running}} <first service>`, then per routed service `inspect -f {{(index .NetworkSettings.Networks
"forge-<app>-<env>").IPAddress}} <container>`; no other call. A printed address that is no IP leaves the service
out, an app without a service is left out. The longest route (without a final `/`) comes first, stable. A folder
whose state or plan cannot be read is logged and left out; an error of docker itself (it did not run) is an
error, so Caddy keeps what it serves.

## firewall.go

```go
func EgressRules(allow []string) []string
func HostRules(allow []string) []string
func RestoreScript(allow []string) string // byte for byte Python's restore_script
// ParseAllow: an IPv4 address or prefix, returned as written; else "not an address: <value, quoted>".
func ParseAllow(value string) (string, error)
// ApplyFirewall checks allow again, loads both chains and adds the missing jumps; what it ran.
func ApplyFirewall(ctx context.Context, run Command, allow []string) ([]string, error)
func MeshRules(rules []host.MeshRule) []string
func MeshRestoreScript(rules []host.MeshRule) string
func ApplyMeshRules(ctx context.Context, run Command, rules []host.MeshRule) ([]string, error) // checks each rule again
```
Errors: `iptables-restore refused the rules (is this root, with iptables?)`, `iptables-restore refused the mesh
rules (is this root, with iptables?)`, `iptables could not add the jump from <chain>`.

## meshconf.go, mesh.go

```go
// NodeConfig is forge0.conf. It checks every value itself (decision 3), whatever MeshView.Validate said:
// an endpoint is IPv4:PORT, [IPv6]:PORT or a plain domain with :PORT, of [0-9A-Za-z.:\[\]-] only.
// Errors: "this node has no address in Forge's network"; "the WireGuard private key is not a key of 32
// bytes in base64" (never the key).
func NodeConfig(privateKey string, view host.MeshView) (string, error)

const ( WireGuardConfig = "/etc/wireguard/forge0.conf"; MeshRetry = 300 * time.Second )
type MeshNode struct {
    Data   string           // wg.key is in it
    Config string
    Run    Command          // RunCommand
    Now    func() time.Time // time.Now
    Log    *slog.Logger     // nil: slog.Default()
}
// NewMeshNode: an error (with Hint()) unless config is an absolute path (as Unix or this OS sees it: the
// default must pass on Windows too) whose last part is forge0.conf: wg-quick takes the interface from it.
func NewMeshNode(data, config string) (*MeshNode, error)
func (m *MeshNode) Sync(ctx context.Context, api *API, revision int64) error // a MeshSync
func (m *MeshNode) Apply(ctx context.Context, view host.MeshView) ([]string, error)
```
- `Sync`: nil without a request for revision 0, the applied one, or a failed one before `MeshRetry` is over; else
  `GET /api/host/mesh`, `Validate`, `Apply`. The error starts with `Forge's WireGuard network could not be set up
  (again in 300 s): ` (the client logs it); success logs `Forge's WireGuard network: <address> with <n> peers`.
- `Apply` returns what it did, as Python: the firewall's lines, then `wg-quick down`, `wg-quick up` or `wg
  syncconf`. Order: text, `ApplyMeshRules`, `wg show forge0`, down when `Address` changed, `writeAtomic(Config)`,
  up, or `wg-quick strip <Config>` into a new 0600 file with an absolute path and `wg syncconf forge0 <file>`.
  That file is gone afterwards, also when ctx ends. No address: nothing at all, `wg.key` is not read.
- Errors name the command and its exit code (`` `wg-quick down` failed (exit 1) ``), never what it printed;
  a missing key: ``no WireGuard key in <path>; this node joined without one (`forge-host-worker join` makes it)``.

## doctor.go

```go
func FirewallCheck(ctx context.Context, run Command, root bool) Check
func CaddyCheck(ctx context.Context, admin string, client *http.Client) Check // GET <admin>/config/ is 200; nil: 5 s
```

## cmd/forge-hostworker

```go
type env struct {
    ...
    command    hostworker.Command // iptables, wg, wg-quick; osEnv: RunCommand
    caddyAdmin string             // osEnv: CaddyAdmin
    askAddr    string             // osEnv: "127.0.0.1:47201"; the port it listens on goes into Edge.AskPort
    hostChecks func(ctx context.Context) []hostworker.Check // osEnv: FirewallCheck and CaddyCheck; nil: none
}
```
- Put the new fields first in `env` and in `osEnv`'s literal: UW06b changes the lines at `checks`, and so the two
  merge without a conflict.
- `doctor` prints `checks` (UW06b's Docker part), `hostChecks`, `DataChecks`, in this order.
- `firewall [--apply] [--allow ADDR]...`: every `--allow` through `ParseAllow` (exit 2 before anything else);
  prints `RestoreScript`, or with `--apply` one `ran: <line>` each; an error is exit 2.
- `run`: a bad `--wg-config`, `--apps-domain` or `--legal-base` is exit 2 before the preflight. `client.Mesh` is a
  `MeshNode` with `command`. With `--apps-domain`: `LiveReleases` over the `*HostRunner`, `Certificates` =
  `--caddy-data`, `Downloads` under `--downloads`, `OnChange = edge.Changed`, `ServeAsk` on `askAddr` (cannot
  listen: exit 2, no poll) and `KeepFresh` next to `client.Serve`; all of them end with the program's context.
