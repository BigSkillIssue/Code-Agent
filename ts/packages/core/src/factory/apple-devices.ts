// Choosing the simulator an Apple app runs on, from what `simctl list devices available --json` prints (Python:
// XcodeBuilder.device in xcode_builder.py).
import { AppleBuildError } from "../models/errors.js";
import type { ApplePlatform } from "../models/ports.js";
import { isTruthy, pyInt } from "./apple-build.js";
import { checkedUdid } from "./apple-checks.js";
import { isTable } from "./manifest-lax.js";
import { pyRepr } from "./names.js";

type Simulated = Exclude<ApplePlatform, "macos">;

const SIMULATOR: Readonly<Record<Simulated, string>> = {
  ios: "iOS Simulator",
  ipados: "iOS Simulator",
  watchos: "watchOS Simulator",
};
const RUNTIME: Readonly<Record<Simulated, string>> = { ios: "iOS", ipados: "iOS", watchos: "watchOS" };
const FAMILY: Readonly<Record<Simulated, string>> = { ios: "iPhone", ipados: "iPad", watchos: "Apple Watch" };

/** A simulator `simctl` knows. */
export interface SimDevice {
  readonly udid: string;
  readonly name: string;
  /** It ran already, or was starting, when simctl listed it. */
  readonly running: boolean;
}

/** What Forge reads of a device in simctl's list; every field may be missing or of another type. */
type Listed = Partial<Record<"isAvailable" | "name" | "udid" | "state", unknown>>;

/** An available device of the platform's runtimes, as simctl listed it. */
interface Candidate {
  readonly version: number[];
  readonly name: string;
  readonly udid: unknown;
  readonly state: unknown;
}

/** `...SimRuntime.iOS-18-2` -> [18, 2], for picking the newest. */
export function runtimeVersion(runtime: string): number[] {
  const last = runtime.slice(runtime.lastIndexOf(".") + 1);
  return (last.match(/\p{Nd}+/gu) ?? []).map(pyInt);
}

/** Orders versions as Python orders tuples: number by number, the shorter one first. */
function compareVersions(a: readonly number[], b: readonly number[]): number {
  for (const [i, number] of a.entries()) {
    const other = b[i];
    if (other === undefined) {
      return 1;
    }
    if (number !== other) {
      return number - other;
    }
  }
  return a.length - b.length;
}

/** The available devices of the platform's runtimes in simctl's order; anything of another shape is skipped. */
function candidatesOf(devices: unknown, platform: Simulated): Candidate[] {
  const found: Candidate[] = [];
  for (const [runtime, listed] of Object.entries(isTable(devices) ? devices : {})) {
    if (!runtime.includes(`.${RUNTIME[platform]}-`) || !Array.isArray(listed)) {
      continue;
    }
    const version = runtimeVersion(runtime);
    for (const device of listed as unknown[]) {
      if (!isTable(device)) {
        continue;
      }
      const { isAvailable = true, name, udid, state } = device as Listed;
      // A device whose name is no text can never be chosen: neither by its name nor by its family.
      if (isTruthy(isAvailable) && typeof name === "string") {
        found.push({ version, name, udid, state });
      }
    }
  }
  return found;
}

/** The simulator to use: the wanted one, else the configured one, else the newest of its family. */
export function chooseDevice(
  listing: Readonly<Record<string, unknown>>,
  platform: ApplePlatform,
  wanted: string | null | undefined,
  configured: Readonly<Record<string, string>>,
): SimDevice {
  if (platform === "macos") {
    throw new AppleBuildError(`${platform} apps run on the Mac itself, not in a simulator`);
  }
  const { devices } = listing as { readonly devices?: unknown };
  const candidates = candidatesOf(devices, platform);
  const name = wanted || (configured[platform] ?? "");
  const family = (): Candidate | undefined =>
    candidates
      .filter((device) => device.name.startsWith(FAMILY[platform]))
      .sort((a, b) => compareVersions(b.version, a.version))[0];
  // A wanted device is never replaced by another one; the configured one may not be installed.
  const chosen = candidates.find((device) => device.name === name) ?? (wanted ? undefined : family());
  if (chosen === undefined) {
    throw new AppleBuildError(
      wanted
        ? `no ${FAMILY[platform]} simulator called ${pyRepr(name)}`
        : `no ${FAMILY[platform]} simulator is installed`,
      "xcrun simctl list devices available; Xcode > Settings > Platforms",
    );
  }
  const udid = chosen.udid ?? "";
  return {
    udid: checkedUdid(typeof udid === "string" ? udid : JSON.stringify(udid)),
    name: chosen.name,
    running: chosen.state === "Booted" || chosen.state === "Booting",
  };
}

/** xcodebuild's destination for a simulator. */
export function simulatorDestination(platform: ApplePlatform, udid: string): string {
  if (platform === "macos") {
    throw new AppleBuildError(`${platform} apps run on the Mac itself, not in a simulator`);
  }
  return `platform=${SIMULATOR[platform]},id=${udid}`;
}
