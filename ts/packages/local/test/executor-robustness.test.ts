// Review round 1 of U40a (no Python counterpart; Python has the same gaps or no such limits): process groups
// whose leader died first, spawn failures as values, long scripts, concurrent jobs, logs of an earlier
// session, and signals that fail with EPERM. The decisions are in API.md, "Review round 1".
import { execFileSync, spawn } from "node:child_process";
import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { Command, SandboxPolicy } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { LocalExecutor, stopTree } from "../src/index.js";
import {
  allGone,
  isRunning,
  makeRoot,
  nodeArgv,
  removeRoot,
  testShell,
  treeCode,
  treePids,
  waitFor,
} from "./support/processes.js";

const POLICY = SandboxPolicy.parse({ mode: "full-access" });
const WINDOWS = process.platform === "win32";
const SHELL = testShell();
const sleep = (ms: number): Promise<void> => new Promise((resolve) => setTimeout(resolve, ms));

let root = "";
let leftovers: number[] = [];

beforeEach(() => {
  root = makeRoot("forge-robust-");
  leftovers = [];
});

afterEach(() => {
  // A red test may leave its sleepers behind; they must not outlive the run.
  for (const pid of leftovers) {
    try {
      process.kill(pid, "SIGKILL");
    } catch {
      // already gone
    }
  }
  removeRoot(root);
});

/** A pid written by the script into `name` below the root, once it is there. */
async function pidFrom(name: string): Promise<number> {
  const path = join(root, name);
  const read = (): number => {
    try {
      return Number(readFileSync(path, "utf8").trim()) || 0;
    } catch {
      return 0;
    }
  };
  await waitFor(() => read() > 0, 5000);
  const pid = read();
  if (pid > 0) {
    leftovers.push(pid);
  }
  return pid;
}

/** True while a live (not zombie) process is in the group `pgid`. */
function groupAlive(pgid: number): boolean {
  try {
    process.kill(-pgid, 0);
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code === "ESRCH") {
      return false;
    }
  }
  // Orphans nobody reaps (PID 1 in some containers) stay as zombies in the group: only live members count.
  const table = execFileSync("ps", ["-eo", "pgid=,stat="], { encoding: "utf8" });
  return table.split("\n").some((row) => {
    const [group, stat] = row.trim().split(/\s+/);
    return Number(group) === pgid && stat !== undefined && !stat.startsWith("Z");
  });
}

/** Polls a job until it has ended. */
async function finished(executor: LocalExecutor, jobId: string) {
  let output = await executor.jobOutput(jobId);
  for (let i = 0; i < 200 && output.exit_code === null; i++) {
    await sleep(25);
    output = await executor.jobOutput(jobId);
  }
  return output;
}

/** A bash script whose child ignores SIGTERM (as `trap '' TERM` does), then `tail`. */
function survivor(tail: string): string {
  const tag = `forge-survivor-${process.pid}-${Date.now()}`;
  return `echo $$ > leader.pid; (trap '' TERM; exec -a ${tag} sleep 100) & echo $! > child.pid; ${tail}`;
}

const NO_BASH = WINDOWS || SHELL !== "bash";

describe.skipIf(NO_BASH)("a group whose leader dies first (skipped: needs POSIX and bash)", () => {
  it("jobStop also ends the child that ignores SIGTERM", { timeout: 15_000 }, async () => {
    const executor = new LocalExecutor(root, { stopGraceMs: 500 });
    try {
      const cmd = Command.parse({ script: survivor("sleep 100"), shell: "bash", cwd: root });
      const started = await executor.run(cmd, POLICY, true);
      const leader = await pidFrom("leader.pid");
      const child = await pidFrom("child.pid");
      expect(leader).toBe(started.pid);
      await sleep(300); // the trap is set
      await executor.jobStop(started.job_id ?? "");
      expect(await waitFor(() => !isRunning(child) && !groupAlive(leader), 1500)).toBe(true);
    } finally {
      await executor.close();
    }
  });

  it("a timeout also ends the child that ignores SIGTERM", { timeout: 15_000 }, async () => {
    const executor = new LocalExecutor(root, { stopGraceMs: 500 });
    try {
      const cmd = Command.parse({ script: survivor("sleep 100"), shell: "bash", cwd: root, timeout_s: 1 });
      const result = await executor.run(cmd, POLICY);
      expect(result.timed_out).toBe(true);
      const leader = await pidFrom("leader.pid");
      const child = await pidFrom("child.pid");
      expect(await waitFor(() => !isRunning(child) && !groupAlive(leader), 1500)).toBe(true);
    } finally {
      await executor.close();
    }
  });

  it("close ends what is left in the group of a job that has ended", { timeout: 15_000 }, async () => {
    const executor = new LocalExecutor(root, { stopGraceMs: 500 });
    const cmd = Command.parse({ script: survivor("exit 0"), shell: "bash", cwd: root });
    const started = await executor.run(cmd, POLICY, true);
    const leader = await pidFrom("leader.pid");
    const child = await pidFrom("child.pid");
    const done = await finished(executor, started.job_id ?? "");
    expect(done.exit_code).toBe(0);
    expect(isRunning(child)).toBe(true); // the leader is gone, its child is not
    await executor.close();
    expect(await waitFor(() => !isRunning(child) && !groupAlive(leader), 1500)).toBe(true);
  });
});

