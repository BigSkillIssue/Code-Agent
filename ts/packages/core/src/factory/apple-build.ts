// Reading what xcodebuild and simctl print: schemes, messages, test counts and the log's end (Python:
// xcode_builder.py::pick_scheme, parse_build and XcodeBuilder.scheme). Everything here is text from outside, and a
// build log can be very large: it is read line by line, with patterns that never look at a line twice.
import { AppleBuildError } from "../models/errors.js";
import type { AppleAction, AppleBuildResult, AppleIssue, ApplePlatform } from "../models/ports.js";
import { ownCopy, pyHead, pyLastLines, pyLines, pyStrip } from "../models/pystr.js";
import { checkedScheme } from "./apple-checks.js";
import { isTable } from "./manifest-lax.js";

/** What to do when an Xcode program is missing. */
export const XCODE_HINT = "install Xcode (App Store) and run `sudo xcode-select -s /Applications/Xcode.app`";
/** How many lines of a build's log its result keeps. */
export const LOG_TAIL_LINES = 60;

const SCHEME_WORDS: Readonly<Record<ApplePlatform, readonly string[]>> = {
  ios: ["ios", "iphone"],
  ipados: ["ipados", "ipad", "ios"],
  macos: ["macos", "mac"],
  watchos: ["watchos", "watch"],
};
// Python's `\d` is every Unicode digit, JavaScript's only 0-9. The patterns are bounded and leave the message to
// `slice`: V8 has a limited stack for `.+` and `\p{Nd}+` in one line of some hundred megabytes. 4300 digits are
// the most Python's `int()` takes.
const DIGITS = String.raw`\p{Nd}{1,4300}`;
const PLACE = new RegExp(`^(${DIGITS})(?::${DIGITS})?: (error|warning): `, "u"); // after "/the/file.swift:"
const PLAIN = /^(?:xcodebuild: )?(error|warning): /;
const TESTS = new RegExp(`Executed (${DIGITS}) tests?, with (${DIGITS}) failures?`, "gu");
const DIGIT = /^\p{Nd}$/u;

/** Python's truth value of parsed JSON: unlike in JavaScript, an empty object or list is false. */
export function isTruthy(value: unknown): boolean {
  return typeof value === "object" && value !== null ? Object.keys(value).length > 0 : Boolean(value);
}

/** The value of one decimal digit of any script. */
function digitValue(digit: string): number {
  const code = digit.codePointAt(0) ?? 0;
  // Unicode has the digits of every script in a row from 0 to 9 (and some rows right after one another).
  let first = code;
  while (DIGIT.test(String.fromCodePoint(first - 1))) {
    first -= 1;
  }
  return (code - first) % 10;
}

/** A run of digits as Python's `int()` reads it, at most Number.MAX_SAFE_INTEGER. */
export function pyInt(digits: string): number {
  const ascii = /^[0-9]+$/.test(digits) ? digits : Array.from(digits, digitValue).join("");
  return Math.min(Number(ascii), Number.MAX_SAFE_INTEGER);
}

/** The JSON object a tool printed; no output at all counts as an empty one. */
export function parseToolJson(tool: string, stdout: string, stderr = ""): Record<string, unknown> {
  const problem = pyStrip(stderr);
  if (stdout === "" && problem === "") {
    return {};
  }
  try {
    const value: unknown = JSON.parse(stdout);
    if (isTable(value)) {
      return value;
    }
  } catch {
    // No JSON: reported below, together with JSON that is no object.
  }
  const [line = ""] = pyLines(pyStrip(stdout) || problem);
  const shown = ownCopy(pyHead(line, 300));
  throw new AppleBuildError(`${tool} did not print JSON${shown === "" ? "" : `: ${shown}`}`);
}

/**
 * The scheme named after the platform, by the end of its name first (Stopwatch_iOS builds iOS, not watchOS), else
 * the only scheme there is.
 */
