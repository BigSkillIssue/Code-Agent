# UW09a — names the tests fix

For the porter of UW09a (part A). Decisions: `uw09-port-note.md`, "Decisions of the orchestrator". Paths are
relative to `forge-web/`. Everything here is checked by a test unless it says *free*.

## Server (Python)

- `HostingSettings.worker: Literal["python", "go"] = "python"`; env `FORGE_WEB_HOSTING__WORKER`.
- `render_node_script(base_url, apps_domain="", worker="python")`: replaces `@@WORKER@@` (shell-quoted); another
  worker is a `ValueError` with "python or go". The `node.sh` route passes `settings.hosting.worker`.
  `install_command` stays as it is.
- `install_api.py`: `WORKERS_DIR = Path("/opt/forge-web/workers")`,
  `install_router(wheels_dir=WHEELS_DIR, workers_dir=WORKERS_DIR)`. Both routes are public, like the wheel's:

| Route | Answer |
| --- | --- |
| `GET /install/workers/SHA256SUMS` | `text/plain`, `no-store`, `nosniff` |
| `GET /install/workers/{name:path}` | `application/octet-stream`, `filename="<name>"`, `no-store`, `nosniff` |

- Names: `forge-host-worker_linux_amd64`, `forge-host-worker_linux_arm64`, `forge-win-worker_windows_amd64.exe`,
  `forge-win-worker_windows_arm64.exe`. Everything else, a link and a folder are 404 as JSON with "worker" in
  `detail`; a missing file or folder also names `server.Dockerfile`.
- It must be `{name:path}`: with `{name}`, encoded slashes fall through to the web UI, which answers 200 with HTML.

## `node.sh`

- Line `WORKER_DEFAULT=@@WORKER@@`; options `--worker python|go` and `--sha256 HEX`, both in `--help`.
- Programs: `/opt/forge-host/bin/forge-host-worker` (Python), `/opt/forge-host/go/forge-host-worker` (Go). Link:
  `/usr/local/bin/forge-host-worker`. Only the unit calls the link; the script runs `join`, `firewall --apply`
  and `doctor` with the full path of the new program.
- Refused before any change (exit not 0, each line starts with `forge node: `):

| Case | Text contains |
| --- | --- |
| another worker | `the worker is python or go: X` |
| `--sha256` malformed (either case is fine) | `--sha256 is 64 hex digits: X` |
| `--sha256` with the Python worker | `--sha256 is for --worker go` |
| other CPU | `only x86-64 and ARM64 are supported, this is X` (exists) |

- Refused during the download, before the old program, link, unit, key or token change: a failed or truncated
  download, no `SHA256SUMS` or no line for the file, a wrong sum (`checksum` and the file name), and
  `/opt/forge-host/go` or the program in it being a link (`is a link`).
- Order: download and verify, program, join, firewall, doctor (still only a warning), unit and `daemon-reload`,
  link, restart. The link moves right before the restart.
- `join` or `firewall --apply` fails: exit not 0; link and unit stay as they were (a first installation has neither)
  and `systemctl` does nothing to the service. The unit has to wait for the firewall too: on a node from before
  UW09a there is no link yet, so a unit rewritten early would not start after a reboot.
- Worker downloads use `curl --proto '=https'`. The program is copied to a temporary file below `/opt/forge-host/`
  (same file system) and put in place by exactly one `mv`. Folder and program are root's, 0755, whatever the umask;
  nothing stays in `/tmp`. With `--sha256` the server's `SHA256SUMS` does not count.
- The Go path uses no python3, venv, pip or uv. A dry run downloads and changes nothing, and prints the `ln` line
  with the link's path at its end.
- `deploy/host/forge-host-worker.service` and the unit inside the script stay the same text.
- `docs/EINRICHTUNG.md` A.3 needs, before the unit is copied:
  `ln -sfn /opt/forge-host/bin/forge-host-worker /usr/local/bin/forge-host-worker`. Section 11.6 calls
  `/usr/local/bin/forge-host-worker doctor --data /var/lib/forge-host`, with no path below `/opt/forge-host/`.

## Image, release

- `docker/server.Dockerfile`: `ARG GO_IMAGE=golang:<go.mod's major.minor>-bookworm` before the first `FROM`;
  `FROM ${GO_IMAGE} AS go-workers`; `go mod download` with `--mount=type=secret,id=ca,required=false`; no `ARG` in
  the stage. The version comes from `packages/server/src/forge_web/__init__.py` (`__version__`). Build with
  `CGO_ENABLED=0 -trimpath -buildvcs=false -ldflags "-s -w -X main.version=$version"`; the four file names are
  written out. Final stage: `COPY --from=go-workers /workers /opt/forge-web/workers`, with `SHA256SUMS`.
- `docker/server.Dockerfile.dockerignore`: `!forge-web/go/**`. `update.sh` and `install.sh` do not mention Go.
- Release: takes the files out of the image it built (`docker cp`), runs `sha256sum -c SHA256SUMS`, hands them over
  as artifact `forge-web-workers` (`workers/…`) and attaches `workers/*` next to `dist/*.whl`. No `go build` there:
  only the image's own bytes match what a server from that image serves.

## Go: the server's address

- `join` and `run` of `forge-hostworker`, `run` and `service install` of `forge-winworker` check `--server` with the
  other options: before the data folder, keys, `wg`, the host's checks or any request. Exit code 2. Host worker
  with its `error: ` prefix, Windows worker without. The texts never repeat the address:
  - `--server must be an https:// address (http:// only for this machine: 127.0.0.1, [::1] or localhost)`
  - `--server must not hold a user name or a password` (goes first when both apply)
- Accepted and refused addresses: `go/wire/testdata/server_urls.json`, for both programs. No name is looked up:
  loopback is `localhost` (any case) or an IP literal in 127.0.0.0/8 or `::1`.
- *Free*, suggested: one function in `go/wire`, `func ServerURLProblem(raw string) string` ("" when it is fine).
- Neither client follows redirects today; `redirect_test.go` in both packages pins that.
- `--version` with `-X main.version=…` works today; `go/version_test.go` pins it.

## Not tested

The Windows guide draft (*free*, suggested: `docs/umbau/uw09a-windows.md`), and a restart that fails after the
link moved.
