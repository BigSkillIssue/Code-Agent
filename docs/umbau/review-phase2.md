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

U40a's Windows round and U40b after round 1: their review follows below.
