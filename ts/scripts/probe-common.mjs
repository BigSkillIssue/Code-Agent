// Shared helpers of the probe-binary scripts (card U04): paths, process calls and the --version check.
import { spawnSync } from "node:child_process";
import { mkdirSync, readFileSync, rmSync, statSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

/** Root of the TypeScript workspace (`ts/`). */
export const WORKSPACE = join(dirname(fileURLToPath(import.meta.url)), "..");

/** Directory all probe artefacts are written to; ignored by git. */
export const PROBE_DIR = join(WORKSPACE, "build", "probe");

/** Entry module of the CLI, bundled from source. */
export const CLI_ENTRY = join(WORKSPACE, "packages", "cli", "src", "main.ts");

/** Package condition under which the workspace packages export their TypeScript sources. */
export const SOURCE_CONDITION = "@forge/source";

/** Returns the platform's file name for an executable (`.exe` on Windows). */
export function executableName(base) {
  return process.platform === "win32" ? `${base}.exe` : base;
}

/** Returns the line `forge --version` must print, taken from the CLI's package.json. */
export function expectedVersionLine() {
  const manifest = JSON.parse(readFileSync(join(WORKSPACE, "packages", "cli", "package.json"), "utf8"));
  return `forge ${manifest.version}`;
}

/** Empties and recreates a directory below the probe directory. */
export function freshDir(name) {
  const dir = join(PROBE_DIR, name);
  rmSync(dir, { recursive: true, force: true });
  mkdirSync(dir, { recursive: true });
  return dir;
}

/** Runs a command, echoing it, and exits the script when it fails. */
export function run(command, args, options = {}) {
  console.log(`$ ${[command, ...args].join(" ")}`);
  const result = spawnSync(command, args, { stdio: "inherit", cwd: WORKSPACE, ...options });
  if (result.error !== undefined) {
    fail(`${command} could not start: ${result.error.message}`);
  }
  if (result.status !== 0) {
    fail(`${command} exited with ${result.status ?? result.signal}`);
  }
}

/** Runs a built binary with --version and --help, checks the output and reports its size. */
export function checkBinary(path) {
  const version = spawnSync(path, ["--version"], { encoding: "utf8" });
  const line = (version.stdout ?? "").trim();
  if (version.status !== 0 || line !== expectedVersionLine()) {
    fail(
      `${path} --version gave exit ${version.status}, stdout ${JSON.stringify(line)}, ` +
        `stderr ${JSON.stringify(version.stderr)}; expected ${JSON.stringify(expectedVersionLine())}`,
    );
  }
  const help = spawnSync(path, ["--help"], { encoding: "utf8" });
  if (help.status !== 0 || (help.stdout ?? "").trim().split("\n").length !== 1) {
    fail(`${path} --help gave exit ${help.status}, stdout ${JSON.stringify(help.stdout)}`);
  }
  const megabytes = (statSync(path).size / 1024 / 1024).toFixed(1);
  console.log(`ok: ${path} --version -> ${line} (${megabytes} MiB)`);
}

/** Prints an error and ends the script with exit code 1. */
export function fail(message) {
  console.error(`probe failed: ${message}`);
  process.exit(1);
}
