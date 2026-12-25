// LocalExecutor: runs commands on this machine, now or as background jobs with log files (Python:
// local/local_executor.py). Differences by the orchestrator's decisions (docs/umbau/u40a-port-note.md):
// scripts run in one-shot shells, not pooled persistent ones (1); there is no OS sandbox, the policy is
// accepted and `sandbox_denied` is always false, as Forge Web isolates commands itself (2); each output
// stream keeps its first 8 MiB (3); a timeout, jobStop and close stop the whole process tree, and a
// timed-out command never becomes a job (1, 4); a program that cannot start is exit 127, not an exception (14).
// Review round 1: job logs are named `<id>-<nonce>.log`, and long scripts run from a file in the scratch folder.
// Round 1b (docs/umbau/phase2-round1b-api.md): a log is answered in parts (job-log.ts), and nothing starts once
// `close` has begun.
import type { StdioOptions } from "node:child_process";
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
import { openBelow, unlinkBelow } from "../runtime/nofollow.js";
import { OUTPUT_LIMIT_BYTES, StreamText } from "../runtime/output.js";
import type { SignalGroup } from "../runtime/process-group.js";
import { STOP_GRACE_MS, stopTreeOf } from "../runtime/process-tree.js";
import { Scratch } from "../runtime/scratch.js";
import { shellEnv } from "../runtime/shell.js";
import { JobLog, LOG_ANSWER_BYTES, type LogAnswer } from "./job-log.js";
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
  /** Bytes of a job's log that one answer holds at most; default LOG_ANSWER_BYTES. */
  logAnswerBytes?: number;
}

/** A background process and the log file its output goes to. */
interface Job {
  readonly id: string;
  readonly started: Started;
  readonly log: JobLog;
  readonly startedAt: number;
  exitCode: number | null;
  endedAt: number | null;
}

/** A plain result with only an exit code and stderr. */
function failed(exitCode: number, stderr: string): CommandResult {
  return CommandResult.parse({ exit_code: exitCode, stdout: "", stderr });
}

/** The result of a program that cannot be started. */
function cannotStart(prepared: Prepared, error: string): CommandResult {
  return failed(127, `cannot start ${prepared.argv[0] ?? ""}: ${error}`);
}

/** The answer to a command that comes once `close` has begun. */
function refused(): CommandResult {
  return failed(126, "the executor is closed");
}

