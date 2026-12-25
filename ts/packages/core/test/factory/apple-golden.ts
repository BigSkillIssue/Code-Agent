// Test helper (no tests here): the golden data of the Apple build in contracts/golden/apple, made from the Python
// code (its README.md says what each file holds), and the outcome of a step in the form the data has it.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { AppleBuildError, type AppleBuildResult, type ApplePlatform } from "../../src/models/index.js";
import { REPO_ROOT } from "./golden-data.js";

/** An AppleBuildError in the golden data. */
export interface GoldenError {
  readonly error: string;
  readonly hint: string;
}

/** What a step returned, or the AppleBuildError it ended with. */
export type Outcome<T> = { readonly value: T } | GoldenError;

/** One program the builder runs, with its time limit in seconds. */
export interface GoldenCall {
  readonly argv: string[];
  readonly timeout: number;
}

/** parse-build.json: `parse_build`. */
export interface ParseCase {
  readonly name: string;
  readonly input: Pick<AppleBuildResult, "ok" | "platform" | "action" | "scheme" | "artifact"> & {
    readonly out: string;
  };
  readonly result: AppleBuildResult;
}

/** build-report.json: `build_report`. */
export interface ReportCase {
  readonly name: string;
  readonly root: string;
  readonly result: AppleBuildResult;
  readonly report: string;
}

/** schemes.json: `pick_scheme`, and the builder's `scheme` on answers of `xcodebuild -list`. */
export interface Schemes {
  readonly pick: { readonly schemes: string[]; readonly picked: Record<ApplePlatform, string | null> }[];
  readonly listing: {
    readonly name: string;
    readonly output: unknown;
    readonly exit_code: number;
    readonly platform: ApplePlatform;
    readonly result: Outcome<string>;
  }[];
}

/** devices.json: the builder's `device` on answers of `simctl list`, and `runtime_version`. */
export interface Devices {
  readonly cases: {
    readonly name: string;
    readonly simctl: unknown;
    readonly platform: ApplePlatform;
    readonly wanted: string | null;
    readonly configured_devices: Record<string, string> | null;
    readonly result: [udid: string, name: string] | GoldenError;
  }[];
  readonly default_devices: Record<string, string>;
  readonly runtime_version: { readonly runtime: string; readonly version: number[] }[];
}

/** A `build` or `release_archive` in argv.json. */
export interface BuildCase {
  readonly platform: ApplePlatform;
  readonly action: AppleBuildResult["action"];
  readonly scheme: string | null;
  readonly build_number: number | null;
  readonly config_timeout_s?: number;
  readonly calls: GoldenCall[];
  readonly result: { readonly value: AppleBuildResult };
}

/** argv.json, without `projects` (they need a disk: xcode-builder-golden.test.ts of the local package). */
export interface Argv {
  readonly builds: BuildCase[];
  readonly releases: BuildCase[];
  readonly simulators: Record<string, unknown>;
}

/** Reads a file of contracts/golden/apple. */
export function readApple<T>(name: string): T {
  return JSON.parse(readFileSync(join(REPO_ROOT, "contracts", "golden", "apple", name), "utf8")) as T;
}

/** A tool's answer as the text it prints: the data has text as it is and JSON as an object. */
export function printed(answer: unknown): string {
  return typeof answer === "string" ? answer : `${JSON.stringify(answer, null, 2)}\n`;
}

/** Runs a step and returns its value or its AppleBuildError; every other error goes through. */
export function outcome<T>(step: () => T): Outcome<T> {
  try {
    return { value: step() };
  } catch (error) {
    if (error instanceof AppleBuildError) {
      return { error: error.message, hint: error.hint };
    }
    throw error;
  }
}
