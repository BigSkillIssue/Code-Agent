# U40a: the API the tests are written against

Written by the test porter before the code exists. The tests import from `../src/index.js` of their package
(`@forge/core` tests) or from `../src/index.js` and `@forge/core` (`@forge/local` tests). Python is the
specification (`src/forge/runtime/{secret_scan,postgres,nofollow}.py`, `src/forge/local/local_executor.py`);
the orchestrator's decisions at the end of `docs/umbau/u40a-port-note.md` override it where they say so.

## `@forge/core` (pure, no Node I/O)

### Secrets (`secrets/secret-scan.ts`)

```ts
export interface SecretFinding {
  readonly path: string; // relative to the project, with `/`
  readonly line: number; // 0 for a whole file
  readonly kind: string; // "an AWS access key", ...
}
/** Secrets in one file's text: one finding per line and pattern, lines counted from 1, in pattern order. */
export function scanText(rel: string, text: string): SecretFinding[];
/** Findings for a file that is a secret by its name (`.env`, `*.pem`, `id_rsa`); `.env.example` is safe. */
export function secretFileFindings(rel: string, name: string): SecretFinding[];
```

Findings are plain objects (the tests compare with `toEqual`). The patterns, kinds and their order are
Python's `SECRET_FILES` and `PATTERNS`; `(?i)` of the database URL becomes the `i` flag. Lines are split as
Python's `str.splitlines` does for `\n`, `\r\n` and `\r`; a final line break adds no line.

### Postgres plan (`runtime/postgres-plan.ts`)

```ts
export class PostgresError extends Error {
  // name "PostgresError"
  readonly hint: string;
  constructor(message: string, hint: string);
}
export interface Postgres {
  readonly binDir: string;
  readonly dataDir: string; // <folder>/data
  readonly host: string; // the socket folder (starts with "/"), or "127.0.0.1"
  readonly port: number;
}
export function postgresUrl(pg: Pick<Postgres, "host" | "port">): string;
// The argv lists; programs are joined to binDir with the separator of `platform`
// (path.win32 for "win32", else path.posix) and get ".exe" on "win32".
export function initdbArgv(pg: Postgres, platform: NodeJS.Platform): string[];
export function pgCtlStartArgv(pg: Postgres, platform: NodeJS.Platform): string[];
export function createdbArgv(pg: Postgres, platform: NodeJS.Platform): string[];
export function pgCtlStopArgv(pg: Postgres, platform: NodeJS.Platform): string[];
/** The numbers in a folder name, in order: "/usr/lib/postgresql/9.6/bin" -> [9, 6]. */
export function versionKey(folder: string): number[];
```

`pgCtlStartArgv` chooses the socket options when `host` starts with `/` (as Python), not by platform. Its log
file is `postgres.log` next to `dataDir`, joined with the separator of `platform`.

## `@forge/local`

### Executor (`executor/local-executor.ts`, `runtime/process-tree.ts`, `runtime/which.ts`)

```ts
export const OUTPUT_LIMIT_BYTES = 8 * 1024 * 1024;
export const STOP_GRACE_MS = 5000;
export interface LocalExecutorOptions {
  hiddenEnv?: Iterable<string>; // variables of Forge's own environment no command sees
  outputLimit?: number; // bytes per stream (stdout, stderr), default OUTPUT_LIMIT_BYTES
  stopGraceMs?: number; // SIGTERM/taskkill -> SIGKILL/taskkill /F, default STOP_GRACE_MS
  pipeQuietMs?: number | null; // default 500 on Windows, else null; see "Review round 2"
}
export class LocalExecutor implements Executor {
  constructor(root: string, options?: LocalExecutorOptions);
  run(
    cmd: Command,
    policy: SandboxPolicy,
    background?: boolean,
    onOutput?: (text: string) => void,
  ): Promise<CommandResult>;
  jobOutput(jobId: string, sinceLine?: number): Promise<CommandResult>;
  jobStop(jobId: string): Promise<CommandResult>;
  close(): Promise<void>;
}
export function stopTree(child: ChildProcess, options?: { graceMs?: number }): Promise<string>;
export function which(program: string, env?: Record<string, string | undefined>): Promise<string | null>;
```

