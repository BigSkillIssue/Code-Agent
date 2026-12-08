// Task specs, questions, steps, plans and todos: the data the pipeline works on (Python: plan.py, todos.py).
// Keys are in Python's field order; list defaults are factories so that no two parses share a list.
import { z } from "zod";

/** A clarifying question for the user (2–6 options for choice/multi is a guideline, not checked). */
export const Question = z.object({
  text: z.string(),
  kind: z.enum(["choice", "multi", "text", "confirm"]),
  options: z.array(z.string()).default(() => []),
  default: z.string().nullable().default(null),
  why: z.string(),
});
/** A clarifying question for the user. */
export type Question = z.infer<typeof Question>;

/** The refined, testable description of what the user wants. */
export const TaskSpec = z.object({
  goal: z.string(),
  context: z.string(),
  requirements: z.array(z.string()),
  constraints: z.array(z.string()).default(() => []),
  acceptance_criteria: z.array(z.string()),
  assumptions: z.array(z.string()).default(() => []),
  open_questions: z.array(Question).default(() => []),
  size: z.enum(["trivial", "small", "medium", "large"]),
});
/** The refined, testable description of what the user wants. */
export type TaskSpec = z.infer<typeof TaskSpec>;

/** Where a step stands. */
export const StepStatus = z.enum(["todo", "doing", "done", "failed", "skipped"]);
/** Where a step stands. */
export type StepStatus = z.infer<typeof StepStatus>;

/** One small, verifiable unit of work in a plan. */
export const Step = z.object({
  id: z.string(),
  title: z.string(),
  detail: z.string(),
  files: z.array(z.string()).default(() => []),
  depends_on: z.array(z.string()).default(() => []),
  check: z.string(),
  role: z.string().default("coder"),
  status: StepStatus.default("todo"),
  notes: z.string().default(""),
  attempts: z.int().default(0),
});
/** One small, verifiable unit of work in a plan. */
export type Step = z.infer<typeof Step>;

/** An ordered checklist of steps for a task spec. */
export const Plan = z.object({
  spec: TaskSpec,
  steps: z.array(Step),
  version: z.int().default(1),
});
/** An ordered checklist of steps for a task spec. */
export type Plan = z.infer<typeof Plan>;

/** One item of an agent's todo list. */
export const Todo = z.object({
  content: z.string(),
  status: z.enum(["pending", "in_progress", "completed"]),
  active_form: z.string().default(""),
});
/** One item of an agent's todo list. */
export type Todo = z.infer<typeof Todo>;
