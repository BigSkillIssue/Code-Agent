// Starting one process for the executor: `.cmd` programs through cmd.exe on Windows, its own process group,
// and a start failure (no such program, not executable) as a value (decision 14), not an exception.
import { type ChildProcess, type StdioOptions, spawn } from "node:child_process";
import { constants } from "node:os";
import { ProcessGroup, type SignalGroup } from "../runtime/process-group.js";
import { hasEnded, processGroupOptions } from "../runtime/process-tree.js";
import type { Env } from "../runtime/which.js";
import { spawnable } from "../runtime/which.js";

/** How a process ended: its exit code, or the signal that killed it. */
export interface Ending {
  readonly code: number | null;
  readonly signal: NodeJS.Signals | null;
}

/** A started process, its group (POSIX) and the promise of its end (all its stdio closed). */
export interface Started {
  readonly child: ChildProcess;
  readonly group: ProcessGroup;
  readonly closed: Promise<Ending>;
}

/** Windows: how long a command's pipes may stay open but quiet once it has ended. */
export const PIPE_QUIET_MS = 500;

// Output keeps the pipes open longer than PIPE_QUIET_MS, but a chatty child left behind not for ever.
const PIPE_LIMIT_MS = 5000;

/** What launch needs besides the argv. */
export interface LaunchOptions {
  readonly cwd: string;
  readonly env: Env;
  readonly stdio: StdioOptions;
  /** How its group is signalled (POSIX); default killProcessGroup. */
  readonly signalGroup?: SignalGroup | undefined;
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
    child.once("spawn", () => {
      const { pid } = child;
      // Never without one: a signal to "group 0" would go to Forge's own.
      resolve(
        pid === undefined
          ? { error: "no pid" }
          : { child, group: watchedGroup(child, pid, options.signalGroup), closed },
      );
    });
    // Kept for the process's life: a later error event (a failed kill) must not go unhandled.
    child.on("error", (error: NodeJS.ErrnoException) => resolve({ error: error.code ?? error.message }));
  });
}

/** The group of a process that just started, looked at once when the process ends: later its number may be reused. */
function watchedGroup(child: ChildProcess, pid: number, signalGroup: SignalGroup | undefined): ProcessGroup {
  const group = new ProcessGroup(pid, signalGroup);
  if (process.platform !== "win32") {
    child.once("exit", () => void group.alive());
  }
  return group;
}

/** Waits up to `ms` for the process's end with all its pipes closed; true when it came. */
export function closedWithin(started: Started, ms: number): Promise<boolean> {
  return new Promise((resolve) => {
    // Timers run before the event loop reads the pipes: one more round, so that what is there is not missed.
    const timer = setTimeout(() => setImmediate(() => resolve(false)), ms);
    void started.closed.then(() => {
      clearTimeout(timer);
      resolve(true);
    });
  });
}

/** Stops reading a process's pipes, also when a child of it still holds them open; `closed` follows. */
export function cutPipes(child: ChildProcess): void {
  child.stdout?.destroy();
  child.stderr?.destroy();
}

/**
 * Cuts the pipes of a process that has ended while a child it left behind holds them open: once no output
 * came for `quietMs`, at the latest after PIPE_LIMIT_MS. Call it when the pipes' readers are attached.
 */
export async function cutPipesAfterExit(started: Started, quietMs: number): Promise<void> {
  const { child } = started;
  let chunks = 0;
  for (const pipe of [child.stdout, child.stderr]) {
    pipe?.on("data", () => chunks++);
  }
  if (!hasEnded(child)) {
    await new Promise((resolve) => child.once("exit", resolve));
  }
  const deadline = Date.now() + PIPE_LIMIT_MS;
  let before = -1;
  while (chunks !== before && Date.now() < deadline) {
    before = chunks;
    if (await closedWithin(started, quietMs)) {
      return;
    }
  }
  cutPipes(child);
}
