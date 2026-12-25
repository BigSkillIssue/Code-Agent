// The log files of background jobs and their ids (API.md, "Review round 2"): a log is always a new file, a
// job that does not start leaves none, and both streams arrive whole and in order. No Python counterpart:
// Python appends to whatever file is there.
import { existsSync, lstatSync, readdirSync, readFileSync, symlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { Command, type CommandResult, JobNotFoundError, SandboxPolicy } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { LocalExecutor } from "../src/index.js";
import { finishedJob } from "./support/jobs.js";
import { makeRoot, nodeArgv, removeRoot, testShell } from "./support/processes.js";

const POLICY = SandboxPolicy.parse({ mode: "full-access" });
const WINDOWS = process.platform === "win32";

let root = "";
let executor: LocalExecutor;

beforeEach(() => {
  root = makeRoot("forge-joblogs-");
  executor = new LocalExecutor(root);
});

afterEach(async () => {
  await executor.close();
  removeRoot(root);
});

/** Starts a background job. */
function startJob(argv: string[]): Promise<CommandResult> {
  return executor.run(Command.parse({ argv, cwd: root }), POLICY, true);
}

/** Runs a job that prints `text`; it must get `jobId` and work. */
async function expectWorkingJob(jobId: string, text: string): Promise<void> {
  const started = await startJob(nodeArgv(`console.log(${JSON.stringify(text)})`));
  expect(started.job_id).toBe(jobId);
  const done = await finishedJob(executor, jobId);
  expect(done.exit_code).toBe(0);
  expect(done.stdout).toBe(text);
}

/** Names in the folder of the job logs, sorted. */
function logs(): string[] {
  return readdirSync(join(root, ".forge", "jobs")).sort();
}

describe("a job whose program is missing", () => {
  it("is exit 127, leaves no log and gives its id back", async () => {
    const result = await startJob(["forge-no-such-program-u40a"]);
    expect(result.exit_code).toBe(127);
    expect(result.job_id).toBeNull();
    expect(logs()).toEqual([]);
    await expectWorkingJob("j1", "first");
    expect(logs()).toHaveLength(1);
  });

  it("gives back the id also after jobs that ran", async () => {
    await expectWorkingJob("j1", "first");
    expect((await startJob(["forge-no-such-program-u40a"])).exit_code).toBe(127);
    expect((await startJob(["forge-no-such-program-u40a"])).exit_code).toBe(127);
    expect(logs()).toHaveLength(1);
    await expectWorkingJob("j2", "second");
    expect((await executor.jobOutput("j1")).stdout).toBe("first");
  });
});

describe("something planted under the next log's name", () => {
  let planted = "";

  beforeEach(async () => {
    // Any job may read the nonce from the name of its own log, and so knows the names to come.
    await expectWorkingJob("j1", "first");
    const [log = ""] = logs();
    expect(log).toMatch(/^j1-.+\.log$/);
    planted = join(root, ".forge", "jobs", log.replace(/^j1-/, "j2-"));
  });

  /** The next job must fail with 126 and use up the id j2; the one after it is j3 and works. */
  async function expectOneBlockedJob(): Promise<void> {
    const result = await startJob(nodeArgv("console.log('into the planted log')"));
    expect(result.exit_code).toBe(126);
    expect(result.stderr).toMatch(/^cannot open the job log/);
    expect(result.job_id).toBeNull();
    const unknown = await executor.jobOutput("j2").catch((error: unknown) => error);
    expect(unknown).toBeInstanceOf(JobNotFoundError);
    await expectWorkingJob("j3", "third");
  }

  it("a file blocks one job and stays as it is", async () => {
    writeFileSync(planted, "planted\n");
    await expectOneBlockedJob();
    expect(lstatSync(planted).isFile()).toBe(true);
    expect(readFileSync(planted, "utf8")).toBe("planted\n");
  });

  it.skipIf(WINDOWS)("a link blocks one job, its target stays (skipped on Windows: POSIX only)", async () => {
    const target = join(root, "target.txt");
    writeFileSync(target, "keep\n");
    symlinkSync(target, planted);
    await expectOneBlockedJob();
    expect(lstatSync(planted).isSymbolicLink()).toBe(true);
    expect(readFileSync(target, "utf8")).toBe("keep\n");
  });

  it.skipIf(WINDOWS)("a dangling link creates no target (skipped on Windows: POSIX only)", async () => {
    const target = join(root, "never-made.txt");
    symlinkSync(target, planted);
    await expectOneBlockedJob();
    expect(lstatSync(planted).isSymbolicLink()).toBe(true);
    expect(existsSync(target)).toBe(false);
  });
});

it.skipIf(testShell() !== "bash")(
  "a bash job's stdout and stderr share the log line by line (skipped: needs bash)",
  { timeout: 15_000 },
  async () => {
    const script = 'for ((i = 0; i < 300; i++)); do echo "out $i"; echo "err $i" >&2; done; exit 5';
    const started = await executor.run(Command.parse({ script, shell: "bash", cwd: root }), POLICY, true);
    const done = await finishedJob(executor, started.job_id ?? "");
    expect(done.exit_code).toBe(5);
    expect(done.stdout.split("\n")).toEqual(
      Array.from({ length: 300 }, (_, i) => [`out ${i}`, `err ${i}`]).flat(),
    );
    expect(done.total_lines).toBe(600);
  },
);