describe("spawn failures are exit 127", () => {
  let executor: LocalExecutor;

  beforeEach(() => {
    executor = new LocalExecutor(root);
  });

  afterEach(async () => {
    await executor.close();
  });

  /** Runs `cmd` in the foreground and as a job; both must report `cannot start <argv0>: <code>`. */
  async function expectCannotStart(cmd: Command, code: string | RegExp): Promise<void> {
    const argv0 = cmd.argv?.[0] ?? "";
    for (const background of [false, true]) {
      const result = await executor.run(cmd, POLICY, background);
      expect(result.exit_code, `background: ${background}`).toBe(127);
      expect(result.job_id).toBeNull();
      expect(result.timed_out).toBe(false);
      if (typeof code === "string") {
        expect(result.stderr).toBe(`cannot start ${argv0}: ${code}`);
      } else {
        expect(result.stderr.startsWith(`cannot start ${argv0}: `)).toBe(true);
        expect(result.stderr.slice(`cannot start ${argv0}: `.length)).toMatch(code);
      }
    }
  }

  it.skipIf(process.platform !== "linux")(
    "an argument over Linux's 128 KiB limit (skipped: MAX_ARG_STRLEN is Linux's)",
    async () => {
      const cmd = Command.parse({ argv: [process.execPath, "-e", "1", "x".repeat(200_000)], cwd: root });
      await expectCannotStart(cmd, "E2BIG");
    },
  );

  it("a NUL byte in an argument", async () => {
    const cmd = Command.parse({ argv: nodeArgv("console.log('a\u0000b')"), cwd: root });
    await expectCannotStart(cmd, "ERR_INVALID_ARG_VALUE");
  });

  it("a NUL byte in cmd.env", async () => {
    const cmd = Command.parse({ argv: nodeArgv("1"), cwd: root, env: { FORGE_TEST_NUL: "a\u0000b" } });
    await expectCannotStart(cmd, "ERR_INVALID_ARG_VALUE");
  });

  it("a program that does not exist", async () => {
    const cmd = Command.parse({ argv: ["forge-no-such-program-u40a", "x"], cwd: root });
    await expectCannotStart(cmd, "ENOENT");
  });

  it.skipIf(!WINDOWS)("a .cmd name with a trailing dot or space (skipped: Windows only)", async () => {
    writeFileSync(join(root, "x.cmd"), "@echo off\r\necho ran\r\n");
    for (const name of ["x.cmd.", "x.cmd "]) {
      const cmd = Command.parse({ argv: [join(root, name), "a"], cwd: root });
      await expectCannotStart(cmd, /^E[A-Z]+$/);
    }
  });
});

describe.skipIf(SHELL === null)("a script over 128 KiB (skipped: neither bash nor PowerShell)", () => {
  // 3000 lines of about 100 bytes: over Linux's per-argument limit and Windows' 32 KiB command line.
  const lines = Array.from({ length: 3000 }, (_, i) => `L${i}-${"x".repeat(90)}`);
  const script = lines.map((line) => `echo ${line}`).join("\n");

  it("runs in the foreground", { timeout: 60_000 }, async () => {
    expect(script.length).toBeGreaterThan(128 * 1024);
    const executor = new LocalExecutor(root);
    try {
      const result = await executor.run(Command.parse({ script, shell: SHELL ?? "bash", cwd: root }), POLICY);
      expect(result.exit_code).toBe(0);
      expect(result.stdout.trimEnd().split("\n")).toEqual(lines);
    } finally {
      await executor.close();
    }
  });

  it("runs as a job", { timeout: 60_000 }, async () => {
    const executor = new LocalExecutor(root);
    try {
      const cmd = Command.parse({ script, shell: SHELL ?? "bash", cwd: root });
      const started = await executor.run(cmd, POLICY, true);
      expect(started.job_id).not.toBeNull();
      let done = await executor.jobOutput(started.job_id ?? "");
      for (let i = 0; i < 1000 && done.exit_code === null; i++) {
        await sleep(25);
        done = await executor.jobOutput(started.job_id ?? "");
      }
      expect(done.exit_code).toBe(0);
      expect(done.total_lines).toBe(3000);
      expect(done.stdout.split("\n").at(-1)).toBe(lines.at(-1));
    } finally {
      await executor.close();
    }
  });
});

