// Every event of the golden runs and evals (contracts/golden/{runs,evals}/*.json, written by the Python
// Forge) parses with parseEvent and writes back the same JSON. Compared as parsed JSON, not as text: the
// files have sorted keys, and Python writes 0.0 where JavaScript writes 0.
import { readdirSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { parseEvent } from "../../src/models/index.js";
import { CONTRACTS_DIR, field, type Json, readJson, toJson } from "./json-shape.js";

/** The event list of one golden file. */
interface GoldenFile {
  readonly file: string;
  readonly events: readonly Json[];
}

/** Every golden run and eval with an event stream (evals/summary.json has none). */
function goldenFiles(): GoldenFile[] {
  const found: GoldenFile[] = [];
  for (const dir of ["runs", "evals"]) {
    const folder = join(CONTRACTS_DIR, "golden", dir);
    for (const name of readdirSync(folder)
      .filter((n) => n.endsWith(".json"))
      .sort()) {
      const events = field(readJson(join(folder, name)), "events");
      if (Array.isArray(events)) {
        found.push({ file: `${dir}/${name}`, events });
      }
    }
  }
  return found;
}

const FILES = goldenFiles();

describe("golden event streams", () => {
  it("finds the 3 runs and 33 evals", () => {
    expect(FILES.filter((f) => f.file.startsWith("runs/"))).toHaveLength(3);
    expect(FILES.filter((f) => f.file.startsWith("evals/"))).toHaveLength(33);
  });

  it.each(FILES)("$file: every event parses and writes back unchanged", ({ events }) => {
    expect(events.length).toBeGreaterThan(0);
    for (const event of events) {
      const parsed = parseEvent(JSON.stringify(event));
      expect(toJson(parsed)).toEqual(event);
    }
  });

  it("covers the event kinds the runs produce", () => {
    const kinds = new Set(FILES.flatMap((f) => f.events).map((event) => field(event, "kind")));
    expect([...kinds].sort()).toEqual([
      "model_delta",
      "model_done",
      "session_done",
      "tool_finished",
      "tool_output",
      "tool_started",
    ]);
  });
});
