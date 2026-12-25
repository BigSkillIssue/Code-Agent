// The pure part of the Xcode builder against the Python data in contracts/golden/apple: reading xcodebuild's output,
// choosing the scheme and the simulator, and the programs a build runs. Ports
// tests/test_apple_template.py::test_the_builder_finds_each_platforms_scheme; the builder itself is in the local
// package, and so are the golden cases that need a disk or a failing program (xcode-builder-golden.test.ts there).
import { describe, expect, it } from "vitest";
import {
  AppleConfig,
  archiveArgv,
  archiveName,
  buildArgv,
  chooseDevice,
  chooseScheme,
  GENERIC,
  listArgv,
  parseBuild,
  parseToolJson,
  pickScheme,
  releaseArgv,
  runtimeVersion,
  SIMCTL_LIST_ARGV,
  STEP_TIMEOUT_S,
  schemesOf,
  simulatorDestination,
  XCODEGEN_ARGV,
} from "../../src/factory/index.js";
import { ApplePlatform } from "../../src/models/index.js";
import {
  type Argv,
  type BuildCase,
  type Devices,
  outcome,
  type ParseCase,
  printed,
  readApple,
  type Schemes,
} from "./apple-golden.js";

// JSON.parse rounds the number of this case, and JavaScript has no such integer (addendum 6 of
// docs/umbau/u41bc-port-note.md): TypeScript limits it, see "limits line numbers beyond 2^53" below.
const TOO_BIG = "a line number beyond 2^53";

describe("parseBuild", () => {
  const { cases } = readApple<{ cases: ParseCase[] }>("parse-build.json");

  it("has the golden cases", () => {
    expect(cases.length).toBeGreaterThanOrEqual(34);
    expect(cases.filter(({ name }) => name === TOO_BIG)).toHaveLength(1); // the one left out below
  });

  it.each(cases.filter(({ name }) => name !== TOO_BIG))("$name", ({ input, result }) => {
    const { out, ok, platform, action, scheme, artifact } = input;
    expect(parseBuild(out, ok, platform, action, scheme, artifact)).toEqual(result);
  });

  it("limits line numbers beyond 2^53", () => {
    const lineOf = (digits: string): number | undefined =>
      parseBuild(`/a/b.swift:${digits}:1: error: huge`, false, "ios", "build", "Demo", "").issues[0]?.line;
    expect(lineOf("9007199254740990")).toBe(Number.MAX_SAFE_INTEGER - 1);
    for (const digits of ["9007199254740991", "9007199254740993", "99999999999999999999", "9".repeat(400)]) {
      expect(lineOf(digits)).toBe(Number.MAX_SAFE_INTEGER);
    }
  });
});

describe("schemes", () => {
  const { pick, listing } = readApple<Schemes>("schemes.json");

  it.each(["Tally", "Stopwatch", "Radios", "Macro"])("finds each platform's scheme of %s", (name) => {
    const schemes = [`${name}_iOS`, `${name}_macOS`, `${name}_watchOS`];
    expect(pickScheme(schemes, "ios")).toBe(`${name}_iOS`);
    expect(pickScheme(schemes, "ipados")).toBe(`${name}_iOS`);
    expect(pickScheme(schemes, "macos")).toBe(`${name}_macOS`);
    expect(pickScheme(schemes, "watchos")).toBe(`${name}_watchOS`);
    expect(pickScheme(["Only"], "watchos")).toBe("Only");
    expect(pickScheme(["Alpha", "Beta"], "ios")).toBeNull();
  });

  it.each(pick)("picks from $schemes", ({ schemes, picked }) => {
    const found = ApplePlatform.options.map((platform) => [platform, pickScheme(schemes, platform)]);
    expect(Object.fromEntries(found)).toEqual(picked);
  });

  // The cases with an exit code are the builder's (local package): here nothing runs.
  it.each(listing.filter(({ exit_code }) => exit_code === 0))(
    "reads $name",
    ({ output, platform, result }) => {
      const choose = (): string =>
        chooseScheme(schemesOf(parseToolJson("xcodebuild -list", printed(output))), platform);
      expect(outcome(choose)).toEqual(result);
    },
  );
});

describe("simulators", () => {
  const { cases, runtime_version } = readApple<Devices>("devices.json");

  it.each(runtime_version)("reads the version of $runtime", ({ runtime, version }) => {
    expect(runtimeVersion(runtime)).toEqual(version);
  });

  it.each(cases)("$name", ({ simctl, platform, wanted, configured_devices, result }) => {
    const { devices } = AppleConfig.parse(configured_devices ? { devices: configured_devices } : {});
    const found = outcome(() => {
      const listing = parseToolJson("xcrun simctl list", printed(simctl));
      const { udid, name } = chooseDevice(listing, platform, wanted, devices);
      return [udid, name];
    });
    expect(found).toEqual(Array.isArray(result) ? { value: result } : result);
  });
});

describe("the programs of a build", () => {
  const { builds, releases, simulators } = readApple<Argv>("argv.json");
  const project = ["-project", "Demo.xcodeproj"];
  const title = ({ platform, action, scheme, build_number, result }: BuildCase): string =>
    `${action} for ${platform}, scheme ${scheme}, number ${build_number}, ${result.value.ok ? "green" : "red"}`;
  const cases = [...builds, ...releases].map((build) => ({ title: title(build), build }));

  /** The xcodebuild call of a case, made with the functions the builder uses. */
  function argvOf({ platform, action, build_number, result }: BuildCase, config: AppleConfig): string[] {
    const target = { project, scheme: result.value.scheme, derived: "<data>/DerivedData" };
    if (action === "archive") {
      const number = build_number ?? undefined;
      const archive = `<data>/archives/${archiveName(target.scheme, platform, number)}`;
      return number === undefined
        ? archiveArgv(target, platform, archive)
        : releaseArgv(target, platform, archive, number);
    }
    const device =
      action === "test" && platform !== "macos"
        ? chooseDevice(simulators, platform, null, config.devices)
        : null;
    const destination = device ? simulatorDestination(platform, device.udid) : GENERIC[platform];
    return buildArgv(target, destination, action);
  }

  it.each(cases)("$title", ({ build }) => {
    const config = AppleConfig.parse(
      build.config_timeout_s === undefined ? {} : { timeout_s: build.config_timeout_s },
    );
    // Which of the short steps run is the builder's choice; their words and time limits are fixed here.
    const steps = [[...XCODEGEN_ARGV], listArgv(project), [...SIMCTL_LIST_ARGV]];
    const calls = build.calls.slice(0, -1);
    expect(steps.map((argv) => ({ argv, timeout: STEP_TIMEOUT_S }))).toEqual(expect.arrayContaining(calls));
    expect({ argv: argvOf(build, config), timeout: config.timeout_s }).toEqual(build.calls.at(-1));
  });

  it("lists the schemes of a package without a project", () => {
    expect(listArgv([])).toEqual(["xcodebuild", "-list", "-json"]);
  });
});