describe("jobs", () => {
  it("concurrent starts get different ids and close stops both", { timeout: 15_000 }, async () => {
    const executor = new LocalExecutor(root);
    const forever = Command.parse({ argv: nodeArgv("setInterval(() => {}, 1000)"), cwd: root });
    const [first, second] = await Promise.all([
      executor.run(forever, POLICY, true),
      executor.run(forever, POLICY, true),
    ]);
    leftovers.push(first.pid ?? 0, second.pid ?? 0);
    expect([first.job_id, second.job_id].sort()).toEqual(["j1", "j2"]);
    expect(first.pid).not.toBe(second.pid);
    await executor.close();
    expect(await allGone([first.pid ?? 0, second.pid ?? 0])).toBe(true);
  });

  it("a new executor never shows an earlier session's log", { timeout: 15_000 }, async () => {
    const earlier = new LocalExecutor(root);
    const later = new LocalExecutor(root);
    try {
      const old = await earlier.run(
        Command.parse({ argv: nodeArgv("console.log('OLD-SESSION')"), cwd: root }),
        POLICY,
        true,
      );
      expect(old.job_id).toBe("j1");
      expect((await finished(earlier, "j1")).stdout).toBe("OLD-SESSION");
      const fresh = await later.run(
        Command.parse({ argv: nodeArgv("console.log('new')"), cwd: root }),
        POLICY,
        true,
      );
      expect(fresh.job_id).toBe("j1"); // ids stay j1, j2, ... per executor
      const output = await finished(later, "j1");
      expect(output.stdout).toBe("new");
      expect(output.stdout).not.toContain("OLD-SESSION");
      expect(output.total_lines).toBe(1);
      expect((await earlier.jobOutput("j1")).stdout).toBe("OLD-SESSION");
      expect(readdirSync(join(root, ".forge", "jobs"))).toHaveLength(2);
    } finally {
      await earlier.close();
      await later.close();
    }
  });
});

describe.skipIf(WINDOWS)("signals that fail with EPERM (skipped on Windows: taskkill, no signals)", () => {
  /** Signals the group, then reports EPERM, as when the group holds a process Forge may not signal. */
  let signalled: number[] = [];

  beforeEach(() => {
    signalled = [];
  });

  const eperm = (pid: number, signal: NodeJS.Signals): void => {
    signalled.push(pid);
    try {
      process.kill(-pid, signal);
    } catch {
      // gone already
    }
    throw Object.assign(new Error(`kill EPERM`), { code: "EPERM", errno: -1, syscall: "kill" });
  };

  it("leave no unhandled rejection after a timeout, a stop or a close", { timeout: 20_000 }, async () => {
    const problems: unknown[] = [];
    const record = (reason: unknown): void => {
      problems.push(reason);
    };
    process.on("unhandledRejection", record);
    process.on("uncaughtException", record);
    try {
      const executor = new LocalExecutor(root, { signalGroup: eperm, stopGraceMs: 300 });
      const forever = Command.parse({
        argv: nodeArgv("setInterval(() => {}, 1000)"),
        cwd: root,
        timeout_s: 1,
      });
      const timedOut = await executor.run(forever, POLICY);
      expect(timedOut.timed_out).toBe(true);
      const job = await executor.run(forever, POLICY, true);
      leftovers.push(job.pid ?? 0);
      await executor.jobStop(job.job_id ?? "");
      const other = await executor.run(forever, POLICY, true);
      leftovers.push(other.pid ?? 0);
      await executor.close();
      await sleep(500); // late rejections from timers
      expect(signalled.length).toBeGreaterThan(0); // the injected signalGroup was used
      expect(problems).toEqual([]);
    } finally {
      process.off("unhandledRejection", record);
      process.off("uncaughtException", record);
    }
  });

  it("stopTree takes EPERM as a group that is gone", { timeout: 15_000 }, async () => {
    const pidFile = join(root, "tree.pid");
    const child = spawn(process.execPath, ["-e", treeCode(pidFile)], { detached: true, stdio: "ignore" });
    const pids = await treePids(pidFile);
    leftovers.push(...pids);
    await expect(stopTree(child, { graceMs: 300, signalGroup: eperm })).resolves.toEqual(expect.any(String));
    expect(signalled).toContain(child.pid);
    expect(await allGone(pids)).toBe(true);
  });
});
