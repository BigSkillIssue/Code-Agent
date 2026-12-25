# Phase 2, round 1b of the collected review: what the tests fix

Written with the tests, before the code. The decisions are D1 to D12 in `review-phase2.md`; the API stays that of
`ts/packages/local/test/API.md` and `API-U40b.md`. Every text here is **new** (not Python's).

## Reading files the product can write (D1)

- `readBelow` opens with `O_NONBLOCK`, then `fstat`: anything but a regular file (named pipe, folder, device) is a
  `NotAFileError` (`runtime/nofollow.ts`, `name` the same), message `<path> is not a regular file`.
- New in `nofollow.ts`, not exported by the package; `readBelow` and the job logs use it:
  `readFileBelow<T>(base, path, use: (fd: number, size: number) => Promise<T>): Promise<T>`.
- `loadManifest`: `cannot read forge.app.toml: Not a regular file` (also through a link, e.g. to `/dev/null`); a
  folder stays `Is a directory`.
- In the gates a `NotAFileError` counts as a `LinkError` does.

## `LocalExecutor`

- **Ended jobs (D2).** When a job's leader ends, its group is looked at once. An empty group is never asked about
  (`kill(-pid, 0)`) or signalled again, by `jobStop` or `close()`. One found empty or stopped later: the same.
- **`jobOutput` (D3, D7).** Read in blocks from the offset the caller has reached.
  - One answer holds whole lines, together at most `LOG_ANSWER_BYTES` (4 MiB, exported; option `logAnswerBytes`) of the
    log, line ends included. The mark is in `stderr`; `stdout` holds only lines of the log. `<k>` is the next `sinceLine`:
    `[left out: <n> line(s), <b> bytes; read on from line <k>]`
  - The first line is always given. When it is longer than the limit it stands alone, cut at a whole character; the rest
    is not to be had: `[this line is cut: <b> bytes left out]`, before the other mark if both apply (one line each).
  - `total_lines` counts the whole log. A last line without its end counts, and is given, only once it ends or the job
    has ended. So a caller follows with: `total_lines === since` means nothing new, else
    `since += stdout.split("\n").length`; it gets every line once.
  - What a line is stays as it was (`splitLines(cleanOutput(log))`, also UTF-16 with a BOM), but escape codes are
    removed from each line by itself: `\r`, a code and `\n` are two line ends. A log that got shorter is read anew.
  - A log that cannot be read: `stderr` `cannot read the job log: <why>`, `stdout` `""`, `total_lines` null; the job's
    state as always.
- **`jobStop`** gives the last 20 lines as far as they fit into the limit (no mark); a log that cannot be read adds a
  second line to `stderr`: `SIGTERM\ncannot read the job log: <why>`. The job is stopped all the same.
- **`close()` (D4)** waits for the starts under way and stops them. From its first moment `run()` answers
  `exit_code` 126, `stderr` `the executor is closed`, and leaves nothing behind (process, log, job id).
  Callers end their work first: abort, wait for `runDev`, `withRunningProduct` or `checkApp` (these stop PostgreSQL
  with a command), then `close()`.

## `forge app dev`

- **D5** (`serviceArgv`; in Python the command `run_dev` starts): `--host X` and `--host=X` with X `0.0.0.0` or `::`
  become `127.0.0.1`, `--forwarded-allow-ips *` (also with `=`) `127.0.0.1`; every occurrence, Python and Node services,
  in the shown line, too. Any other value and the manifest itself stay. No golden case holds such a command (the
  templates and their golden files stay as they are), so nothing is exported again.
- **Following (D3).** `runDev` follows as described above, shows what is left of a log before `stopped (exit <n>)`, and
  shows `[<name>] cannot read the job log: <why>` once, not at each poll; the product runs on.
- **D8.** `waitHealthy` asks with `node:http`; `options.fetch`, when given, is used instead. One request takes at most
  2 s in all (not 2 s of silence); what is no HTTP is "not ready yet".
- **D9.** The job is noted before its start is shown.

## `forge app check`

- **D6.** `git rev-parse HEAD` is the first command and is asked again after the gates, before `git status`. Another
  commit then: `dirty`, and the report names the first.
- **D10.** `npm run api:types` succeeded but the file named by `--output` is not there: the web gate fails,
  `` `api:types` did not write <output> ``, fix `name the file after --output of api:types in <root> without quotes, and
  commit it`. This replaces "passed" for a generator that writes nothing (U40b, decision 11).
- **D11.** Values nested too deeply to compare count as different (`… differs from package.json …`); a `package.json`
  that is gone, or no regular file, when the web gate reads it counts as `<root>/package.json is not valid JSON`.

**Confirmed (orchestrator, 2026-12-25):** the mark and a read error in `stderr`; escape codes removed line by line; JSON
nested too deeply counts as different. Added for the code: a write or an append with `writeBelow` must not wait at a named
pipe either (`O_NONBLOCK`, then only a regular file). Open issues, not in this round: `--output=…` and `-o` of `api:types`
pass the types gate unseen; `withRunningProduct` does not resolve a relative `root`.
