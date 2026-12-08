// Everything the core reports goes through the EventBus as one of these events (Python: events.py).
// Every event starts with session_id, agent_id, ts and kind, in that order, as Python writes them. `kind`
// has no default: the contract requires it when reading, so building an event means passing it.
import { z } from "zod";
import { Message, ToolCall, ToolResult, Usage } from "./messages.js";
import { Plan, Question, Todo } from "./plan.js";

// Python's events module re-exports Todo, and callers import it from there.
export { Todo };

// The base of every event: which session and agent it belongs to, and when (`ts` in seconds, as time.time()).
const eventBase = z.object({
  session_id: z.string(),
  agent_id: z.string().default("main"),
  ts: z.number(),
});

/** A chunk of streamed model text. */
export const ModelDelta = eventBase.extend({
  kind: z.literal("model_delta"),
  text: z.string(),
});
/** A chunk of streamed model text. */
export type ModelDelta = z.infer<typeof ModelDelta>;

/** The model finished one turn. */
export const ModelDone = eventBase.extend({
  kind: z.literal("model_done"),
  message: Message,
  usage: Usage,
});
/** The model finished one turn. */
export type ModelDone = z.infer<typeof ModelDone>;

/** A tool call is about to run. */
export const ToolStarted = eventBase.extend({
  kind: z.literal("tool_started"),
  call: ToolCall,
});
/** A tool call is about to run. */
export type ToolStarted = z.infer<typeof ToolStarted>;

/** Output of a running tool so far: whole lines, throttled. */
export const ToolOutput = eventBase.extend({
  kind: z.literal("tool_output"),
  call_id: z.string(),
  text: z.string(),
});
/** Output of a running tool so far: whole lines, throttled. */
export type ToolOutput = z.infer<typeof ToolOutput>;

/** An agent replaced its todo list. */
export const TodosUpdated = eventBase.extend({
  kind: z.literal("todos_updated"),
  todos: z.array(Todo),
});
/** An agent replaced its todo list. */
export type TodosUpdated = z.infer<typeof TodosUpdated>;

/** A tool call finished. */
export const ToolFinished = eventBase.extend({
  kind: z.literal("tool_finished"),
  result: ToolResult,
});
/** A tool call finished. */
export type ToolFinished = z.infer<typeof ToolFinished>;

/** Questions for the user; the answer arrives through the Renderer. */
export const QuestionAsked = eventBase.extend({
  kind: z.literal("question"),
  questions: z.array(Question),
});
/** Questions for the user; the answer arrives through the Renderer. */
export type QuestionAsked = z.infer<typeof QuestionAsked>;

/** The plan or a step status changed. */
export const PlanUpdated = eventBase.extend({
  kind: z.literal("plan_updated"),
  plan: Plan,
});
/** The plan or a step status changed. */
export type PlanUpdated = z.infer<typeof PlanUpdated>;

/** A step finished, with or without a passing check. */
export const StepDone = eventBase.extend({
  kind: z.literal("step_done"),
  step_id: z.string(),
  ok: z.boolean(),
});
/** A step finished, with or without a passing check. */
export type StepDone = z.infer<typeof StepDone>;

/** The context was compressed. */
export const Compacted = eventBase.extend({
  kind: z.literal("compacted"),
  level: z.int(),
  tokens_before: z.int(),
  tokens_after: z.int(),
});
/** The context was compressed. */
export type Compacted = z.infer<typeof Compacted>;

/** The session ended. */
export const SessionDone = eventBase.extend({
  kind: z.literal("session_done"),
  ok: z.boolean(),
  report: z.string(),
});
/** The session ended. */
export type SessionDone = z.infer<typeof SessionDone>;

/** Something went wrong that the user should see. */
export const ErrorEvent = eventBase.extend({
  kind: z.literal("error"),
  message: z.string(),
});
/** Something went wrong that the user should see. */
export type ErrorEvent = z.infer<typeof ErrorEvent>;

/** A message between agents (send_message); agent_id is the sender. */
export const AgentMessage = eventBase.extend({
  kind: z.literal("agent_message"),
  to: z.string(),
  summary: z.string(),
  text: z.string(),
});
/** A message between agents (send_message); agent_id is the sender. */
export type AgentMessage = z.infer<typeof AgentMessage>;

