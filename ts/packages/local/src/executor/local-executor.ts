// LocalExecutor: runs commands on this machine, now or as background jobs with log files (Python:
// local/local_executor.py). Differences by the orchestrator's decisions (docs/umbau/u40a-port-note.md):
// scripts run in one-shot shells, not pooled persistent ones (1); there is no OS sandbox, the policy is
// accepted and `sandbox_denied` is always false, as Forge Web isolates commands itself (2); each output
// stream keeps its first 8 MiB (3); a timeout, jobStop and close stop the whole process tree, and a
// timed-out command never becomes a job (1, 4); a program that cannot start is exit 127, not an exception (14).
// Review round 1: job logs are named `<id>-<nonce>.log`, and long scripts run from a file in the scratch folder.
import { randomBytes } from "node:crypto";
import { constants } from "node:fs";
import { join } from "node:path";
import {
  type Command,
  CommandResult,
  type Executor,
  JobNotFoundError,
  type SandboxPolicy,
} from "@forge/core";
import { closeFd } from "../runtime/fd.js";
import { openBelow, readBelow, unlinkBelow } from "../runtime/nofollow.js";
import { cleanOutput, OUTPUT_LIMIT_BYTES, StreamText, splitLines } from "../runtime/output.js";
import type { SignalGroup } from "../runtime/process-group.js";
import { STOP_GRACE_MS, type StopOptions, stopTree } from "../runtime/process-tree.js";
import { Scratch } from "../runtime/scratch.js";
import { shellEnv } from "../runtime/shell.js";
import type { Env } from "../runtime/which.js";
import {
  closedWithin,
  cutPipes,
  cutPipesAfterExit,
  exitCodeOf,
  launch,
  PIPE_QUIET_MS,
  type Started,
} from "./launch.js";
import { type Prepared, prepare, removeTemp } from "./prepare.js";

const WINDOWS = process.platform === "win32";

// Always a new file, never one planted under the log's name. O_APPEND lets a job's own `> /dev/stdout` do no
// harm on POSIX. On Windows libuv opens O_APPEND without FILE_WRITE_DATA; Git Bash (Cygwin) takes such a
// handle for read-only and fails every write with EBADF. stdout and stderr are copies of one handle, which
// share its file pointer, so they do not overwrite each other without it.
const LOG_FLAGS =
  constants.O_WRONLY | constants.O_CREAT | constants.O_EXCL | (WINDOWS ? 0 : constants.O_APPEND);

// setTimeout fires at once for delays over 2^31 - 1 ms (about 24.8 days), so longer timeouts are capped.
const MAX_TIMER_MS = 2 ** 31 - 1;

/** Lines of a job's log that jobStop shows. */
export const LAST_LINES = 20;

/** Settings of a LocalExecutor. */
export interface LocalExecutorOptions {
  /** Variables of Forge's own environment no command sees (its model keys). */
  hiddenEnv?: Iterable<string>;
  /** Bytes kept per stream (stdout, stderr); default OUTPUT_LIMIT_BYTES. */
  outputLimit?: number;
  /** SIGTERM/taskkill -> SIGKILL/taskkill /F; default STOP_GRACE_MS. */
  stopGraceMs?: number;
  /** How process groups are signalled (POSIX); default `process.kill(-pid, signal)`. */
  signalGroup?: SignalGroup;
  /** Where the executor's scratch folder (long scripts) is made; default the OS temp folder. */
  scratchRoot?: string;
  /**
   * Once a command has ended: how long its pipes may stay open but quiet (a child left behind holds them)
   * before its result is returned. null waits for their end, as Python; default PIPE_QUIET_MS on Windows,
   * null elsewhere.
   */
  pipeQuietMs?: number | null;
}

/** A background process and the log file its output goes to. */
interface Job {
  readonly id: string;
  readonly started: Started;
  readonly logPath: string;
  readonly startedAt: number;
  exitCode: number | null;
  endedAt: number | null;
}

/** A plain result with only an exit code and stderr. */
function failed(exitCode: number, stderr: string): CommandResult {
  return CommandResult.parse({ exit_code: exitCode, stdout: "", stderr });
}

/** Runs commands locally: argv lists and one-shot shell scripts, now or as jobs with log files. */
export class LocalExecutor implements Executor {
  /** The policy of the last command (the policy is not enforced here, see the module comment). */
  lastPolicy: SandboxPolicy | null = null;
  private readonly hidden: ReadonlySet<string>;
  private readonly limit: number;
  private readonly graceMs: number;
  private readonly signalGroup: SignalGroup | undefined;
  private readonly scratch: Scratch;
  private readonly pipeQuietMs: number | null;
  // In the log names, so a new executor never reads an earlier session's `j1` log.
  private readonly nonce = randomBytes(4).toString("hex");
  private readonly jobs = new Map<string, Job>();
  private readonly running = new Set<Started>();
  private nextJob = 1;

