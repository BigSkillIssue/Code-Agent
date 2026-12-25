// Runs the gates of one product through the Executor port and records their results (Python:
// app_checks.py::Checker), plus the file questions the gates ask.
import { stat } from "node:fs/promises";
import { resolve } from "node:path";
import {
  Command,
  type CommandResult,
  type Executor,
  GateResult,
  type GateStatus,
  RUN_TIMEOUT_S,
  type SandboxPolicy,
  type Service,
} from "@forge/core";
import type { PostgresDeps } from "../runtime/postgres.js";
import { which } from "../runtime/which.js";

/** What checking and running a product look up on the machine; tests replace it. */
export interface AppDeps {
  /** Passed to startPostgres. */
  postgres?: PostgresDeps;
  /** Finds a program on PATH; default which(). */
  which?: (name: string) => Promise<string | null>;
  /** Milliseconds since the epoch, for checked_at and the gates' seconds; default the system clock. */
  now?: () => number;
  /** For the caller of waitHealthy, to hand on as its `fetch` option. */
  fetch?: typeof fetch;
}

/** How a gate's outcome is described beyond its name, status and summary. */
export interface RecordOptions {
  service?: Service;
  fix?: string;
  output?: string;
  /** When the gate started (from `Checker.clock`); without it the gate took no time. */
  started?: number;
}

/** True when `path` is a file (following links, as Python's is_file). */
export async function isFile(path: string): Promise<boolean> {
  return stat(path).then(
    (info) => info.isFile(),
    () => false,
  );
}

/** True when `path` is a folder (following links, as Python's is_dir). */
export async function isFolder(path: string): Promise<boolean> {
  return stat(path).then(
    (info) => info.isDirectory(),
    () => false,
  );
}

/** The argv with its program's full path where PATH has it (npm is npm.cmd on Windows). */
export async function withProgram(
  argv: readonly string[],
  find: (name: string) => Promise<string | null>,
): Promise<string[]> {
  const [program = "", ...rest] = argv;
  return [(await find(program)) ?? program, ...rest];
}

/** The `which` to use: the injected one or the real one. */
export function finder(deps: AppDeps): (name: string) => Promise<string | null> {
  return deps.which ?? ((name: string) => which(name));
}

/** Runs the gates of one product through the Executor port. */
export class Checker {
  readonly gates: GateResult[] = [];
  readonly root: string;
  readonly executor: Executor;
  readonly policy: SandboxPolicy;
  readonly deps: AppDeps;
  private readonly onGate: ((gate: GateResult) => void) | undefined;

  /** A checker for the product in `root`; `onGate` hears of every gate as it is recorded. */
  constructor(
    root: string,
    executor: Executor,
    policy: SandboxPolicy,
    onGate: ((gate: GateResult) => void) | undefined,
    deps: AppDeps,
  ) {
    // Absolute, so that readBelow and writeBelow recognise the paths joined to it as lying below it.
    this.root = resolve(root);
    this.executor = executor;
    this.policy = policy;
    this.onGate = onGate;
    this.deps = deps;
  }

  /** Milliseconds for timing gates: the injected clock, else a monotonic one (Python: time.monotonic). */
  clock(): number {
    return this.deps.now !== undefined ? this.deps.now() : performance.now();
  }

  /** Seconds since the epoch, for the report's stamp (Python: time.time). */
  wallClock(): number {
    return (this.deps.now !== undefined ? this.deps.now() : Date.now()) / 1000;
  }

  /** Records a gate's outcome and reports it to whoever watches. */
  record(gate: string, status: GateStatus, summary: string, options: RecordOptions = {}): void {
    const seconds = options.started !== undefined ? (this.clock() - options.started) / 1000 : 0;
    const result = GateResult.parse({
      gate,
      service: options.service?.name ?? "",
      status,
      summary,
      fix: options.fix ?? "",
      output: options.output ?? "",
      seconds: Math.round(seconds * 10) / 10,
    });
    this.gates.push(result);
    this.onGate?.(result);
  }

  /** Runs one command in the product; only the variables in `env` are added to the executor's own. */
  async run(
    argv: readonly string[],
    cwd: string,
    timeoutS: number = RUN_TIMEOUT_S,
    env: Record<string, string> = {},
  ): Promise<CommandResult> {
    const cmd = Command.parse({
      argv: await withProgram(argv, finder(this.deps)),
      cwd,
      timeout_s: timeoutS,
      env,
    });
    const result = await this.executor.run(cmd, this.policy);
    // An executor may keep a timed-out command as a job (the LocalExecutor never does): stop it.
    if (result.timed_out && result.job_id) {
      await this.executor.jobStop(result.job_id);
    }
    return result;
  }
}
