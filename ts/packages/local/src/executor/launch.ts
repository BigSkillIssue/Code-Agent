// Starting one process for the executor: `.cmd` programs through cmd.exe on Windows, its own process group,
// and a start failure (no such program, not executable) as a value (decision 14), not an exception.
import { type ChildProcess, type StdioOptions, spawn } from "node:child_process";
import { constants } from "node:os";
import { processGroupOptions } from "../runtime/process-tree.js";
import type { Env } from "../runtime/which.js";
import { spawnable } from "../runtime/which.js";

/** How a process ended: its exit code, or the signal that killed it. */
export interface Ending {
  readonly code: number | null;
  readonly signal: NodeJS.Signals | null;
}

/** A started process and the promise of its end (all its stdio closed). */
export interface Started {
  readonly child: ChildProcess;
  readonly closed: Promise<Ending>;
}

/** What launch needs besides the argv. */
export interface LaunchOptions {
  readonly cwd: string;
  readonly env: Env;
  readonly stdio: StdioOptions;
}

/** Python's exit code: the code, or the negative number of the signal that killed the process. */
export function exitCodeOf(ending: Ending): number {
  if (ending.code !== null) {
    return ending.code;
  }
  const signals: Partial<Record<string, number>> = constants.signals;
  return -(signals[ending.signal ?? ""] ?? 0);
}

/**
 * Starts `argv` in its own process group; resolves once it runs, or to the error code (`ENOENT`, `EACCES`,
 * ...) when it cannot start.
 */
export function launch(
  argv: readonly string[],
  options: LaunchOptions,
): Promise<Started | { error: string }> {
  const target = spawnable(argv, options.env);
  if (target === null) {
    return Promise.resolve({ error: "EINVAL" }); // an argument a batch file cannot take safely
  }
  let child: ChildProcess;
  try {
    child = spawn(target.file, target.args, {
      cwd: options.cwd,
      env: options.env,
      stdio: options.stdio,
      windowsVerbatimArguments: target.verbatim,
      ...processGroupOptions(),
    });
  } catch (error) {
    // spawn throws for some arguments itself (a NUL byte: ERR_INVALID_ARG_VALUE; E2BIG on some systems).
    const failure = error as NodeJS.ErrnoException;
    return Promise.resolve({ error: failure.code ?? failure.message });
  }
  // Listened to at once, so that an early end is never missed.
  const closed = new Promise<Ending>((resolve) => {
    child.once("close", (code: number | null, signal: NodeJS.Signals | null) => resolve({ code, signal }));
  });
  return new Promise((resolve) => {
    child.once("spawn", () => resolve({ child, closed }));
    // Kept for the process's life: a later error event (a failed kill) must not go unhandled.
    child.on("error", (error: NodeJS.ErrnoException) => resolve({ error: error.code ?? error.message }));
  });
}
