// stopTree, which and .cmd programs on Windows (src/forge/local/local_executor.py::stop_tree,
// runtime/proc.py::which; decision 10 of docs/umbau/u40a-port-note.md). Python has no own tests for these:
// stop_tree is tested through the job tests (ported in executor.test.ts), which is shutil.which.
import { spawn } from "node:child_process";
import { chmodSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { delimiter, dirname, join } from "node:path";
import { Command, SandboxPolicy } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { cmdExe, LocalExecutor, STOP_GRACE_MS, spawnable, stopTree, which } from "../src/index.js";
import { allGone, makeRoot, removeRoot, treeCode, treePids } from "./support/processes.js";

const POLICY = SandboxPolicy.parse({ mode: "full-access" });
const WINDOWS = process.platform === "win32";
const sleep = (ms: number): Promise<void> => new Promise((resolve) => setTimeout(resolve, ms));

describe("stopTree", () => {
  let root = "";

  beforeEach(() => {
    root = makeRoot();
  });

  afterEach(() => {
    removeRoot(root);
  });

  /** Starts a tree in its own process group, as the executor does. */
  function startTree(pidFile: string, ignoreTerm = false): ReturnType<typeof spawn> {
    return spawn(process.execPath, ["-e", treeCode(pidFile, ignoreTerm)], {
      detached: !WINDOWS,
      stdio: "ignore",
      windowsHide: true,
    });
  }

  it("stops a process and its children", { timeout: 15_000 }, async () => {
    const pidFile = join(root, "tree.pid");
    const child = startTree(pidFile);
    const pids = await treePids(pidFile);
    expect(pids).toHaveLength(2);
    const how = await stopTree(child);
    expect(how).toMatch(WINDOWS ? /^taskkill( \/F)?$/ : /^SIGTERM$/);
    expect(await allGone(pids)).toBe(true);
  });

  it.skipIf(WINDOWS)(
    "kills after the grace time when SIGTERM is ignored (skipped on Windows: no signals)",
    { timeout: 15_000 },
    async () => {
      expect(STOP_GRACE_MS).toBe(5000);
      const pidFile = join(root, "stubborn.pid");
      const child = startTree(pidFile, true);
      const pids = await treePids(pidFile);
      await sleep(100);
      const started = Date.now();
      expect(await stopTree(child, { graceMs: 300 })).toBe("SIGKILL");
      expect(Date.now() - started).toBeLessThan(3000);
      expect(await allGone(pids)).toBe(true);
    },
  );

  it("says so when the process has already exited", async () => {
    const child = spawn(process.execPath, ["-e", ""], { stdio: "ignore", windowsHide: true });
    await new Promise((resolve) => child.on("exit", resolve));
    expect(await stopTree(child)).toBe("already exited");
  });
});

describe("cmdExe", () => {
  // Review round 1: cmd.exe comes from Forge's own SystemRoot; a command's env (cmd.env) cannot redirect it.
  const KEY = "SystemRoot";
  let saved: string | undefined;

  beforeEach(() => {
    saved = process.env[KEY];
  });

  afterEach(() => {
    if (saved === undefined) {
      delete process.env[KEY];
    } else {
      process.env[KEY] = saved;
    }
  });

  it("joins process.env.SystemRoot with System32\\cmd.exe", () => {
    process.env[KEY] = "D:\\Win";
    expect(cmdExe()).toBe("D:\\Win\\System32\\cmd.exe");
  });

  it.skipIf(WINDOWS)("falls back to C:\\Windows (skipped on Windows: SystemRoot is always set)", () => {
    delete process.env[KEY];
    expect(cmdExe()).toBe("C:\\Windows\\System32\\cmd.exe");
  });

  it.skipIf(!WINDOWS)(
    "a .cmd is started by the real cmd.exe whatever cmd.env says (skipped: Windows only)",
    () => {
      const real = cmdExe();
      const started = spawnable(["C:\\tools\\x.cmd", "a"], { ...process.env, SystemRoot: "C:\\evil" });
      expect(started?.file).toBe(real);
      expect(real.toLowerCase().startsWith("c:\\evil")).toBe(false);
    },
  );
});

describe("which", () => {
  let root = "";

  beforeEach(() => {
    root = makeRoot("forge-which-");
  });

  afterEach(() => {
    removeRoot(root);
  });

  it.skipIf(WINDOWS)(
    "finds executable files on PATH, first folder first (skipped on Windows: modes)",
    async () => {
      const first = join(root, "first");
      const second = join(root, "second");
      mkdirSync(first);
      mkdirSync(second);
      for (const folder of [first, second]) {
        writeFileSync(join(folder, "tool"), "#!/bin/sh\n");
        chmodSync(join(folder, "tool"), 0o755);
      }
      writeFileSync(join(first, "plain"), "not a program\n");
      chmodSync(join(first, "plain"), 0o644);
      const env = { PATH: [first, second].join(delimiter) };
      expect(await which("tool", env)).toBe(join(first, "tool"));
      expect(await which("plain", env)).toBeNull();
      expect(await which("missing", env)).toBeNull();
      expect(await which(join(second, "tool"), env)).toBe(join(second, "tool"));
      rmSync(join(first, "tool"));
      expect(await which("tool", env)).toBe(join(second, "tool"));
    },
  );

  it("finds this Node on the real PATH", async () => {
    const found = await which("node", { PATH: dirname(process.execPath), PATHEXT: ".COM;.EXE;.BAT;.CMD" });
    expect(found?.toLowerCase()).toBe(process.execPath.toLowerCase());
  });

  it.skipIf(!WINDOWS)("tries the PATHEXT extensions (skipped: Windows only)", async () => {
    writeFileSync(join(root, "tool.cmd"), "@echo off\r\n");
    const env = { PATH: root, PATHEXT: ".COM;.EXE;.BAT;.CMD" };
    expect((await which("tool", env))?.toLowerCase()).toBe(join(root, "tool.cmd").toLowerCase());
    expect((await which("tool.cmd", env))?.toLowerCase()).toBe(join(root, "tool.cmd").toLowerCase());
    expect(await which("tool", { PATH: root, PATHEXT: ".EXE" })).toBeNull();
  });
});

describe.skipIf(!WINDOWS)("Windows .cmd programs (skipped: Windows only)", () => {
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

  it("starts a .cmd with its arguments intact and its exit code", async () => {
    const script = join(root, "show args.cmd");
    writeFileSync(script, "@echo off\r\necho [%~1] [%~2]\r\nexit /b 4\r\n");
    const result = await executor.run(
      Command.parse({ argv: [script, "hello world", "x"], cwd: root }),
      POLICY,
    );
    expect(result.exit_code).toBe(4);
    expect(result.stdout.trim()).toBe("[hello world] [x]");
  });

  it("starts a .cmd found by which", async () => {
    writeFileSync(join(root, "greet.cmd"), "@echo off\r\necho hi\r\n");
    const found = await which("greet", { PATH: root, PATHEXT: ".COM;.EXE;.BAT;.CMD" });
    expect(found).not.toBeNull();
    const result = await executor.run(Command.parse({ argv: [found ?? "", "a"], cwd: root }), POLICY, true);
    const output = await waitForJob(executor, result.job_id ?? "");
    expect(output.exit_code).toBe(0);
    expect(output.stdout.trim()).toBe("hi");
  });
});

/** Polls a job of `executor` until it has ended. */
async function waitForJob(
  executor: LocalExecutor,
  jobId: string,
): Promise<Awaited<ReturnType<LocalExecutor["jobOutput"]>>> {
  let output = await executor.jobOutput(jobId);
  for (let i = 0; i < 200 && output.exit_code === null; i++) {
    await sleep(25);
    output = await executor.jobOutput(jobId);
  }
  return output;
}
