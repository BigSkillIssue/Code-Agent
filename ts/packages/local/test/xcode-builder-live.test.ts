// The app of `forge apple new` (writeAppleApp) and a product's Apple app (writeApp), built, tested, archived and
// photographed with a real Xcode: port of tests/apple/test_xcode_live.py, test by test. It runs only on macOS with
// FORGE_APPLE_LIVE=1 (CI's `apple` job): it needs Xcode, XcodeGen and minutes, and the gate runs on macOS, too.
// With APPLE_SHOTS_DIR set, the screenshots are saved there for a person to look at.
import { execFileSync, spawnSync } from "node:child_process";
import { mkdirSync, readdirSync, statSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { AppleConfig, type ApplePlatform, buildReport, writeApp, writeAppleApp } from "@forge/core";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { XcodeBuilder } from "../src/index.js";
import { makeRoot, removeRoot } from "./support/processes.js";

const LIVE_KEY = "FORGE_APPLE_LIVE";
const SHOTS_KEY = "APPLE_SHOTS_DIR";
const LIVE = process.platform === "darwin" && process.env[LIVE_KEY] === "1";
const MINUTE = 60_000;
const LONG = { timeout: 40 * MINUTE };

/** One DerivedData per app: later builds reuse what earlier ones made. A step that hangs ends after 15 min. */
function builder(app: string): XcodeBuilder {
  const cfg = AppleConfig.parse({ timeout_s: 900 });
  return new XcodeBuilder(app, cfg, { dataDir: join(dirname(app), "data"), launchWaitS: 8 });
}

/** The one app in an archive. */
function archivedApp(archive: string): string {
  const applications = join(archive, "Products", "Applications");
  const apps = readdirSync(applications).filter((name) => name.endsWith(".app"));
  expect(apps).toHaveLength(1);
  return join(applications, apps[0] ?? "");
}

/** The build number in an Info.plist. */
function bundleVersion(plist: string): string {
  const argv = ["-extract", "CFBundleVersion", "raw", "-o", "-", plist];
  return execFileSync("plutil", argv, { encoding: "utf8" }).trim();
}

/** True for an existing folder. */
function isFolder(path: string): boolean {
  return statSync(path, { throwIfNoEntry: false })?.isDirectory() ?? false;
}

describe.skipIf(!LIVE)("the app of forge apple new, live (needs macOS and FORGE_APPLE_LIVE=1)", LONG, () => {
  let home = "";
  let app = "";

  beforeAll(async () => {
    home = makeRoot("forge-apple-live-");
    app = join(home, "Tally");
    await writeAppleApp(app, "Tally", "com.example.tally");
  });

  afterAll(() => {
    if (home) {
      removeRoot(home);
    }
  });

  it.each<ApplePlatform>(["ios", "macos", "watchos"])("builds without warnings for %s", async (platform) => {
    const result = await builder(app).build(platform, "build");
    expect([result.ok, result.issues], buildReport(result, app)).toEqual([true, []]);
  });

  it.each<ApplePlatform>(["ios", "macos"])("passes its unit tests on %s", async (platform) => {
    const result = await builder(app).build(platform, "test");
    expect(result.ok, buildReport(result, app)).toBe(true);
    expect([result.tests_run, result.tests_failed]).toEqual([2, 0]);
  });

  it("carries the Watch app in the iPhone archive", async () => {
    const result = await builder(app).build("ios", "archive");
    expect(result.ok, buildReport(result, app)).toBe(true);
    const bundle = archivedApp(result.artifact);
    expect(bundle.endsWith("/Tally.app")).toBe(true);
    expect(isFolder(join(bundle, "Watch", "TallyWatch.app"))).toBe(true);
  });

  it.each<[ApplePlatform, boolean]>([
    ["ios", false],
    ["ipados", true],
    ["watchos", true],
    ["macos", false],
  ])("takes a picture on %s (dark: %s)", async (platform, dark) => {
    const apple = builder(app);
    // Its simulator goes down before the next device starts.
    const screen = await apple.screenshot(platform, undefined, dark).finally(() => apple.close());
    const data = Buffer.from(screen.image.data_b64, "base64");
    expect(data.subarray(0, 8).toString("latin1"), screen.device).toBe("\x89PNG\r\n\x1a\n");
    expect(data.length, screen.device).toBeGreaterThan(2000);
    const shots = process.env[SHOTS_KEY];
    if (shots) {
      mkdirSync(shots, { recursive: true });
      writeFileSync(join(shots, `${platform}-${screen.dark ? "dark" : "light"}.png`), data);
    }
  });

  it.each<ApplePlatform>(["ios", "macos"])(
    "keeps entitlements and build number in a release archive for %s",
    async (platform) => {
      const result = await builder(app).releaseArchive(platform, 7);
      expect(result.ok, buildReport(result, app)).toBe(true);
      const bundle = archivedApp(result.artifact);
      const contents = platform === "macos" ? join(bundle, "Contents") : bundle;
      expect(bundleVersion(join(contents, "Info.plist"))).toBe("7");
      const argv = ["-d", "--entitlements", "-", "--xml", bundle];
      const signed = spawnSync("codesign", argv, { encoding: "utf8" });
      if (platform === "macos") {
        expect(signed.status, signed.stderr).toBe(0); // signed ad hoc, so the export can re-sign it
        expect(signed.stdout).toContain("com.apple.security.app-sandbox"); // the Mac App Store needs it
      } else {
        // iOS allows no ad hoc signature: the archive stays unsigned until the export signs it.
        expect(signed.status).not.toBe(0);
        expect(signed.stderr).toContain("not signed");
        expect(bundleVersion(join(bundle, "Watch", "TallyWatch.app", "Info.plist"))).toBe("7");
      }
    },
  );
});

describe.skipIf(!LIVE)("a product's Apple app, live (needs macOS and FORGE_APPLE_LIVE=1)", LONG, () => {
  let home = "";
  let app = "";

  // The Apple app of a full-stack product that sells digital goods (S70), with the client of its server's API
  // generated by swift-openapi-generator.
  beforeAll(async () => {
    home = makeRoot("forge-product-live-");
    const root = join(home, "shop");
    await writeApp(root, { name: "shop", features: ["payments", "apple", "digital_goods"] });
    app = join(root, "apple");
    const made = spawnSync("sh", ["generate-api.sh"], {
      cwd: app,
      encoding: "utf8",
      timeout: 30 * MINUTE,
      maxBuffer: 256 * 1024 * 1024,
    });
    expect(made.status, `${made.stdout.slice(-3000)}${made.stderr.slice(-3000)}`).toBe(0);
  }, 35 * MINUTE);

  afterAll(() => {
    if (home) {
      removeRoot(home);
    }
  });

  it.each<ApplePlatform>(["ios", "macos", "watchos"])(
    "builds with its API client for %s",
    async (platform) => {
      for (const file of ["Client.swift", "Types.swift"]) {
        expect(statSync(join(app, "Shared", "API", file)).isFile()).toBe(true);
      }
      const result = await builder(app).build(platform, "build");
      expect(result.ok, buildReport(result, app)).toBe(true);
    },
  );
});
