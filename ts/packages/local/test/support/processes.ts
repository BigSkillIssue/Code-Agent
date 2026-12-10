// Helpers for the executor tests: temp roots, the shell to test with, small Node programs as commands (so
// the tests run the same on all three OSes) and a liveness check that ignores zombies, as Python's
// tests/test_shell.py::is_running does.
import { execFileSync } from "node:child_process";
import { accessSync, constants, existsSync, mkdtempSync, readFileSync, realpathSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";

/** A fresh temp folder, resolved (macOS /var -> /private/var, Windows short names). */
export function makeRoot(prefix = "forge-exec-"): string {
  return realpathSync.native(mkdtempSync(join(tmpdir(), prefix)));
}

/** Removes a temp folder, retrying while Windows still holds a file open. */
export function removeRoot(root: string): void {
  rmSync(root, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
}

/** True when `name` is an executable file in one of PATH's folders (POSIX). */
function onPath(name: string): boolean {
  const pathKey = "PATH";
  for (const folder of (process.env[pathKey] ?? "").split(delimiter)) {
    try {
      accessSync(join(folder, name), constants.X_OK);
      return true;
    } catch {
      // not in this folder
    }
  }
  return false;
}

/**
 * The shell the conformance tests use, as Python's `"bash" if find_shell("bash") else "powershell"`:
 * Git Bash on Windows (never WSL's bash), else PowerShell (always present on Windows); null when neither.
 */
export function testShell(): "bash" | "powershell" | null {
  if (process.platform === "win32") {
    return existsSync("C:/Program Files/Git/bin/bash.exe") ? "bash" : "powershell";
  }
  if (onPath("bash")) {
    return "bash";
  }
  return onPath("pwsh") ? "powershell" : null;
}

/** True when PowerShell (pwsh, or Windows PowerShell on Windows) is installed. */
export function hasPowershell(): boolean {
  return process.platform === "win32" || onPath("pwsh");
}

/** argv that runs a piece of JavaScript in this Node. */
export function nodeArgv(code: string): string[] {
  return [process.execPath, "-e", code];
}

/**
 * JavaScript for a process tree: it starts a child that runs forever, writes "<own pid> <child pid>" to
 * `pidFile`, prints "ready" and runs forever itself. With `ignoreTerm` both ignore SIGTERM.
 */
export function treeCode(pidFile: string, ignoreTerm = false): string {
  const trap = ignoreTerm ? "process.on('SIGTERM', () => {});" : "";
  const child = `${trap} setInterval(() => {}, 1000);`;
  return [
    "const { spawn } = require('node:child_process');",
    "const { writeFileSync } = require('node:fs');",
    trap,
    `const child = spawn(process.execPath, ['-e', ${JSON.stringify(child)}], { stdio: 'ignore' });`,
    `child.on('spawn', () => { writeFileSync(${JSON.stringify(pidFile)}, process.pid + ' ' + child.pid);`,
    "console.log('ready'); });",
    "setInterval(() => {}, 1000);",
  ].join("\n");
}

/** Waits until `check` is true or `ms` passed; returns the last result of `check`. */
export async function waitFor(check: () => boolean, ms = 5000, stepMs = 20): Promise<boolean> {
  const until = Date.now() + ms;
  while (!check()) {
    if (Date.now() > until) {
      return false;
    }
    await new Promise((resolve) => setTimeout(resolve, stepMs));
  }
  return true;
}

/** The pids a tree program wrote, once both are there (empty after `ms`). */
export async function treePids(pidFile: string, ms = 5000): Promise<number[]> {
  const read = (): number[] => {
    try {
      return readFileSync(pidFile, "utf8").trim().split(" ").filter(Boolean).map(Number);
    } catch {
      return [];
    }
  };
  await waitFor(() => read().length === 2, ms);
  return read();
}

/** True if the process exists and is not a zombie (containers may never reap orphans). */
export function isRunning(pid: number): boolean {
  if (process.platform === "win32") {
    const out = execFileSync("tasklist", ["/FI", `PID eq ${pid}`, "/NH", "/FO", "CSV"], { encoding: "utf8" });
    return out.includes(`"${pid}"`);
  }
  try {
    process.kill(pid, 0);
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code === "ESRCH") {
      return false;
    }
  }
  let stat = "";
  try {
    stat = execFileSync("ps", ["-o", "stat=", "-p", String(pid)], { encoding: "utf8" }).trim();
  } catch {
    return false; // ps exits 1 when the process is gone
  }
  return stat !== "" && !stat.startsWith("Z");
}

/** Waits up to `ms` until none of the pids runs; true when all are gone. */
export async function allGone(pids: number[], ms = 3000): Promise<boolean> {
  return waitFor(() => pids.every((pid) => !isRunning(pid)), ms, 50);
}
