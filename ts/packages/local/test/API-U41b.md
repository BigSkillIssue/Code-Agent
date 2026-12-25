# U41b: the API the tests are written against

Written by the test porter before the code exists. Python is the specification (`src/forge/local/xcode_builder.py`,
`src/forge/runtime/apple.py`, `AppleConfig` and `forge_home` in `src/forge/config.py`); the orchestrator's decisions
at the end of `docs/umbau/u41bc-port-note.md` override it where they say so. Every text is Python's, character for
character, except the ones marked **new**. The tests in this folder import from `../src/index.js` and `@forge/core`;
the pure part is tested in core against golden data, so its signatures here are the seam both sides build on.

## `@forge/core`, `src/factory/` (pure: strings and parsed JSON in, no Node I/O)

```ts
// apple-config.ts
export const DEFAULT_DEVICES: Readonly<Record<"ios" | "ipados" | "watchos", string>>;
export const AppleConfig; // z.strictObject: timeout_s = 1800, max_screenshots = 40, review = false, listing = true,
//   devices = { ...DEFAULT_DEVICES } (a given `devices` replaces it, as in Python); keys in this order
export type AppleConfig = z.infer<typeof AppleConfig>;

// apple-build.ts: constants (port note, A2) and choices
export const XCODE_HINT: string;
export const GENERIC: Readonly<Record<ApplePlatform, string>>; // destinations of a build
export const ARCHIVE: Readonly<Record<ApplePlatform, string>>; // destinations of an archive
export const PRODUCTS: Readonly<Record<ApplePlatform, string>>; // "Debug-iphonesimulator", ...
export const LOG_TAIL_LINES = 60;
export function pickScheme(schemes: readonly string[], platform: ApplePlatform): string | null;
export function schemesOf(listing: Readonly<Record<string, unknown>>): string[];
//   the schemes of `workspace`, else of `project`, each as a string; an empty object counts as missing (Python's
//   truth value: `{"workspace": {}, "project": ...}` is the project's); anything but a list counts as none
export function chooseScheme(schemes: readonly string[], platform: ApplePlatform): string;
//   pickScheme, else AppleBuildError "which scheme builds <p>? found: ..."; the chosen one went through checkedScheme
export function runtimeVersion(runtime: string): number[]; // "...iOS-18-2" -> [18, 2], "x" -> []
export interface SimDevice {
  readonly udid: string;
  readonly name: string;
}
export function chooseDevice(
  listing: Readonly<Record<string, unknown>>, // simctl's JSON, with `devices`
  platform: ApplePlatform,
  wanted: string | null | undefined, // "" counts as not given
  configured: Readonly<Record<string, string>>, // AppleConfig.devices
): SimDevice; // throws AppleBuildError with Python's texts; also for macos; the UDID went through checkedUdid
export function simulatorDestination(platform: ApplePlatform, udid: string): string; // "platform=iOS Simulator,id=..."

// apple-build.ts: argument lists; `project` is [] or ["-project" | "-workspace", name], paths are strings
export const STEP_TIMEOUT_S = 120; // every program but the builds (AppleConfig.timeout_s) and the ones in local below
export const XCODEGEN_ARGV: readonly string[]; // xcodegen generate --spec project.yml --quiet
export const SIMCTL_LIST_ARGV: readonly string[]; // xcrun simctl list devices available --json
export interface XcodeTarget {
  readonly project: readonly string[];
  readonly scheme: string;
  readonly derived: string; // DerivedData
}
export function listArgv(project: readonly string[]): string[]; // xcodebuild -list -json ...
export function buildArgv(target: XcodeTarget, destination: string, action: "build" | "test"): string[];
export function archiveArgv(target: XcodeTarget, platform: ApplePlatform, archive: string): string[];
export function releaseArgv(
  target: XcodeTarget,
  platform: ApplePlatform,
  archive: string,
  buildNumber: number,
): string[];
export function archiveName(scheme: string, platform: ApplePlatform, buildNumber?: number): string;
//   "<scheme>-<platform>[-<number>].xcarchive"; in the scheme each character outside [A-Za-z0-9._ +()-] becomes "_"

// apple-build.ts: what the tools print
export function parseToolJson(tool: string, stdout: string, stderr?: string): Record<string, unknown>; // **new**
//   stdout "" with a blank or missing stderr -> {}. No JSON or no object: AppleBuildError "<tool> did not print JSON:
//   <line>", the first line of pyStrip(stdout), or of pyStrip(stderr) when stdout is blank, cut at 300 code points;
//   both blank: without ": ...". `tool` is "xcodebuild -list" or "xcrun simctl list"
export function parseBuild(
  out: string,
  ok: boolean,
  platform: ApplePlatform,
  action: AppleAction,
  scheme: string,
  artifact: string,
): AppleBuildResult; // same argument order as parse_build
//   Python's `\d` is Unicode: "/a/b.swift:\u0661\u0662:3: error: x" is line 12 (`\p{Nd}` and its value). Binding:
//   a line number beyond 2^53 becomes Number.MAX_SAFE_INTEGER (**new**; the golden case is skipped, a test of its own
//   checks the limit)

// apple-build.ts: checks of names from the project (decision 8, all texts **new**, <r> is pyRepr); each returns its value
export function checkedScheme(scheme: string): string; // not "-...": "a scheme may not start with a dash: <r>"
export function checkedBundleId(id: string): string;
//   ^[A-Za-z0-9][A-Za-z0-9.-]*$, else "the app's CFBundleIdentifier is no bundle ID: <r>"
export function checkedExecutable(name: string): string;
//   not "", ".", "..", with "/" or with a leading "-", else "the app's CFBundleExecutable is no file name: <r>"
export function checkedUdid(udid: string): string;
//   ^[A-Za-z0-9][A-Za-z0-9-]*$ (missing: ""), else "simctl listed a simulator with a strange UDID: <r>"

// apple-report.ts
export const MAX_ERRORS = 30;
export const MAX_WARNINGS = 15;
export const LOG_LINES = 40;
export function buildReport(result: AppleBuildResult, root: string): string;
export function issueLine(issue: AppleIssue, root: string): string; // lexical, as Path.relative_to: never adds ".."

// models/port-interfaces.ts (decision 7)
export interface AppleReleaseBuilder extends AppleBuilder {
  releaseArchive(
    platform: ApplePlatform,
    buildNumber: number,
    scheme?: string | undefined,
  ): Promise<AppleBuildResult>;
}
export function isAppleReleaseBuilder(builder: AppleBuilder): builder is AppleReleaseBuilder; // has the method
```

