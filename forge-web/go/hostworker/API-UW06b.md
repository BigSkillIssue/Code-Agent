# hostworker: the API the UW06b tests use

Written by the test porter of UW06b before the code exists. It adds to `API.md` (UW05) and `API-UW06a.md`; the
row "this host worker cannot run <kind> jobs yet" there ends with this card. Port note:
`docs/umbau/uw06-port-note.md` (its *Entscheidungen der Orchestrierung* come first). Python:
`forge_hostworker/{checks,backup,agent_sql,android,doctor}.py`; its texts stay word for word.
The jobs are tested through `HostRunner.Run` only, so the functions inside are free; no name is added to
`export_test.go`. Files: `checks.go`, `backup.go`, `drill.go`, `agentsql.go`, `android.go`, `dockerchecks.go`.

## New exported names (`dockerchecks.go`)

```go
const TestImage = "mirror.gcr.io/library/busybox:1.37"
// DockerChecks: "gVisor" (when it fails, the only one), "user namespaces", "worker user", "sandbox",
// "build network", in this order; an ok check has no Fix. root: does the worker run as root.
// Any error of d counts as a failed check; for the first one: "Docker does not answer: <err>" with
// RequireRunsc's hint (Python broke off there).
// The fix round (API-UW06a.md, at the end) adds the check "names" and the parameter resolvConf.
func DockerChecks(ctx context.Context, d Docker, image string, root bool, resolvConf string) []Check
```
`cmd/forge-hostworker`: `env.checks` becomes `func(ctx context.Context, program, image, resolvConf string) []hostworker.Check`
(from `--docker` and `--test-image`, whose default is `TestImage`; `resolvConf` since the fix round); `osEnv` sets it with `os.Geteuid() == 0`. `doctor`
prints these checks before `DataChecks`; exit 1 when one fails.

## Every job of this card

- Work folders (0700) are `<data>/checks/<12 hex>`, `archives/<job id>`, `drills/<job id>`, `android/<job id>`; they
  and the env files are gone after success, failure, exit 124 and cancel. Networks are `forge-check-<12 hex>` and
  `forge-drill-<12 hex>`, the database `<network>-db` (`throwawayDatabase`).
- `--label forge.job=<job id>` is the last label, right before the image, on every container the job runs.
- Clean-up of a check or drill, always with a fresh context: first the job's containers that still run (`ps -aq
  --filter label=forge.job=<id>`, `rm -f`, on cancel and on exit 124), then `rm -f <network>-db`, then `network
  rm <network>`. Docker keeps a network a container is on, so the order counts; the stand-in does the same.
- Limits: builds and check steps 1800 s; `pg_dump`, `tar`, `pg_restore`, Gradle 3600 s; the set-up of the SQL roles
  60 s, a query `timeout_s + 15`; doctor's test container 300 s.
- `sql` without its query: `the sql job came without its query`; `android` without its build: `the android job came
  without its build`. Neither asks docker for more than `info`, neither stops the app.

## check

Python's order: build network, unpack, hand over, builds (with `check_build` when it is not nil, an empty one
builds nothing), internal network, database when `plan.database`, then per service `migrations` (only with a
database) and `tests`. A failed step does not stop the next one. The `-e` arguments are sorted by key: the
service's env, then over it `PORT`, `PATH`, `HOME`, `DATABASE_URL`, `TEST_DATABASE_URL`. No secret is passed, whatever
`values` holds. Before every mount (builds and steps) the service's folder must be a plain folder (`plainFolder`):
the code of a service whose root is `.` can put a link there, and the mount is writable. The error is `the service
<name> has a root or output Docker cannot mount`.

## archive

`BACKUP_KEY` must pass Python's `b64decode(validate=True)` and be 32 bytes. Go's decoder skips `\r` and `\n`; they are
refused here. Never the value in an error. `db.dump`, `files.tar` and `backup.tar` are 0600; `backup.tar` holds
`db.dump`, then `files.tar`. Only the finished `<data>/outgoing/<job id>.fbk` (0600, folder 0700) appears there.
`pg_dump` and `tar` go through `RunOut`.

## restore_drill

The key is checked first. Only a regular entry named exactly `db.dump` is written (none: `the backup holds no
database`); `files.tar` is counted as a stream, every other entry is ignored, no link is ever made. A tar that does not
read, outer or inner: `the backup cannot be read as an archive` (Python raised). FBK1 errors are
`crypto.ErrBackup`'s texts. All of this comes before any container.

The extracted `db.dump` is **0644** whatever the umask, in its 0700 folder: under userns-remap the container's root is
another host user and could not read a 0600 file of the worker (Python's was 0644).

A failed count of the tables is `ok: false` with the check `restore` not ok and no error, as in Python.

## sql

`JobResult{OK, LogTail: <text>, Error: "" or "the query failed"}`; also refusals are the `LogTail`. White space is
Python's `str.isspace`: `unicode.IsSpace` and U+001C to U+001F. The first word is lower-cased as in Python:
`strings.ToLower` turns `İ` into `i` and `EqualFold` takes `ſ` for `s`; compare ASCII only. `SETUP` is in
`agentsql_test.go`, word for word.

The answer is cut to its **first** 19000 characters. `Docker.Run` keeps only the last 64 KiB of stdout, so the query runs
through `RunOut` with a writer that keeps the beginning and drops the rest.

## android

Python's argv plus the job's label. The bundle counts only when every stage from `android/` to `app-release.aab` is no
link and the file is regular (opened without following links and without waiting for a named pipe); otherwise `the build
made no release bundle`, and nothing is in `<data>/outgoing`. The copy is 0600 and appears only when complete.