  /** An executor for the project at `root` (job logs go to `<root>/.forge/jobs`). */
  constructor(
    readonly root: string,
    options: LocalExecutorOptions = {},
  ) {
    this.hidden = new Set(options.hiddenEnv ?? []);
    this.limit = options.outputLimit ?? OUTPUT_LIMIT_BYTES;
    this.graceMs = options.stopGraceMs ?? STOP_GRACE_MS;
    this.signalGroup = options.signalGroup;
    this.scratch = new Scratch(options.scratchRoot);
    const { pipeQuietMs = WINDOWS ? PIPE_QUIET_MS : null } = options;
    this.pipeQuietMs = pipeQuietMs;
  }

  /** Runs a command now, or starts it as a background job; `onOutput` gets stdout while it runs. */
  async run(
    cmd: Command,
    policy: SandboxPolicy,
    background = false,
    onOutput?: ((text: string) => void) | undefined,
  ): Promise<CommandResult> {
    this.lastPolicy = policy;
    // Taken before the first await, so that concurrent starts never share an id.
    const jobId = background ? `j${this.nextJob++}` : null;
    const prepared = await prepare(cmd, this.scratch).catch((error: unknown) => {
      this.release(jobId);
      throw error;
    });
    if (prepared === null) {
      this.release(jobId);
      return failed(127, `${cmd.shell} is not installed`);
    }
    const env = shellEnv(cmd.env, this.hidden);
    if (jobId !== null) {
      return this.startJob(jobId, prepared, cmd, env);
    }
    try {
      return await this.runNow(prepared.argv, cmd, env, onOutput);
    } finally {
      await removeTemp(prepared.temp);
    }
  }

  /** Log lines of a job from `sinceLine` (0-based); exit_code is null while it runs. */
  async jobOutput(jobId: string, sinceLine = 0): Promise<CommandResult> {
    // The state from before the read: a job that ends meanwhile must not look done with half its log.
    const job = { ...this.job(jobId) };
    const lines = await this.logLines(job);
    return this.jobResult(job, lines.slice(sinceLine).join("\n"), lines.length);
  }

  /** Stops a job and its children; stderr says how (`SIGTERM`, `SIGKILL`, `taskkill`, ...). */
  async jobStop(jobId: string): Promise<CommandResult> {
    const job = this.job(jobId);
    // Also for a job that has ended: what is left of its process group is stopped, too.
    const how = await stopTree(job.started.child, this.stopOptions());
    await closedWithin(job.started, this.graceMs);
    const lines = await this.logLines(job);
    const result = this.jobResult(job, lines.slice(-LAST_LINES).join("\n"), lines.length);
    return { ...result, stderr: how };
  }

  /** Stops every job and running command with its children, also what is left of ended jobs' groups. */
  async close(): Promise<void> {
    const all = [...[...this.jobs.values()].map((job) => job.started), ...this.running];
    await Promise.allSettled(all.map((started) => stopTree(started.child, this.stopOptions())));
    await this.scratch.remove();
  }

  /** How this executor stops a tree. */
  private stopOptions(): StopOptions {
    return this.signalGroup === undefined
      ? { graceMs: this.graceMs }
      : { graceMs: this.graceMs, signalGroup: this.signalGroup };
  }

  /** Gives back a job id that was not used, if no later one was taken meanwhile (ids stay j1, j2, ...). */
  private release(jobId: string | null): void {
    if (jobId !== null && jobId === `j${this.nextJob - 1}`) {
      this.nextJob--;
    }
  }

  /** Runs a command to its end or its timeout, collecting stdout and stderr. */
  private async runNow(
    argv: string[],
    cmd: Command,
    env: Env,
    onOutput?: ((text: string) => void) | undefined,
  ): Promise<CommandResult> {
    const started = await launch(argv, { cwd: cmd.cwd, env, stdio: ["ignore", "pipe", "pipe"] });
    if ("error" in started) {
      return failed(127, `cannot start ${argv[0] ?? ""}: ${started.error}`);
    }
    this.running.add(started);
    const stdout = new StreamText(this.limit, onOutput);
    const stderr = new StreamText(this.limit);
    started.child.stdout?.on("data", (chunk: Buffer) => stdout.push(chunk));
    started.child.stderr?.on("data", (chunk: Buffer) => stderr.push(chunk));
    let timedOut = false;
    const timer = setTimeout(
      () => {
        timedOut = true;
        // A failed stop must not become an unhandled rejection; the command's own end still comes.
        this.stopAfterTimeout(started).catch(() => undefined);
      },
      Math.min(cmd.timeout_s * 1000, MAX_TIMER_MS),
    );
    this.endAfterExit(started, timer);
    const ending = await started.closed;
    clearTimeout(timer);
    this.running.delete(started);
    if (timedOut) {
      return CommandResult.parse({ exit_code: null, stdout: stdout.text(), stderr: "", timed_out: true });
    }
    return CommandResult.parse({
      exit_code: exitCodeOf(ending),
      stdout: stdout.text(),
      stderr: stderr.text(),
    });
  }

