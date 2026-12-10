// Port of tests/conformance/test_executor_conformance.py: every Executor implementation must run commands
// and jobs the same way. `executorConformance(name, factory)` registers the suite for one implementation
// (LocalExecutor in ../executor.test.ts; later ones call it too).
//
// Adapted (decision 1 of docs/umbau/u40a-port-note.md): Python's test_a_long_command_moves_to_the_background
// expected a timed-out shell command to become a background job. The TypeScript executor runs scripts as
// one-shot shells and stops the whole tree on a timeout instead, so the test here asserts timed_out, no exit
// code and no job. It needs no bash-only skip: `sleep` exists in bash and PowerShell.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { Command, type Executor, JobNotFoundError, SandboxPolicy } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { makeRoot, nodeArgv, removeRoot, testShell } from "./processes.js";

/** An Executor under test; `close` (when it has one) ends what it started. */
export type ConformanceExecutor = Executor & { close?: () => Promise<void> };

const POLICY = SandboxPolicy.parse({ mode: "full-access" });
const SHELL = testShell();

/** A script for the test shell, run in `root`. */
function script(root: string, text: string, timeoutS = 30): Command {
  return Command.parse({ script: text, shell: SHELL ?? "bash", cwd: root, timeout_s: timeoutS });
}

/** An argv command run in `root`. */
function argv(root: string, words: string[], timeoutS = 30): Command {
  return Command.parse({ argv: words, cwd: root, timeout_s: timeoutS });
}

