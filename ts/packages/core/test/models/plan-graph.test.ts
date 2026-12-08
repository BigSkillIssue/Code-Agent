// Port of tests/test_plan.py: the methods of Plan as free functions (next ready step, graph checks, checklist).
import { describe, expect, it } from "vitest";
import {
  checklist,
  findStep,
  MARKS,
  nextReadyStep,
  Plan,
  readySteps,
  type StepStatus,
  validateGraph,
} from "../../src/models/index.js";

const SPEC = { goal: "g", context: "c", requirements: [], acceptance_criteria: ["a"], size: "medium" };

/** A plan over the steps, as `plan(*steps)` in test_plan.py. */
function plan(...steps: object[]): Plan {
  return Plan.parse({ spec: SPEC, steps });
}

/** A step input, as `step(sid, *deps, status=..., check=...)` in test_plan.py. */
function step(sid: string, deps: string[] = [], status: StepStatus = "todo", check = "pytest"): object {
  return { id: sid, title: `do ${sid}`, detail: "", depends_on: deps, status, check };
}

/** The ids of steps, in order. */
function ids(steps: readonly { id: string }[]): string[] {
  return steps.map((s) => s.id);
}

describe("ready steps", () => {
  it("respects dependencies and skips", () => {
    // test_next_ready_step_respects_dependencies_and_skips
    const p = plan(
      step("s1", [], "done"),
      step("s2", ["s3"]),
      step("s3", ["s1"]),
      step("s4", ["s5"]),
      step("s5", [], "skipped"),
    );
    expect(nextReadyStep(p)?.id).toBe("s3");
    expect(ids(readySteps(p))).toEqual(["s3", "s4"]);
  });

  it("has no ready step when all are done or blocked", () => {
    // test_no_ready_step_when_all_done_or_blocked
    expect(nextReadyStep(plan(step("s1", [], "done")))).toBeNull();
    expect(nextReadyStep(plan(step("s1", ["s2"]), step("s2", [], "failed")))).toBeNull();
  });

  it("lists independent steps", () => {
    // test_ready_steps_lists_independent_steps
    const p = plan(step("s1"), step("s2"), step("s3", ["s1"]));
    expect(ids(readySteps(p))).toEqual(["s1", "s2"]);
  });

  it("only lists steps still to do", () => {
    const p = plan(step("s1", [], "doing"), step("s2", [], "failed"), step("s3"));
    expect(ids(readySteps(p))).toEqual(["s3"]);
  });
});

describe("validateGraph", () => {
  it("finds every problem", () => {
    // test_validate_graph_finds_every_problem
    const p = plan(
      step("s1"),
      step("s1"),
      step("s2", ["s9"]),
      step("s3", [], "todo", " "),
      step("s4", ["s5"]),
      step("s5", ["s4"]),
    );
    const errors = validateGraph(p);
    expect(errors).toContain("duplicate step id s1");
    expect(errors).toContain("s2 depends on unknown step s9");
    expect(errors).toContain("s3 has no check");
    expect(
      errors.some((e) => e.startsWith("dependency cycle:") && e.includes("s4") && e.includes("s5")),
    ).toBe(true);
    // Python's full answer for this plan, character for character and in its order.
    expect(errors).toEqual([
      "duplicate step id s1",
      "s2 depends on unknown step s9",
      "s3 has no check",
      "dependency cycle: s4 -> s5 -> s4",
    ]);
  });

  it("has no errors for a valid graph", () => {
    // test_valid_graph_has_no_errors
    expect(validateGraph(plan(step("s1"), step("s2", ["s1"]), step("s3", ["s1", "s2"])))).toEqual([]);
  });

  it("reports a self-dependency", () => {
    // test_self_dependency_is_an_error
    const errors = validateGraph(plan(step("s1", ["s1"])));
    expect(errors).toContain("s1 depends on itself");
    expect(errors).toEqual(["s1 depends on itself"]);
  });

  // Expected values below come from `uv run python` against src/forge/plan.py.
  it("strips checks as Python's str.strip does", () => {
    // U+001F is whitespace for str.strip (JavaScript's trim keeps it); U+FEFF is not (trim removes it).
    expect(validateGraph(plan(step("s1", [], "todo", "\x1f")))).toEqual(["s1 has no check"]);
    expect(validateGraph(plan(step("s1", [], "todo", "﻿")))).toEqual([]);
  });

  it("reports duplicate ids in code-point order, as Python's sorted()", () => {
    // UTF-16 order would put the astral id (surrogate U+D83D) before U+E000.
    const astral = "s\u{1F600}";
    const privateUse = "s";
    const p = plan(step(astral), step(astral), step(privateUse), step(privateUse));
    expect(validateGraph(p)).toEqual([`duplicate step id ${privateUse}`, `duplicate step id ${astral}`]);
  });

  it("reports only the cycle itself, not the steps leading into it", () => {
    const p = plan(step("s1", ["s2"]), step("s2", ["s3"]), step("s3", ["s2"]));
    expect(validateGraph(p)).toEqual(["dependency cycle: s2 -> s3 -> s2"]);
  });

  it("reports duplicate ids and a cycle in Python's order", () => {
    const p = plan(step("s2"), step("s1", ["s2"]), step("s2", ["s1"]));
    expect(validateGraph(p)).toEqual(["duplicate step id s2", "dependency cycle: s2 -> s1 -> s2"]);
  });
});

describe("findStep", () => {
  it("returns the step with the id, or null", () => {
    const p = plan(step("s1"), step("s2", ["s1"]));
    expect(findStep(p, "s2")?.depends_on).toEqual(["s1"]);
    expect(findStep(p, "s9")).toBeNull();
  });
});

describe("checklist", () => {
  it("marks status and dependencies", () => {
    // test_checklist
    const p = plan(step("s1", [], "done"), step("s2", ["s1"], "doing"));
    expect(checklist(p)).toBe("[x] s1 do s1\n[>] s2 do s2 (after s1)");
  });

  it("adds the notes of failed and skipped steps", () => {
    const p = plan(
      step("s1", [], "done"),
      step("s2", ["s1"], "failed"),
      step("s3", ["s1", "s2"], "skipped"),
      step("s4"),
    );
    const [s1, s2, s3] = p.steps;
    if (s1 === undefined || s2 === undefined || s3 === undefined) {
      throw new Error("plan lost its steps");
    }
    s1.notes = "not shown when done";
    s2.notes = "tests red";
    s3.notes = "not needed";
    expect(checklist(p)).toBe(
      "[x] s1 do s1\n[!] s2 do s2 (after s1) (failed: tests red)\n" +
        "[-] s3 do s3 (after s1, s2) (skipped: not needed)\n[ ] s4 do s4",
    );
  });

  it("has a mark for every step status", () => {
    expect(MARKS).toEqual({ todo: "[ ]", doing: "[>]", done: "[x]", failed: "[!]", skipped: "[-]" });
  });

  it("cannot change the marks", () => {
    expect(Object.isFrozen(MARKS)).toBe(true);
  });
});
