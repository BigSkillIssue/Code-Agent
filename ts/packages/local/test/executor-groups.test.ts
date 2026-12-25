// The process group of a job that has ended (D2 of docs/umbau/review-phase2.md; no Python counterpart): its number
// may belong to someone else by now, so an empty group is never asked about or signalled again. Nothing here depends
// on a PID being reused: the tests watch every `process.kill` for the group. Decisions: phase2-round1b-api.md.
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { Command, SandboxPolicy } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { LocalExecutor } from "../src/index.js";
import { finishedJob } from "./support/jobs.js";
import { allGone, isRunning, makeRoot, nodeArgv, removeRoot } from "./support/processes.js";

const POLICY = SandboxPolicy.parse({ mode: "full-access" });
const WINDOWS = process.platform === "win32";

describe.skipIf(WINDOWS)("the group of a job that has ended (skipped on Windows: no process groups)", () => {
  let root = "";
  let executor: LocalExecutor;
  let kills: string[] = [];
  let last = 0;

  beforeEach(() => {
    root = makeRoot("forge-groups-");
    executor = new LocalExecutor(root, { stopGraceMs: 500 });
    kills = [];
    last = Date.now();
    const real = process.kill.bind(process);
    vi.spyOn(process, "kill").mockImplementation((pid, signal) => {
      kills.push(`${pid} ${signal}`);
      last = Date.now();
      return real(pid, signal);
    });
  });

  afterEach(async () => {
    vi.restoreAllMocks();
    const child = Number(
      existsSync(join(root, "child.pid")) && readFileSync(join(root, "child.pid"), "utf8"),
    );
    if (child > 0 && isRunning(child)) {
      process.kill(child, "SIGKILL"); // left behind by a red test
    }
    await executor.close();
    removeRoot(root);
  });

  /** Runs JavaScript as a job to its end and lets the executor's own look at the group pass; the job's pid. */
  async function ended(code: string): Promise<number> {
    const started = await executor.run(Command.parse({ argv: nodeArgv(code), cwd: root }), POLICY, true);
    expect((await finishedJob(executor, "j1")).exit_code).toBe(0);
    last = Math.max(last, Date.now());
    while (Date.now() - last < 500) {
      await sleep(50);
    }
    return started.pid ?? 0;
  }

  /** Everything sent to the group since the last call, also the question whether it lives (signal 0). */
  function sent(pid: number): string[] {
    const own = kills.filter((entry) => entry.startsWith(`-${pid} `));
    kills = [];
    return own;
  }

  /** JavaScript that leaves a child behind in the job's group, its pid in `child.pid`. */
  const LEAVES_CHILD = [
    "const child = require('node:child_process')",
    "  .spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)'], { stdio: 'ignore' });",
    "require('node:fs').writeFileSync('child.pid', String(child.pid));",
    "child.on('spawn', () => process.exit(0));",
  ].join("\n");

  it("jobStop neither asks about nor signals an empty group", { timeout: 15_000 }, async () => {
    const pid = await ended("console.log('done')");
    sent(pid);
    const stopped = await executor.jobStop("j1");
    expect(stopped).toMatchObject({ stderr: "already exited", exit_code: 0, stdout: "done" });
    expect(sent(pid)).toEqual([]);
  });

  it("close neither asks about nor signals an empty group", { timeout: 15_000 }, async () => {
    const pid = await ended("console.log('done')");
    sent(pid);
    await executor.close();
    expect(sent(pid)).toEqual([]);
  });

  it("a group that lives on is stopped by jobStop, once", { timeout: 15_000 }, async () => {
    const pid = await ended(LEAVES_CHILD);
    const child = Number(readFileSync(join(root, "child.pid"), "utf8"));
    expect(isRunning(child)).toBe(true);
    sent(pid);
    expect((await executor.jobStop("j1")).stderr).toBe("already exited");
    expect(sent(pid)).toContain(`-${pid} SIGTERM`);
    expect(await allGone([child])).toBe(true);
    await sleep(100);
    sent(pid);
    await executor.jobStop("j1");
    await executor.close();
    expect(sent(pid)).toEqual([]);
  });

  it("a job that was stopped is not asked about again", { timeout: 15_000 }, async () => {
    const forever = Command.parse({ argv: nodeArgv("setInterval(() => {}, 1000)"), cwd: root });
    const { pid } = await executor.run(forever, POLICY, true);
    expect((await executor.jobStop("j1")).stderr).toBe("SIGTERM");
    await sleep(500);
    expect(sent(pid ?? 0)).toContain(`-${pid} SIGTERM`);
    expect((await executor.jobStop("j1")).stderr).toBe("already exited");
    await executor.close();
    expect(sent(pid ?? 0)).toEqual([]);
  });
});
