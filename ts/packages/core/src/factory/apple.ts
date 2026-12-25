// A new SwiftUI app for iPhone, iPad, Mac and Apple Watch (`forge apple new`; Python: apple_template.py). The project
// is described by an XcodeGen `project.yml`; Xcode's project file is generated from it and never edited. One code
// base (`Shared/`) runs on every platform, the Watch app ships inside the iPhone app.
import { mkdir, writeFile } from "node:fs/promises";
import { dirname, join } from "node:path";
import { catalogJson, iconFiles } from "./apple-icons.js";
import {
  appSwift,
  CONTENT_VIEW_SWIFT,
  COUNTER_SWIFT,
  GITIGNORE,
  projectYml,
  readme,
  testsSwift,
} from "./apple-sources.js";
import { FolderNotEmptyError, holdsFiles } from "./engine.js";
import { plistXml } from "./plist.js";

const NAME = /^[A-Za-z][A-Za-z0-9]{0,29}$/;
const BUNDLE_ID = /^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$/;

/** Why `name` cannot name an app (it becomes a Swift module), or null. */
export function appleNameProblem(name: string): string | null {
  if (NAME.test(name)) {
    return null;
  }
  return "use a letter followed by letters and digits, at most 30 (e.g. Tally or MyApp2)";
}

/** Why `bundleId` is no valid bundle identifier, or null. */
export function bundleProblem(bundleId: string): string | null {
  if (BUNDLE_ID.test(bundleId)) {
    return null;
  }
  return "use reverse domain parts of letters, digits and hyphens (e.g. com.example.tally)";
}

/** The bundle id of an app until its maker gives one: "MyApp2" -> "com.example.myapp2". */
export function defaultBundleId(name: string): string {
  return `com.example.${name.toLowerCase()}`;
}

/** Every file of the new app by its path relative to the app's folder. */
export function appleFiles(name: string, bundleId: string): Map<string, Uint8Array> {
  const privacy = {
    NSPrivacyTracking: false,
    NSPrivacyTrackingDomains: [],
    NSPrivacyCollectedDataTypes: [],
    NSPrivacyAccessedAPITypes: [],
  };
  const texts: ReadonlyArray<readonly [path: string, text: string]> = [
    ["project.yml", projectYml(name, bundleId)],
    [`Shared/${name}App.swift`, appSwift(name)],
    ["Shared/ContentView.swift", CONTENT_VIEW_SWIFT],
    ["Shared/Counter.swift", COUNTER_SWIFT],
    ["Tests/CounterTests.swift", testsSwift(name)],
    [".gitignore", GITIGNORE],
    ["README.md", readme(name, bundleId)],
    ["Shared/Assets.xcassets/Contents.json", catalogJson([])],
    ["Shared/PrivacyInfo.xcprivacy", plistXml(privacy)],
    [`macOS/${name}.entitlements`, plistXml({ "com.apple.security.app-sandbox": true })],
  ];
  const encoder = new TextEncoder();
  return new Map([...texts.map(([path, text]) => [path, encoder.encode(text)] as const), ...iconFiles(name)]);
}

/** Writes the app into `folder`, which must be missing or empty; returns the files written. */
export async function writeAppleApp(folder: string, name: string, bundleId: string): Promise<string[]> {
  if (await holdsFiles(folder)) {
    throw new FolderNotEmptyError(`${folder} already exists and is not empty`);
  }
  const written: string[] = [];
  for (const [relative, data] of appleFiles(name, bundleId)) {
    const path = join(folder, ...relative.split("/"));
    await mkdir(dirname(path), { recursive: true });
    await writeFile(path, data);
    written.push(path);
  }
  return written;
}
