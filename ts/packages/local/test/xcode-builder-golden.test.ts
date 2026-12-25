// The builder's calls (programs, arguments, order, time limits) and results against the Python data in
// contracts/golden/apple: argv.json, and the answers with an exit code of schemes.json. The pure functions are
// tested against the same data in core (test/factory/apple-*.test.ts).
import { chmodSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import {
  type AppleAction,
  AppleBuildError,
  type AppleBuildResult,
  AppleConfig,
  type ApplePlatform,
} from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { findProject, type RunResult } from "../src/index.js";
import { buildError, PNG, POSIX_ONLY } from "./support/apple-tools.js";
import { makeRoot, removeRoot } from "./support/processes.js";
import { type RecordedCall, RecordingBuilder } from "./support/recording-builder.js";

/** `{value}`, or the text and hint of an AppleBuildError. */
type Outcome<T> = { readonly value: T } | { readonly error: string; readonly hint: string };

interface BuildCase {
  readonly call: "build" | "release_archive";
  readonly platform: ApplePlatform;
  readonly action: AppleAction;
  readonly scheme: string | null;
  readonly build_number: number | null;
  readonly config_timeout_s?: number;
  readonly calls: RecordedCall[];
  readonly result: { readonly value: AppleBuildResult };
}

interface ProjectCase {
  readonly name: string;
  readonly files: { readonly path: string; readonly kind: "file" | "dir" }[];
  readonly xcodegen_exit: number;
  readonly calls: RecordedCall[];
  readonly result: Outcome<string[]>;
}

interface Argv {
  readonly builds: BuildCase[];
  readonly releases: BuildCase[];
  readonly projects: ProjectCase[];
  readonly schemes: string[];
  readonly simulators: unknown;
}

interface ListingCase {
  readonly name: string;
  readonly platform: ApplePlatform;
  readonly output: unknown;
  readonly exit_code: number;
  readonly result: Outcome<string>;
}

/** Reads a file of contracts/golden/apple. */
function golden<T>(name: string): T {
  const url = new URL(`../../../../contracts/golden/apple/${name}`, import.meta.url);
  return JSON.parse(readFileSync(fileURLToPath(url), "utf8")) as T;
}

const ARGV = golden<Argv>("argv.json");
const LISTINGS = golden<{ listing: ListingCase[] }>("schemes.json").listing;

let folder = "";
let root = "";

beforeEach(() => {
  folder = makeRoot("forge-xcode-golden-");
  root = join(folder, "Demo");
  mkdirSync(root);
});

afterEach(() => {
  removeRoot(folder);
});

/** A value with the data folder written as the golden data has it, with "/" on Windows, too. */
function portable<T>(value: T): T {
  const text = JSON.stringify(value, (_key, item: unknown) =>
    typeof item === "string" && item.startsWith(folder)
      ? item.replace(join(folder, "data"), "<data>").replaceAll("\\", "/")
      : item,
  );
  return JSON.parse(text) as T;
}

/** A recording builder in `root`; `answer` comes first, then what the golden data's tools say. */
function recorder(
  answer: (line: string) => RunResult | undefined,
  config: Partial<AppleConfig> = {},
): RecordingBuilder {
  const options = { dataDir: join(folder, "data"), launchWaitS: 0 };
  return new RecordingBuilder(root, AppleConfig.parse(config), options, (argv) => {
    const line = argv.join(" ");
    const own = answer(line);
    if (own) {
      return own;
    }
    if (argv[0] === "xcodegen") {
      mkdirSync(join(root, "Demo.xcodeproj"), { recursive: true }); // as the real tool
    } else if (line.startsWith("xcodebuild -list")) {
      return { code: 0, output: JSON.stringify({ project: { schemes: ARGV.schemes } }) };
    } else if (line.startsWith("xcrun simctl list")) {
      return { code: 0, output: JSON.stringify(ARGV.simulators) };
    }
    return undefined;
  });
}

describe("builds and release archives", () => {
  const cases = [...ARGV.builds, ...ARGV.releases].map((build) => ({
    title: `${build.call} ${build.action} for ${build.platform}, scheme ${build.scheme}, number ${build.build_number}, ${build.result.value.ok ? "green" : "red"}`,
    build,
  }));

  it.each(cases)("$title", async ({ build }) => {
    writeFileSync(join(root, "project.yml"), "name: Demo\n");
    const { ok, log_tail: output } = build.result.value; // the data's outputs are shorter than a log's end
    const config = build.config_timeout_s === undefined ? {} : { timeout_s: build.config_timeout_s };
    const builder = recorder(
      (line) => (line.includes(" -scheme ") ? { code: ok ? 0 : 65, output } : undefined),
      config,
    );
    const scheme = build.scheme ?? undefined;
    const result =
      build.build_number === null
        ? await builder.build(build.platform, build.action, scheme)
        : await builder.releaseArchive(build.platform, build.build_number, scheme);
    expect(portable(builder.calls)).toEqual(build.calls);
    expect(portable(result)).toEqual(build.result.value);
  });
});

describe("projects", () => {
  it.each(ARGV.projects)("$name", async ({ files, xcodegen_exit, calls, result }) => {
    for (const { path, kind } of files) {
      if (kind === "dir") {
        mkdirSync(join(root, path));
      } else {
        writeFileSync(join(root, path), "");
      }
    }
    const builder = recorder((line) =>
      line.startsWith("xcodegen") && xcodegen_exit !== 0
        ? { code: xcodegen_exit, output: "error: bad spec\n" }
        : undefined,
    );
    const step = builder.build("macos", "build", "Demo");
    if ("error" in result) {
      const { message, hint } = await buildError(step);
      expect({ error: message, hint }).toEqual(result);
      expect(builder.calls).toEqual(calls);
    } else {
      await step;
      expect(builder.calls.slice(0, -1)).toEqual(calls);
      const argv = builder.calls.at(-1)?.argv ?? [];
      expect(argv.slice(1, argv.indexOf("-scheme"))).toEqual(result.value);
      expect(await findProject(root)).toEqual(result.value);
    }
  });
});

describe("answers of xcodebuild -list", () => {
  it.each(LISTINGS)("$name", async ({ platform, output, exit_code, result }) => {
    mkdirSync(join(root, "Demo.xcodeproj"));
    const text = typeof output === "string" ? output : JSON.stringify(output);
    const builder = recorder((line) =>
      line.startsWith("xcodebuild -list") ? { code: exit_code, output: text } : undefined,
    );
    const end = await builder.build(platform, "build").then(
      ({ scheme }) => ({ value: scheme }),
      (error: unknown) => {
        if (error instanceof AppleBuildError) {
          return { error: error.message, hint: error.hint };
        }
        throw error;
      },
    );
    expect(end).toEqual(result);
  });
});

describe("the time limits of a screenshot (port note, A2)", () => {
  /** Makes the app xcodebuild would make; its program, for a Mac app, runs until it is stopped. */
  function makeApp(products: string): void {
    const programs = join(folder, "data", "DerivedData", "Build", "Products", products, "Demo.app");
    mkdirSync(join(programs, "Contents", "MacOS"), { recursive: true });
    const program = join(programs, "Contents", "MacOS", "Demo");
    writeFileSync(program, "#!/bin/sh\nexec /bin/sleep 120\n");
    chmodSync(program, 0o755);
  }

  /** The tools of a screenshot: the build makes the app, `plutil` names it, the camera writes a picture. */
  function camera(line: string): RunResult | undefined {
    if (line.startsWith("xcodebuild -project")) {
      // Now, not before: the builder removes the apps of earlier builds (A5 of docs/umbau/review-phase2.md).
      makeApp(line.includes("platform=macOS") ? "Debug" : "Debug-iphonesimulator");
    } else if (line.startsWith("plutil")) {
      return { code: 0, output: line.includes("CFBundleExecutable") ? "Demo\n" : "com.example.demo\n" };
    }
    if (line.startsWith("screencapture") || line.startsWith("xcrun simctl io")) {
      writeFileSync(line.slice(line.indexOf(folder)), PNG);
    }
    return undefined;
  }

  beforeEach(() => {
    mkdirSync(join(root, "Demo.xcodeproj"));
  });

  it("are Python's for a simulator, also for shutting it down", async () => {
    const builder = recorder(camera);
    await builder.screenshot("ios");
    await builder.close();
    const limits = builder.calls.map(({ argv, timeout }) => [argv.slice(0, 3).join(" "), timeout]);
    expect(limits).toEqual([
      ["xcrun simctl list", 120],
      ["xcodebuild -list -json", 120],
      ["xcodebuild -project Demo.xcodeproj", 1800],
      ["plutil -extract CFBundleIdentifier", 120],
      ["xcrun simctl boot", 120],
      ["xcrun simctl bootstatus", 600],
      ["xcrun simctl ui", 120],
      ["xcrun simctl install", 300],
      ["xcrun simctl launch", 120],
      ["xcrun simctl io", 120],
      ["xcrun simctl shutdown", 120],
    ]);
  });

  it.skipIf(process.platform === "win32")(`are Python's for the Mac ${POSIX_ONLY}`, async () => {
    const builder = recorder(camera);
    await builder.screenshot("macos");
    expect(builder.calls.map(({ argv, timeout }) => [argv[0], timeout])).toEqual([
      ["xcodebuild", 120],
      ["xcodebuild", 1800],
      ["plutil", 120],
      ["screencapture", 60],
    ]);
  });

  it("leave a simulator to close() that did not boot in time", async () => {
    // Only an exit code says that Forge did not start it (addendum 4): a time limit does not.
    const late = new AppleBuildError("xcrun took longer than 120 s");
    const builder = recorder((line) => {
      if (line === "xcrun simctl boot PHONE") {
        throw late;
      }
      return camera(line);
    });
    expect(await buildError(builder.screenshot("ios"))).toBe(late);
    await builder.close();
    expect(builder.calls.at(-1)?.argv).toEqual(["xcrun", "simctl", "shutdown", "PHONE"]);
  });
});