  /**
   * Windows: lets a command end with its own exit, not with the last child that inherited its pipes. Every
   * child inherits them there, also a server that writes to its own log (pg_ctl start), so waiting for their
   * end would take until the timeout. On POSIX such a server closes them, and Python's wait stays.
   */
  private endAfterExit(started: Started, timeout: NodeJS.Timeout): void {
    if (this.pipeQuietMs !== null) {
      started.child.once("exit", () => clearTimeout(timeout)); // it ended in time, whatever its children do
      void cutPipesAfterExit(started, this.pipeQuietMs);
    }
  }

  /** Stops a timed-out command's tree; a child that still holds its pipes after that is cut off. */
  private async stopAfterTimeout(started: Started): Promise<void> {
    const { child } = started;
    // Also when the command itself has ended: children of its group may keep the pipes open.
    await stopTree(child, this.stopOptions());
    if (!(await closedWithin(started, 1000))) {
      cutPipes(child);
    }
  }

  /** Starts a background job whose stdout and stderr go to its log file. */
  private async startJob(jobId: string, prepared: Prepared, cmd: Command, env: Env): Promise<CommandResult> {
    const logPath = join(this.root, ".forge", "jobs", `${jobId}-${this.nonce}.log`);
    const fd = await openBelow(this.root, logPath, LOG_FLAGS).catch((error: unknown) => error as Error);
    if (typeof fd !== "number") {
      // e.g. a link planted in .forge/jobs; the id stays used, so a planted name blocks only one job.
      return this.notStarted(null, prepared, 126, `cannot open the job log: ${fd.message}`);
    }
    let started: Started | { error: string };
    try {
      started = await launch(prepared.argv, { cwd: cmd.cwd, env, stdio: ["ignore", fd, fd] });
    } finally {
      await closeFd(fd); // the child has its own copy
    }
    if ("error" in started) {
      const stderr = `cannot start ${prepared.argv[0] ?? ""}: ${started.error}`;
      // The next job may get this id only without its log: that is opened as a new file.
      const removed = await unlinkBelow(this.root, logPath).then(
        () => true,
        () => false,
      );
      return this.notStarted(removed ? jobId : null, prepared, 127, stderr);
    }
    const job: Job = { id: jobId, started, logPath, startedAt: Date.now(), exitCode: null, endedAt: null };
    this.jobs.set(jobId, job);
    void started.closed.then((ending) => {
      job.exitCode = exitCodeOf(ending);
      job.endedAt = Date.now();
      return removeTemp(prepared.temp);
    });
    const pid = started.child.pid;
    return CommandResult.parse({ exit_code: null, stdout: "", stderr: "", job_id: jobId, pid });
  }

  /** A job that could not start: its script file is removed and its id (unless null) given back. */
  private async notStarted(jobId: string | null, prepared: Prepared, code: number, stderr: string) {
    this.release(jobId);
    await removeTemp(prepared.temp);
    return failed(code, stderr);
  }

  /** The job with this id; JobNotFoundError with the known ids otherwise. */
  private job(jobId: string): Job {
    const job = this.jobs.get(jobId);
    if (job === undefined) {
      throw new JobNotFoundError(jobId, [...this.jobs.keys()].sort());
    }
    return job;
  }

  /** The cleaned lines of a job's log; none when it cannot be read. */
  private async logLines(job: Job): Promise<string[]> {
    try {
      return splitLines(cleanOutput(await readBelow(this.root, job.logPath)));
    } catch {
      return [];
    }
  }

  /** A job's state with `text` as its output. */
  private jobResult(job: Job, text: string, total: number): CommandResult {
    return CommandResult.parse({
      exit_code: job.exitCode,
      stdout: text,
      stderr: "",
      job_id: job.id,
      pid: job.started.child.pid ?? null,
      elapsed_s: ((job.endedAt ?? Date.now()) - job.startedAt) / 1000,
      total_lines: total,
    });
  }
}
