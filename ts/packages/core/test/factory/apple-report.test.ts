// The report of an Apple build the agent reads, against the Python data in contracts/golden/apple. Also ports the
// report texts of tests/test_apple_tools.py; the agent's tools around them are not ported (port note, A5).
import { describe, expect, it } from "vitest";
import { buildReport, issueLine } from "../../src/factory/index.js";
import { AppleBuildResult, AppleIssue } from "../../src/models/index.js";
import { type ReportCase, readApple } from "./apple-golden.js";

const ROOT = "/work/project";

describe("buildReport", () => {
  const { cases } = readApple<{ cases: ReportCase[] }>("build-report.json");

  it.each(cases)("$name", ({ root, result, report }) => {
    expect(buildReport(result, root)).toBe(report);
  });

  it("reports a green build briefly", () => {
    const green = AppleBuildResult.parse({ ok: true, platform: "ios", action: "build", scheme: "Demo_iOS" });
    expect(buildReport(green, ROOT)).toBe("build for ios (scheme Demo_iOS): succeeded");
  });

  it("lists errors, tests and the log's end of a failed build", () => {
    const file = `${ROOT}/Sources/App.swift`;
    const failed = AppleBuildResult.parse({
      ok: false,
      platform: "macos",
      action: "test",
      scheme: "Demo_macOS",
      issues: [
        { severity: "error", message: "cannot find 'foo' in scope", file, line: 12 },
        { severity: "warning", message: "variable 'x' was never used", file, line: 3 },
        { severity: "error", message: "linker command failed" },
      ],
      tests_run: 4,
      tests_failed: 1,
      log_tail: "** TEST FAILED **",
    });
    const lines = buildReport(failed, ROOT).split("\n");
    expect(lines[0]).toBe("test for macos (scheme Demo_macOS): failed");
    expect(lines).toContain("tests: 4 run, 1 failed");
    expect(lines).toContain("Sources/App.swift:12: error: cannot find 'foo' in scope"); // relative to the root
    expect(lines).toContain("error: linker command failed");
    expect(lines).toContain("Sources/App.swift:3: warning: variable 'x' was never used");
    expect(lines.at(-1)).toBe("** TEST FAILED **");
  });

  it("says where an archive is", () => {
    const artifact = "/builds/Demo_iOS-ios.xcarchive";
    const archived = AppleBuildResult.parse({
      ok: true,
      platform: "ios",
      action: "archive",
      scheme: "Demo_iOS",
      artifact,
    });
    expect(buildReport(archived, ROOT)).toContain(`archive: ${artifact}`);
  });
});

describe("issueLine", () => {
  it("shows a file inside the project relative to it, any other as it is", () => {
    const line = (file: string): string =>
      issueLine(AppleIssue.parse({ severity: "error", message: "m", file, line: 2 }), ROOT);
    expect(line(`${ROOT}/a/B.swift`)).toBe("a/B.swift:2: error: m");
    expect(line(`${ROOT}s/B.swift`)).toBe(`${ROOT}s/B.swift:2: error: m`);
    expect(line("")).toBe("error: m");
  });
});
