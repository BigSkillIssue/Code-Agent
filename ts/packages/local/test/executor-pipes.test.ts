// When a command's result comes while a child it left behind still holds its pipes (`pipeQuietMs`, API.md
// "Review round 2"). No Python counterpart: Python always waits for the end of the pipes, which on Windows
// every child inherits, also a server that keeps running (pg_ctl start).
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { Command, SandboxPolicy } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { LocalExecutor, type LocalExecutorOptions } from "../src/index.js";
import { allGone, makeRoot, nodeArgv, removeRoot, testShell } from "./support/processes.js";

const POLICY = SandboxPolicy.parse({ mode: "full-access" });
const WINDOWS = process.platform === "win32";
const NO_BASH = testShell() !== "bash";

// Saves the pid of the last background child. Git Bash's own $! is no Windows pid; its /proc knows that, but
// only for good once the child has become `sleep` (exec starts a new Windows process), hence the short wait.
const SAVE_PID = "sleep 0.3; { cat /proc/$!/winpid 2>/dev/null || echo $!; } > child.pid";

let root = "";

beforeEach(() => {
  root = makeRoot("forge-pipes-");
});

afterEach(async () => {
  // Children left behind on purpose must not outlive their test (on Windows they also hold the folder).
  const pid = Number(readText("child.pid"));
  if (pid > 0) {
    try {
      process.kill(pid, "SIGKILL");
    } catch {
      // ended already
    }
    await allGone([pid]);
  }
  removeRoot(root);
});

/** A file below the root, "" while it is missing. */
function readText(name: string): string {
  try {
    return readFileSync(join(root, name), "utf8");
  } catch {
    return "";
  }
}

/** Runs a command to its result, with the time it took. */
async function timed(cmd: object, options: LocalExecutorOptions) {
  const executor = new LocalExecutor(root, options);
  try {
    const started = Date.now();
    const result = await executor.run(Command.parse({ cwd: root, ...cmd }), POLICY);
    const endedAt = Date.now();
    return { result, endedAt, ms: endedAt - started };
  } finally {
    await executor.close();
  }
}

/**
 * A Node command that leaves `child` (JavaScript) behind on its own stdout and stderr, then runs `tail`.
 * On Windows Node ends its children with itself unless they are detached, so nothing would stay behind.
 */
function leaving(child: string, tail: string): string[] {
  return nodeArgv(
    [
      "const { spawn } = require('node:child_process');",
      "const { writeFileSync } = require('node:fs');",
      `const child = spawn(process.execPath, ['-e', ${JSON.stringify(child)}],`,
      `  { stdio: ['ignore', 'inherit', 'inherit'], detached: ${WINDOWS}, windowsHide: true });`,
      "writeFileSync('child.pid', String(child.pid));",
      "child.unref();",
      tail,
    ].join("\n"),
  );
}

describe("pipeQuietMs: a command that leaves a child behind", () => {
  it.skipIf(NO_BASH)(
    "ends with its own exit code and all its output (skipped: needs bash)",
    { timeout: 20_000 },
    async () => {
      const script = `sleep 8 & ${SAVE_PID}; echo hi; exit 3`;
      const { result, ms } = await timed({ script, shell: "bash" }, { pipeQuietMs: 300 });
      expect(result.exit_code).toBe(3);
      expect(result.stdout).toBe("hi\n");
      expect(result.stderr).toBe("");
      expect(result.timed_out).toBe(false);
      expect(ms).toBeLessThan(5000);
    },
  );

  it("gives all of a large output on both streams", { timeout: 20_000 }, async () => {
    // Far more than a pipe holds, so much of it is read only after the write that ends the command.
    const tail = [
      "const { writeSync } = require('node:fs');",
      "for (let i = 0; i < 2000; i++) { writeSync(1, 'o'.repeat(999) + '\\n'); }",
      "for (let i = 0; i < 1000; i++) { writeSync(2, 'e'.repeat(999) + '\\n'); }",
      "process.exit(4);",
    ].join("\n");
    const { result, ms } = await timed(
      { argv: leaving("setTimeout(() => {}, 15000)", tail) },
      { pipeQuietMs: 300 },
    );
    expect(result.exit_code).toBe(4);
    expect(result.timed_out).toBe(false);
    expect(ms).toBeLessThan(10_000); // before the child ends
    expect(result.stdout === `${"o".repeat(999)}\n`.repeat(2000)).toBe(true);
    expect(result.stderr === `${"e".repeat(999)}\n`.repeat(1000)).toBe(true);
  });

  it("loses nothing a chatty child writes before the cut", { timeout: 20_000 }, async () => {
    // Every tick goes to the pipe first, then with its time to a file, which shows what the result must hold.
    const ticker = [
      "const { appendFileSync, writeSync } = require('node:fs');",
      "let i = 0;",
      "setInterval(() => {",
      "  writeSync(1, 'tick ' + i + '\\n');",
      "  appendFileSync('ticks.txt', i + ' ' + Date.now() + '\\n');",
      "  if (++i === 75) process.exit(0);", // 15 s, should the test not get to stop it
      "}, 200);",
    ].join("\n");
    // Quiet for five ticks: a slow machine must not look like the child's end.
    const { result, endedAt, ms } = await timed(
      { argv: leaving(ticker, "process.exit(0);"), timeout_s: 1 },
      { pipeQuietMs: 1000 },
    );
    expect(result.timed_out).toBe(false); // the command itself ended in time
    expect(result.exit_code).toBe(0);
    expect(ms).toBeGreaterThan(3000); // not cut at timeout_s either
    expect(ms).toBeLessThan(9000); // "at most about 5 s", also for a child that never falls silent
    const seen = result.stdout.trimEnd().split("\n");
    expect(seen).toEqual(seen.map((_, i) => `tick ${i}`));
    const written = readText("ticks.txt")
      .trimEnd()
      .split("\n")
      .map((line) => line.split(" ").map(Number))
      .filter(([, at]) => (at ?? 0) < endedAt - 500);
    expect(written.length).toBeGreaterThan(5);
    expect(seen.length).toBeGreaterThanOrEqual(written.length);
  });
});

describe.skipIf(NO_BASH)("waiting for the end of the pipes, as Python (skipped: needs bash)", () => {
  const script = "sleep 2 & echo hi";

  it.skipIf(WINDOWS)(
    "is the default on POSIX (skipped on Windows: 500 ms there)",
    { timeout: 15_000 },
    async () => {
      const { result, ms } = await timed({ script, shell: "bash" }, {});
      expect(result.exit_code).toBe(0);
      expect(result.stdout).toBe("hi\n");
      expect(ms).toBeGreaterThanOrEqual(1900);
    },
  );

  it("is what pipeQuietMs: null asks for", { timeout: 15_000 }, async () => {
    const { result, ms } = await timed({ script, shell: "bash" }, { pipeQuietMs: null });
    expect(result.exit_code).toBe(0);
    expect(result.stdout).toBe("hi\n");
    expect(ms).toBeGreaterThanOrEqual(1900);
  });
});
