// LocalExecutor (src/forge/local/local_executor.py, runtime/proc.py, runtime/shell.py job parts): the
// conformance suite, then what only the local executor does: job ids and logs, stopping process trees,
// signals, the output limit and the environment (stopTree, which and .cmd programs: process-tree.test.ts).
//
// Python tests ported here (tests/test_shell.py, the job and stop parts):
// - test_stop_a_running_job, test_stopping_a_job_stops_its_children, test_unknown_job_lists_known_jobs,
//   test_environment_is_quiet_and_stdin_closed: below, on CommandResult instead of the tools' text.
// - test_background_job_log_and_paging: in the conformance suite.
// - test_timeout_moves_command_to_background and test_sleep_is_killed_instead_of_backgrounded: adapted by
//   decision 1 (no move to the background): a timeout stops the whole tree and leaves no job (below and in
//   the conformance suite).
// Python children are found with `bash -c "sleep 60 & echo $! > child.pid"`; here a small Node program
// writes its own and its child's pid, so the tree tests run on all three OSes.
// Not ported (persistent shells, U21, or the tools of a later card): the bash/PowerShell tool tests
// (sections, exit codes, cd, syntax errors, restarts, PowerShell streams/location/UTF-8, robocopy,
// FORGE_BASH overrides, UTF-16 stderr, NUL bytes, first_program).
import { mkdirSync, readdirSync, symlinkSync } from "node:fs";
import { constants } from "node:os";
import { join } from "node:path";
import { Command, JobNotFoundError, SandboxPolicy } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { LocalExecutor, OUTPUT_LIMIT_BYTES } from "../src/index.js";
import { executorConformance } from "./support/executor-conformance.js";
import { canSymlink } from "./support/links.js";
import {
  allGone,
  hasPowershell,
  makeRoot,
  nodeArgv,
  removeRoot,
  testShell,
  treeCode,
  treePids,
} from "./support/processes.js";

executorConformance("LocalExecutor", (root) => new LocalExecutor(root));

const POLICY = SandboxPolicy.parse({ mode: "full-access" });
const WINDOWS = process.platform === "win32";
const SHELL = testShell();
const CAN_SYMLINK = canSymlink();
const sleep = (ms: number): Promise<void> => new Promise((resolve) => setTimeout(resolve, ms));

/** An argv command running JavaScript in `root`. */
function node(root: string, code: string, timeoutS = 30, env: Record<string, string> = {}): Command {
  return Command.parse({ argv: nodeArgv(code), cwd: root, timeout_s: timeoutS, env });
}

