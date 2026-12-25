// The report of an Apple build the agent reads (Python: runtime/apple.py::build_report).
import type { AppleBuildResult, AppleIssue } from "../models/ports.js";
import { pyLastLines } from "../models/pystr.js";

/** How many errors a report shows. */
export const MAX_ERRORS = 30;
/** How many warnings a report shows. */
export const MAX_WARNINGS = 15;
/** How many lines of the log's end a report of a failed build shows. */
export const LOG_LINES = 40;

/** Outcome, tests, errors and warnings (paths relative to the project), and on failure the end of the log. */
export function buildReport(result: AppleBuildResult, root: string): string {
  const outcome = result.ok ? "succeeded" : "failed";
  const lines = [`${result.action} for ${result.platform} (scheme ${result.scheme}): ${outcome}`];
  if (result.action === "test") {
    lines.push(`tests: ${result.tests_run} run, ${result.tests_failed} failed`);
  }
  if (result.artifact) {
    lines.push(`archive: ${result.artifact}`);
  }
  lines.push(...issueLines(result, "error", MAX_ERRORS, root));
  lines.push(...issueLines(result, "warning", MAX_WARNINGS, root));
  if (!result.ok && result.log_tail) {
    lines.push("", "end of the build log:", ...pyLastLines(result.log_tail, LOG_LINES));
  }
  return lines.join("\n");
}

/** The lines of the first `limit` messages of one severity, and how many more there are. */
function issueLines(
  result: AppleBuildResult,
  severity: AppleIssue["severity"],
  limit: number,
  root: string,
): string[] {
  const issues = result.issues.filter((issue) => issue.severity === severity);
  const lines = issues.slice(0, limit).map((issue) => issueLine(issue, root));
  return issues.length > limit ? [...lines, `... and ${issues.length - limit} more ${severity}s`] : lines;
}

/** `file:line: severity: message`, the file relative to the project when it is inside. */
export function issueLine(issue: AppleIssue, root: string): string {
  const text = `${issue.severity}: ${issue.message}`;
  return issue.file ? `${relativeTo(issue.file, root)}:${issue.line}: ${text}` : text;
}

/**
 * The path below `root`, or the path as it is when it lies elsewhere. Always with "/", whatever this system uses:
 * the messages come from a Mac. By its text alone, as Python's `Path.relative_to`: `node:path` would resolve `..`.
 */
function relativeTo(path: string, root: string): string {
  const inner = partsOf(path);
  const outer = partsOf(root);
  return outer.every((part, i) => part === inner[i]) ? inner.slice(outer.length).join("/") || "." : path;
}

/** A path's start ("/", "//" or "" for a relative one) and its parts, as pathlib reads them. */
function partsOf(path: string): string[] {
  const [slashes = ""] = /^\/*/.exec(path) ?? [];
  // POSIX leaves the meaning of exactly two slashes open, so pathlib keeps them; more count as one.
  const start = slashes.length === 2 ? "//" : slashes.slice(0, 1);
  return [start, ...path.split("/").filter((part) => part !== "" && part !== ".")];
}