- `run`: argv, or `script` with `shell: "bash" | "powershell"` as a one-shot shell. stdin is closed. The
  environment is `process.env` without `hiddenEnv`, then `NO_COLOR=1 TERM=dumb CI=1 PAGER=cat GIT_PAGER=cat`,
  then `cmd.env`. Output is UTF-8 (broken bytes become U+FFFD, a character split across chunks stays whole),
  ANSI escapes are removed and `\r\n` becomes `\n`. `onOutput` receives stdout while the command runs.
  `sandbox_denied` is always false (decision 2). A missing shell gives exit 127 and stderr
  `"<shell> is not installed"`; bash on Windows is Git Bash (`C:/Program Files/Git/bin/bash.exe`).
- Each stream keeps its first `outputLimit` bytes; the rest is dropped and `"\n[output truncated]"` is
  appended once (decision 3).
- Timeout in the foreground: the whole process tree is stopped; `timed_out: true`, `exit_code: null`,
  `job_id: null` (decision 1). Death by a signal: `exit_code = -os.constants.signals[signal]` (decision 7).
- `background: true`: `job_id` `j1`, `j2`, ... (`j{jobs+1}`), `pid` set, `exit_code: null`. stdout and stderr
  go to a log in `<root>/.forge/jobs/` named with the id and a nonce per executor, opened with `openBelow`; a link planted there gives exit 126 and stderr
  starting with `"cannot open the job log"`.
- `jobOutput(id, sinceLine = 0)`: the cleaned log lines from `sinceLine` joined with `\n`, `total_lines`,
  `exit_code` (null while running; never set with an incomplete log, see "Review round 2"), `job_id`, `pid`,
  `elapsed_s`. Unknown id: rejects with
  `JobNotFoundError(id, sortedKnownIds)` from `@forge/core`.
- `jobStop(id)`: stops the tree, waits for the end, returns the last 20 log lines in `stdout`, `total_lines`,
  and in `stderr` how: `"SIGTERM"`, `"SIGKILL"`, `"taskkill"`, `"taskkill /F"` or `"already exited"`.
- `close()`: stops the tree of every running job.
- `stopTree(child, { graceMs })`: `child` was spawned in its own process group (POSIX `detached: true`).
  POSIX: SIGTERM to the group, after `graceMs` SIGKILL; Windows: `taskkill /PID <pid> /T`, then `/T /F`.
  Resolves to the same words as `jobStop`'s `stderr`; `"already exited"` when `child` has ended.
- `which(program, env = process.env)`: Python's `shutil.which`: a name with a path separator is checked as
  it is; otherwise the first executable match in `env.PATH`, on Windows also with each `PATHEXT` extension
  (names of PATH and PATHEXT case-insensitive on Windows). `null` when nothing matches.
- On Windows `.cmd`/`.bat` programs in argv are started through `cmd.exe /d /s /c` with correct quoting.

### nofollow (`runtime/nofollow.ts`, all async)

```ts
export class LinkError extends Error {
  // name "LinkError"
  readonly code: "ELOOP" | "ENOTDIR" | "EMLINK" | "EXDEV";
}
export function writeBelow(
  base: string,
  path: string,
  data: Uint8Array | string,
  options?: { append?: boolean; executable?: boolean },
): Promise<void>;
export function readBelow(base: string, path: string): Promise<Buffer>; // ENOENT error when missing
export function unlinkBelow(base: string, path: string): Promise<void>; // missing is not an error
export function symlinkBelow(base: string, path: string, target: string): Promise<void>;
export function openBelow(base: string, path: string, flags: number, mode?: number): Promise<number>; // raw fd
```

- `path` is absolute. It is checked lexically (it is not normalised first): relative to `base` or to
  `realpath(base)`, without a `..` part; else `LinkError` with code `EXDEV` and message
  `"<folder> is outside <base>"`. `base` itself may be a link (macOS `/var` -> `/private/var`).
- A link (or a Windows junction) as a folder part below `base`: `LinkError` (`ELOOP`, `ENOTDIR` or
  `EMLINK`). The last part: `readBelow`, `openBelow` and `append` refuse a link with `LinkError`; a replacing
  write renames a fresh file over the link itself, so the link's target is never touched (Python's
  `os.replace`).
- Replacing writes go through `.<name>.forge-<8 hex>.tmp` and a rename; after a failure no temp file is left.
  POSIX: the mode of an existing regular file is kept; `executable: true` adds `x` for each `r`
  (`mode | (mode & 0o444) >> 2`), `false` clears `0o111`; a new file gets the default mode.
