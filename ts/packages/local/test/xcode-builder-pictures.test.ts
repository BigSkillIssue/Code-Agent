// What a picture shows and what may lie in its place: decisions A5, A7 and A8 of docs/umbau/review-phase2.md. The
// builds and the project's own scripts write into the same data folder, so anything can be there.
import {
  existsSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  AppleFakes,
  buildError,
  newBuilder,
  newProject,
  PNG,
  POSIX_ONLY,
  SLOW,
} from "./support/apple-tools.js";
import { makeRoot, removeRoot } from "./support/processes.js";

const WINDOWS = process.platform === "win32";
const MIB = 1024 * 1024;

describe.skipIf(WINDOWS)(`pictures ${POSIX_ONLY}`, SLOW, () => {
  let folder = "";
  let root = "";
  let fakes: AppleFakes;

  beforeEach(() => {
    folder = makeRoot("forge-xcode-pictures-");
    root = newProject(folder);
    fakes = new AppleFakes(folder);
  });

  afterEach(() => {
    vi.unstubAllEnvs();
    removeRoot(folder);
  });

  /** A folder of DerivedData with the apps of one kind of build. */
  const products = (kind: string): string => join(folder, "data", "DerivedData", "Build", "Products", kind);

  describe("the app in the picture (A5)", () => {
    it.each([
      ["ios", "Debug-iphonesimulator"],
      ["watchos", "Debug-watchsimulator"],
      ["macos", "Debug"],
    ] as const)("is the one just built after a renaming, on %s", async (platform, kind) => {
      const builder = newBuilder(root, folder, { launchWaitS: 0.1 });
      await builder.screenshot(platform);
      fakes.set({ app_name: "Renamed" }); // sorts after "Demo"
      await builder.screenshot(platform);
      const read = fakes.calls("plutil").map((call) => call.at(-1) ?? "");
      expect(read).toHaveLength(2);
      expect(read[0]).toContain(join(products(kind), "Demo.app"));
      expect(read[1]).toContain(join(products(kind), "Renamed.app"));
      expect(readdirSync(products(kind)).sort()).toEqual(["DemoTests.xctest", "Renamed.app"]);
      if (platform !== "macos") {
        const installed = fakes.simctl().filter(([verb]) => verb === "install");
        expect(installed.at(-1)?.at(-1)).toBe(join(products(kind), "Renamed.app"));
      }
    });

    it("is never an old one when the build makes none", async () => {
      const builder = newBuilder(root, folder);
      await builder.screenshot("ios");
      fakes.set({ no_app: true });
      const error = await buildError(builder.screenshot("ios"));
      expect(error.message).toBe(`the build made no app in ${products("Debug-iphonesimulator")}`);
    });

    it("takes nothing else away: other products, other platforms, other builds", async () => {
      const builder = newBuilder(root, folder, { launchWaitS: 0.1 });
      await builder.build("macos", "build");
      await builder.build("ios", "build");
      const kept = join(products("Debug-iphonesimulator"), "Demo.swiftmodule");
      writeFileSync(kept, "kept"); // Xcode builds only what changed
      fakes.set({ app_name: "Renamed" });
      await builder.build("ios", "build");
      expect(readdirSync(products("Debug-iphonesimulator"))).toContain("Demo.app");
      await builder.screenshot("ios");
      expect(readdirSync(products("Debug-iphonesimulator")).sort()).toEqual([
        "Demo.swiftmodule",
        "DemoTests.xctest",
        "Renamed.app",
      ]);
      expect(readFileSync(kept, "utf8")).toBe("kept");
      expect(readdirSync(products("Debug"))).toContain("Demo.app");
    });

    it("leaves the target of a link alone, be it an app or the products folder", async () => {
      const outside = join(folder, "Applications");
      mkdirSync(join(outside, "Other.app"), { recursive: true });
      writeFileSync(join(outside, "Other.app", "file"), "mine");
      mkdirSync(products("Debug-watchsimulator"), { recursive: true });
      symlinkSync(join(outside, "Other.app"), join(products("Debug-watchsimulator"), "Old.app"));
      symlinkSync(outside, products("Debug-iphonesimulator"));
      const builder = newBuilder(root, folder);
      await builder.screenshot("watchos");
      expect(readdirSync(products("Debug-watchsimulator")).sort()).toEqual(["Demo.app", "DemoTests.xctest"]);
      await builder.screenshot("ios").catch(() => {}); // whether it works is left open
      expect(readFileSync(join(outside, "Other.app", "file"), "utf8")).toBe("mine");
    });
  });

  describe.each([
    ["ios", "ios-PHONE.png"],
    ["macos", "macos.png"],
  ] as const)("the picture's place on %s (A7, A8)", (platform, name) => {
    const place = (): string => join(folder, "data", "shots", name);
    const take = () => newBuilder(root, folder, { launchWaitS: 0.1 }).screenshot(platform);

    it("is cleared of a folder with something in it", async () => {
      mkdirSync(join(place(), "sub"), { recursive: true });
      writeFileSync(join(place(), "sub", "file"), "x");
      const { image } = await take();
      expect(image.data_b64).toBe(PNG.toString("base64"));
      expect(statSync(place()).isFile()).toBe(true);
    });

    // Opening a pipe nobody writes to would wait for ever.
    it.each(["pipe", "folder"] as const)(
      "has no picture when the tool leaves a %s there",
      async (picture) => {
        fakes.set({ picture });
        expect((await buildError(take())).message).toBe("the screenshot was not written");
        expect(existsSync(place())).toBe(true);
      },
    );

    it("takes no picture over 50 MB, and does not read it", async () => {
      // A hole in the file: Node would refuse to read 5 GB at once with an error of its own.
      fakes.set({ picture: { bytes: 5 * 1024 * MIB } });
      expect((await buildError(take())).message).toBe("the screenshot is larger than 50 MB");
      fakes.set({ picture: { bytes: 50 * MIB + 1 } });
      expect((await buildError(take())).message).toBe("the screenshot is larger than 50 MB");
    });
  });

  it("may be 50 MB large (A8)", async () => {
    fakes.set({ picture: { bytes: 50 * MIB } });
    const { image } = await newBuilder(root, folder).screenshot("ios");
    expect(Buffer.byteLength(image.data_b64, "base64")).toBe(50 * MIB);
  });

  describe("the Mac app (A7)", () => {
    it("gets a new log for each picture in the same data folder", async () => {
      const log = join(folder, "data", "shots", "macos.log");
      for (const dark of [true, false]) {
        const builder = newBuilder(root, folder, { launchWaitS: 0.1 });
        expect((await builder.screenshot("macos", undefined, dark)).dark).toBe(dark);
        expect([statSync(log).size, statSync(log).mode & 0o777]).toEqual([0, 0o600]);
        writeFileSync(log, "from the last time");
      }
      expect(fakes.calls("app")).toHaveLength(2);
    });

    it("has ten seconds to quit by itself", async () => {
      fakes.set({ app_quit_ms: 6500 }); // longer than the five seconds other programs get
      await newBuilder(root, folder, { launchWaitS: 0.1 }).screenshot("macos");
      expect(existsSync(join(folder, "app.saved"))).toBe(true);
    });

    it("is reported when it cannot be started", async () => {
      fakes.set({ app_mode: 0o644 });
      const error = await buildError(newBuilder(root, folder).screenshot("macos"));
      expect(error.message).toBe("the app could not be started: EACCES");
    });
  });
});
