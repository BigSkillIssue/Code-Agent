// Port of tests/support.py::ScriptedExecutor: an Executor that runs nothing. `answer(cmd)` decides each
// command's result (undefined: exit 0); background jobs print `jobLines[program]` and run until stopped (or
// until `ended` names them). For the Postgres tests here and the app checks of U40b.
import { basename, extname } from "node:path";
import { type Command, CommandResult, type Executor, type SandboxPolicy } from "@forge/core";

/** Decides the result of one command; undefined means exit 0 without output. */
export type Answer = (cmd: Command) => CommandResult | undefined;

/** An Executor that records commands and answers them from a script. */
export class ScriptedExecutor implements Executor {
  readonly answer: Answer;
  readonly jobLines: Record<string, string[]>;
  readonly commands: Command[] = [];
  readonly jobs = new Map<string, string[]>();
  readonly ended = new Set<string>();
  readonly stopped: string[] = [];

  /** Answers with `answer` (default: exit 0); jobs print `jobLines` of their program. */
  constructor(answer?: Answer, jobLines?: Record<string, string[]>) {
    this.answer = answer ?? (() => undefined);
    this.jobLines = jobLines ?? {};
  }

  /** The command's argv with the program as a bare name (`/usr/bin/npm` -> `npm`). */
  static words(cmd: Command): string[] {
    const argv = cmd.argv ?? [];
    const [program, ...rest] = argv;
    if (program === undefined) {
      return [];
    }
    const name = basename(program);
    // Windows: which gives `uv.EXE` or `npm.CMD` (the case PATHEXT uses).
    const suffix = extname(name);
    const windows = [".exe", ".cmd", ".bat"].includes(suffix.toLowerCase());
    return [windows ? name.slice(0, -suffix.length) : name, ...rest];
  }

  /** Records the command; a background job gets the next `job<n>` id. */
  async run(
    cmd: Command,
    _policy: SandboxPolicy,
    background = false,
    _onOutput?: ((text: string) => void) | undefined,
  ): Promise<CommandResult> {
    this.commands.push(cmd);
    if (background) {
      const jobId = `job${this.jobs.size + 1}`;
      const program = ScriptedExecutor.words(cmd)[0] ?? "";
      this.jobs.set(jobId, [...(this.jobLines[program] ?? [])]);
      return CommandResult.parse({ exit_code: null, stdout: "", stderr: "", job_id: jobId });
    }
    return this.answer(cmd) ?? CommandResult.parse({ exit_code: 0, stdout: "", stderr: "" });
  }

  /** The job's lines from `sinceLine`; exit 1 once `ended` names it, else still running. */
  async jobOutput(jobId: string, sinceLine = 0): Promise<CommandResult> {
    const lines = this.jobs.get(jobId);
    if (lines === undefined) {
      throw new Error(`unknown job ${jobId}`); // Python: KeyError
    }
    const code = this.ended.has(jobId) ? 1 : null;
    return CommandResult.parse({
      exit_code: code,
      stdout: lines.slice(sinceLine).join("\n"),
      stderr: "",
      total_lines: lines.length,
    });
  }

  /** Records the stop; the job "ends" by SIGTERM. */
  async jobStop(jobId: string): Promise<CommandResult> {
    this.stopped.push(jobId);
    return CommandResult.parse({ exit_code: -15, stdout: "", stderr: "SIGTERM" });
  }

  /** The commands that started with these words. */
  ran(...words: string[]): Command[] {
    return this.commands.filter((cmd) => {
      const head = ScriptedExecutor.words(cmd).slice(0, words.length);
      return head.length === words.length && head.every((word, i) => word === words[i]);
    });
  }
}
