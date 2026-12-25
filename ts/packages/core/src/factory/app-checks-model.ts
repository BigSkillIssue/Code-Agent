// The report of `forge app check` (Python: app_checks.py): one result per gate, the whole check, and how it is
// shown to people and the agent and saved as checks.json. Running the gates is @forge/local's `checkApp`.
import { z } from "zod";
import type { CommandResult } from "../models/ports.js";
import { pyLast, pyRstrip, pySplitlines } from "../models/pystr.js";

/** Where the report is saved, relative to the product, with `/`. */
export const REPORT_PATH = ".forge/out/app/checks.json";
/** How long an install may take. */
export const INSTALL_TIMEOUT_S = 900;
/** How long a check command may take. */
export const RUN_TIMEOUT_S = 900;
/** How many characters of a command's output a gate keeps. */
export const OUTPUT_TAIL = 3000;
/** The Python program that compares the committed openapi.json with the server's API (byte for byte Python's). */
export const SNAPSHOT_CHECK =
  "import sys\nfrom app.openapi_snapshot import SNAPSHOT, current, render\n" +
  "sys.exit(0 if SNAPSHOT.read_text(encoding='utf-8') == render(current()) else 1)";

/** How a gate ended; a skipped gate counts as passed. */
export const GateStatus = z.enum(["passed", "failed", "skipped"]);
/** How a gate ended; a skipped gate counts as passed. */
export type GateStatus = z.infer<typeof GateStatus>;

/** One gate's outcome; a failed gate always says how to fix it. */
export const GateResult = z.object({
  gate: z.string(),
  service: z.string().default(""),
  status: GateStatus,
  summary: z.string(),
  fix: z.string().default(""),
  output: z.string().default(""), // the end of what the commands printed
  seconds: z.number().default(0),
});
/** One gate's outcome; a failed gate always says how to fix it. */
export type GateResult = z.infer<typeof GateResult>;

/** Every gate of one check of the product. */
export const AppCheckReport = z.object({
  ok: z.boolean(),
  commit: z.string().default(""), // HEAD when the check ran
  dirty: z.boolean().default(false), // uncommitted changes were checked too
  checked_at: z.number().default(0),
  gates: z.array(GateResult).default(() => []),
});
/** Every gate of one check of the product. */
export type AppCheckReport = z.infer<typeof AppCheckReport>;

/** True unless the command ran to the end and exited 0. */
export function failed(result: CommandResult): boolean {
  return result.timed_out || result.exit_code !== 0;
}

/** The end of a command's output: stdout and stderr, the last 3000 characters. */
export function tail(result: CommandResult): string {
  const text = [pyRstrip(result.stdout), pyRstrip(result.stderr)].filter((part) => part !== "").join("\n");
  return pyLast(text, OUTPUT_TAIL);
}

/** The report for people and for the agent: one line per gate, fixes and output below. */
export function reportText(report: AppCheckReport): string {
  const failures = report.gates.filter((gate) => gate.status === "failed");
  const lines = [report.ok ? "app check: passed" : `app check: failed (${failures.length} gate(s))`];
  for (const gate of report.gates) {
    const name = gate.service ? `${gate.gate} (${gate.service})` : gate.gate;
    lines.push(`${gate.status.toUpperCase().padEnd(7)} ${name}: ${gate.summary}`);
    if (gate.status === "failed") {
      lines.push(`        fix: ${gate.fix}`);
      lines.push(
        ...pySplitlines(gate.output)
          .slice(-40)
          .map((line) => `        | ${line}`),
      );
    }
  }
  return lines.join("\n");
}

/** The text of checks.json: the report's fields in Python's order, indented by two, with a final line end. */
export function formatReportJson(report: AppCheckReport): string {
  // Built field by field, so the order is the model's whatever order the object was made in.
  const data = {
    ok: report.ok,
    commit: report.commit,
    dirty: report.dirty,
    checked_at: report.checked_at,
    gates: report.gates.map((gate) => ({
      gate: gate.gate,
      service: gate.service,
      status: gate.status,
      summary: gate.summary,
      fix: gate.fix,
      output: gate.output,
      seconds: gate.seconds,
    })),
  };
  return `${JSON.stringify(data, null, 2)}\n`;
}
