// The project's files (Python: runtime/ignore.py::project_files and runtime/gitops.py::run_git): in a git
// repository the tracked plus the untracked-but-not-ignored files, elsewhere a walk that skips a built-in
// list of tool folders. A small private version until the file tools' card brings the full one.
import { type ChildProcess, spawn } from "node:child_process";
import type { Dirent } from "node:fs";
import { readdir, stat } from "node:fs/promises";
import { devNull } from "node:os";
import { join, relative, sep } from "node:path";
import { compareCodePoints } from "@forge/core";
import { QUIET_ENV } from "./shell.js";
import { which } from "./which.js";

/** Folders of tools that a walk outside git skips. */
export const BUILTIN_IGNORES: ReadonlySet<string> = new Set([
  ".git",
  "node_modules",
  ".venv",
  "venv",
  "__pycache__",
  "dist",
  "build",
  ".forge",
  ".mypy_cache",
  ".pytest_cache",
]);

// Sandboxed commands can write .git/config, which can name programs git runs (the fsmonitor, hooks,
// filters, drivers); these settings on git's command line beat every config file.
const SAFE_SETTINGS = [
  "core.fsmonitor=false",
  `core.hooksPath=${devNull}`,
  `core.attributesFile=${devNull}`,
  "core.pager=cat",
  "core.sshCommand=",
  "core.askPass=",
  "credential.helper=",
  "diff.external=",
  "gpg.program=",
  "uploadpack.packObjectsHook=",
];
// Drivers are named by the config ("filter.<name>.clean"), so each one found is switched off.
const DRIVER_KEYS = "^(filter|diff|merge)\\..+\\.(clean|smudge|process|textconv|command|driver)$";

/** `-c key=value` for every fixed setting. */
function safeOptions(): string[] {
  return SAFE_SETTINGS.flatMap((setting) => ["-c", setting]);
}

/** How long one git call may run, as Python's run_argv default. */
export const GIT_TIMEOUT_MS = 60_000;

/** What a git call gave; `code` null when it could not start or ran out of time. */
export interface GitResult {
  readonly code: number | null;
  readonly stdout: string;
  readonly stderr: string;
}

/** Runs a program to its end; tests inject their own. */
export type GitRun = (
  argv: readonly string[],
  options: { cwd: string; timeoutMs: number },
) => Promise<GitResult>;

/** How the project files find and run git. */
export interface GitDeps {
  /** Default: which; null means no git, so the folder is walked. */
  which?: (name: string) => Promise<string | null>;
  /** Default: spawn without a shell, stdin closed, killed after `timeoutMs`. */
  run?: GitRun;
}

/** Collects a started program's output until it ends, killing it after `timeoutMs` (code null then). */
function collect(child: ChildProcess, timeoutMs: number): Promise<GitResult> {
  return new Promise((resolve) => {
    const out: Buffer[] = [];
    const err: Buffer[] = [];
    let timedOut = false;
    const finish = (code: number | null): void => {
      clearTimeout(timer);
      const text = (chunks: Buffer[]): string => Buffer.concat(chunks).toString("utf8");
      resolve({ code: timedOut ? null : code, stdout: text(out), stderr: text(err) });
    };
    const timer = setTimeout(() => {
      timedOut = true;
      child.kill("SIGKILL");
    }, timeoutMs);
    child.stdout?.on("data", (chunk: Buffer) => out.push(chunk));
    child.stderr?.on("data", (chunk: Buffer) => err.push(chunk));
    child.on("error", () => finish(null));
    child.on("close", (code) => finish(code));
  });
}

/** Runs `argv` without a shell, stdin closed; killed after `timeoutMs` (code null then, or when it cannot start). */
export const runProgram: GitRun = async (argv, options) => {
  const [file = "", ...args] = argv;
  try {
    const env = { ...process.env, ...QUIET_ENV };
    const child = spawn(file, args, {
      cwd: options.cwd,
      env,
      stdio: ["ignore", "pipe", "pipe"],
      windowsHide: true,
    });
    return await collect(child, options.timeoutMs);
  } catch {
    return { code: null, stdout: "", stderr: "" }; // spawn itself threw (a NUL byte, for one)
  }
};

/** Runs one git command (`git` is the absolute path which gave) in `root` with the git timeout. */
type GitCall = (words: readonly string[]) => Promise<GitResult>;

