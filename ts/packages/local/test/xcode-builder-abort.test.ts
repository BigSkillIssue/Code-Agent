// Aborting a builder through `options.signal` (decisions 3 and 6 of docs/umbau/u41bc-port-note.md). The first test
// is Python's test_a_cancelled_step_stops_its_program; an AbortSignal takes the place of asyncio's cancellation.
import { existsSync } from "node:fs";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AppleFakes, logsLeft, newBuilder, newProject, POSIX_ONLY, SLOW } from "./support/apple-tools.js";
import { allGone, makeRoot, nodeArgv, removeRoot, treeCode, treePids } from "./support/processes.js";

const WINDOWS = process.platform === "win32";
// Read before a test puts the fakes alone on PATH: `isRunning` needs the real `ps`.
const PATH_KEY = "PATH";
const REAL_PATH = process.env[PATH_KEY] ?? "";

describe.skipIf(WINDOWS)(`aborting ${POSIX_ONLY}`, SLOW, () => {
  const reason = new Error("the job was cancelled");
  let folder = "";
  let root = "";
  let controller: AbortController;

  beforeEach(() => {
    folder = makeRoot("forge-xcode-abort-");
    root = newProject(folder);
    controller = new AbortController();
  });

  afterEach(() => {
    vi.unstubAllEnvs();
    removeRoot(folder);
  });

  /** Aborts, and checks that the step ends with the signal's reason well before it would by itself. */
  async function abort(step: Promise<unknown>): Promise<void> {
    const started = Date.now();
    controller.abort(reason);
    await expect(step).rejects.toBe(reason);
    expect(Date.now() - started).toBeLessThan(20_000);
  }

  /** Checks that both processes of a tree ran and are gone. */
  async function treeGone(pids: number[]): Promise<void> {
    vi.stubEnv(PATH_KEY, REAL_PATH);
    expect(pids).toHaveLength(2);
    expect(await allGone(pids)).toBe(true);
  }

  it("stops the program, its children and the log of a step", async () => {
    const pidFile = join(folder, "slow.pid");
    const step = newBuilder(root, folder, { signal: controller.signal }).run(nodeArgv(treeCode(pidFile)));
    step.catch(() => {}); // awaited below; it must not count as unhandled before
    const pids = await treePids(pidFile, 30_000);
    expect(logsLeft(folder)).toHaveLength(1);
    await abort(step);
    await treeGone(pids);
    expect(logsLeft(folder)).toEqual([]);
  });

  it("stops a build with everything it started and goes no further", async () => {
    const fakes = new AppleFakes(folder);
    fakes.set({ hangs: { "xcodebuild -project": true } });
    const step = newBuilder(root, folder, { signal: controller.signal }).screenshot("ios");
    step.catch(() => {});
    const pids = await fakes.pids("hung");
    const calls = fakes.all().length;
    await abort(step);
    await treeGone(pids);
    expect(fakes.all()).toHaveLength(calls);
  });

  it("starts nothing when the signal is aborted already", async () => {
    const fakes = new AppleFakes(folder);
    controller.abort(reason);
    const builder = newBuilder(root, folder, { signal: controller.signal });
    await expect(builder.build("ios", "build")).rejects.toBe(reason);
    await expect(builder.releaseArchive("ios", 1)).rejects.toBe(reason);
    await expect(builder.screenshot("macos")).rejects.toBe(reason);
    // Trying to start this one would end with "not found" instead.
    await expect(builder.run(["forge-no-such-program"])).rejects.toBe(reason);
    await builder.close(); // no simulator to shut down
    expect(fakes.all()).toEqual([]);
    expect(logsLeft(folder)).toEqual([]);
  });

  it("still shuts down the simulators it started on close", async () => {
    const fakes = new AppleFakes(folder);
    fakes.set({ hangs: { "xcrun simctl bootstatus": true } });
    const builder = newBuilder(root, folder, { signal: controller.signal });
    const step = builder.screenshot("ios");
    step.catch(() => {});
    const pids = await fakes.pids("hung");
    await abort(step);
    expect(fakes.shutdowns()).toEqual([]);
    await builder.close();
    expect(fakes.shutdowns()).toEqual(["PHONE"]);
    await builder.close(); // once is enough
    expect(fakes.shutdowns()).toEqual(["PHONE"]);
    await treeGone(pids);
  });

  it("shuts down a simulator that was still booting", async () => {
    const fakes = new AppleFakes(folder);
    fakes.set({ hangs: { "xcrun simctl boot PHONE": true } });
    const builder = newBuilder(root, folder, { signal: controller.signal });
    const step = builder.screenshot("ios");
    step.catch(() => {});
    const pids = await fakes.pids("hung");
    await abort(step);
    await builder.close();
    expect(fakes.shutdowns()).toEqual(["PHONE"]);
    await treeGone(pids);
  });

  it("leaves a simulator running that did not boot because it ran before", async () => {
    const fakes = new AppleFakes(folder);
    fakes.set({ booted: true, hangs: { "xcrun simctl bootstatus": true } });
    const builder = newBuilder(root, folder, { signal: controller.signal });
    const step = builder.screenshot("ios");
    step.catch(() => {});
    const pids = await fakes.pids("hung");
    expect(fakes.simctl()).toContainEqual(["boot", "PHONE"]);
    await abort(step);
    await builder.close();
    expect(fakes.shutdowns()).toEqual([]);
    await treeGone(pids);
  });

  it("does not wait until the app on the simulator shows itself", async () => {
    const fakes = new AppleFakes(folder);
    const builder = newBuilder(root, folder, { signal: controller.signal, launchWaitS: 50 });
    const step = builder.screenshot("ios");
    step.catch(() => {});
    expect(await fakes.called("xcrun", "simctl", "launch")).toBe(true);
    await new Promise((resolve) => setTimeout(resolve, 300)); // simctl has ended by now, the wait has begun
    await abort(step);
    await builder.close();
    expect(fakes.shutdowns()).toEqual(["PHONE"]);
    expect(fakes.simctl().some(([verb]) => verb === "io")).toBe(false);
  });

  it("stops the Mac app and its children", async () => {
    const fakes = new AppleFakes(folder);
    const builder = newBuilder(root, folder, { signal: controller.signal, launchWaitS: 50 });
    const step = builder.screenshot("macos");
    step.catch(() => {});
    const pids = await fakes.pids("app");
    await abort(step);
    await treeGone(pids);
    expect(fakes.calls("screencapture")).toEqual([]);
    expect(existsSync(join(folder, "data", "shots", "macos.png"))).toBe(false);
  });
});
