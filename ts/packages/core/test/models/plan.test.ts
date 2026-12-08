// The plan models of plan.py and todos.py: Python's defaults, key order and literal fields. Their round trip
// inside events is in events.test.ts (test_messages.py builds them only as event payloads).
import { describe, expect, it } from "vitest";
import { Plan, Question, Step, StepStatus, TaskSpec, Todo } from "../../src/models/index.js";
import { keyPaths, toJson } from "./json-shape.js";
import { PLAN, PLAN_PYTHON_JSON, QUESTION, QUESTION_PYTHON_JSON, SPEC } from "./samples.js";

/** Asserts that a parsed model is what Python's model_dump_json() wrote, in the same key order. */
function expectPython(model: unknown, python: string): void {
  expect(toJson(model)).toEqual(JSON.parse(python));
  expect(keyPaths(model)).toEqual(keyPaths(JSON.parse(python)));
}

describe("plan models have Python's defaults", () => {
  it("Plan, TaskSpec and Step", () => {
    const plan = Plan.parse(PLAN);
    expectPython(plan, PLAN_PYTHON_JSON);
    expect(Plan.parse(JSON.parse(JSON.stringify(plan)))).toStrictEqual(plan);
  });

  it("Step", () => {
    expectPython(
      Step.parse({ id: "s1", title: "t", detail: "d", check: "true" }),
      '{"id":"s1","title":"t","detail":"d","files":[],"depends_on":[],"check":"true","role":"coder",' +
        '"status":"todo","notes":"","attempts":0}',
    );
  });

  it("Question", () => {
    expectPython(Question.parse(QUESTION), QUESTION_PYTHON_JSON);
    expectPython(
      Question.parse({ text: "Proceed?", kind: "confirm", why: "w" }),
      '{"text":"Proceed?","kind":"confirm","options":[],"default":null,"why":"w"}',
    );
  });

  it("Todo", () => {
    expectPython(
      Todo.parse({ content: "Run tests", status: "in_progress" }),
      '{"content":"Run tests","status":"in_progress","active_form":""}',
    );
  });
});

describe("plan models check what pydantic checks", () => {
  it("knows the five step states", () => {
    for (const status of ["todo", "doing", "done", "failed", "skipped"]) {
      expect(StepStatus.parse(status)).toBe(status);
    }
    expect(StepStatus.safeParse("blocked").success).toBe(false);
  });

  it("requires the fields pydantic requires", () => {
    const { size: _size, ...withoutSize } = SPEC;
    expect(TaskSpec.safeParse(withoutSize).success).toBe(false);
    expect(TaskSpec.safeParse({ ...SPEC, size: "huge" }).success).toBe(false);
    expect(Step.safeParse({ id: "s1", title: "t", detail: "d" }).success).toBe(false);
    expect(Plan.safeParse({ spec: SPEC }).success).toBe(false);
    expect(Question.safeParse({ text: "q", kind: "choice" }).success).toBe(false);
    expect(Question.safeParse({ ...QUESTION, kind: "pick" }).success).toBe(false);
    expect(Todo.safeParse({ content: "c", status: "done" }).success).toBe(false);
  });

  it("drops unknown keys like pydantic does", () => {
    const plan = Plan.parse({ ...PLAN, legacy: true, steps: [{ ...PLAN.steps[0], owner: "x" }] });
    expectPython(plan, PLAN_PYTHON_JSON);
  });

  it("gives every parse its own default lists", () => {
    const first = Step.parse({ id: "s1", title: "t", detail: "d", check: "true" });
    const second = Step.parse({ id: "s2", title: "t", detail: "d", check: "true" });
    first.depends_on.push("s0");
    first.files.push("a.py");
    expect(second.depends_on).toEqual([]);
    expect(second.files).toEqual([]);
  });
});