/** `-c key=` for every filter, diff and merge driver the repository's config names. */
async function driverOptions(call: GitCall): Promise<string[]> {
  const listed = await call([...safeOptions(), "config", "--name-only", "--get-regexp", DRIVER_KEYS]);
  const pattern = new RegExp(DRIVER_KEYS);
  const options: string[] = [];
  for (const key of listed.stdout.split(/\s+/).filter(Boolean)) {
    if (pattern.test(key)) {
      options.push("-c", `${key}=`);
    }
    if (key.startsWith("filter.")) {
      options.push("-c", `${key.slice(0, key.lastIndexOf("."))}.required=false`);
    }
  }
  return options;
}

/**
 * Runs git in `root` without any program the repository's own config names, by the absolute path `which`
 * gives (never a `git` planted in the project or on a relative PATH entry); null without git.
 */
export async function runGit(
  root: string,
  args: readonly string[],
  deps: GitDeps = {},
): Promise<GitResult | null> {
  const exe = await (deps.which ?? ((name: string) => which(name)))("git");
  if (exe === null) {
    return null;
  }
  const run = deps.run ?? runProgram;
  const call: GitCall = (words) => run([exe, ...words], { cwd: root, timeoutMs: GIT_TIMEOUT_MS });
  return call([...safeOptions(), ...(await driverOptions(call)), ...args]);
}

/** True when `path` is a file, following a link (as Python's is_file). */
async function isFile(path: string): Promise<boolean> {
  return stat(path).then(
    (info) => info.isFile(),
    () => false,
  );
}

/** Tracked and untracked, not ignored files from git; null outside a repository or without git. */
async function gitFiles(base: string, deps: GitDeps): Promise<string[] | null> {
  const result = await runGit(base, ["ls-files", "--cached", "--others", "--exclude-standard", "-z"], deps);
  if (result === null || result.code !== 0) {
    return null;
  }
  const paths = result.stdout
    .split("\0")
    .filter(Boolean)
    .map((name) => join(base, ...name.split("/")));
  const files = await Promise.all(paths.map(async (path) => ((await isFile(path)) ? path : null)));
  return files.filter((path): path is string => path !== null);
}

/** Every file below `base`, skipping .git and the built-in tool folders; links are not descended. */
async function walk(base: string): Promise<string[]> {
  const found: string[] = [];
  const folders = [base];
  for (let folder = folders.pop(); folder !== undefined; folder = folders.pop()) {
    const entries: Dirent[] = await readdir(folder, { withFileTypes: true }).catch(() => []);
    for (const entry of entries) {
      const path = join(folder, entry.name);
      if (entry.isDirectory()) {
        if (!BUILTIN_IGNORES.has(entry.name)) {
          folders.push(path);
        }
      } else if (entry.isFile() || (entry.isSymbolicLink() && (await isFile(path)))) {
        found.push(path);
      }
    }
  }
  return found;
}

/** The parts of a path below `base`, for Python's part-by-part order (case-folded on Windows). */
function sortParts(base: string, path: string): string[] {
  const rel = relative(base, path);
  return (process.platform === "win32" ? rel.toLowerCase() : rel).split(sep);
}

/** Orders paths as Python's `sorted(Path)`: part by part, by code point. */
function compareParts(a: readonly string[], b: readonly string[]): number {
  for (let i = 0; i < Math.min(a.length, b.length); i++) {
    const diff = compareCodePoints(a[i] ?? "", b[i] ?? "");
    if (diff !== 0) {
      return diff;
    }
  }
  return a.length - b.length;
}

/** Absolute paths of the files under `base`, sorted as Python sorts paths; hidden ones only if asked. */
export async function projectFiles(
  base: string,
  options: { hidden?: boolean; git?: GitDeps } = {},
): Promise<string[]> {
  const info = await stat(base).catch(() => null);
  if (info === null || !info.isDirectory()) {
    return info?.isFile() ? [base] : [];
  }
  let files = (await gitFiles(base, options.git ?? {})) ?? (await walk(base));
  if (options.hidden !== true) {
    files = files.filter(
      (path) =>
        !relative(base, path)
          .split(sep)
          .some((part) => part.startsWith(".")),
    );
  }
  const keyed = files.map((path) => ({ path, parts: sortParts(base, path) }));
  return keyed.sort((x, y) => compareParts(x.parts, y.parts)).map((entry) => entry.path);
}
