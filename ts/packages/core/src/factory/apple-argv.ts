// The programs of an Apple build as argument lists, never as shell text (Python: XcodeBuilder.build,
// release_archive, project, scheme and device in xcode_builder.py).
import type { ApplePlatform } from "../models/ports.js";

/** Where a build without a device of its own is made for. */
export const GENERIC: Readonly<Record<ApplePlatform, string>> = {
  ios: "generic/platform=iOS Simulator",
  ipados: "generic/platform=iOS Simulator",
  watchos: "generic/platform=watchOS Simulator",
  macos: "platform=macOS",
};

/** Where an archive is made for. */
export const ARCHIVE: Readonly<Record<ApplePlatform, string>> = {
  ios: "generic/platform=iOS",
  ipados: "generic/platform=iOS",
  watchos: "generic/platform=watchOS",
  macos: "generic/platform=macOS",
};

/** The folder of DerivedData/Build/Products a debug build ends up in. */
export const PRODUCTS: Readonly<Record<ApplePlatform, string>> = {
  ios: "Debug-iphonesimulator",
  ipados: "Debug-iphonesimulator",
  watchos: "Debug-watchsimulator",
  macos: "Debug",
};

/** The time limit in seconds of every program but the builds and a few slow steps of a screenshot. */
export const STEP_TIMEOUT_S = 120;

/** Makes the Xcode project from project.yml. */
export const XCODEGEN_ARGV: readonly string[] = ["xcodegen", "generate", "--spec", "project.yml", "--quiet"];

/** Lists the installed simulators as JSON. */
export const SIMCTL_LIST_ARGV: readonly string[] = [
  "xcrun",
  "simctl",
  "list",
  "devices",
  "available",
  "--json",
];

const UNSIGNED = ["CODE_SIGNING_ALLOWED=NO"];
// Signed without a key ("-"): the entitlements are kept in the signature, which the export for the App Store
// replaces with the real one. Nothing here needs a team or a profile. Only the Mac SDK allows it ("Ad Hoc code
// signing is not allowed with SDK 'iOS'"); iPhone and Watch archives stay unsigned, and the export signs them
// with the profile's entitlements.
const AD_HOC = [
  "CODE_SIGN_IDENTITY=-",
  "CODE_SIGN_STYLE=Manual",
  "CODE_SIGNING_REQUIRED=NO",
  "DEVELOPMENT_TEAM=",
  "PROVISIONING_PROFILE_SPECIFIER=",
];

/** What xcodebuild builds, and the folder it builds in. */
export interface XcodeTarget {
  /** `[]`, or `-project` or `-workspace` and its name. */
  readonly project: readonly string[];
  readonly scheme: string;
  /** The DerivedData folder. */
  readonly derived: string;
}

/** Lists the project's schemes as JSON. */
export function listArgv(project: readonly string[]): string[] {
  return ["xcodebuild", "-list", "-json", ...project];
}

/** The start all builds share. */
function xcodebuild({ project, scheme, derived }: XcodeTarget, destination: string): string[] {
  const place = ["-destination", destination, "-derivedDataPath", derived];
  return ["xcodebuild", ...project, "-scheme", scheme, ...place];
}

/** Builds or tests, unsigned: simulators need no signature. */
export function buildArgv(target: XcodeTarget, destination: string, action: "build" | "test"): string[] {
  return [...xcodebuild(target, destination), action, ...UNSIGNED];
}

/** Makes an unsigned archive at the path `archive`. */
export function archiveArgv(target: XcodeTarget, platform: ApplePlatform, archive: string): string[] {
  return [...xcodebuild(target, ARCHIVE[platform]), "archive", "-archivePath", archive, ...UNSIGNED];
}

/** Makes an archive for the App Store: every target gets the build number, and the Mac's is signed ad hoc. */
export function releaseArgv(
  target: XcodeTarget,
  platform: ApplePlatform,
  archive: string,
  buildNumber: number,
): string[] {
  return [
    ...xcodebuild(target, ARCHIVE[platform]),
    "archive",
    "-archivePath",
    archive,
    ...(platform === "macos" ? AD_HOC : UNSIGNED),
    // For all targets, so that the Watch app's number matches the iPhone app's.
    `CURRENT_PROJECT_VERSION=${buildNumber}`,
  ];
}

/** The archive's folder name; what could lead out of its folder in the scheme's name becomes "_". */
export function archiveName(scheme: string, platform: ApplePlatform, buildNumber?: number): string {
  const safe = scheme.replace(/[^A-Za-z0-9._ +()-]/gu, "_");
  const number = buildNumber === undefined ? "" : `-${buildNumber}`;
  return `${safe}-${platform}${number}.xcarchive`;
}
