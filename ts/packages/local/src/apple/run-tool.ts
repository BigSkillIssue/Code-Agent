// Running the programs of an Apple build (Python: XcodeBuilder.run and start, and stopped, in xcode_builder.py).
// Always an argument list, never a shell; without Forge's secrets in the environment; and at the time limit or an
// abort the program stops with everything it started.
import { setTimeout as sleep } from "node:timers/promises";
import { AppleBuildError, ownCopy, pyHead, pyLastLines, pyRound, pyStrip, XCODE_HINT } from "@forge/core";
import { type Ending, exitCodeOf, launch, type Started } from "../executor/launch.js";
import { stopTree } from "../runtime/process-tree.js";
import type { Env } from "../runtime/which.js";
import { readLog, withLog } from "./data-files.js";

// The names config.py takes for secrets. A build runs the project's scripts, and xcodebuild prints its environment
// when one of them fails.
const SECRET_NAME = /key|token|secret|password|authorization|cookie/i;
const LONGEST_TIMER_MS = 2 ** 31 - 1; // setTimeout takes a longer wait for none at all

/** How `XcodeBuilder.run` runs a program. */
export interface RunOptions {
  /** Keep stderr apart. */
  split?: boolean;
  /** Run also when the builder's signal is aborted: shutting down simulators must still work then. */
  ignoreAbort?: boolean;
}

/** What a program ended with. */
export interface RunResult {
  /** The exit code, negative for a signal. */
  readonly code: number;
  /** stdout and stderr in the order they were written; with `split` stdout alone. */
  readonly output: string;
  /** Only with `split`. */
  readonly stderr?: string;
}

/** Where and how a tool runs. */
export interface ToolSetup {
  readonly cwd: string;
  readonly env: Env;
  /** The builder's data folder, for the logs. */
  readonly data: string;
  readonly timeoutS: number;
  readonly signal: AbortSignal | undefined;
  readonly split: boolean;
}

/** Forge's own environment without variables that look like secrets, then `extra` as it is. */
export function toolEnv(extra: Readonly<Record<string, string>>): Env {
  const plain = Object.entries(process.env).filter(([name]) => !SECRET_NAME.test(name));
  return { ...Object.fromEntries(plain), ...extra };
}

/** Seconds as a delay setTimeout can keep. */
function milliseconds(seconds: number): number {
  return Math.min(seconds * 1000, LONGEST_TIMER_MS);
}

/** Waits; an abort ends the wait at once with the signal's reason. */
export async function pause(seconds: number, signal: AbortSignal | undefined): Promise<void> {
  try {
    await sleep(milliseconds(seconds), undefined, signal ? { signal } : {});
  } catch (error) {
    signal?.throwIfAborted(); // the reason itself, not the AbortError Node wraps it in
    throw error;
  }
}

/** How the program ended, or null when it still runs after `seconds`; an abort rejects with its reason. */
export async function endWithin(
  started: Started,
  seconds: number,
  signal: AbortSignal | undefined,
): Promise<Ending | null> {
  const ended = new AbortController();
  const wait = pause(seconds, signal ? AbortSignal.any([signal, ended.signal]) : ended.signal);
  try {
    return await Promise.race([started.closed, wait.then(() => null)]);
  } finally {
    ended.abort();
  }
}

/** Runs a program to its end; an AppleBuildError when it is missing or takes too long. */
export async function runTool(argv: readonly string[], setup: ToolSetup): Promise<RunResult> {
  setup.signal?.throwIfAborted();
  return withLog(setup.data, (out) =>
    setup.split
      ? withLog(setup.data, (err) => follow(argv, setup, out, err))
      : follow(argv, setup, out, null),
  );
}

/** Starts the program with its output going to the logs, waits for its end and reads them. */
async function follow(
  argv: readonly string[],
  setup: ToolSetup,
  out: number,
  err: number | null,
): Promise<RunResult> {
  const [program = ""] = argv;
  setup.signal?.throwIfAborted(); // the logs took a moment to open
  // Node cannot merge two pipes in the order they were written; one open file for both streams keeps it.
  const { cwd, env } = setup;
  const started = await launch(argv, { cwd, env, stdio: ["ignore", out, err ?? out] });
  if ("error" in started) {
    throw notStarted(program, started.error);
  }
  let ending: Ending | null = null;
  try {
    ending = await endWithin(started, setup.timeoutS, setup.signal);
  } finally {
    // After a normal end, too: a child left behind would go on writing to a log that is read and deleted.
    await stopTree(started.child);
  }
  if (ending === null) {
    throw new AppleBuildError(`${program} took longer than ${pyRound(setup.timeoutS)} s`);
  }
  const result = { code: exitCodeOf(ending), output: await readLog(out, program) };
  return err === null ? result : { ...result, stderr: await readLog(err, program) };
}

/** The result of a program that has to work; an AppleBuildError with its last line when it failed. */
export function expectSuccess(argv: readonly string[], result: RunResult): RunResult {
  if (result.code !== 0) {
    const last = lastLine(result.stderr ?? "") || lastLine(result.output) || `exit code ${result.code}`;
    throw new AppleBuildError(`${argv.slice(0, 3).join(" ")} failed: ${last}`);
  }
  return result;
}

/** The last line of an output, at most 300 characters of it, as a text of its own; "" for one without text. */
export function lastLine(output: string): string {
  const [last = ""] = pyLastLines(pyStrip(output), 1);
  return ownCopy(pyHead(last, 300));
}

/** Why a program did not start, with how to install it when it is missing. */
function notStarted(program: string, code: string): AppleBuildError {
  if (code !== "ENOENT") {
    return new AppleBuildError(`${program} could not be started: ${code}`);
  }
  return new AppleBuildError(
    `${program} not found`,
    program === "xcodegen" ? "brew install xcodegen" : XCODE_HINT,
  );
}
