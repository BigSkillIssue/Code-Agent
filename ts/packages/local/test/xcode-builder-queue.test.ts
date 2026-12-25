// The steps of one builder run one after the other (decisions A1 and A3 of docs/umbau/review-phase2.md): two calls
// at once, or a close() while a simulator boots, must neither leave a simulator running nor mix up pictures. The
// fake simctl keeps the state of its simulators, and one boots on when its simctl is stopped.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AppleFakes, newBuilder, newProject, PNG, POSIX_ONLY, SLOW } from "./support/apple-tools.js";
import { makeRoot, removeRoot, waitFor } from "./support/processes.js";

const WINDOWS = process.platform === "win32";
const PHONE = "iPhone 16";
const TABLET = "iPad Air 11-inch (M2)";

describe.skipIf(WINDOWS)(`the queue of a builder ${POSIX_ONLY}`, SLOW, () => {
  const reason = new Error("the job was cancelled");
  let folder = "";
  let root = "";
  let fakes: AppleFakes;

  beforeEach(() => {
    folder = makeRoot("forge-xcode-queue-");
    root = newProject(folder);
    fakes = new AppleFakes(folder);
  });

  afterEach(() => {
    vi.unstubAllEnvs();
    removeRoot(folder);
  });

  /** The programs that ran, each by its first words: enough to see the steps and their order. */
  const programs = (): string[] =>
    fakes.all().map(([tool, first, second]) => {
      const action = tool === "xcodebuild" && first !== "-list" ? "build" : first;
      return [tool, tool === "xcrun" ? second : action].join(" ");
    });

  const BUILD = ["xcodegen generate", "xcodebuild -list", "xcodebuild build"];

  /** Lets what was just called get as far as it can in a moment. */
  const moment = (): Promise<void> => new Promise((resolve) => setTimeout(resolve, 400));

  it("lets close() wait for a picture whose simulator is booting", async () => {
    fakes.set({ boot_ms: 700 });
    const builder = newBuilder(root, folder);
    const picture = builder.screenshot("ios");
    picture.catch(() => {});
    expect(await fakes.called("xcrun", "simctl", "boot")).toBe(true);
    await builder.close();
    expect(fakes.running()).toEqual([]);
    expect((await picture).device).toBe(PHONE);
    expect(fakes.running()).toEqual([]);
    expect(fakes.simctl().slice(-2)).toEqual([expect.arrayContaining(["io"]), ["shutdown", "PHONE"]]);
  });

  it("takes two pictures at once one after the other, and close() leaves nothing running", async () => {
    fakes.set({ boot_ms: 300 });
    const builder = newBuilder(root, folder);
    const pictures = Promise.all([builder.screenshot("ios"), builder.screenshot("ipados")]);
    pictures.catch(() => {});
    await builder.close(); // called at once: it waits for both
    expect(fakes.running()).toEqual([]);
    expect((await pictures).map(({ device }) => device)).toEqual([PHONE, TABLET]);
    const steps = fakes.simctl().filter(([verb]) => ["boot", "io", "shutdown"].includes(verb ?? ""));
    expect(steps.map(([verb, udid]) => `${verb} ${udid}`)).toEqual([
      "boot PHONE",
      "io PHONE",
      "shutdown PHONE",
      "boot TABLET",
      "io TABLET",
      "shutdown TABLET",
    ]);
    expect(fakes.running()).toEqual([]);
  });

  it("shuts each simulator down once, however often it is closed", async () => {
    fakes.set({ delays: { "xcrun simctl shutdown": 300 } });
    const builder = newBuilder(root, folder);
    await builder.screenshot("ios");
    await Promise.all([builder.close(), builder.close()]);
    await builder.close();
    expect(fakes.shutdowns()).toEqual(["PHONE"]);
    expect(fakes.running()).toEqual([]);
  });

  it("runs builds and archives one after the other, in the order of the calls", async () => {
    const builder = newBuilder(root, folder);
    const ends: string[] = [];
    await Promise.all([
      builder.build("ios", "build").then(() => ends.push("build")),
      builder.releaseArchive("ios", 7).then(() => ends.push("release")),
      builder.build("macos", "build").then(() => ends.push("mac")),
    ]);
    expect(programs()).toEqual([...BUILD, ...BUILD, ...BUILD]);
    expect(ends).toEqual(["build", "release", "mac"]);
    const [, archive] = fakes.calls("xcodebuild").filter(([first]) => first !== "-list");
    expect(archive).toContain("CURRENT_PROJECT_VERSION=7");
  });

  it("goes on after a call that failed", async () => {
    const builder = newBuilder(root, folder);
    const missing = builder.screenshot("ios", "iPhone 99");
    const refused = builder.build("ios", "build", "-quiet");
    const [first, second, third] = await Promise.allSettled([
      missing,
      refused,
      builder.build("ios", "build"),
    ]);
    expect(first).toMatchObject({ reason: { message: "no iPhone simulator called 'iPhone 99'" } });
    expect(second).toMatchObject({ reason: { message: "a scheme may not start with a dash: '-quiet'" } });
    expect(third).toMatchObject({ value: { ok: true } });
    expect(programs()).toEqual(["xcrun list", "xcodegen generate", ...BUILD]);
  });

  it("ends a waiting call at once when it is aborted, without starting a program", async () => {
    const controller = new AbortController();
    const builder = newBuilder(root, folder, { signal: controller.signal });
    await builder.screenshot("ios");
    // close() ignores the abort, so the next call waits for as long as the shutdown takes.
    fakes.set({ delays: { "xcrun simctl shutdown": 3000 } });
    let closed = false;
    const closing = builder.close().then(() => {
      closed = true;
    });
    expect(await fakes.called("xcrun", "simctl", "shutdown")).toBe(true);
    const calls = fakes.all().length;
    const waiting = [
      builder.build("ios", "build"),
      builder.releaseArchive("ios", 1),
      builder.screenshot("macos"),
    ];
    for (const step of waiting) {
      step.catch(() => {});
    }
    await moment();
    controller.abort(reason);
    for (const step of waiting) {
      await expect(step).rejects.toBe(reason);
    }
    const again = builder.close(); // behind the first one still, although the calls between them are gone
    expect(closed).toBe(false);
    await Promise.all([closing, again]);
    expect(fakes.all()).toHaveLength(calls);
    expect(fakes.running()).toEqual([]);
  });

  it("starts nothing for the calls that wait behind an aborted one", async () => {
    fakes.set({ hangs: { "xcodebuild -project": true } });
    const controller = new AbortController();
    const builder = newBuilder(root, folder, { signal: controller.signal });
    const steps = [builder.build("ios", "build"), builder.screenshot("ios"), builder.build("macos", "build")];
    for (const step of steps) {
      step.catch(() => {});
    }
    await fakes.pids("hung");
    await moment();
    controller.abort(reason);
    for (const step of steps) {
      await expect(step).rejects.toBe(reason);
    }
    await builder.close();
    expect(programs()).toEqual(BUILD);
  });

  it("lets close() wait for an aborted picture, too, and then shuts its simulator down", async () => {
    fakes.set({ hangs: { "xcrun simctl bootstatus": true } });
    const controller = new AbortController();
    const builder = newBuilder(root, folder, { signal: controller.signal });
    const picture = builder.screenshot("ios");
    picture.catch(() => {});
    await fakes.pids("hung");
    const closing = builder.close();
    await moment();
    expect(fakes.shutdowns()).toEqual([]);
    controller.abort(reason);
    await expect(picture).rejects.toBe(reason);
    await closing;
    expect(fakes.shutdowns()).toEqual(["PHONE"]);
    expect(fakes.running()).toEqual([]);
  });

  it("gives each of two Mac pictures its own appearance (A3)", async () => {
    fakes.set({ show_apps: true });
    const builder = newBuilder(root, folder, { launchWaitS: 0.1 });
    const screens = await Promise.all([
      builder.screenshot("macos", undefined, true),
      builder.screenshot("macos", undefined, false),
    ]);
    const shown = screens.map(({ image }) => Buffer.from(image.data_b64, "base64").subarray(PNG.length));
    expect(shown.map(String)).toEqual(["Dark", "Light"]);
    expect(screens.map(({ dark }) => dark)).toEqual([true, false]);
    expect(await waitFor(() => fakes.calls("app").length === 2)).toBe(true);
  });
});