`$` in the patterns must not match before a trailing line break (JavaScript's does not). `plutil`'s value goes through
`pyStrip` before the check.

## `@forge/local`

```ts
// runtime/forge-home.ts
export function forgeHome(): string; // $FORGE_HOME, else (also when empty) join(homedir(), ".forge")

// apple/apple-project.ts
export function isAppleProject(root: string): Promise<boolean>; // a missing folder is none
export function findProject(root: string): Promise<string[]>;
//   ["-workspace", name], ["-project", name] or [] (Package.swift), names sorted by code point;
//   else AppleBuildError "no Xcode project here". It runs nothing: the builder calls xcodegen before.

// apple/xcode-builder.ts
export interface XcodeBuilderOptions {
  dataDir?: string; // default <forgeHome()>/apple/<12 hex digits of sha256(root)>
  launchWaitS?: number; // default 4
  signal?: AbortSignal; // for the whole builder, except close()
  env?: Readonly<Record<string, string>>; // laid over the filtered environment, taken as it is
}
export class XcodeBuilder implements AppleReleaseBuilder {
  readonly data: string;
  constructor(root: string, cfg: AppleConfig, options?: XcodeBuilderOptions);
  build(platform, action, scheme?): Promise<AppleBuildResult>;
  releaseArchive(platform, buildNumber, scheme?): Promise<AppleBuildResult>;
  screenshot(platform, device?, dark?): Promise<AppleScreen>;
  close(): Promise<void>;
  run(argv: readonly string[], timeoutS?: number, options?: RunOptions): Promise<RunResult>; // default 120
}
export interface RunOptions {
  split?: boolean; // keep stderr apart
}
export interface RunResult {
  readonly code: number;
  readonly output: string; // stdout and stderr in the order they were written; with `split` stdout alone
  readonly stderr?: string; // only with `split`
}
```

Every program but the Mac app goes through `this.run(argv, timeoutS, options)`, with the limit passed or left to the
default: `support/recording-builder.ts` overrides it to compare the calls with `contracts/golden/apple/argv.json`.
Limits: builds `cfg.timeout_s`, `simctl install` 300, `simctl bootstatus` 600, `screencapture` 60, all others 120.

Behaviour the tests pin beyond Python's:

- **Output** (decision 2): each call has a log file of its own in `<data>/logs/`, with a random name, opened with
  `O_EXCL` and mode 0600; stdout and stderr are the same open file, stdin is empty. It is deleted after reading, also when
  the program fails, is not found, takes too long or is aborted. A log longer than V8's longest string
  (`buffer.constants.MAX_STRING_LENGTH`, compare it with the file's size before reading) is an AppleBuildError
  `<argv[0]> printed more than Forge can read` (**new**). The Mac app keeps its `<data>/shots/macos.log`.
- **JSON** (addendum 3): `xcodebuild -list` and `simctl list` run with `split`, in two log files of the same kind;
  only stdout is read as JSON. When such a call fails, the message shows the last line of stderr, or of stdout when
  stderr is blank.
- **Picture** (addendum 5): a missing PNG after `simctl io` or `screencapture` is an AppleBuildError
  `the screenshot was not written` (**new**). Binding: before each picture the builder removes what is at its path in
  `<data>/shots/`, so an older picture is never shown as the new one. A link there is removed itself, also one to
  nothing; its target stays as it is.
- **Time limit** (decision 3): the program and its children are stopped with `stopTree`; the text is Python's,
  `<argv[0]> took longer than <n> s`, `n` rounded as `f"{t:.0f}"` does (`pyRound`: 0.5 is "0").
- **Exit codes**: a signal gives a negative code (`-9`), as in Python.
- **Environment** (decision 4): `process.env` without names that match `/key|token|secret|password|authorization|cookie/i`,
  then `options.env`, for every program and the Mac app. Nothing of QUIET_ENV. The programs are looked up on the
  child's PATH.
- **Abort** (decisions 3 and 6): the running program or Mac app and its children are stopped, the step rejects with
  `signal.reason` itself (as `throwIfAborted` does), and nothing further starts; the wait for the app
  (`launchWaitS`) ends at once. With a signal that is aborted already nothing starts at all. `close()` ignores the signal and
  shuts down every simulator this builder booted, once. The builder counts a simulator as its own before it starts
  `simctl boot`; only an exit code other than 0 takes it out again, not an abort or the time limit (addendum 4).
- **Checks** (decisions 5 and 8): a failed check happens before the name is used: a bad scheme before any build, a
  bad UDID before the build, a bad bundle ID before `simctl boot`, a bad program name before anything is started.