describe("LocalExecutor", () => {
  let root = "";
  let executor: LocalExecutor;

  beforeEach(() => {
    root = makeRoot();
    executor = new LocalExecutor(root);
  });

  afterEach(async () => {
    await executor.close();
    removeRoot(root);
  });

  /** Polls a job until it has ended. */
  async function finished(jobId: string): Promise<Awaited<ReturnType<LocalExecutor["jobOutput"]>>> {
    let output = await executor.jobOutput(jobId);
    for (let i = 0; i < 200 && output.exit_code === null; i++) {
      await sleep(25);
      output = await executor.jobOutput(jobId);
    }
    return output;
  }

  describe("jobs", () => {
    it("numbers jobs j1, j2 and logs them under .forge/jobs", async () => {
      const first = await executor.run(node(root, "console.log('one')"), POLICY, true);
      const second = await executor.run(node(root, "console.log('two')"), POLICY, true);
      expect([first.job_id, second.job_id]).toEqual(["j1", "j2"]);
      expect(first.exit_code).toBeNull();
      expect(first.pid).toBeGreaterThan(0);
      const done = await finished("j1");
      expect(done.stdout).toBe("one");
      expect(done.pid).toBe(first.pid);
      expect(done.elapsed_s).toBeGreaterThanOrEqual(0);
      // Review round 1: the log name carries the id and a nonce per executor (`j1.log` was Python's).
      const logs = readdirSync(join(root, ".forge", "jobs"));
      expect(logs).toHaveLength(2);
      expect(logs.every((name) => name.endsWith(".log"))).toBe(true);
      expect(logs.filter((name) => name.includes("j1"))).toHaveLength(1);
      expect(logs.filter((name) => name.includes("j2"))).toHaveLength(1);
      await finished("j2");
    });

    it("an unknown job lists the known jobs", async () => {
      // Python: test_unknown_job_lists_known_jobs (`hint: known jobs: j1`).
      await executor.run(node(root, "console.log('hi')"), POLICY, true);
      const error = await executor.jobOutput("j9").catch((caught: unknown) => caught);
      expect(error).toBeInstanceOf(JobNotFoundError);
      expect((error as JobNotFoundError).message).toBe("j9");
      expect((error as JobNotFoundError).known).toEqual(["j1"]);
    });

    it("sends stdout and stderr of a job to its log, cleaned of escape codes", async () => {
      const code = "process.stdout.write('\\x1b[31mred\\x1b[0m\\r\\n'); process.stderr.write('oops\\n');";
      const started = await executor.run(node(root, code), POLICY, true);
      const done = await finished(started.job_id ?? "");
      expect(done.exit_code).toBe(0);
      expect(done.stdout.split("\n").sort()).toEqual(["oops", "red"]);
    });

    it("stops a running job, which then has an exit code", { timeout: 15_000 }, async () => {
      // Python: test_stop_a_running_job.
      await executor.run(node(root, "setInterval(() => {}, 1000)"), POLICY, true);
      const started = Date.now();
      const stopped = await executor.jobStop("j1");
      expect(Date.now() - started).toBeLessThan(6000);
      expect(stopped.job_id).toBe("j1");
      if (WINDOWS) {
        expect(stopped.stderr).toMatch(/^taskkill( \/F)?$/);
      } else {
        expect(stopped.stderr).toBe("SIGTERM");
      }
      const status = await executor.jobOutput("j1");
      expect(status.exit_code).not.toBeNull();
      if (!WINDOWS) {
        expect(status.exit_code).toBe(-constants.signals.SIGTERM);
      }
      const again = await executor.jobStop("j1");
      expect(again.stderr).toBe("already exited");
      expect(again.exit_code).toBe(status.exit_code);
    });

    it("a stopped job shows its last 20 lines", { timeout: 15_000 }, async () => {
      const code = "for (let i = 0; i < 30; i++) console.log('line ' + i); setInterval(() => {}, 1000);";
      await executor.run(node(root, code), POLICY, true);
      let output = await executor.jobOutput("j1");
      for (let i = 0; i < 200 && output.total_lines !== 30; i++) {
        await sleep(25);
        output = await executor.jobOutput("j1");
      }
      const stopped = await executor.jobStop("j1");
      expect(stopped.total_lines).toBe(30);
      expect(stopped.stdout.split("\n")).toEqual(Array.from({ length: 20 }, (_, i) => `line ${i + 10}`));
    });

    it("stopping a job stops its children", { timeout: 15_000 }, async () => {
      // Python: test_stopping_a_job_stops_its_children (POSIX only there; taskkill /T here on Windows).
      const pidFile = join(root, "tree.pid");
      const started = await executor.run(node(root, treeCode(pidFile)), POLICY, true);
      const pids = await treePids(pidFile);
      expect(pids).toHaveLength(2);
      expect(pids[0]).toBe(started.pid);
      await executor.jobStop("j1");
      expect(await allGone(pids)).toBe(true);
    });

    it.skipIf(WINDOWS)(
      "a job that ignores SIGTERM is killed after the grace time (skipped on Windows: no signals)",
      { timeout: 15_000 },
      async () => {
        const quick = new LocalExecutor(root, { stopGraceMs: 300 });
        try {
          const pidFile = join(root, "stubborn.pid");
          await quick.run(node(root, treeCode(pidFile, true)), POLICY, true);
          const pids = await treePids(pidFile);
          await sleep(100); // the SIGTERM handlers are set before the pid file is written; let them settle
          const started = Date.now();
          const stopped = await quick.jobStop("j1");
          expect(stopped.stderr).toBe("SIGKILL");
          expect(Date.now() - started).toBeLessThan(3000);
          expect((await quick.jobOutput("j1")).exit_code).toBe(-constants.signals.SIGKILL);
          expect(await allGone(pids)).toBe(true);
        } finally {
          await quick.close();
        }
      },
    );

    it("close stops every running job and its children", { timeout: 15_000 }, async () => {
      const pidFile = join(root, "tree.pid");
      await executor.run(node(root, treeCode(pidFile)), POLICY, true);
      const pids = await treePids(pidFile);
      expect(pids).toHaveLength(2);
      await executor.close();
      expect(await allGone(pids)).toBe(true);
    });

    it.skipIf(!CAN_SYMLINK)(
      "refuses a job log behind a planted link (skipped: links cannot be made here)",
      async () => {
        const outside = makeRoot("forge-outside-");
        try {
          mkdirSync(join(root, ".forge"));
          symlinkSync(outside, join(root, ".forge", "jobs"), "dir");
          const result = await executor.run(node(root, "console.log('x')"), POLICY, true);
          expect(result.exit_code).toBe(126);
          expect(result.stderr).toMatch(/^cannot open the job log/);
          expect(result.job_id).toBeNull();
          expect(readdirSync(outside)).toEqual([]);
        } finally {
          removeRoot(outside);
        }
      },
    );
  });

  describe("timeouts and signals", () => {
    it("a timeout stops the whole tree and leaves no job", { timeout: 15_000 }, async () => {
      // Decisions 1 and 4: Python killed only the main process of an argv command.
      const pidFile = join(root, "tree.pid");
      const started = Date.now();
      const result = await executor.run(node(root, treeCode(pidFile), 2), POLICY);
      expect(result.timed_out).toBe(true);
      expect(result.exit_code).toBeNull();
      expect(result.job_id).toBeNull();
      expect(Date.now() - started).toBeLessThan(9000);
      const pids = await treePids(pidFile, 100);
      expect(pids).toHaveLength(2);
      expect(await allGone(pids)).toBe(true);
    });

    it.skipIf(WINDOWS)(
      "death by a signal is the negative signal number (skipped on Windows: no signals)",
      async () => {
        const killed = await executor.run(node(root, "process.kill(process.pid, 'SIGKILL')"), POLICY);
        expect(killed.exit_code).toBe(-constants.signals.SIGKILL);
        expect(killed.timed_out).toBe(false);
        const terminated = await executor.run(node(root, "process.kill(process.pid, 'SIGTERM')"), POLICY);
        expect(terminated.exit_code).toBe(-constants.signals.SIGTERM);
      },
    );
  });

  describe("output", () => {
    it("keeps the first 8 MiB of a stream and marks the rest as dropped", { timeout: 30_000 }, async () => {
      // Decision 3: a deliberate difference from Python, which keeps everything.
      expect(OUTPUT_LIMIT_BYTES).toBe(8 * 1024 * 1024);
      const code = "const s = 'x'.repeat(1024 * 1024); for (let i = 0; i < 9; i++) process.stdout.write(s);";
      const result = await executor.run(node(root, code), POLICY);
      expect(result.exit_code).toBe(0);
      expect(result.stdout.length).toBe(OUTPUT_LIMIT_BYTES + "\n[output truncated]".length);
      expect(result.stdout).toBe(`${"x".repeat(OUTPUT_LIMIT_BYTES)}\n[output truncated]`);
    });

    it("limits stdout and stderr each, with one mark", async () => {
      const small = new LocalExecutor(root, { outputLimit: 1000 });
      try {
        const code = [
          "for (let i = 0; i < 50; i++) process.stdout.write('x'.repeat(100));",
          "for (let i = 0; i < 30; i++) process.stderr.write('y'.repeat(100));",
        ].join("\n");
        const result = await small.run(node(root, code), POLICY);
        expect(result.stdout).toBe(`${"x".repeat(1000)}\n[output truncated]`);
        expect(result.stderr).toBe(`${"y".repeat(1000)}\n[output truncated]`);
        const exact = await small.run(node(root, "process.stdout.write('z'.repeat(1000))"), POLICY);
        expect(exact.stdout).toBe("z".repeat(1000));
      } finally {
        await small.close();
      }
    });

    it("removes escape codes and uses \\n line endings", async () => {
      const code = "process.stdout.write('\\x1b[31mred\\x1b[0m\\r\\nnext\\r\\n')";
      const result = await executor.run(node(root, code), POLICY);
      expect(result.stdout).toBe("red\nnext\n");
    });

    it("keeps a character whole when its bytes arrive apart", async () => {
      const code = [
        "process.stdout.write(Buffer.from([0xc3]));",
        "setTimeout(() => process.stdout.write(Buffer.from([0xa4, 0x0a])), 100);",
      ].join("\n");
      const seen: string[] = [];
      const result = await executor.run(node(root, code), POLICY, false, (text) => seen.push(text));
      expect(result.stdout).toBe("ä\n");
      expect(seen.join("")).toBe("ä\n");
    });

    it("replaces broken bytes instead of failing", async () => {
      const result = await executor.run(
        node(root, "process.stdout.write(Buffer.from([0x61, 0xff, 0x62]))"),
        POLICY,
      );
      expect(result.stdout).toBe("a�b");
    });
  });

  describe("environment", () => {
    const HIDDEN = "FORGE_TEST_HIDDEN_KEY";
    const VISIBLE = "FORGE_TEST_VISIBLE";

    beforeEach(() => {
      process.env[HIDDEN] = "hidden-value";
      process.env[VISIBLE] = "visible-value";
    });

    afterEach(() => {
      delete process.env[HIDDEN];
      delete process.env[VISIBLE];
    });

    const SHOW = [
      "const e = process.env;",
      "console.log([e.FORGE_TEST_HIDDEN_KEY ?? '-', e.FORGE_TEST_VISIBLE ?? '-', e.FORGE_TEST_EXTRA ?? '-'].join(' '));",
    ].join("\n");

    it("is quiet and stdin is closed", async () => {
      // Python: test_environment_is_quiet_and_stdin_closed (`echo "$CI $PAGER $NO_COLOR"; cat`).
      const code = [
        "let input = '';",
        "process.stdin.on('data', (d) => { input += d; });",
        "process.stdin.on('end', () => {",
        "  const e = process.env;",
        "  console.log([e.CI, e.PAGER, e.NO_COLOR, e.TERM, e.GIT_PAGER, JSON.stringify(input)].join(' '));",
        "});",
      ].join("\n");
      const started = Date.now();
      const result = await executor.run(node(root, code, 10), POLICY);
      expect(result.timed_out).toBe(false);
      expect(result.stdout).toBe('1 cat 1 dumb cat ""\n');
      expect(Date.now() - started).toBeLessThan(5000);
    });

    it("passes cmd.env and hides Forge's own variables", async () => {
      const hiding = new LocalExecutor(root, { hiddenEnv: [HIDDEN] });
      try {
        const extra = { FORGE_TEST_EXTRA: "extra-value" };
        const result = await hiding.run(node(root, SHOW, 30, extra), POLICY);
        expect(result.stdout).toBe("- visible-value extra-value\n");
        const plain = await executor.run(node(root, SHOW), POLICY);
        expect(plain.stdout).toBe("hidden-value visible-value -\n");
      } finally {
        await hiding.close();
      }
    });

    it("hides Forge's own variables from background jobs too", async () => {
      const hiding = new LocalExecutor(root, { hiddenEnv: [HIDDEN] });
      try {
        const started = await hiding.run(node(root, SHOW, 30, { FORGE_TEST_EXTRA: "x" }), POLICY, true);
        let output = await hiding.jobOutput(started.job_id ?? "");
        for (let i = 0; i < 200 && output.exit_code === null; i++) {
          await sleep(25);
          output = await hiding.jobOutput(started.job_id ?? "");
        }
        expect(output.stdout).toBe("- visible-value x");
      } finally {
        await hiding.close();
      }
    });

    it.skipIf(SHELL !== "bash")(
      "a bash script sees cmd.env, not hidden variables (skipped: no bash)",
      async () => {
        const hiding = new LocalExecutor(root, { hiddenEnv: [HIDDEN] });
        try {
          const cmd = Command.parse({
            script: 'echo "[$FORGE_TEST_HIDDEN_KEY] $FORGE_TEST_EXTRA"',
            shell: "bash",
            cwd: root,
            env: { FORGE_TEST_EXTRA: "extra-value" },
          });
          const result = await hiding.run(cmd, POLICY);
          expect(result.exit_code).toBe(0);
          expect(result.stdout).toBe("[] extra-value\n");
        } finally {
          await hiding.close();
        }
      },
    );

    it.skipIf(!hasPowershell())(
      "a PowerShell script sees cmd.env, not hidden variables (skipped: no PowerShell)",
      { timeout: 30_000 },
      async () => {
        const hiding = new LocalExecutor(root, { hiddenEnv: [HIDDEN] });
        try {
          const cmd = Command.parse({
            script: 'Write-Output "[$env:FORGE_TEST_HIDDEN_KEY] $env:FORGE_TEST_EXTRA"; exit 2',
            shell: "powershell",
            cwd: root,
            env: { FORGE_TEST_EXTRA: "extra-value" },
          });
          const result = await hiding.run(cmd, POLICY);
          expect(result.exit_code).toBe(2);
          expect(result.stdout.trim()).toBe("[] extra-value");
        } finally {
          await hiding.close();
        }
      },
    );

    it.skipIf(hasPowershell())("a missing shell is exit 127 (skipped: PowerShell is installed)", async () => {
      const cmd = Command.parse({ script: "echo hi", shell: "powershell", cwd: root });
      const result = await executor.run(cmd, POLICY);
      expect(result.exit_code).toBe(127);
      expect(result.stderr).toBe("powershell is not installed");
      const job = await executor.run(cmd, POLICY, true);
      expect(job.exit_code).toBe(127);
      expect(job.job_id).toBeNull();
    });

    it("never reports a sandbox denial (decision 2: no OS sandbox)", async () => {
      const readOnly = SandboxPolicy.parse({ mode: "read-only" });
      const result = await executor.run(node(root, "process.exit(1)"), readOnly);
      expect(result.exit_code).toBe(1);
      expect(result.sandbox_denied).toBe(false);
    });
  });
});
