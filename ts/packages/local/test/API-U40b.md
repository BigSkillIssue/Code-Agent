# U40b: the API the tests are written against

Written by the test porter before the code exists. Python is the specification (`src/forge/app_checks.py`,
`src/forge/app_dev.py`); the orchestrator's decisions at the end of `docs/umbau/u40b-port-note.md` override it
where they say so. Core tests import from `core/src/index.js` (re-exporting `factory/index.ts`); local tests
import from `local/src/index.js` and `@forge/core`. Every text below is Python's, character for character.

## `@forge/core`, `src/factory/` (pure)

```ts
// app-checks-model.ts
export const REPORT_PATH = ".forge/out/app/checks.json"; // POSIX, relative to the product
export const INSTALL_TIMEOUT_S = 900;
export const RUN_TIMEOUT_S = 900;
export const OUTPUT_TAIL = 3000;
export const SNAPSHOT_CHECK: string; // Python's one-liner, byte for byte
export const GateStatus: z.ZodEnum<["passed", "failed", "skipped"]>;
export const GateResult; // z.object: gate, service = "", status, summary, fix = "", output = "", seconds = 0
export const AppCheckReport; // z.object: ok, commit = "", dirty = false, checked_at = 0, gates = []
// (each also a type of the same name; the parsed object's keys are in exactly this order)
export function failed(result: CommandResult): boolean; // timed_out || exit_code !== 0 (null counts as failed)
export function tail(result: CommandResult): string; // rstrip both, join non-empty with "\n", last 3000 code points
export function reportText(report: AppCheckReport): string;
export function formatReportJson(report: AppCheckReport): string; // JSON.stringify(fields in Python's order, null, 2) + "\n"

// app-checks-text.ts
export function npmLockProblems(root: string, packageJson: string, lockJson: string | null): string[];
//   lockJson null: "<root>/package-lock.json is missing (run `npm install` in <root>)"
//   package.json not valid JSON (a BOM, or JSON that is no object, counts as invalid): "<root>/package.json is not valid JSON" (checked first)
//   lock not valid JSON (or no object): "<root>/package-lock.json is not valid JSON"
//   dependencies or devDependencies differ from lock.packages[""] (missing = {}, key order ignored):
//   "<root>/package-lock.json differs from package.json (run `npm install`)"; at most one line
export function typesTarget(script: string): string | null; // word after the first "--output" (whitespace split)
export function webSteps(scripts: Readonly<Record<string, unknown>>, root: string): { argv: string[]; fix: string }[];
//   npm ci --no-audit --no-fund, then npm test if scripts.test, then npm run build if scripts.build (own keys)
export function secretsOutput(findings: readonly SecretFinding[]): string; // "<path>[:<line>]: <kind>" lines

// app-dev-plan.ts
export const DEV_POLL_MS = 300;
export const DEV_READY_TIMEOUT_MS = 120_000;
export const DEV_JOB_TIMEOUT_S = 86_400;
export const DEV_STORAGE = ".forge/dev/storage";
export type Show = (line: string) => void;
export function apiUrl(manifest: AppManifest): string; // route "/api", else first python3.12, else ""
export function appUrl(manifest: AppManifest): string; // route "/", else apiUrl
export function devCommand(service: Service): string[]; // static: npm run dev -- --port <p> --strictPort; else a copy of command
export function serviceArgv(service: Service): string[]; // python3.12: ["uv","run","--locked",...command]; else devCommand
export function serviceEnv(root: string, manifest: AppManifest, service: Service, databaseUrl: string | null): Record<string, string>;
//   all: PORT, APP_URL; python3.12: STORAGE_DIR = join(root, ".forge", "dev", "storage", name), DATABASE_URL if non-empty;
//   others: API_URL. Nothing else (the executor adds the process environment).
export function serviceSteps(service: Service, databaseUrl: string | null,
  has: { alembicIni: boolean; nodeModules: boolean }): string[][];
//   python3.12: uv sync --locked [+ uv run --locked alembic upgrade head if databaseUrl and alembicIni];
//   others: [npm ci --no-audit] unless nodeModules
export function healthUrl(service: Service): string; // http://127.0.0.1:<port><health>
```

## `@forge/local`, `src/app/`

