// The local AppleBuilder (XcodeGen, xcodebuild, simctl) against fake Apple tools that log their calls: port of
// tests/test_xcode_builder.py, test by test. Parser, report, scheme and device choice and the argument lists are
// tested in core against golden data; what TypeScript adds is in the other xcode-builder-*.test.ts files.
import {
  existsSync,
  lstatSync,
  mkdirSync,
  readFileSync,
  rmSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { dirname, join } from "node:path";
import { AppleConfig, type AppleReleaseBuilder, isAppleReleaseBuilder } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { XcodeBuilder } from "../src/index.js";
import {
  AppleFakes,
  after,
  buildError,
  newBuilder,
  newProject,
  PNG,
  POSIX_ONLY,
  SLOW,
} from "./support/apple-tools.js";
import { makeRoot, removeRoot } from "./support/processes.js";

const WINDOWS = process.platform === "win32";

let folder = "";

beforeEach(() => {
  folder = makeRoot("forge-xcode-");
});

afterEach(() => {
  vi.unstubAllEnvs();
  removeRoot(folder);
});

describe.skipIf(WINDOWS)(`building ${POSIX_ONLY}`, SLOW, () => {
  let root = "";

  beforeEach(() => {
    root = newProject(folder);
  });

  it("generates the project and picks the platform's scheme", async () => {
    const fakes = new AppleFakes(folder);
    const result = await newBuilder(root, folder).build("ios", "build");
    expect([result.ok, result.scheme, result.issues]).toEqual([true, "Demo_iOS", []]);
    expect(fakes.calls("xcodegen")).toEqual([["generate", "--spec", "project.yml", "--quiet"]]);
    const [listing, build] = fakes.calls("xcodebuild");
    expect(fakes.calls("xcodebuild")).toHaveLength(2);
    expect(listing).toEqual(["-list", "-json", "-project", "Demo.xcodeproj"]);
    expect(build?.slice(0, 6)).toEqual([
      "-project",
      "Demo.xcodeproj",
      "-scheme",
      "Demo_iOS",
      "-destination",
      "generic/platform=iOS Simulator",
    ]);
    expect(build?.slice(-2)).toEqual(["build", "CODE_SIGNING_ALLOWED=NO"]);
    const mac = await newBuilder(root, folder).build("macos", "build");
    expect(mac.scheme).toBe("Demo_macOS");
    expect(fakes.calls("xcodebuild").at(-1)).toContain("platform=macOS");
  });

  it("lists each message of a failed build once", async () => {
    const fakes = new AppleFakes(folder);
    const source = join(root, "Sources", "ContentView.swift");
    const error = `${source}:12:5: error: cannot find 'foo' in scope`;
    const output = [
      error,
      `${source}:3:9: warning: variable 'x' was never used`,
      error,
      'error: Signing for "Demo" requires a development team.',
      "** BUILD FAILED **",
    ].join("\n");
    fakes.set({ output, exit: 65 });
    const result = await newBuilder(root, folder).build("ipados", "build", "Demo_iOS");
    expect([result.ok, result.platform]).toEqual([false, "ipados"]);
    expect(result.issues.map((i) => [i.severity, i.file, i.line])).toEqual([
      ["error", source, 12],
      ["warning", source, 3],
      ["error", "", 0],
    ]);
    expect(result.issues[0]?.message).toBe("cannot find 'foo' in scope");
    expect(result.log_tail.endsWith("** BUILD FAILED **")).toBe(true);
    expect(fakes.calls("xcodebuild")[0]?.[0]).not.toBe("-list"); // a given scheme needs no listing
  });

  it("runs tests on a simulator of the right family", async () => {
    const fakes = new AppleFakes(folder);
    const output = "Executed 3 tests, with 1 failure (0 unexpected) in 0.2 s\n** TEST FAILED **";
    fakes.set({ output, exit: 65 });
    // The configured Series 10 is not installed: the newest Apple Watch there is takes its place.
    const result = await newBuilder(root, folder).build("watchos", "test");
    expect([result.tests_run, result.tests_failed, result.scheme]).toEqual([3, 1, "Demo_watchOS"]);
    const test = fakes.calls("xcodebuild").at(-1);
    expect(test).toContain("platform=watchOS Simulator,id=WATCH");
    expect(test?.at(-2)).toBe("test");
    await newBuilder(root, folder).build("ios", "test");
    expect(fakes.calls("xcodebuild").at(-1)).toContain("platform=iOS Simulator,id=PHONE"); // newest runtime
  });

  it("leaves an archive unsigned and keeps it on the builder", async () => {
    const fakes = new AppleFakes(folder);
    const result = await newBuilder(root, folder).build("ios", "archive");
    const archive = join(folder, "data", "archives", "Demo_iOS-ios.xcarchive");
    expect([result.ok, result.artifact]).toEqual([true, archive]);
    expect(statSync(archive).isDirectory()).toBe(true);
    const call = fakes.calls("xcodebuild").at(-1);
    expect(call).toEqual(
      expect.arrayContaining(["generic/platform=iOS", "archive", "CODE_SIGNING_ALLOWED=NO"]),
    );
    expect(after(call, "-archivePath")).toBe(archive);
  });

  it("signs a Mac release archive ad hoc, with its build number", async () => {
    const fakes = new AppleFakes(folder);
    const result = await newBuilder(root, folder).releaseArchive("macos", 7);
    const archive = join(folder, "data", "archives", "Demo_macOS-macos-7.xcarchive");
    expect([result.ok, result.action, result.artifact]).toEqual([true, "archive", archive]);
    const call = fakes.calls("xcodebuild").at(-1);
    expect(call).toEqual(expect.arrayContaining(["generic/platform=macOS", "CURRENT_PROJECT_VERSION=7"]));
    // Signed ad hoc, not left unsigned: the entitlements (the Mac sandbox) live in the signature.
    expect(call).toContain("CODE_SIGN_IDENTITY=-");
    expect(call).not.toContain("CODE_SIGNING_ALLOWED=NO");
  });

  it("leaves an iPhone release archive unsigned for the export", async () => {
    const fakes = new AppleFakes(folder);
    const result = await newBuilder(root, folder).releaseArchive("ios", 8);
    expect(result.ok).toBe(true);
    expect(result.artifact.endsWith("-ios-8.xcarchive")).toBe(true);
    const call = fakes.calls("xcodebuild").at(-1);
    expect(call).toEqual(expect.arrayContaining(["generic/platform=iOS", "CURRENT_PROJECT_VERSION=8"]));
    // Apple's iOS and watchOS SDKs refuse ad hoc signatures; the export signs these archives.
    expect(call).toContain("CODE_SIGNING_ALLOWED=NO");
    expect(call).not.toContain("CODE_SIGN_IDENTITY=-");
  });

  it("says plainly what cannot work", async () => {
    new AppleFakes(folder, "xcodegen");
    const missing = await buildError(newBuilder(root, folder).build("ios", "build"));
    expect(missing.message).toBe("xcodegen not found");
    expect(missing.hint).toBe("brew install xcodegen");
    rmSync(join(root, "project.yml"));
    const none = await buildError(newBuilder(root, folder).build("ios", "build"));
    expect(none.message).toBe("no Xcode project here");
  });

  it("reports unclear schemes and devices", async () => {
    const fakes = new AppleFakes(folder);
    fakes.set({ schemes: ["Alpha", "Beta"] });
    const unclear = await buildError(newBuilder(root, folder).build("ios", "build"));
    expect(unclear.message).toBe("which scheme builds ios? found: Alpha, Beta");
    expect(unclear.hint).toContain("scheme");
    fakes.set({ devices: {} });
    const unknown = await buildError(newBuilder(root, folder).screenshot("ios", "iPhone 99"));
    expect(unknown.message).toBe("no iPhone simulator called 'iPhone 99'");
  });

  it("says so without Xcode", async () => {
    const plain = join(folder, "Plain");
    mkdirSync(join(plain, "Demo.xcodeproj"), { recursive: true });
    vi.stubEnv("PATH", folder); // no Apple tools at all
    const missing = await buildError(newBuilder(plain, folder).build("macos", "build", "Demo"));
    expect(missing.message).toBe("xcodebuild not found");
    expect(missing.hint).toContain("Xcode");
  });
});

describe.skipIf(WINDOWS)(`screenshots ${POSIX_ONLY}`, SLOW, () => {
  let root = "";

  beforeEach(() => {
    root = newProject(folder);
  });

  it("builds, boots, installs and launches for a simulator's picture", async () => {
    const fakes = new AppleFakes(folder);
    fakes.set({ booted: true }); // already running: that is fine
    const screen = await newBuilder(root, folder).screenshot("ipados", undefined, true);
    expect([screen.device, screen.dark]).toEqual(["iPad Air 11-inch (M2)", true]);
    expect(Buffer.from(screen.image.data_b64, "base64")).toEqual(PNG);
    expect(screen.image.media_type).toBe("image/png");
    const products = join(folder, "data", "DerivedData", "Build", "Products", "Debug-iphonesimulator");
    // Python's test checks that these calls are there; their order is Python's code (port note, A2).
    expect(fakes.simctl()).toEqual([
      ["list", "devices", "available", "--json"],
      ["boot", "TABLET"],
      ["bootstatus", "TABLET", "-b"],
      ["ui", "TABLET", "appearance", "dark"],
      ["install", "TABLET", join(products, "Demo.app")],
      ["launch", "--terminate-running-process", "TABLET", "com.example.demo"],
      ["io", "TABLET", "screenshot", "--type=png", join(folder, "data", "shots", "ipados-TABLET.png")],
    ]);
    // Built for any simulator first (Xcode need not know the device), then booted.
    const order = fakes.all();
    const build = order.findIndex(([tool, first]) => tool === "xcodebuild" && first !== "-list");
    expect(build).toBeGreaterThan(-1);
    expect(build).toBeLessThan(order.findIndex((call) => call[2] === "boot"));
    expect(fakes.calls("xcodebuild").at(-1)).toContain("generic/platform=iOS Simulator");
  });

  it("shuts down the simulators Forge started, and only those", async () => {
    const fakes = new AppleFakes(folder);
    const apple = newBuilder(root, folder);
    await apple.screenshot("ios");
    await apple.screenshot("ipados"); // one simulator at a time: the iPhone goes first
    expect(fakes.shutdowns()).toEqual(["PHONE"]);
    await apple.screenshot("ipados", undefined, true); // the same device stays up
    await apple.close();
    expect(fakes.shutdowns()).toEqual(["PHONE", "TABLET"]);
    fakes.set({ booted: true }); // running before Forge came: Forge leaves it running
    const other = newBuilder(root, folder);
    await other.screenshot("watchos");
    await other.close();
    expect(fakes.shutdowns()).toEqual(["PHONE", "TABLET"]);
  });

  it("takes a Watch picture always dark", async () => {
    const fakes = new AppleFakes(folder);
    const screen = await newBuilder(root, folder).screenshot("watchos");
    expect([screen.device, screen.dark]).toEqual(["Apple Watch Series 9 (45mm)", true]);
    expect(fakes.simctl().some(([verb]) => verb === "ui")).toBe(false); // it has no light appearance
  });

  it("starts a Mac app in its appearance and stops it", async () => {
    const fakes = new AppleFakes(folder);
    // Python waits 2 s for the app to start; here the fake camera waits until the app runs.
    const screen = await newBuilder(root, folder, { launchWaitS: 0.1 }).screenshot("macos", undefined, true);
    expect([screen.device, screen.dark]).toEqual(["Mac", true]);
    expect(Buffer.from(screen.image.data_b64, "base64")).toEqual(PNG);
    expect(fakes.calls("screencapture")).toEqual([["-x", join(folder, "data", "shots", "macos.png")]]);
    expect(fakes.calls("app")).toEqual([["-AppleInterfaceStyle", "Dark"]]);
    const [pid = 0] = await fakes.pids("app");
    expect(pid).toBeGreaterThan(0);
    expect(() => process.kill(pid, 0)).toThrow("ESRCH"); // stopped and reaped once the picture is taken
  });

  it("reports a picture that was not written (addendum 5)", async () => {
    const fakes = new AppleFakes(folder);
    fakes.set({ no_png: true });
    const apple = newBuilder(root, folder, { launchWaitS: 0.1 });
    expect((await buildError(apple.screenshot("ios"))).message).toBe("the screenshot was not written");
    expect((await buildError(apple.screenshot("macos"))).message).toBe("the screenshot was not written");
    expect([fakes.calls("screencapture").length, fakes.simctl().at(-1)?.[0]]).toEqual([1, "io"]);
    const [pid = 0] = await fakes.pids("app");
    expect(() => process.kill(pid, 0)).toThrow("ESRCH"); // the Mac app was stopped all the same
  });

  describe.each([
    ["ios", "ios-PHONE.png"],
    ["macos", "macos.png"],
  ] as const)("an older picture for %s", (platform, name) => {
    let picture = "";
    const target = (): string => join(folder, "target.png");

    beforeEach(() => {
      picture = join(folder, "data", "shots", name);
      mkdirSync(dirname(picture), { recursive: true });
    });

    /** Takes a picture that the tool does not write, and checks what the step says. */
    async function missing(): Promise<void> {
      new AppleFakes(folder).set({ no_png: true });
      const step = newBuilder(root, folder, { launchWaitS: 0.1 }).screenshot(platform);
      expect((await buildError(step)).message).toBe("the screenshot was not written");
    }

    it("is never shown as the new one", async () => {
      writeFileSync(picture, "old");
      await missing();
      expect(existsSync(picture)).toBe(false);
    });

    it("is removed as a link, not its target", async () => {
      writeFileSync(target(), "old");
      symlinkSync(target(), picture);
      await missing();
      expect(lstatSync(picture, { throwIfNoEntry: false })).toBeUndefined();
      expect(readFileSync(target(), "utf8")).toBe("old");
    });

    it("is not written through when it is a link to nothing", async () => {
      new AppleFakes(folder);
      symlinkSync(target(), picture);
      const { image } = await newBuilder(root, folder, { launchWaitS: 0.1 }).screenshot(platform);
      expect(image.data_b64).toBe(PNG.toString("base64"));
      expect(lstatSync(picture).isFile()).toBe(true);
      expect(existsSync(target())).toBe(false);
    });
  });

  it("reports a Mac app that quits at once", async () => {
    const fakes = new AppleFakes(folder);
    fakes.set({ app_crashes: true });
    const quitEarly = await buildError(newBuilder(root, folder, { launchWaitS: 50 }).screenshot("macos"));
    expect(quitEarly.message).toBe(
      "the app quit right after it started (exit code 1): Fatal error: no window",
    );
    expect(fakes.calls("screencapture")).toEqual([]);
  });
});

describe("the builder itself", () => {
  it("has a default data folder per project", () => {
    vi.stubEnv("FORGE_HOME", folder);
    const one = new XcodeBuilder(join(folder, "a"), AppleConfig.parse({}));
    const two = new XcodeBuilder(join(folder, "b"), AppleConfig.parse({}));
    expect(one.data).not.toBe(two.data);
    expect([dirname(one.data), dirname(two.data)]).toEqual([join(folder, "apple"), join(folder, "apple")]);
  });

  it("names that folder by 12 characters of the project's hash, as Python does (A7)", () => {
    vi.stubEnv("FORGE_HOME", folder);
    // hashlib.sha256(b"/p/Demo").hexdigest()[:12]
    expect(new XcodeBuilder("/p/Demo", AppleConfig.parse({})).data).toBe(
      join(folder, "apple", "191f17eb2ea1"),
    );
  });

  it("is an AppleReleaseBuilder, which a builder without releaseArchive is not (decision 7)", () => {
    const builder: AppleReleaseBuilder = newBuilder(join(folder, "a"), folder);
    expect(isAppleReleaseBuilder(builder)).toBe(true);
    const plain = { build: vi.fn(), screenshot: vi.fn(), close: vi.fn() };
    expect(isAppleReleaseBuilder(plain)).toBe(false);
  });
});