export function pickScheme(schemes: readonly string[], platform: ApplePlatform): string | null {
  const words = SCHEME_WORDS[platform];
  const named = (matches: (name: string, word: string) => boolean): string | undefined => {
    for (const word of words) {
      const found = schemes.find((scheme) => matches(scheme.toLowerCase(), word));
      if (found !== undefined) {
        return found;
      }
    }
    return undefined;
  };
  const found = named((name, word) => name.endsWith(word)) ?? named((name, word) => name.includes(word));
  return found ?? (schemes.length === 1 ? (schemes[0] ?? null) : null);
}

/** The schemes in the answer of `xcodebuild -list`: the workspace's, else the project's. */
export function schemesOf(listing: Readonly<Record<string, unknown>>): string[] {
  const { workspace, project } = listing as { readonly workspace?: unknown; readonly project?: unknown };
  const place = isTruthy(workspace) ? workspace : project;
  const { schemes } = (isTable(place) ? place : {}) as { readonly schemes?: unknown };
  return Array.isArray(schemes) ? schemes.map((scheme: unknown) => String(scheme)) : [];
}

/** The scheme that builds the platform; an AppleBuildError when that is not clear. */
export function chooseScheme(schemes: readonly string[], platform: ApplePlatform): string {
  const chosen = pickScheme(schemes, platform);
  if (!chosen) {
    throw new AppleBuildError(
      `which scheme builds ${platform}? found: ${schemes.join(", ") || "none"}`,
      "pass scheme, or name schemes after their platform (App_iOS, App_macOS)",
    );
  }
  return checkedScheme(chosen);
}

/** The compiler's (`/file:line:column: error: ...`) or the build system's message in a line of the log, or null. */
function issueOf(line: string): AppleIssue | null {
  const colon = line.startsWith("/") ? line.indexOf(":") : -1;
  if (colon > 1) {
    const rest = line.slice(colon + 1);
    const [place, number = "", severity = ""] = PLACE.exec(rest) ?? [];
    const file = line.slice(0, colon);
    return place === undefined ? null : newIssue(severity, rest.slice(place.length), file, pyInt(number));
  }
  const [start, severity = ""] = PLAIN.exec(line) ?? [];
  return start === undefined ? null : newIssue(severity, line.slice(start.length), "", 0);
}

/** A message with its text trimmed; null when there is no text at all, which no pattern of Python's takes. */
function newIssue(severity: string, text: string, file: string, line: number): AppleIssue | null {
  return text === "" ? null : { severity: severityOf(severity), message: pyStrip(text), file, line };
}

/** The severity a message names. */
function severityOf(word: string): AppleIssue["severity"] {
  return word === "error" ? "error" : "warning";
}

/** The messages of a log, each once, in the order they came; none of them keeps the log in memory. */
function issuesOf(out: string): AppleIssue[] {
  const issues = new Map<string, AppleIssue>();
  for (const line of pyLines(out)) {
    const issue = issueOf(line);
    if (issue !== null) {
      const key = JSON.stringify([issue.severity, issue.file, issue.line, issue.message]);
      if (!issues.has(key)) {
        issues.set(key, { ...issue, message: ownCopy(issue.message), file: ownCopy(issue.file) });
      }
    }
  }
  return [...issues.values()];
}

/** How many tests ran and failed: the last count is the one of the whole run. */
function testCounts(out: string): [run: number, failed: number] {
  let counts: [number, number] = [0, 0];
  for (const [, run = "", failed = ""] of out.matchAll(TESTS)) {
    counts = [pyInt(run), pyInt(failed)];
  }
  return counts;
}

/** The messages (each once, in order), test counts and log end of an xcodebuild run. */
export function parseBuild(
  out: string,
  ok: boolean,
  platform: ApplePlatform,
  action: AppleAction,
  scheme: string,
  artifact: string,
): AppleBuildResult {
  const [tests_run, tests_failed] = testCounts(out);
  const log_tail = ownCopy(pyLastLines(pyStrip(out), LOG_TAIL_LINES).join("\n"));
  return { ok, platform, action, scheme, issues: issuesOf(out), tests_run, tests_failed, log_tail, artifact };
}
