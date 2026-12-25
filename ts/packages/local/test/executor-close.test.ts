// Closing a LocalExecutor (D4 and D12 of docs/umbau/review-phase2.md; no Python counterpart): starts under way are
// waited for and stopped, later ones refused as a value, a running foreground command ends. Also the end of a
// timed-out command whose child left its process group. Texts: docs/umbau/phase2-round1b-api.md.
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { Command, type CommandResult, SandboxPolicy } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { LocalExecutor } from "../src/index.js";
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
const CLOSED = {
  exit_code: 126,
  stdout: "",
  stderr: "the executor is closed",
  job_id: null,
  timed_out: false,
};

let root = "";
let executor: LocalExecutor;

beforeEach(() => {
  root = makeRoot("forge-close-");
  executor = new LocalExecutor(root, { stopGraceMs: 1000 });
});

afterEach(async () => {
  await executor.close();
  for (const pid of pids()) {
    if (isRunning(pid)) {
      process.kill(pid, "SIGKILL"); // left behind by a red test; only pids our own programs wrote
    }
  }
  removeRoot(root);
});

/** The pids the programs of a test wrote into `*.pid` files. */
function pids(): number[] {
  const files = readdirSync(root).filter((name) => name.endsWith(".pid"));
  return files.flatMap((name) => readFileSync(join(root, name), "utf8").trim().split(" ").map(Number));
}

/** A program that writes its pid to `<name>.pid` and runs forever. */
function forever(name: string): Command {
  const code = `require('node:fs').writeFileSync('${name}.pid', String(process.pid)); setInterval(() => {}, 1000)`;
  return Command.parse({ argv: nodeArgv(code), cwd: root, timeout_s: 60 });
}

/** What `work` gives; fails when it takes longer than `ms`. */
async function soon<T>(work: Promise<T>, ms = 5000): Promise<T> {
  const late = Symbol("late");
  const first = await Promise.race([work, sleep(ms, late, { ref: false })]);
  if (first === late) {
    throw new Error(`still waiting after ${ms} ms`);
  }
  return first as T;
}

describe("close during a start", () => {
  // Every moment of a start: in the same tick (null), while the program is spawned, once it runs.
  const DELAYS = [null, 0, 1, 3, 8, 20, 50];

  it("leaves no job behind", { timeout: 20_000 }, async () => {
    for (const delay of DELAYS) {
      const own = new LocalExecutor(root, { stopGraceMs: 1000 });
      const run = own.run(forever(`job${delay}`), POLICY, true);
      if (delay !== null) {
        await sleep(delay);
      }
      await soon(own.close());
      const result = await soon(run, 200); // close waited for it
      if (result.pid !== null) {
        expect(isRunning(result.pid), `after ${delay} ms`).toBe(false);
      } else {
        expect(result).toMatchObject(CLOSED);
      }
    }
    await sleep(300);
    expect(pids().filter(isRunning)).toEqual([]);
  });

  it("leaves no foreground command behind", { timeout: 20_000 }, async () => {
    for (const delay of DELAYS) {
      const own = new LocalExecutor(root, { stopGraceMs: 1000 });
      const run = own.run(forever(`run${delay}`), POLICY);
      if (delay !== null) {
        await sleep(delay);
      }
      await soon(own.close());
      const result = await soon(run, 1000);
      expect(result.timed_out, `after ${delay} ms`).toBe(false);
      expect(result.exit_code).not.toBe(0);
    }
    await sleep(300);
    expect(pids().filter(isRunning)).toEqual([]);
  });

  it("does not wait for one that fails", { timeout: 15_000 }, async () => {
    const missing = Command.parse({ argv: ["forge-no-such-program"], cwd: root });
    const runs = [executor.run(missing, POLICY, true), executor.run(missing, POLICY)];
    await soon(executor.close());
    for (const result of await soon(Promise.all(runs), 200)) {
      expect([126, 127]).toContain(result.exit_code);
      expect(result.job_id).toBeNull();
    }
  });
});

describe("run once close has begun", () => {
  /** Tries every kind of command; each must be refused without a trace. */
  async function expectRefused(): Promise<void> {
    for (const background of [false, true]) {
      const result: CommandResult = await soon(executor.run(forever("late"), POLICY, background));
      expect(result, `background: ${background}`).toMatchObject(CLOSED);
    }
    if (testShell() !== null) {
      const script = Command.parse({ script: "echo hi", shell: testShell(), cwd: root });
      expect(await soon(executor.run(script, POLICY))).toMatchObject(CLOSED);
    }
    await sleep(200);
    expect(existsSync(join(root, "late.pid"))).toBe(false);
    expect(existsSync(join(root, ".forge"))).toBe(false);
  }

  it("is refused as a value after close", { timeout: 15_000 }, async () => {
    await executor.close();
    await expectRefused();
  });

  it("is refused while close still stops the others", { timeout: 15_000 }, async () => {
    const running = executor.run(forever("first"), POLICY);
    expect(await waitFor(() => pids().length === 1)).toBe(true);
    const closing = executor.close();
    await expectRefused();
    await soon(closing);
    await soon(running);
  });

  it("closing twice is fine, and a job's output can still be read", { timeout: 15_000 }, async () => {
    const code = "console.log('hello'); setInterval(() => {}, 1000)";
    await executor.run(Command.parse({ argv: nodeArgv(code), cwd: root }), POLICY, true);
    const until = Date.now() + 5000;
    while ((await executor.jobOutput("j1")).total_lines !== 1 && Date.now() < until) {
      await sleep(20);
    }
    await Promise.all([soon(executor.close()), soon(executor.close())]);
    await soon(executor.close());
    const output = await executor.jobOutput("j1");
    expect(output.stdout).toBe("hello");
    expect(output.exit_code).not.toBeNull();
  });
});

it("close ends a running foreground command and its children (D12)", { timeout: 15_000 }, async () => {
  const pidFile = join(root, "tree.pid");
  const cmd = Command.parse({ argv: nodeArgv(treeCode(pidFile)), cwd: root, timeout_s: 60 });
  const run = executor.run(cmd, POLICY);
  const tree = await treePids(pidFile);
  expect(tree).toHaveLength(2);
  await soon(executor.close());
  const result = await soon(run, 1000);
  expect(result.timed_out).toBe(false);
  expect(result.exit_code).not.toBe(0);
  expect(await allGone(tree)).toBe(true);
});

it.skipIf(WINDOWS)(
  "a timed-out command answers although a child outside its group holds its pipes (D12; skipped on Windows: no groups)",
  { timeout: 20_000 },
  async () => {
    // `detached` gives the child a group of its own, which stopping the command's group cannot reach.
    const code = [
      "const child = require('node:child_process').spawn(process.execPath,",
      "  ['-e', 'setTimeout(() => {}, 12000)'], { stdio: 'inherit', detached: true });",
      "require('node:fs').writeFileSync('escaped.pid', String(child.pid));",
      "console.log('started');",
      "setInterval(() => {}, 1000);",
    ].join("\n");
    const started = Date.now();
    const result = await executor.run(
      Command.parse({ argv: nodeArgv(code), cwd: root, timeout_s: 1 }),
      POLICY,
    );
    expect(result).toMatchObject({ timed_out: true, exit_code: null, stdout: "started\n" });
    expect(Date.now() - started).toBeLessThan(6000);
    expect(pids().filter(isRunning)).toHaveLength(1); // the child was really there, and held them
  },
);