- Missing folders are made (also by `openBelow` with `O_CREAT`); concurrent writers making the same folders
  all succeed.
- Errors that are no link errors are Node's own (`code: "ENOENT"`, ...).

### Secrets in files (`runtime/secret-scan.ts`)

```ts
export function scanSecrets(root: string): Promise<SecretFinding[]>;
```

Files: in a git repository `git ls-files --cached --others --exclude-standard -z` run with Python's
`SAFE_SETTINGS` (`-c core.fsmonitor=false`, ...), regular files only; otherwise a walk that skips `.git`,
`node_modules`, `.venv`, `venv`, `__pycache__`, `dist`, `build`, `.forge`, `.mypy_cache` and `.pytest_cache`.
Hidden files count. Order: sorted like Python's `sorted(Path)` (by path part, so `a/b.txt` before `a-b.txt`);
per file the name findings first, then the text findings. Lockfiles (`uv.lock`, `package-lock.json`,
`poetry.lock`, `yarn.lock`) and files over 1 000 000 bytes are checked by name only, as are files that are not
valid UTF-8.

### Postgres (`runtime/postgres.ts`)

```ts
export interface PostgresDeps {
  findBinDir?: () => Promise<string | null>; // default: findBinDir()
  geteuid?: () => number; // default: process.geteuid (POSIX only)
  tmpRoot?: string; // where "forge-pg-*" is made; default: Forge's scratch folder
}
export function startPostgres(
  executor: Executor,
  policy: SandboxPolicy,
  deps?: PostgresDeps,
): Promise<Postgres>;
export function stopPostgres(executor: Executor, policy: SandboxPolicy, pg: Postgres): Promise<void>;
export function findBinDir(options?: {
  search?: readonly string[]; // default: Python's SEARCH
  which?: (name: string) => Promise<string | null>; // default: which
}): Promise<string | null>;
export function freePort(): Promise<number>;
```

- `startPostgres`: no `initdb` -> `PostgresError("PostgreSQL is not installed (no initdb found)", hint)`;
  POSIX and `geteuid() === 0` -> `PostgresError("PostgreSQL refuses to run as root", hint)` with "normal user"
  in the hint. Folder `mkdtemp(<tmpRoot>/forge-pg-)`, data in `<folder>/data`; POSIX host = the folder and
  port 5432, Windows `127.0.0.1` and `freePort()`. Runs initdb, pg_ctl start, createdb, each as
  `Command({ argv, cwd: <folder>, timeout_s: 60 })`; a non-zero exit raises
  `PostgresError("<step> failed: <last 1500 chars of trimmed stderr, or stdout>",
  "fix what it says, or pass --database-url with a throwaway database")` and removes the folder.
- `stopPostgres`: runs `pgCtlStopArgv` (its result ignored) and always removes the folder.
- `findBinDir`: `which("initdb")`'s folder, else each `search` pattern (`*` is one whole path part; `/` or
  the native separator) sorted by `versionKey` descending; the first folder with `initdb` (`initdb.exe`
  on Windows) wins. Paths are returned with native separators (`path.join`).

## Review round 1 (2026-12-13)

Fixes decided by the orchestrator; the tests are in `executor-robustness.test.ts`, `project-files.test.ts`,
`process-tree.test.ts`, `postgres.test.ts` and `core/test/secret-scan.test.ts`.

- **Process groups.** Stopping a tree (jobStop, timeout, close) ends every member of the group, also when the
  leader died from SIGTERM and a child ignores it: after the call no live process is left in the group
  (`process.kill(-pid, 0)` gives ESRCH). `close()` also signals the groups of jobs whose leader has ended.
- **Spawn failures are values.** Whatever `spawn` throws or reports (`E2BIG`, `ERR_INVALID_ARG_VALUE` for a NUL
  in an argument or in `cmd.env`, `ENOENT`, `EINVAL` for `x.cmd.` on Windows) gives `exit_code: 127` and
  `stderr` `"cannot start <argv[0]>: <code>"` (`argv[0]` as given), in the foreground and as a job (then
  `job_id: null`). A `script` of any size runs (no command-line limit): pass it over stdin or a temp file
  below the scratch folder.
- **Job ids** are unique also for concurrent `run(…, true)` calls. Job ids stay `j1`, `j2`, … per executor;
  the log file name in `.forge/jobs/` carries a nonce per executor, so a new executor never shows an earlier
  session's log.
