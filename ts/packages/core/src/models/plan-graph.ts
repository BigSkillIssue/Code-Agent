// The methods of Python's Plan as free functions, because zod models are plain data: which steps can run,
// what is wrong with the dependency graph, and the plan as a checklist (Python: plan.py).
import type { Plan, Step, StepStatus } from "./plan.js";
import { compareCodePoints, pyStrip } from "./pystr.js";

/** The checkbox each step status shows in a checklist. */
export const MARKS: Readonly<Record<StepStatus, string>> = Object.freeze({
  todo: "[ ]",
  doing: "[>]",
  done: "[x]",
  failed: "[!]",
  skipped: "[-]",
});

/** All steps that could run now in parallel: still to do, every dependency done or skipped. */
export function readySteps(plan: Plan): Step[] {
  const finished = new Set(
    plan.steps.filter((s) => s.status === "done" || s.status === "skipped").map((s) => s.id),
  );
  return plan.steps.filter((s) => s.status === "todo" && s.depends_on.every((d) => finished.has(d)));
}

/** The first step that could run now, or null. */
export function nextReadyStep(plan: Plan): Step | null {
  return readySteps(plan)[0] ?? null;
}

/** The step with this id, or null. */
export function findStep(plan: Plan, stepId: string): Step | null {
  return plan.steps.find((s) => s.id === stepId) ?? null;
}

/** Errors of the plan's graph (duplicate ids, missing checks, unknown dependencies, cycles); empty = valid. */
export function validateGraph(plan: Plan): string[] {
  const errors: string[] = [];
  const ids = plan.steps.map((s) => s.id);
  const duplicates = new Set(ids.filter((id, index) => ids.indexOf(id) !== index));
  errors.push(...[...duplicates].sort(compareCodePoints).map((id) => `duplicate step id ${id}`));
  const known = new Set(ids);
  for (const step of plan.steps) {
    if (pyStrip(step.check) === "") {
      errors.push(`${step.id} has no check`);
    }
    for (const dep of step.depends_on) {
      if (!known.has(dep)) {
        errors.push(`${step.id} depends on unknown step ${dep}`);
      }
    }
    if (step.depends_on.includes(step.id)) {
      errors.push(`${step.id} depends on itself`);
    }
  }
  const cycle = findCycle(plan);
  if (cycle.length > 0) {
    errors.push(`dependency cycle: ${cycle.join(" -> ")}`);
  }
  return errors;
}

/** The plan as a checklist, one line per step: `[x] s1 Title (after s0) (failed: note)`. */
export function checklist(plan: Plan): string {
  return plan.steps
    .map((step) => {
      const after = step.depends_on.length > 0 ? ` (after ${step.depends_on.join(", ")})` : "";
      const noted = (step.status === "skipped" || step.status === "failed") && step.notes !== "";
      const note = noted ? ` (${step.status}: ${step.notes})` : "";
      return `${MARKS[step.status]} ${step.id} ${step.title}${after}${note}`;
    })
    .join("\n");
}

/** The first dependency cycle a depth-first search meets, as a closed path of ids; empty when none. */
function findCycle(plan: Plan): string[] {
  // Self-dependencies are reported on their own, so they are left out here. A Map keeps the position of a
  // duplicate id's first step but the edges of its last, as Python's dict comprehension does.
  const edges = new Map<string, string[]>();
  for (const s of plan.steps) {
    edges.set(
      s.id,
      s.depends_on.filter((d) => d !== s.id),
    );
  }
  // 1 = on the current path, 2 = fully explored.
  const state = new Map<string, 1 | 2>();

  const visit = (node: string, path: string[]): string[] => {
    state.set(node, 1);
    for (const next of edges.get(node) ?? []) {
      if (state.get(next) === 1) {
        return path.includes(next) ? [...path.slice(path.indexOf(next)), next] : [node, next];
      }
      if (edges.has(next) && !state.has(next)) {
        const found = visit(next, [...path, next]);
        if (found.length > 0) {
          return found;
        }
      }
    }
    state.set(node, 2);
    return [];
  };

  for (const start of edges.keys()) {
    if (!state.has(start)) {
      const found = visit(start, [start]);
      if (found.length > 0) {
        return found;
      }
    }
  }
  return [];
}