```ts
export interface AppDeps {
  postgres?: PostgresDeps; // passed to startPostgres
  which?: (name: string) => Promise<string | null>; // default which(); argv[0] = which(argv[0]) ?? argv[0]
  now?: () => number; // ms since the epoch, default Date.now; used for checked_at (now()/1000) AND gate seconds
  fetch?: typeof fetch;
}
export function checkApp(
  root: string,
  executor: Executor,
  policy: SandboxPolicy,
  options?: {
    databaseUrl?: string | null;
    onGate?: (gate: GateResult) => void;
    deps?: AppDeps;
  },
): Promise<AppCheckReport>;
export function saveReport(root: string, report: AppCheckReport): Promise<string>; // writeBelow; returns the path

export interface Running {
  name: string;
  jobId: string;
  line: number;
}
export interface Product {
  manifest: AppManifest;
  services: Running[];
}
export function withRunningProduct<T>(
  root: string,
  executor: Executor,
  policy: SandboxPolicy,
  show: Show,
  fn: (product: Product | null) => Promise<T> | T,
  options?: { databaseUrl?: string | null; deps?: AppDeps; signal?: AbortSignal },
): Promise<T>;
export function runDev(
  root: string,
  executor: Executor,
  policy: SandboxPolicy,
  show: Show,
  signal: AbortSignal,
  options?: { databaseUrl?: string | null; deps?: AppDeps },
): Promise<number>; // 0 on abort, 1 on failure or a stopped service
export function waitHealthy(
  manifest: AppManifest,
  options?: {
    timeoutMs?: number;
    pollMs?: number;
    signal?: AbortSignal;
    fetch?: typeof fetch;
  },
): Promise<boolean>;
```

Behaviour the tests pin beyond Python:

- Gate `web` when package.json is no valid JSON: failed, summary `<root>/package.json is not valid JSON`, fix
  `fix package.json in <root>`, output "", no npm command (decision 4).
- `typesMatch`: a types file missing before is removed afterwards (never left empty); an existing one gets its old
  bytes back (decision 11).
- Commands get only the variables listed in Python (`{}` for most); the caller's `DATABASE_URL` never leaks in
  through them (decision 10). Timeouts: 900 s, git 30 s, background jobs 86 400 s.
- `checkApp` stops PostgreSQL in `finally`, also when a gate throws; `withRunningProduct` stops the jobs in start
  order (a `JobNotFoundError` is ignored), then PostgreSQL, also when `fn` throws (decision 5).
- A failed preparation step shows `[<name>] failed:\n<last 3000 code points of stdout.strip and stderr.strip>`.
- `waitHealthy`: GET each service in order, status < 500 is healthy, the body is dropped (a body that never ends
  must not delay it), one deadline for all, at least one request per service; connection errors are "not ready";
  an aborted signal (also already aborted) resolves `false` promptly.
- Abort (review round 1, decision 5): `withRunningProduct` and `runDev` check the signal before every step and
  every service; after an abort no further command runs, what was started is stopped (then PostgreSQL), `fn` gets
  `null`, and `runDev` returns 0. An already aborted signal runs no command at all and `runDev` returns 0.
- stopAll (decisions 4 and 8): a `jobStop` that throws something other than `JobNotFoundError` does not stop the
  clean-up: every other job is stopped, then PostgreSQL, then the first such error is thrown. An error of `fn`
  wins over an error of the clean-up.
- typesMatch (decision 1): an `--output` that is absolute or has a `..` part fails the web gate before
  `npm run api:types` runs: summary `` `api:types` writes outside the product (<output>) ``, fix
  `point --output of api:types at a file inside <root>`, output "". The types file is read, put back and removed
  only with `readBelow`/`writeBelow`/`unlinkBelow`; a `LinkError` counts as "the API types differ from
  openapi.json". It is put back in a `finally`, also when the executor throws.
- The lockfiles and web gates read package.json and package-lock.json only with `readBelow`; a link, like JSON that
  is no object, counts as "<root>/package.json is not valid JSON" (resp. package-lock.json) (decision 7).
- headCommit: a failing `git status` counts as dirty (decision 6).
- `waitHealthy` never follows a redirect: a 3xx answer is healthy, its target is never asked. A caller hands
  `AppDeps.fetch` on as `options.fetch`, which is then the only fetch used.
- `pyStrip`/`pyRstrip` (core `models/pystr.ts`) run in linear time: 1e6 blanks in under 200 ms (decision 3).