/** A foreground command that was started, and what it printed so far. */
interface Foreground {
  readonly started: Started;
  readonly stdout: StreamText;
  readonly stderr: StreamText;
  readonly temp: string | null;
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
  private readonly logAnswerBytes: number;
  // In the log names, so a new executor never reads an earlier session's `j1` log.
  private readonly nonce = randomBytes(4).toString("hex");
  private readonly jobs = new Map<string, Job>();
  private readonly running = new Set<Started>();
  // Starts under way: what they start is in none of the lists above yet.
  private readonly starts = new Set<Promise<unknown>>();
  private closing: Promise<void> | null = null;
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
    this.logAnswerBytes = options.logAnswerBytes ?? LOG_ANSWER_BYTES;
  }

  /** Runs a command now, or starts it as a background job; `onOutput` gets stdout while it runs. */
  async run(
    cmd: Command,
    policy: SandboxPolicy,
    background = false,
    onOutput?: ((text: string) => void) | undefined,
  ): Promise<CommandResult> {
    this.lastPolicy = policy;
    if (this.closing !== null) {
      return refused();
    }
    if (background) {
      return this.untilStarted(this.startJob(cmd));
    }
    const command = await this.untilStarted(this.startNow(cmd, onOutput));
    return "started" in command ? this.finish(command, cmd.timeout_s) : command;
  }

  /** Log lines of a job from `sinceLine` (0-based); exit_code is null while it runs. */
  async jobOutput(jobId: string, sinceLine = 0): Promise<CommandResult> {
    // The state from before the read: a job that ends meanwhile must not look done with half its log.
    const job = { ...this.job(jobId) };
    const answer = await job.log.from(sinceLine, job.exitCode !== null);
    return this.jobResult(job, answer, answer.note);
  }

  /** Stops a job and its children; stderr says how (`SIGTERM`, `SIGKILL`, `taskkill`, ...). */
  async jobStop(jobId: string): Promise<CommandResult> {
    const { started } = this.job(jobId);
    // Also for a job that has ended: what is left of its process group is stopped, too.
    const how = await stopTreeOf(started.child, started.group, this.graceMs);
    await closedWithin(started, this.graceMs);
    const job = { ...this.job(jobId) };
    const answer = await job.log.last(LAST_LINES, job.exitCode !== null);
    return this.jobResult(job, answer, answer.note === "" ? how : `${how}\n${answer.note}`);
  }

  /**
   * Stops every job and running command with its children, also what is left of ended jobs' groups. From now on
   * `run` refuses every command; starts under way are waited for and stopped, too.
   */
  close(): Promise<void> {
    this.closing ??= this.stopAll();
    return this.closing;
  }

  /** Waits for the starts under way, then stops everything and removes the scratch folder. */
  private async stopAll(): Promise<void> {
    await Promise.allSettled(this.starts); // no new one begins: `closing` is set in this same moment
    const jobs = [...this.jobs.values()].map(({ started }) =>
      stopTreeOf(started.child, started.group, this.graceMs),
    );
    await Promise.allSettled([...jobs, ...[...this.running].map((started) => this.stopNow(started))]);
    await this.scratch.remove();
  }

  /** Gives what `start` gives; until then `close` waits for it. */
  private async untilStarted<T>(start: Promise<T>): Promise<T> {
    this.starts.add(start);
    try {
      return await start;
    } finally {
      this.starts.delete(start);
    }
  }

  /** Gives back a job id that was not used, if no later one was taken meanwhile (ids stay j1, j2, ...). */
  private release(jobId: string | null): void {
    if (jobId !== null && jobId === `j${this.nextJob - 1}`) {
      this.nextJob--;
    }
  }

  /** Starts a foreground command and begins to collect its output; a result when it does not start. */
  private async startNow(
    cmd: Command,
    onOutput: ((text: string) => void) | undefined,
  ): Promise<Foreground | CommandResult> {
    const prepared = await prepare(cmd, this.scratch);
    if (prepared === null) {
      return failed(127, `${cmd.shell} is not installed`);
    }
    if (this.closing !== null) {
      return this.notStarted(null, prepared, refused());
    }
    const started = await this.startProgram(prepared, cmd, ["ignore", "pipe", "pipe"]);
    if ("error" in started) {
      return this.notStarted(null, prepared, cannotStart(prepared, started.error));
    }
    this.running.add(started);
    const stdout = new StreamText(this.limit, onOutput);
    const stderr = new StreamText(this.limit);
    started.child.stdout?.on("data", (chunk: Buffer) => stdout.push(chunk));
    started.child.stderr?.on("data", (chunk: Buffer) => stderr.push(chunk));
    return { started, stdout, stderr, temp: prepared.temp };
  }

  /** Waits for a foreground command's end or its timeout; its result. */
  private async finish(command: Foreground, timeoutS: number): Promise<CommandResult> {
    const { started, stdout, stderr } = command;
    let timedOut = false;
    const timer = setTimeout(
      () => {
        timedOut = true;
        // A failed stop must not become an unhandled rejection; the command's own end still comes.
        this.stopNow(started).catch(() => undefined);
      },
      Math.min(timeoutS * 1000, MAX_TIMER_MS),
    );
    this.endAfterExit(started, timer);
    const ending = await started.closed;
    clearTimeout(timer);
    this.running.delete(started);
    await removeTemp(command.temp);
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

  /** Stops a foreground command's tree; a child that still holds its pipes after that is cut off. */
  private async stopNow(started: Started): Promise<void> {
    // Also when the command itself has ended: children of its group may keep the pipes open.
    await stopTreeOf(started.child, started.group, this.graceMs);
    if (!(await closedWithin(started, 1000))) {
      cutPipes(started.child);
    }
  }

  /** Starts a background job whose stdout and stderr go to its log file. */
  private async startJob(cmd: Command): Promise<CommandResult> {
    // Taken before the first await, so that concurrent starts never share an id.
    const jobId = `j${this.nextJob++}`;
    const prepared = await prepare(cmd, this.scratch).catch((error: unknown) => {
      this.release(jobId);
      throw error;
    });
    if (prepared === null) {
      this.release(jobId);
      return failed(127, `${cmd.shell} is not installed`);
    }
    if (this.closing !== null) {
      return this.notStarted(jobId, prepared, refused());
    }
    const logPath = join(this.root, ".forge", "jobs", `${jobId}-${this.nonce}.log`);
    const fd = await openBelow(this.root, logPath, LOG_FLAGS).catch((error: unknown) => error as Error);
    if (typeof fd !== "number") {
      // e.g. a link planted in .forge/jobs; the id stays used, so a planted name blocks only one job.
      return this.notStarted(null, prepared, failed(126, `cannot open the job log: ${fd.message}`));
    }
    const started = await this.launchJob(prepared, cmd, fd);
    if ("exit_code" in started) {
      // The next job may get this id only without its log: that is opened as a new file.
      const removed = await unlinkBelow(this.root, logPath).then(
        () => true,
        () => false,
      );
      return this.notStarted(removed ? jobId : null, prepared, started);
    }
    return this.addJob(jobId, started, logPath, prepared.temp);
  }

  /** Starts a job's program with its open log, which is closed here; a result when it does not start. */
  private async launchJob(prepared: Prepared, cmd: Command, fd: number): Promise<Started | CommandResult> {
    try {
      if (this.closing !== null) {
        return refused();
      }
      const started = await this.startProgram(prepared, cmd, ["ignore", fd, fd]);
      return "error" in started ? cannotStart(prepared, started.error) : started;
    } finally {
      await closeFd(fd); // the child has its own copy
    }
  }

  /** Starts the prepared argv in the command's folder and environment. */
  private startProgram(
    prepared: Prepared,
    cmd: Command,
    stdio: StdioOptions,
  ): Promise<Started | { error: string }> {
    const env = shellEnv(cmd.env, this.hidden);
    return launch(prepared.argv, { cwd: cmd.cwd, env, stdio, signalGroup: this.signalGroup });
  }

  /** Notes a job that was started; its first result. */
  private addJob(jobId: string, started: Started, logPath: string, temp: string | null): CommandResult {
    const log = new JobLog(this.root, logPath, this.logAnswerBytes);
    const job: Job = { id: jobId, started, log, startedAt: Date.now(), exitCode: null, endedAt: null };
    this.jobs.set(jobId, job);
    void started.closed.then((ending) => {
      job.exitCode = exitCodeOf(ending);
      job.endedAt = Date.now();
      return removeTemp(temp);
    });
    const { pid } = started.child;
    return CommandResult.parse({ exit_code: null, stdout: "", stderr: "", job_id: jobId, pid });
  }

  /** A command that did not start: its script file is removed and its job id (unless null) given back. */
  private async notStarted(
    jobId: string | null,
    prepared: Prepared,
    result: CommandResult,
  ): Promise<CommandResult> {
    this.release(jobId);
    await removeTemp(prepared.temp);
    return result;
  }

  /** The job with this id; JobNotFoundError with the known ids otherwise. */
  private job(jobId: string): Job {
    const job = this.jobs.get(jobId);
    if (job === undefined) {
      throw new JobNotFoundError(jobId, [...this.jobs.keys()].sort());
    }
    return job;
  }

  /** A job's state with what its log answered. */
  private jobResult(job: Job, answer: LogAnswer, stderr: string): CommandResult {
    return CommandResult.parse({
      exit_code: job.exitCode,
      stdout: answer.text,
      stderr,
      job_id: job.id,
      pid: job.started.child.pid ?? null,
      elapsed_s: ((job.endedAt ?? Date.now()) - job.startedAt) / 1000,
      total_lines: answer.total,
    });
  }
}