/** A background sub-agent ended; its report went to the parent's inbox. */
export const AgentFinished = eventBase.extend({
  kind: z.literal("agent_finished"),
  role: z.string(),
  status: z.string(),
  report: z.string(),
});
/** A background sub-agent ended; its report went to the parent's inbox. */
export type AgentFinished = z.infer<typeof AgentFinished>;

/** The App Store Review Guidelines sections 1-5, or the HIG. */
export const GuidelineArea = z.enum(["safety", "performance", "business", "design", "legal", "hig"]);
/** The App Store Review Guidelines sections 1-5, or the HIG. */
export type GuidelineArea = z.infer<typeof GuidelineArea>;

/** How a reviewer judges one area, and the verdict of a whole review. */
export const GuidelineStatus = z.enum(["ok", "concern", "violation"]);
/** How a reviewer judges one area, and the verdict of a whole review. */
export type GuidelineStatus = z.infer<typeof GuidelineStatus>;

/** The Apple reviewer's judgement of one guideline area. */
export const GuidelineFinding = z.object({
  area: GuidelineArea,
  status: GuidelineStatus,
  guideline: z.string().default(""),
  reason: z.string(),
  fix: z.string().default(""),
});
/** The Apple reviewer's judgement of one guideline area. */
export type GuidelineFinding = z.infer<typeof GuidelineFinding>;

/** The Apple reviewer's verdict on the request, the plan, the finished app or its App Store listing. */
export const GuidelineReview = eventBase.extend({
  kind: z.literal("guideline_review"),
  stage: z.enum(["prompt", "plan", "product", "listing"]),
  verdict: GuidelineStatus,
  summary: z.string(),
  findings: z.array(GuidelineFinding).default(() => []),
  sources: z.array(z.string()).default(() => []),
  // Set when no review could be made: that is never a pass.
  error: z.string().default(""),
});
/** The Apple reviewer's verdict on the request, the plan, the finished app or its App Store listing. */
export type GuidelineReview = z.infer<typeof GuidelineReview>;

/** The release reviewer's judgement of one rulebook area (a built-in rulebook or one of the admin's). */
export const ReleaseFinding = z.object({
  area: z.string(),
  status: GuidelineStatus,
  rule: z.string().default(""),
  reason: z.string(),
  fix: z.string().default(""),
});
/** The release reviewer's judgement of one rulebook area. */
export type ReleaseFinding = z.infer<typeof ReleaseFinding>;

/** The release reviewer's verdict on the request, the plan or the finished product before it is hosted. */
export const ReleaseReview = eventBase.extend({
  kind: z.literal("release_review"),
  stage: z.enum(["prompt", "plan", "product"]),
  verdict: GuidelineStatus,
  summary: z.string(),
  findings: z.array(ReleaseFinding).default(() => []),
  areas: z.array(z.string()).default(() => []),
  // Set when no review could be made: that is never a pass.
  error: z.string().default(""),
});
/** The release reviewer's verdict on the request, the plan or the finished product before it is hosted. */
export type ReleaseReview = z.infer<typeof ReleaseReview>;

/** The 16 event schemas in the order of Python's EVENT_TYPES. */
export const EVENT_SCHEMAS = [
  ModelDelta,
  ModelDone,
  ToolStarted,
  ToolOutput,
  ToolFinished,
  TodosUpdated,
  QuestionAsked,
  PlanUpdated,
  StepDone,
  Compacted,
  SessionDone,
  ErrorEvent,
  AgentMessage,
  AgentFinished,
  GuidelineReview,
  ReleaseReview,
] as const;

/** Any event, told apart by `kind`. */
export const AnyEvent = z.discriminatedUnion("kind", EVENT_SCHEMAS);
/** Any event, told apart by `kind`. */
export type Event = z.infer<typeof AnyEvent>;

/** Parses one JSON line back into its event; throws a ZodError on data that is no event (SyntaxError on bad JSON). */
export function parseEvent(line: string): Event {
  return AnyEvent.parse(JSON.parse(line));
}
