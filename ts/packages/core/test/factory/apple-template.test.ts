// The standalone SwiftUI app of `forge apple new` (card U41a). Ports tests/test_apple_template.py up to its product
// tests, which are in apple-client.test.ts; the icons are in apple-icons.test.ts, the golden files (all texts, plists
// and catalogs byte for byte) in golden.test.ts, the golden refusals in names.test.ts.
//
// Left out or re-cast, with reasons:
// - test_the_builder_finds_each_platforms_scheme: pick_scheme belongs to the Xcode builder (card U41b).
// - test_write_app_refuses_a_folder_that_is_in_use: its is_apple_project check is U41b's; project.yml is read here.
// - test_forge_apple_new: there is no TypeScript CLI yet. Kept are its parts below the CLI: the default bundle id,
//   the bundle id in project.yml, the refusal of a used folder and of a name with a space.
// Expected API: test/factory/API-U41a.md.
import { mkdir, mkdtemp, readdir, readFile, rm, stat, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import {
  appleFiles,
  appleNameProblem,
  bundleProblem,
  defaultBundleId,
  FolderNotEmptyError,
  plistXml,
  writeAppleApp,
} from "../../src/factory/index.js";
import { fileOf } from "./golden-data.js";
import { expectYamlMapping, read, targetBlock } from "./template-files.js";
import { parseXml, type XmlElement } from "./xml.js";

const ON_WINDOWS = process.platform === "win32";
const NAME_TEXT = "use a letter followed by letters and digits, at most 30 (e.g. Tally or MyApp2)";
const BUNDLE_TEXT = "use reverse domain parts of letters, digits and hyphens (e.g. com.example.tally)";
const PLIST_HEAD =
  '<?xml version="1.0" encoding="UTF-8"?>\n<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" ' +
  '"http://www.apple.com/DTDs/PropertyList-1.0.dtd">\n<plist version="1.0">\n<dict>\n';

/** A value of a property list as plistlib.loads gives it. */
function plistValue(element: XmlElement): unknown {
  if (element.name === "true" || element.name === "false") {
    return element.name === "true";
  }
  if (element.name === "array") {
    return element.children.map(plistValue);
  }
  expect(element.name).toBe("string");
  return element.text;
}

/** The dictionary of an XML property list (plistlib.loads). */
function plistDict(source: string): Record<string, unknown> {
  const root = parseXml(source);
  expect([root.name, root.attrs]).toEqual(["plist", { version: "1.0" }]);
  const [dict, ...others] = root.children;
  expect([dict?.name, others.length]).toEqual(["dict", 0]);
  const parts = dict?.children ?? [];
  const found: Record<string, unknown> = {};
  for (let n = 0; n < parts.length; n += 2) {
    const [key, value] = [parts[n], parts[n + 1]];
    if (key?.name !== "key" || value === undefined) {
      throw new Error("a dictionary holds pairs of <key> and value");
    }
    found[key.text] = plistValue(value);
  }
  return found;
}

describe("names and bundle ids", () => {
  it("are checked", () => {
    // test_names_and_bundle_ids_are_checked
    expect(appleNameProblem("Tally")).toBeNull();
    expect(appleNameProblem("Tally2")).toBeNull();
    for (const bad of ["", "my app", "2Tally", "Tally_App", "Tällý", "T".repeat(40)]) {
      expect(appleNameProblem(bad), bad).toBe(NAME_TEXT);
    }
    expect(bundleProblem("com.example.tally")).toBeNull();
    expect(bundleProblem("de.max-d.app")).toBeNull();
    for (const bad of ["tally", "com..tally", "com.example.", "com.example.tally app", "com.ex_ample.t"]) {
      expect(bundleProblem(bad), bad).toBe(BUNDLE_TEXT);
    }
  });

  it("must not end in a newline or hold one (they go into paths and project.yml)", () => {
    // Python's fullmatch refuses these too; `$` with match (U39's decision 5) would not.
    for (const bad of ["Tally\n", "\nTally", "Tal\nly", "Tally\r\n", "T\u2028"]) {
      expect(appleNameProblem(bad), JSON.stringify(bad)).toBe(NAME_TEXT);
    }
    for (const bad of ["com.example.tally\n", "\ncom.example.tally", "com.example\n.tally", "com.a\r\n"]) {
      expect(bundleProblem(bad), JSON.stringify(bad)).toBe(BUNDLE_TEXT);
    }
  });

  it("allow a bundle id of two parts, digits first and hyphens anywhere", () => {
    for (const good of ["a.b", "com.example.9lives", "-.-", "COM.Example.X"]) {
      expect(bundleProblem(good), good).toBeNull();
    }
    for (const bad of ["", ".", ".com.example", "com.exämple.x", "com.example.\u0661"]) {
      expect(bundleProblem(bad), bad).toBe(BUNDLE_TEXT);
    }
  });

  it("give the default bundle id com.example.<name in lower case>", () => {
    // test_forge_apple_new (cmd_apple's default)
    expect(defaultBundleId("Other")).toBe("com.example.other");
    expect(defaultBundleId("MyApp2")).toBe("com.example.myapp2");
    expect(bundleProblem(defaultBundleId("MyApp2"))).toBeNull();
  });
});

describe("the app's files", () => {
  it("have a target for every device", () => {
    // test_the_app_has_a_target_for_every_device
    const files = appleFiles("Tally", "com.acme.tally");
    const spec = read(files, "project.yml");
    for (const target of [
      "Tally_iOS",
      "Tally_macOS",
      "Tally_watchOS",
      "Tally_iOSTests",
      "Tally_macOSTests",
    ]) {
      expect(spec, target).toContain(`\n  ${target}:\n`);
    }
    expect(spec).toContain('TARGETED_DEVICE_FAMILY: "1,2"'); // iPhone and iPad
    expect(spec).toContain("PRODUCT_BUNDLE_IDENTIFIER: com.acme.tally.watchkitapp");
    expect(spec).toContain("INFOPLIST_KEY_WKCompanionAppBundleIdentifier: com.acme.tally");
    expect(spec).toContain("- target: Tally_watchOS"); // the Watch app ships inside the iPhone app
    // XcodeGen finds the test host by the target's productName, Xcode names the app by PRODUCT_NAME: both must say
    // the same, or the unit tests find no host (seen on real Xcode).
    for (const [target, product] of [
      ["Tally_iOS", "Tally"],
      ["Tally_macOS", "Tally"],
      ["Tally_watchOS", "TallyWatch"],
    ] as const) {
      const block = targetBlock(spec, "Tally", target);
      expect(block, target).toContain(`\n    productName: ${product}\n`);
      expect(block, target).toContain(`\n        PRODUCT_NAME: ${product}`);
    }
    expect(spec).not.toContain("\t");
    for (const line of spec.split("\n")) {
      expect((line.length - line.trimStart().length) % 2, line).toBe(0);
    }
    expectYamlMapping("project.yml", spec);
    expect(read(files, "Shared/TallyApp.swift")).toContain("@main");
    expect(read(files, "Shared/ContentView.swift")).toContain("struct ContentView: View");
    expect(read(files, "Tests/CounterTests.swift")).toContain("@testable import Tally");
    expect(read(files, ".gitignore")).toContain("*.xcodeproj"); // generated from project.yml
  });

  it("come in Python's order", () => {
    const icons = "Shared/Assets.xcassets/AppIcon.appiconset";
    expect([...appleFiles("Tally", "com.example.tally").keys()]).toEqual([
      "project.yml",
      "Shared/TallyApp.swift",
      "Shared/ContentView.swift",
      "Shared/Counter.swift",
      "Tests/CounterTests.swift",
      ".gitignore",
      "README.md",
      "Shared/Assets.xcassets/Contents.json",
      "Shared/PrivacyInfo.xcprivacy",
      "macOS/Tally.entitlements",
      ...[16, 32, 64, 128, 256, 512, 1024].map((size) => `${icons}/icon-${size}.png`),
      `${icons}/Contents.json`,
    ]);
  });

  it("keep the braces and the backslash of the YAML and Swift sources", () => {
    const files = appleFiles("Tally", "com.example.tally");
    expect(read(files, "project.yml")).toContain("\n    scheme: {}\n");
    expect(read(files, "Shared/ContentView.swift")).toContain('Text("Count: \\(counter.count)")');
  });

  it("hold a privacy manifest and the Mac's sandbox", () => {
    // test_privacy_manifest_and_mac_sandbox
    const files = appleFiles("Tally", "com.example.tally");
    const privacy = plistDict(read(files, "Shared/PrivacyInfo.xcprivacy"));
    expect(privacy).toEqual({
      NSPrivacyTracking: false,
      NSPrivacyTrackingDomains: [],
      NSPrivacyCollectedDataTypes: [],
      NSPrivacyAccessedAPITypes: [],
    });
    const sandbox = plistDict(read(files, "macOS/Tally.entitlements"));
    expect(sandbox).toEqual({ "com.apple.security.app-sandbox": true }); // the Mac App Store needs it
    const spec = read(files, "project.yml"); // XcodeGen writes the file from here: both must agree
    expect(spec).toContain("path: macOS/Tally.entitlements");
    expect(spec).toContain("com.apple.security.app-sandbox: true");
  });
});

describe("plistXml", () => {
  // Expected texts from Python's plistlib.dumps
  it("writes booleans and empty arrays with tabs and a newline at the end", () => {
    expect(plistXml({ a: true, b: false, c: [] })).toBe(
      `${PLIST_HEAD}\t<key>a</key>\n\t<true/>\n\t<key>b</key>\n\t<false/>\n\t<key>c</key>\n\t<array/>\n</dict>\n</plist>\n`,
    );
  });

  it("escapes &, < and > in keys and strings, and leaves quotes alone", () => {
    const xml = plistXml({ "b&<>\"'": "x & <y> \"q\" 'z' &amp;", list: ["one", "t&o"], none: "" });
    expect(xml).toBe(
      `${PLIST_HEAD}${[
        "\t<key>b&amp;&lt;&gt;\"'</key>",
        "\t<string>x &amp; &lt;y&gt; \"q\" 'z' &amp;amp;</string>",
        "\t<key>list</key>",
        "\t<array>",
        "\t\t<string>one</string>",
        "\t\t<string>t&amp;o</string>",
        "\t</array>",
        "\t<key>none</key>",
        "\t<string></string>",
      ].join("\n")}\n</dict>\n</plist>\n`,
    );
    expect(plistDict(xml)).toEqual({
      "b&<>\"'": "x & <y> \"q\" 'z' &amp;",
      list: ["one", "t&o"],
      none: "",
    });
  });

  it("sorts the keys by code point, as Python does", () => {
    const keys = [
      ...plistXml({ "\u{1f600}": true, a: true, "\uff5e": true, Z: true }).matchAll(/<key>(.+)</gu),
    ];
    expect(keys.map((match) => match[1])).toEqual(["Z", "a", "\uff5e", "\u{1f600}"]);
  });
});

describe("writeAppleApp", () => {
  let home = "";

  beforeEach(async () => {
    home = await mkdtemp(join(tmpdir(), "forge-u41a-"));
  });

  afterEach(async () => {
    await rm(home, { recursive: true, force: true });
  });

  it("writes every file, returns their paths and refuses a folder in use", async () => {
    // test_write_app_refuses_a_folder_that_is_in_use and test_forge_apple_new, without the CLI
    const folder = join(home, "Tally");
    const written = await writeAppleApp(folder, "Tally", "de.max.t");
    const files = appleFiles("Tally", "de.max.t");
    expect(written).toEqual([...files.keys()].map((path) => join(folder, ...path.split("/"))));
    for (const path of files.keys()) {
      const data = await readFile(join(folder, ...path.split("/")));
      expect(Buffer.compare(data, Buffer.from(fileOf(files, path))), path).toBe(0);
    }
    const spec = await readFile(join(folder, "project.yml"), "utf8");
    expect(spec).toContain("PRODUCT_BUNDLE_IDENTIFIER: de.max.t\n");
    const again = writeAppleApp(folder, "Tally", "de.max.t");
    await expect(again).rejects.toThrow(FolderNotEmptyError);
    await expect(again).rejects.toThrow(`${folder} already exists and is not empty`);
  });

  it("leaves a folder in use as it was", async () => {
    await writeFile(join(home, "mine.txt"), "mine", "utf8");
    await expect(writeAppleApp(home, "Tally", "com.example.tally")).rejects.toThrow(FolderNotEmptyError);
    expect(await readdir(home)).toEqual(["mine.txt"]);
    expect(await readFile(join(home, "mine.txt"), "utf8")).toBe("mine");
  });

  it("writes into an empty folder and creates missing parents", async () => {
    await mkdir(join(home, "empty"));
    expect(await writeAppleApp(join(home, "empty"), "Tally", "com.example.tally")).toHaveLength(18);
    expect(await writeAppleApp(join(home, "a", "b"), "Tally", "com.example.tally")).toHaveLength(18);
  });

  it.skipIf(ON_WINDOWS)("makes no file executable (POSIX)", async () => {
    for (const path of await writeAppleApp(join(home, "Tally"), "Tally", "com.example.tally")) {
      expect((await stat(path)).mode & 0o111, path).toBe(0);
    }
  });
});
