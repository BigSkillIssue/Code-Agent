// What the builder refuses although Python passed it on (decisions 5 and 8 of docs/umbau/u41bc-port-note.md):
// answers of the Apple tools that are no JSON, and names from the project that would leave a folder or be read as
// an option. The project is somebody else's code.
import { existsSync, mkdirSync, readdirSync } from "node:fs";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  AppleFakes,
  after,
  buildError,
  type FakeState,
  newBuilder,
  newProject,
  POSIX_ONLY,
  SLOW,
  simulator,
} from "./support/apple-tools.js";
import { makeRoot, removeRoot } from "./support/processes.js";

const WINDOWS = process.platform === "win32";

describe.skipIf(WINDOWS)(`checks ${POSIX_ONLY}`, SLOW, () => {
  let folder = "";
  let root = "";
  let fakes: AppleFakes;

  beforeEach(() => {
    folder = makeRoot("forge-xcode-checks-");
    root = newProject(folder);
    fakes = new AppleFakes(folder);
  });

  afterEach(() => {
    vi.unstubAllEnvs();
    removeRoot(folder);
  });

  /** The simctl verbs called so far. */
  const verbs = (): (string | undefined)[] => fakes.simctl().map(([verb]) => verb);

  /** The xcodebuild calls that are no listing. */
  const builds = (): string[][] => fakes.calls("xcodebuild").filter(([first]) => first !== "-list");

  it.each([
    ["text", "xcode-select: note: no tools\nmore", "xcode-select: note: no tools"],
    ["JSON that is no object", "[]\n", "[]"],
    ["a long line", "\u{1f34e}".repeat(400), "\u{1f34e}".repeat(300)],
  ])("reports %s instead of a list of schemes", async (_what, output, shown) => {
    fakes.set({ answers: { "xcodebuild -list": { output } } });
    const error = await buildError(newBuilder(root, folder).build("ios", "build"));
    expect(error.message).toBe(`xcodebuild -list did not print JSON: ${shown}`);
    expect(builds()).toEqual([]);
  });

  it("reports text instead of a list of simulators", async () => {
    fakes.set({ answers: { "xcrun simctl list": { output: "\nCoreSimulator is updating\n{}\n" } } });
    const error = await buildError(newBuilder(root, folder).screenshot("ios"));
    expect(error.message).toBe("xcrun simctl list did not print JSON: CoreSimulator is updating");
    expect(builds()).toEqual([]);
  });

  it("reads JSON next to warnings on stderr", async () => {
    // Python reads both streams together, so a warning like Xcode's breaks the JSON (addendum 3).
    const warning = "2026-12-25 10:00:00.123 xcodebuild[1:2] [MT] IDERunDestination: Supported platforms\n";
    fakes.set({ warnings: { "xcodebuild -list": warning, "xcrun simctl list": warning } });
    const result = await newBuilder(root, folder).build("ios", "test");
    expect([result.ok, result.scheme]).toEqual([true, "Demo_iOS"]);
    expect(builds().at(-1)).toContain("platform=iOS Simulator,id=PHONE");
    expect(result.log_tail).toBe("** BUILD SUCCEEDED **");
  });

  it("shows stderr when a list fails or is empty", async () => {
    const listing = (exit: number): FakeState => ({
      warnings: { "xcodebuild -list": "note\nxcodebuild: error: no such project\n" },
      answers: { "xcodebuild -list": { output: exit === 0 ? "" : '{"project": {}}\n', exit } },
    });
    fakes.set(listing(70));
    const failed = await buildError(newBuilder(root, folder).build("ios", "build"));
    expect(failed.message).toBe("xcodebuild -list -json failed: xcodebuild: error: no such project");
    fakes.set(listing(0));
    const empty = await buildError(newBuilder(root, folder).build("ios", "build"));
    expect(empty.message).toBe("xcodebuild -list did not print JSON: note");
  });

  it("takes no output at all as an empty list, as Python does", async () => {
    fakes.set({ answers: { "xcodebuild -list": { output: "" }, "xcrun simctl list": { output: "" } } });
    const schemes = await buildError(newBuilder(root, folder).build("ios", "build"));
    expect(schemes.message).toBe("which scheme builds ios? found: none");
    const devices = await buildError(newBuilder(root, folder).screenshot("ios"));
    expect(devices.message).toBe("no iPhone simulator is installed");
  });

  it.each([
    ["Team/Demo_iOS", "Team_Demo_iOS"],
    ["../../Demo", ".._.._Demo"],
    ["My App (iOS)+1.0-b", "My App (iOS)+1.0-b"],
  ])("keeps the archive of scheme %s in the archives folder", async (scheme, name) => {
    const archives = join(folder, "data", "archives");
    const archived = await newBuilder(root, folder).build("ios", "archive", scheme);
    expect(archived.artifact).toBe(join(archives, `${name}-ios.xcarchive`));
    const released = await newBuilder(root, folder).releaseArchive("macos", 3, scheme);
    expect(released.artifact).toBe(join(archives, `${name}-macos-3.xcarchive`));
    expect(readdirSync(archives).sort()).toEqual([`${name}-ios.xcarchive`, `${name}-macos-3.xcarchive`]);
    // Xcode and the result still get the scheme's real name.
    expect(builds().map((call) => after(call, "-scheme"))).toEqual([scheme, scheme]);
    expect([archived.scheme, released.scheme]).toEqual([scheme, scheme]);
  });

  it("refuses a scheme that would be read as an option, given or listed", async () => {
    const builder = newBuilder(root, folder);
    const message = "a scheme may not start with a dash: '-quiet_iOS'";
    expect((await buildError(builder.build("ios", "build", "-quiet_iOS"))).message).toBe(message);
    expect((await buildError(builder.releaseArchive("ios", 1, "-quiet_iOS"))).message).toBe(message);
    fakes.set({ schemes: ["-quiet_iOS"] });
    expect((await buildError(builder.build("ios", "test"))).message).toBe(message);
    expect((await buildError(builder.screenshot("ios"))).message).toBe(message);
    expect(builds()).toEqual([]);
  });

  it("refuses a project that would be read as an option (A8 of docs/umbau/review-phase2.md)", async () => {
    mkdirSync(join(root, "-quiet.xcodeproj"));
    const builder = newBuilder(root, folder);
    const message = "a project may not start with a dash: '-quiet.xcodeproj'";
    expect((await buildError(builder.build("ios", "build"))).message).toBe(message);
    expect((await buildError(builder.releaseArchive("ios", 1))).message).toBe(message);
    expect((await buildError(builder.screenshot("macos"))).message).toBe(message);
    expect(fakes.calls("xcodebuild")).toEqual([]);
  });

  it.each(["-com.example.demo", "com.example/demo", "com example", ""])(
    "refuses the bundle ID %j",
    async (bundleId) => {
      fakes.set({ bundle_id: bundleId });
      const error = await buildError(newBuilder(root, folder).screenshot("ios"));
      expect(error.message).toBe(`the app's CFBundleIdentifier is no bundle ID: '${bundleId}'`);
      expect(verbs()).toEqual(["list"]);
    },
  );

  it.each(["../../../../bin/xcrun", "sub/Demo", "-Demo", "..", ""])(
    "refuses the Mac app's program %j",
    async (executable) => {
      fakes.set({ answers: { "plutil -extract CFBundleExecutable": { output: `${executable}\n` } } });
      const error = await buildError(newBuilder(root, folder).screenshot("macos"));
      expect(error.message).toBe(`the app's CFBundleExecutable is no file name: '${executable}'`);
      expect(fakes.calls("app")).toEqual([]);
      expect(fakes.calls("xcrun")).toEqual([]);
      expect(fakes.calls("screencapture")).toEqual([]);
    },
  );

  it("starts a Mac app whose program has a space in its name", async () => {
    fakes.set({ executable: "My Demo" });
    await newBuilder(root, folder, { launchWaitS: 0.1 }).screenshot("macos");
    expect(fakes.calls("app")).toEqual([["-AppleInterfaceStyle", "Light"]]);
  });

  it.each(["../../PHONE", "-b", "a b", ""])("refuses the simulator UDID %j", async (udid) => {
    fakes.set({
      devices: { "com.apple.CoreSimulator.SimRuntime.iOS-18-2": [simulator("iPhone 16", udid)] },
    });
    const message = `simctl listed a simulator with a strange UDID: '${udid}'`;
    expect((await buildError(newBuilder(root, folder).screenshot("ios"))).message).toBe(message);
    expect((await buildError(newBuilder(root, folder).build("ios", "test"))).message).toBe(message);
    expect(verbs()).toEqual(["list", "list"]);
    expect(builds()).toEqual([]);
    expect(existsSync(join(folder, "data", "shots"))).toBe(false);
  });
});
