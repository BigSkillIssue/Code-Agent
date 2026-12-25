# Forge Web in Go

The host worker and the Windows worker of Forge Web, ported from `packages/hostworker` and
`packages/winworker` (migration phase 1, `docs/UMBAU.md` on `main`, cards UW02–UW08). Go 1.27; only the
standard library, `golang.org/x/crypto` and `golang.org/x/sys`.

## Commands

```bash
cd forge-web/go
gofmt -l .                      # must print nothing
go vet ./...
go test ./...
go build -ldflags "-X main.version=1.2.3" ./cmd/forge-hostworker   # version defaults to 0.0.0-dev
GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go build ./cmd/forge-winworker
```

## Layout

| Path | What |
| --- | --- |
| `wire/` | JSON types exchanged with the server, after `forge-web/contracts/` (UW03) |
| `crypto/` | sealed secrets and `FBK1`, byte for byte against `forge-web/contracts/vectors/` (UW04) |
| `devicesession/` | the device loop both workers run: poll, start, relay actions and answers (UW07b) |
| `hostworker/` | Linux host worker: join, long-poll, gVisor runner, Postgres, Caddy, WireGuard, Android emulator (UW05–UW07) |
| `winworker/` | Windows worker: build, Velopack, Windows Sandbox, device sessions, service (UW08) |
| `cmd/forge-hostworker/`, `cmd/forge-winworker/` | the two programs |
| `arch_test.go`, `gomod_test.go` | only allowed modules (no replace, tool or nested module); `wire`, `crypto` and `devicesession` never import the workers |

The server image builds what it hands out itself (stage `go-workers` of `docker/server.Dockerfile`, UW09a): both
programs with the server's version, served from `/install/workers/` with their `SHA256SUMS`; the release attaches
the files of that image.

CI: the `go` job in `.github/workflows/forge-web.yml` runs gofmt, vet and the tests on Linux, macOS and
Windows and cross-builds both programs for linux, darwin and windows on amd64 and arm64.