- **Signals are injectable** (POSIX):

  ```ts
  type SignalGroup = (pid: number, signal: NodeJS.Signals) => void; // default: process.kill(-pid, signal)
  interface LocalExecutorOptions { signalGroup?: SignalGroup; /* plus the options above */ }
  function stopTree(child: ChildProcess, options?: { graceMs?: number; signalGroup?: SignalGroup }): Promise<string>;
  ```

  An error from `signalGroup` with code `EPERM` counts as `ESRCH` (the group is gone); no stop, timeout or
  close ever leaves an unhandled rejection or an uncaught exception.
- **Git for the project files** runs by its absolute path and with a 60 s timeout:

  ```ts
  export const GIT_TIMEOUT_MS = 60_000;
  export interface GitDeps {
    which?: (name: string) => Promise<string | null>; // default: which; null -> the walk
    run?: (argv: readonly string[], options: { cwd: string; timeoutMs: number })
      => Promise<{ code: number | null; stdout: string; stderr: string }>; // default: spawn without a shell
  }
  export function projectFiles(base: string, options?: { hidden?: boolean; git?: GitDeps }): Promise<string[]>;
  ```

  Every git call (also `config --get-regexp` for the drivers) has `argv[0]` = the path `which("git")` gave and
  `timeoutMs` = `GIT_TIMEOUT_MS`. `projectFiles` returns absolute paths.
- **cmd.exe** comes from Forge's own environment: `export function cmdExe(): string` gives
  `path.win32.join(process.env.SystemRoot ?? "C:\\Windows", "System32", "cmd.exe")`; a `SystemRoot` in
  `cmd.env` (the child's environment) never changes it. `spawnable` uses `cmdExe()` for `.cmd`/`.bat`.
- **Postgres cleanup.** When `pg_ctl start` fails (also by timeout) or `createdb` fails, `startPostgres` runs
  `pgCtlStopArgv` before it removes the folder.
- **Secret scan.** The database URL pattern runs in linear time: a 1 MB line without `@` takes well under a
  second; its matches stay as before.

## Review round 2 (Windows, 2026-12-25)

The tests are in `executor-pipes.test.ts`, `job-logs.test.ts`, `job-output-race.test.ts` and
`rename-over.test.ts`.

- **`pipeQuietMs`** (`LocalExecutorOptions`, `number | null`; default 500 on Windows, `null` elsewhere). A child
  the command left behind may hold its stdout and stderr open. With a number, a foreground `run` returns once
  the command itself has ended and its pipes were quiet for that long, at the latest about 5 s after its end:
  with the command's real exit code and everything written until then. `timeout_s` counts only up to the
  command's own end, so such a result is never `timed_out`. The child runs on; nothing stops it. `null` waits
  for the end of the pipes, as Python does (then `timeout_s` covers the wait, too).
- **Job logs are always new files** (`O_CREAT | O_EXCL`): nothing that lies under the name is opened, followed or
  changed.
- **Job ids of jobs that did not start.** The program cannot be started (127): the log is deleted and the id is
  free again, so the next job gets it (unless a later id was taken meanwhile, or the log cannot be deleted). The
  log cannot be opened (126): the id stays used, so something planted under one name blocks one job only. In
  both cases `job_id` is null and `jobOutput` does not know the id.
- **`jobOutput` never pairs an exit code with an incomplete log.** The state it reports is from before it read the
  log: a job that ends during the read is still shown as running, and the next call has its exit code and
  the whole log. So a caller that polls until `exit_code` is set has every line.
- **Renames over a busy file** (`runtime/rename-over.ts`, not exported by the package; used by the replacing
  `writeBelow`):

  ```ts
  export const RENAME_RETRY_MS = 2000;
  export interface RenameOptions {
    retryMs?: number; // default RENAME_RETRY_MS on Windows, else 0 (one attempt)
    rename?: (from: string, to: string) => Promise<void>; // default: node:fs/promises
  }
  export function renameOver(
    from: string,
    to: string,
    beforeRetry: () => Promise<void>,
    options?: RenameOptions,
  ): Promise<void>;
  ```

  `EPERM`, `EACCES` and `EBUSY` are tried again until `retryMs` has passed, then the last error is thrown.
  `beforeRetry` runs before each new attempt (not before the first); its error (a `LinkError`) ends the attempts
  and reaches the caller. A folder in the target's place and every other error code fail at once.