/** Registers the executor conformance suite for one implementation. */
export function executorConformance(
  name: string,
  factory: (root: string) => ConformanceExecutor | Promise<ConformanceExecutor>,
): void {
  describe(`Executor conformance: ${name}`, () => {
    let root = "";
    let executor: ConformanceExecutor;

    beforeEach(async () => {
      root = makeRoot();
      executor = await factory(root);
    });

    afterEach(async () => {
      await executor.close?.();
      removeRoot(root);
    });

    it.skipIf(SHELL === null)(
      "reports output and exit code (skipped: neither bash nor PowerShell)",
      async () => {
        const ok = await executor.run(script(root, "echo hello"), POLICY);
        expect(ok.exit_code).toBe(0);
        expect(ok.stdout.trim()).toBe("hello");
        const failed = await executor.run(script(root, "exit 3"), POLICY);
        expect(failed.exit_code).toBe(3);
      },
    );

    it("runs an argv command with its own stdout, stderr and exit code", async () => {
      const code = "process.stdout.write('out\\n'); process.stderr.write('err\\n'); process.exitCode = 4;";
      const result = await executor.run(argv(root, nodeArgv(code)), POLICY);
      expect(result.exit_code).toBe(4);
      expect(result.stdout).toBe("out\n");
      expect(result.stderr).toBe("err\n");
      expect(result.timed_out).toBe(false);
      expect(result.sandbox_denied).toBe(false);
    });

    it("runs in the command's folder", async () => {
      const result = await executor.run(argv(root, nodeArgv("console.log(process.cwd())")), POLICY);
      expect(result.stdout.trim()).toBe(root);
    });

    it.skipIf(SHELL === null)(
      "runs a background job, shows its output and stops it (skipped: neither bash nor PowerShell)",
      async () => {
        const started = await executor.run(script(root, "echo started; sleep 30"), POLICY, true);
        expect(started.exit_code).toBeNull();
        expect(started.job_id).not.toBeNull();
        const jobId = started.job_id ?? "";
        let output = await executor.jobOutput(jobId);
        for (let i = 0; i < 100 && !output.stdout.includes("started"); i++) {
          await new Promise((resolve) => setTimeout(resolve, 50));
          output = await executor.jobOutput(jobId);
        }
        expect(output.stdout).toContain("started");
        expect(output.exit_code).toBeNull();
        const stopped = await executor.jobStop(jobId);
        expect(stopped.job_id).toBe(jobId);
        expect((await executor.jobOutput(jobId)).exit_code).not.toBeNull();
        const missing = executor.jobOutput("j999");
        await expect(missing).rejects.toBeInstanceOf(JobNotFoundError);
        await expect(missing).rejects.toMatchObject({ message: "j999" });
        const error = await executor.jobOutput("j999").catch((caught: unknown) => caught);
        expect((error as JobNotFoundError).known).toContain(jobId);
        await expect(executor.jobStop("j999")).rejects.toBeInstanceOf(JobNotFoundError);
      },
      15_000,
    );

    it("pages a background job's log by line", async () => {
      // Python: test_shell.py::test_background_job_log_and_paging, on the CommandResult instead of the
      // job_output tool's text (the tool is not part of U40a).
      const count = "for (let i = 0; i < 5; i++) console.log(i);";
      const started = await executor.run(argv(root, nodeArgv(count)), POLICY, true);
      const jobId = started.job_id ?? "";
      let done = await executor.jobOutput(jobId);
      for (let i = 0; i < 100 && done.exit_code === null; i++) {
        await new Promise((resolve) => setTimeout(resolve, 50));
        done = await executor.jobOutput(jobId);
      }
      expect(done.exit_code).toBe(0);
      expect(done.stdout).toBe("0\n1\n2\n3\n4");
      expect(done.total_lines).toBe(5);
      expect(done.job_id).toBe(jobId);
      const later = await executor.jobOutput(jobId, 3);
      expect(later.stdout).toBe("3\n4");
      expect(later.total_lines).toBe(5);
      const empty = await executor.jobOutput(jobId, 5);
      expect(empty.stdout).toBe("");
      expect(empty.total_lines).toBe(5);
    });

    it.skipIf(SHELL === null)(
      "stops a command that runs into its timeout, without a job (skipped: neither bash nor PowerShell)",
      async () => {
        const started = Date.now();
        const slow = await executor.run(script(root, "echo early; sleep 30", 1), POLICY);
        expect(slow.timed_out).toBe(true);
        expect(slow.exit_code).toBeNull();
        expect(slow.job_id).toBeNull();
        expect(Date.now() - started).toBeLessThan(8000);
      },
      15_000,
    );

    it.skipIf(SHELL === null)(
      "streams output while running (skipped: neither bash nor PowerShell)",
      async () => {
        const seen: string[] = [];
        const result = await executor.run(script(root, "echo live"), POLICY, false, (text) =>
          seen.push(text),
        );
        expect(result.exit_code).toBe(0);
        expect(seen.join("")).toContain("live");
      },
    );

    it("streams an argv command's output before it ends", async () => {
      const code = "console.log('first'); setTimeout(() => console.log('second'), 1000);";
      let firstAt = 0;
      const seen: string[] = [];
      const result = await executor.run(argv(root, nodeArgv(code)), POLICY, false, (text) => {
        seen.push(text);
        if (firstAt === 0 && seen.join("").includes("first")) {
          firstAt = Date.now();
        }
      });
      const endedAt = Date.now();
      expect(result.exit_code).toBe(0);
      expect(firstAt).toBeGreaterThan(0);
      expect(endedAt - firstAt).toBeGreaterThanOrEqual(500);
      expect(seen.join("")).toBe("first\nsecond\n");
      expect(result.stdout).toBe("first\nsecond\n");
    });

    it("writes into the command's folder (a smoke test of cwd for jobs)", async () => {
      const code = "require('node:fs').writeFileSync('made.txt', 'yes');";
      const started = await executor.run(argv(root, nodeArgv(code)), POLICY, true);
      const jobId = started.job_id ?? "";
      let output = await executor.jobOutput(jobId);
      for (let i = 0; i < 100 && output.exit_code === null; i++) {
        await new Promise((resolve) => setTimeout(resolve, 50));
        output = await executor.jobOutput(jobId);
      }
      expect(output.exit_code).toBe(0);
      expect(readFileSync(join(root, "made.txt"), "utf8")).toBe("yes");
    });
  });
}
