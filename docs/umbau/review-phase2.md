# Collected review of phase 2 (app factory), decisions of the orchestrator

Tests first, then code. Python (`src/forge`) stays as it is: the core is frozen, and nothing here is a security fix there.

## U41a, U41b, U41c (2026-12-25, on 68f98a4)

U41a and U41c without a finding; 30,000 build logs, 32,000 scheme choices and 40,000 store entries like Python.

| No. | Severity | Finding | Decision |
| --- | --- | --- | --- |
| A1 | medium | Two calls at once, or `close()` while `simctl boot` runs, leave a simulator running for good | Fix. `build`, `releaseArchive`, `screenshot` and `close` of one builder run one after the other (a queue in the builder); a failed or aborted call does not stop the next; a call whose signal is aborted while it waits ends at once and starts nothing. `close()` waits for the running step, then shuts down what is booted |
| A2 | medium | `parseBuild`'s messages are slices that keep the whole log (up to 512 MB) in memory | Fix. The kept texts are real copies; the same for `pyHead(line, 300)` in error texts |
| A3 | low | Two Mac pictures at once get each other's picture | Solved by A1; a test of its own |
| A4 | low | Children a program leaves behind keep running after a normal end and write to a deleted log | Fix. `stopTree` after a normal end, too. The live Xcode job must stay green |
| A5 | low | After a renaming the old app is photographed | Fix. Every `*.app` in that products folder is removed before the picture's build |
| A6 | low | An abort can shut down a simulator the user had started | Fix. `state` from `simctl list`: a device that is `Booted` is never counted as the builder's own |
| A7 | low | Security and error paths without an effective test (nine mutations) | Tests for each: `openAnew` (two Mac pictures with one data folder, `O_EXCL`), pipe or folder in the picture's place, `recursive`, errors in `close()` (all are tried, the UDID stays), grace time of the Mac app, `EACCES`, very long `timeout_s`, 12 characters of the hash |
| A8 | nits | Size of a picture; `close()` silent when a shutdown fails; `-` project names | Picture over 50 MB: `AppleBuildError`, seen before it is read. `close()` throws an `AppleBuildError` with every device that could not be shut down, except "current state: Shutdown". A project name that starts with `-` is refused like a scheme. |
| A9 | nit | 100 MB of empty lines hold the event loop for 12 s; logs stay after a hard end | Open issue for UW15 |

## Older open points, taken into this round

| No. | Finding | Decision |
| --- | --- | --- |
| B1 | `parseManifest` (U39) reports a value of the wrong type twice | Fix as in U41c; the texts both files have move to one place |
| B2 | `service.root` in the manifest may be `..` or absolute (U39, Python alike) | Fix in TypeScript: refused with a plain reason. Python's golden cases stay as they are |
| B3 | `checkApp` takes no `AbortSignal` | Open issue for UW10 (nobody can abort yet) |

## U40a's Windows round, U40b after round 1 (2026-12-25, on da447c6)

No high finding. Probes under Linux with Node 24; Windows, macOS and a real product were only read.

| No. | Severity | Finding | Decision |
| --- | --- | --- | --- |
| D1 | medium | A FIFO in a job log's place blocks a libuv thread for good; four of them stop the whole process. `forge.app.toml` as a FIFO the same | Fix. Reading opens with `O_NONBLOCK`, then `fstat`: regular files only. `loadManifest`, `readTypes` and every other read of a file the product can write, too |
| D2 | medium | `close()` and `jobStop` signal the group of a job that ended long ago; its PID may belong to someone else now | Fix. When the leader has ended, look at once whether its group still lives; an empty group makes the job done, and it is never signalled again |
| D3 | medium | A job log of 600 MB reads as empty with exit code 0; 100 MB block the event loop for half a second at each question | Fix. Read in blocks from the offset the caller has reached; at most 4 MiB for each answer with a mark that says how much was left out; an error of reading is an error, never an empty log. `total_lines` stays right |
| D4 | medium | `run()` during `close()` leaves processes behind | Fix. Starts under way are counted; `close()` waits for them and stops them; a `run()` after `close()` began is refused as a value. `stopPostgres` runs before the executor closes |
| D5 | medium | `forge app dev` opens the API with its database to the local network (`--host 0.0.0.0` from the template) | Fix in both languages, as a security fix: in dev a service's `--host 0.0.0.0` (or `::`, also as `--host=…`) becomes `127.0.0.1`, and `--forwarded-allow-ips *` becomes `127.0.0.1`. Hosting is untouched (it does not use this path). Forge Web's preview reaches the program from inside its container by `localhost`, so it keeps working; Android's emulator (10.0.2.2) and Apple's simulator do, too |
| D6 | low | The report names another commit than the one that was checked | Fix. HEAD before and after; another one afterwards sets `dirty` and the report names the first |
| D7 | low | `total_lines` counts an unfinished last line: its rest is lost | Fix. It counts when it ends or the job has ended |
| D8 | low | `fetch` refuses some ports the manifest allows (6000, 5060, 10080) | Fix. `node:http` for the health check |
| D9 | low | A service keeps running when `show` throws | Fix. The job is noted before anything is shown |
| D10 | low | `--output "src/t.ts"` with quotes goes round the types gate | Fix. The gate fails when the named target is not there after generating |
| D11 | nits | `checkApp` throws for very deep JSON and for a `package.json` that is gone; an abort during `npm ci` waits up to 900 s | First two: a failed gate instead of an exception. Abort: open issue with B3 |
| D12 | tests | 13 of 29 mutations unseen | Tests for: `close()` with a running foreground command, `cutPipes` after a time limit, `git status` that fails, `jobStop` after a time limit in the checker, `resolve(root)`, abort at the end of `startProduct`, the health check's 2 s limit, `putBack` with a folder in the place |

D1, D3, D4, D6, D7, D9 and D10 are in Python as well; its core is frozen, and there the product runs in the sandbox.
