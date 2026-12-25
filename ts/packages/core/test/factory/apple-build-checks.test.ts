// What the Xcode builder refuses although Python passed it on (decisions 5 and 8 and the addenda of
// docs/umbau/u41bc-port-note.md): tools' answers that are no JSON, and names from the project that would leave a
// folder or be read as an option. The local package tests that the builder uses these checks.
import { describe, expect, it } from "vitest";
import {
  archiveName,
  checkedBundleId,
  checkedExecutable,
  checkedScheme,
  checkedUdid,
  chooseDevice,
  chooseScheme,
  parseToolJson,
  pyRepr,
  schemesOf,
} from "../../src/factory/index.js";
import { outcome } from "./apple-golden.js";

const APPLE = "\u{1f34e}";

describe("parseToolJson", () => {
  const parse = (stdout: string, stderr?: string): unknown =>
    outcome(() => parseToolJson("some tool", stdout, stderr));

  it("reads an object and takes no output as an empty one", () => {
    expect(parse('\n{"project": {"schemes": ["A"]}}\n')).toEqual({ value: { project: { schemes: ["A"] } } });
    expect(parse("")).toEqual({ value: {} });
    expect(parse("", " \n")).toEqual({ value: {} });
    expect(parse("{}", "a warning")).toEqual({ value: {} });
  });

  it.each([
    ["text", "\n  no tools \r\nmore", "", ": no tools "],
    ["cut JSON", '{"project": ', "", ': {"project":'],
    ["an object with text around it", "warning: w\n{}", "", ": warning: w"],
    ["a list", "[1]", "", ": [1]"],
    ["null", "null", "", ": null"],
    ["a text in JSON", '"x"', "", ': "x"'],
    ["a long line", APPLE.repeat(400), "", `: ${APPLE.repeat(300)}`],
    ["text on both streams", "from stdout", "from stderr", ": from stdout"],
    ["text on stderr only", "", "\nfrom stderr\nmore", ": from stderr"],
    ["blanks and text on stderr", " \n", "from stderr", ": from stderr"],
    ["blanks only", " \n", "", ""],
  ])("refuses %s", (_what, stdout, stderr, shown) => {
    expect(parse(stdout, stderr)).toEqual({ error: `some tool did not print JSON${shown}`, hint: "" });
  });
});

describe("answers with other shapes than Apple's", () => {
  it.each([
    { project: { schemes: "Demo" } },
    { project: { schemes: null } },
    { project: ["Demo"] },
    { project: 1 },
  ])("finds no schemes in %j", (listing) => {
    expect(schemesOf(listing)).toEqual([]);
  });

  it.each([{ devices: [] }, { devices: null }, { devices: { "x.SimRuntime.iOS-18-2": "iPhone 16" } }])(
    "finds no simulators in %j",
    (listing) => {
      expect(outcome(() => chooseDevice(listing, "ios", null, {}))).toMatchObject({
        error: "no iPhone simulator is installed",
      });
    },
  );
});

/** The names a check lets through unchanged, and the ones it refuses with a text that shows them. */
interface Check {
  readonly name: string;
  readonly check: (value: string) => string;
  readonly text: string;
  readonly good: string[];
  readonly bad: string[];
}

const CHECKS: Check[] = [
  {
    name: "checkedScheme",
    check: checkedScheme,
    text: "a scheme may not start with a dash",
    good: ["Demo_iOS", "Team/Demo", "My App (iOS)", "Zähler", "a-b"],
    bad: ["-quiet", "-", "--help"],
  },
  {
    name: "checkedBundleId",
    check: checkedBundleId,
    text: "the app's CFBundleIdentifier is no bundle ID",
    good: ["com.example.demo", "de.max.My-App2", "9x"],
    bad: ["", "-com.example", ".com", "com/example", "com example", "com.exämple", "com.example\n", "a'b"],
  },
  {
    name: "checkedExecutable",
    check: checkedExecutable,
    text: "the app's CFBundleExecutable is no file name",
    good: ["Demo", "My Demo", "Zähler", ".hidden", "a-b", "a..b"],
    bad: ["", ".", "..", "../Demo", "/bin/sh", "sub/Demo", "Demo/", "-Demo"],
  },
  {
    name: "checkedUdid",
    check: checkedUdid,
    text: "simctl listed a simulator with a strange UDID",
    good: ["2A7C0E64-1F0B-4C5F-9B1B-3D0B3F2C8E11", "PHONE", "0"],
    bad: ["", "-b", "../PHONE", "a b", "a.b", "PHONE\n"],
  },
];

describe.each(CHECKS)("$name", ({ check, text, good, bad }) => {
  it.each(good)("lets %j through", (value) => {
    expect(check(value)).toBe(value);
  });

  it.each(bad)("refuses %j", (value) => {
    expect(outcome(() => check(value))).toEqual({ error: `${text}: ${pyRepr(value)}`, hint: "" });
  });
});

describe("the choices use the checks", () => {
  it("refuses a listed scheme that starts with a dash", () => {
    const refused = { error: "a scheme may not start with a dash: '-x_iOS'", hint: "" };
    expect(outcome(() => chooseScheme(["-x_iOS", "Demo_macOS"], "ios"))).toEqual(refused);
    expect(chooseScheme(["-x_iOS", "Demo_macOS"], "macos")).toBe("Demo_macOS"); // only the chosen one counts
  });

  it.each([
    ["../PHONE", "'../PHONE'"],
    [undefined, "''"],
    [null, "''"],
  ])("refuses the UDID %j", (udid, shown) => {
    const listing = { devices: { "x.SimRuntime.iOS-18-2": [{ name: "iPhone 16", udid }] } };
    expect(outcome(() => chooseDevice(listing, "ios", null, {}))).toEqual({
      error: `simctl listed a simulator with a strange UDID: ${shown}`,
      hint: "",
    });
  });
});

describe("archiveName", () => {
  it.each([
    ["Demo_iOS", "Demo_iOS"],
    ["Team/Demo", "Team_Demo"],
    ["../../x", ".._.._x"],
    ["My App (iOS)+1.0-b", "My App (iOS)+1.0-b"],
    ["a\\b:c\nd\0e", "a_b_c_d_e"],
    [`Zähler ${APPLE}`, "Z_hler _"], // one "_" for each character, also for an emoji
  ])("keeps %j in its folder", (scheme, name) => {
    expect(archiveName(scheme, "ios")).toBe(`${name}-ios.xcarchive`);
    expect(archiveName(scheme, "macos", 12)).toBe(`${name}-macos-12.xcarchive`);
  });
});
