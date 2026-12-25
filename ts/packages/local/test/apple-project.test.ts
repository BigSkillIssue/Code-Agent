// Recognizing an Apple project and finding what xcodebuild shall open (Python: runtime/apple.py::is_apple_project
// and the second half of XcodeBuilder.project). Ports the is_apple_project parts of tests/test_apple_tools.py and
// tests/test_apple_template.py; the other cases follow the Python code (its behaviour was measured).
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { AppleBuildError, writeAppleApp } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { findProject, isAppleProject } from "../src/index.js";
import { makeRoot, removeRoot } from "./support/processes.js";

let root = "";

beforeEach(() => {
  root = makeRoot("forge-apple-");
});

afterEach(() => {
  removeRoot(root);
});

/** Makes folders in the project. */
function folders(...names: string[]): void {
  for (const name of names) {
    mkdirSync(join(root, name));
  }
}

describe("isAppleProject", () => {
  it("recognizes a project.yml and an Xcode project", async () => {
    expect(await isAppleProject(root)).toBe(false);
    writeFileSync(join(root, "project.yml"), "name: Demo\n");
    expect(await isAppleProject(root)).toBe(true);
    const other = join(root, "other");
    mkdirSync(join(other, "Demo.xcodeproj"), { recursive: true });
    expect(await isAppleProject(other)).toBe(true);
  });

  it("recognizes the app of `forge apple new`", async () => {
    const tally = join(root, "Tally");
    expect(await writeAppleApp(tally, "Tally", "com.example.tally")).toContain(join(tally, "project.yml"));
    expect(await isAppleProject(tally)).toBe(true);
  });

  it("recognizes a workspace", async () => {
    folders("Demo.xcworkspace");
    expect(await isAppleProject(root)).toBe(true);
  });

  it("looks only at the top, and project.yml has to be a file", async () => {
    folders("project.yml", "sub", "Demo.xcodeproj.bak");
    mkdirSync(join(root, "sub", "Demo.xcodeproj"));
    writeFileSync(join(root, "Package.swift"), "");
    expect(await isAppleProject(root)).toBe(false);
    expect(await isAppleProject(join(root, "missing"))).toBe(false);
  });
});

describe("findProject", () => {
  it("prefers a workspace to a project to a package", async () => {
    writeFileSync(join(root, "Package.swift"), "");
    expect(await findProject(root)).toEqual([]);
    folders("Demo.xcodeproj");
    expect(await findProject(root)).toEqual(["-project", "Demo.xcodeproj"]);
    folders("Demo.xcworkspace");
    expect(await findProject(root)).toEqual(["-workspace", "Demo.xcworkspace"]);
  });

  it("takes the first by code point, not by locale or UTF-16", async () => {
    folders("a.xcodeproj", "\u{1f34e}.xcodeproj", "\uff5e.xcodeproj");
    expect(await findProject(root)).toEqual(["-project", "a.xcodeproj"]);
    folders("B.xcodeproj");
    expect(await findProject(root)).toEqual(["-project", "B.xcodeproj"]);
    folders("\u{1f34e}.xcworkspace", "\uff5e.xcworkspace");
    expect(await findProject(root)).toEqual(["-workspace", "\uff5e.xcworkspace"]);
  });

  it("finds names that start with a dot, as Python's glob does", async () => {
    folders(".Demo.xcodeproj");
    expect(await isAppleProject(root)).toBe(true);
    expect(await findProject(root)).toEqual(["-project", ".Demo.xcodeproj"]);
  });

  it.each([
    ["-quiet.xcworkspace", "Demo.xcodeproj"],
    ["-quiet.xcodeproj", "Package.swift"],
    ["--help.xcodeproj", "Demo.xcodeproj"], // "-" sorts before letters, so it is the one Python takes, too
  ])("refuses %s, which xcodebuild could read as an option (A8)", async (name, other) => {
    folders(name, other);
    const error = await findProject(root).catch((caught: unknown) => caught);
    expect(error).toBeInstanceOf(AppleBuildError);
    expect(error).toMatchObject({ message: `a project may not start with a dash: '${name}'`, hint: "" });
  });

  it("minds only the name it takes", async () => {
    folders("Demo.xcworkspace", "-quiet.xcodeproj");
    expect(await findProject(root)).toEqual(["-workspace", "Demo.xcworkspace"]);
  });

  it("says so when there is none", async () => {
    folders("Package.swift"); // a folder is no package
    const error = await findProject(root).catch((caught: unknown) => caught);
    expect(error).toBeInstanceOf(AppleBuildError);
    expect(error).toMatchObject({
      message: "no Xcode project here",
      hint: "add a project.yml (XcodeGen) or an .xcodeproj",
    });
  });
});
