// Following a job's log through several answers, and what the tests of round 1b (docs/umbau/phase2-round1b-api.md)
// need to write into a log themselves.
import { appendFileSync, readdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { Command, type CommandResult, SandboxPolicy } from "@forge/core";
import { LocalExecutor, type LocalExecutorOptions } from "../../src/index.js";
import { allGone, nodeArgv } from "./processes.js";

const POLICY = SandboxPolicy.parse({ mode: "full-access" });

/** The options with the limit of one answer, small enough for a short test. */
export type LogOptions = LocalExecutorOptions & { logAnswerBytes?: number };

/** A job that writes nothing itself and ends with exit 0 once `end()` is called; the test writes its log. */
export interface QuietJob {
  readonly executor: LocalExecutor;
  readonly id: string;
  readonly log: string;
  /** Appends to the job's log, as the job would. */
  write(data: string | Uint8Array): void;
  /** Lets the job end and waits until the executor knows it. */
  end(): Promise<void>;
}

/** Starts a quiet job in `root`, in an executor of its own. */
export async function quietJob(root: string, options: LogOptions = {}): Promise<QuietJob> {
  // Windows ends a console program only by force, after the whole grace: with the default each close takes 5 s.
  const executor = new LocalExecutor(root, { stopGraceMs: 300, ...options });
  const code = "setInterval(() => { if (require('node:fs').existsSync('go')) process.exit(0); }, 20)";
  const started = await executor.run(Command.parse({ argv: nodeArgv(code), cwd: root }), POLICY, true);
  const id = started.job_id ?? "";
  const folder = join(root, ".forge", "jobs");
  const name = readdirSync(folder).find((entry) => entry.startsWith(`${id}-`)) ?? "no log";
  const log = join(folder, name);
  return {
    executor,
    id,
    log,
    write: (data) => appendFileSync(log, data),
    end: async () => {
      writeFileSync(join(root, "go"), "");
      // Watched from outside, as an answer from a big log takes its time.
      if (!(await allGone([started.pid ?? 0]))) {
        throw new Error("the job did not end");
      }
      await sleep(200); // Node reaped it, so its exit event is under way
    },
  };
}

/** The lines an answer gives, by the rule callers follow with (docs/umbau/phase2-round1b-api.md). */
export function linesOf(answer: CommandResult, since: number): string[] {
  return answer.total_lines === since ? [] : answer.stdout.split("\n");
}

/** Asks from line `since` on until nothing is new: every line in order, and the answers. */
export async function followLog(
  job: QuietJob,
  since = 0,
): Promise<{ lines: string[]; next: number; answers: CommandResult[] }> {
  const lines: string[] = [];
  const answers: CommandResult[] = [];
  let next = since;
  for (let i = 0; i < 2000; i++) {
    const answer = await job.executor.jobOutput(job.id, next);
    const given = linesOf(answer, next);
    if (given.length === 0) {
      return { lines, next, answers };
    }
    answers.push(answer);
    lines.push(...given);
    next += given.length;
  }
  throw new Error("the log never came to its end");
}
