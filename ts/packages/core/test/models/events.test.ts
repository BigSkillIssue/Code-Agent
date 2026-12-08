// Port of tests/test_messages.py (event part): one JSON line per event, parse_event, unique kinds, unknown kinds.
import { describe, expect, it } from "vitest";
import { z } from "zod";
import { Todo as TodoFromEvents } from "../../src/models/events.js";
import {
  AgentFinished,
  AgentMessage,
  AnyEvent,
  Compacted,
  ErrorEvent,
  EVENT_SCHEMAS,
  GuidelineFinding,
  GuidelineReview,
  ModelDelta,
  ModelDone,
  PlanUpdated,
  parseEvent,
  QuestionAsked,
  ReleaseFinding,
  ReleaseReview,
  SessionDone,
  StepDone,
  Todo,
  TodosUpdated,
  ToolFinished,
  ToolOutput,
  ToolStarted,
} from "../../src/models/index.js";
import { keyPaths, toJson } from "./json-shape.js";
import {
  CALL,
  MESSAGE,
  MESSAGE_PYTHON_JSON,
  PLAN,
  PLAN_PYTHON_JSON,
  QUESTION,
  QUESTION_PYTHON_JSON,
  RESULT,
  RESULT_PYTHON_JSON,
  USAGE,
  USAGE_PYTHON_JSON,
} from "./samples.js";

/** One event of test_messages.EVENTS: its schema, the constructor input and Python's model_dump_json(). */
interface EventCase {
  readonly name: string;
  readonly schema: z.ZodType;
  readonly input: { readonly kind: string } & Record<string, unknown>;
  readonly python: string;
}

/** The fields every event of the Python test shares; agent_id is left to its default. */
const BASE = { session_id: "s", ts: 1.0 };

/** Python's JSON of the shared fields, in Python's order (`ts` written as 1.0). */
function head(kind: string, agentId = "main"): string {
  return `{"session_id":"s","agent_id":"${agentId}","ts":1.0,"kind":"${kind}"`;
}

// Same order and values as EVENTS in tests/test_messages.py, which is also the order of EVENT_TYPES.
const EVENTS: readonly EventCase[] = [
  {
    name: "ModelDelta",
    schema: ModelDelta,
    input: { ...BASE, kind: "model_delta", text: "multi\nline" },
    python: `${head("model_delta")},"text":"multi\\nline"}`,
  },
  {
    name: "ModelDone",
    schema: ModelDone,
    input: { ...BASE, kind: "model_done", message: MESSAGE, usage: USAGE },
    python: `${head("model_done")},"message":${MESSAGE_PYTHON_JSON},"usage":${USAGE_PYTHON_JSON}}`,
  },
  {
    name: "ToolStarted",
    schema: ToolStarted,
    input: { ...BASE, agent_id: "a1", kind: "tool_started", call: CALL },
    python: `${head("tool_started", "a1")},"call":{"id":"call_1","name":"read_file","arguments":{"path":"src/app.py","limit":10}}}`,
  },
  {
    name: "ToolOutput",
    schema: ToolOutput,
    input: { ...BASE, agent_id: "a1", kind: "tool_output", call_id: "c1", text: "line 1\n" },
    python: `${head("tool_output", "a1")},"call_id":"c1","text":"line 1\\n"}`,
  },
  {
    name: "ToolFinished",
    schema: ToolFinished,
    input: { ...BASE, kind: "tool_finished", result: RESULT },
    python: `${head("tool_finished")},"result":${RESULT_PYTHON_JSON}}`,
  },
  {
    name: "TodosUpdated",
    schema: TodosUpdated,
    input: { ...BASE, kind: "todos_updated", todos: [{ content: "Run tests", status: "pending" }] },
    python: `${head("todos_updated")},"todos":[{"content":"Run tests","status":"pending","active_form":""}]}`,
  },
  {
    name: "QuestionAsked",
    schema: QuestionAsked,
    input: { ...BASE, kind: "question", questions: [QUESTION] },
    python: `${head("question")},"questions":[${QUESTION_PYTHON_JSON}]}`,
  },
  {
    name: "PlanUpdated",
    schema: PlanUpdated,
    input: { ...BASE, kind: "plan_updated", plan: PLAN },
    python: `${head("plan_updated")},"plan":${PLAN_PYTHON_JSON}}`,
  },
  {
    name: "StepDone",
    schema: StepDone,
    input: { ...BASE, kind: "step_done", step_id: "s1", ok: true },
    python: `${head("step_done")},"step_id":"s1","ok":true}`,
  },
  {
    name: "Compacted",
    schema: Compacted,
    input: { ...BASE, kind: "compacted", level: 2, tokens_before: 9000, tokens_after: 1200 },
    python: `${head("compacted")},"level":2,"tokens_before":9000,"tokens_after":1200}`,
  },
  {
    name: "SessionDone",
    schema: SessionDone,
    input: { ...BASE, kind: "session_done", ok: true, report: "all done\nreport" },
    python: `${head("session_done")},"ok":true,"report":"all done\\nreport"}`,
  },
  {
    name: "ErrorEvent",
    schema: ErrorEvent,
    input: { ...BASE, kind: "error", message: "boom" },
    python: `${head("error")},"message":"boom"}`,
  },
  {
    name: "AgentMessage",
    schema: AgentMessage,
    input: { ...BASE, agent_id: "a1", kind: "agent_message", to: "a2", summary: "hi", text: "hi" },
    python: `${head("agent_message", "a1")},"to":"a2","summary":"hi","text":"hi"}`,
  },
  {
    name: "AgentFinished",
    schema: AgentFinished,
    input: { ...BASE, agent_id: "a2", kind: "agent_finished", role: "tester", status: "done", report: "ok" },
    python: `${head("agent_finished", "a2")},"role":"tester","status":"done","report":"ok"}`,
  },
  {
    name: "GuidelineReview",
    schema: GuidelineReview,
    input: {
      ...BASE,
      agent_id: "apple-reviewer-plan",
      kind: "guideline_review",
      stage: "plan",
      verdict: "concern",
      summary: "Login needs Sign in with Apple.",
      sources: ["https://developer.apple.com/"],
      findings: [{ area: "design", status: "concern", guideline: "4.8", reason: "Google login" }],
    },
    python:
      `${head("guideline_review", "apple-reviewer-plan")},"stage":"plan","verdict":"concern",` +
      `"summary":"Login needs Sign in with Apple.","findings":[{"area":"design","status":"concern",` +
      `"guideline":"4.8","reason":"Google login","fix":""}],"sources":["https://developer.apple.com/"],"error":""}`,
  },
  {
    name: "ReleaseReview",
    schema: ReleaseReview,
    input: {
      ...BASE,
      agent_id: "release-reviewer-product",
      kind: "release_review",
      stage: "product",
      verdict: "violation",
      summary: "Posts cannot be reported.",
      areas: ["content", "shop_rules"],
      findings: [{ area: "content", status: "violation", rule: "DSA Art. 16", reason: "no report button" }],
    },
    python:
      `${head("release_review", "release-reviewer-product")},"stage":"product","verdict":"violation",` +
      `"summary":"Posts cannot be reported.","findings":[{"area":"content","status":"violation",` +
      `"rule":"DSA Art. 16","reason":"no report button","fix":""}],"areas":["content","shop_rules"],"error":""}`,
  },
];

describe("events", () => {
  // test_event_is_one_json_line_and_parses_back
  it.each(EVENTS)("$name is one JSON line and parses back", ({ schema, input }) => {
    const event = schema.parse(input);
    const line = JSON.stringify(event);
    expect(line).not.toContain("\n");
    const parsed = parseEvent(line);
    expect(parsed.kind).toBe(input.kind);
    expect(schema.safeParse(parsed).success).toBe(true);
    expect(parsed).toStrictEqual(event);
  });

  it.each(EVENTS)("$name writes what Python writes, in Python's key order", ({ schema, input, python }) => {
    const event = schema.parse(input);
    expect(toJson(event)).toEqual(JSON.parse(python));
    expect(keyPaths(event)).toEqual(keyPaths(JSON.parse(python)));
  });

  it("has one unique kind per event type", () => {
    // test_every_event_kind_is_unique
    const kinds = EVENTS.map((event) => event.input.kind);
    expect(new Set(kinds).size).toBe(kinds.length);
    expect(kinds.length).toBe(EVENT_SCHEMAS.length);
    expect(EVENT_SCHEMAS.length).toBe(16);
  });

  it("lists the event schemas in Python's EVENT_TYPES order", () => {
    EVENTS.forEach(({ name, input }, index) => {
      expect(EVENT_SCHEMAS[index]?.safeParse(input).success, name).toBe(true);
    });
  });

  it("rejects an unknown event kind", () => {
    // test_unknown_event_kind_is_rejected
    const line = '{"session_id": "s", "ts": 1.0, "kind": "nope"}';
    expect(() => parseEvent(line)).toThrow(z.ZodError);
    const result = AnyEvent.safeParse(JSON.parse(line));
    expect(result.error?.issues.map((issue) => issue.path)).toContainEqual(["kind"]);
  });

  it("rejects an event without kind, even though Python's constructor fills it in", () => {
    expect(() => parseEvent('{"session_id": "s", "ts": 1.0, "text": "x"}')).toThrow(z.ZodError);
    expect(ModelDelta.safeParse({ session_id: "s", ts: 1.0, text: "x" }).success).toBe(false);
  });

  it("rejects missing required fields and invalid JSON", () => {
    expect(() => parseEvent('{"session_id": "s", "ts": 1.0, "kind": "model_delta"}')).toThrow(z.ZodError);
    expect(() => parseEvent('{"agent_id": "main", "ts": 1.0, "kind": "error", "message": "m"}')).toThrow(
      z.ZodError,
    );
    expect(() => parseEvent('{"session_id": "s", "kind": "error", "message": "m"}')).toThrow(z.ZodError);
    expect(() => parseEvent('{"session_id": "s", "ts": 1.0, "kind": "error"')).toThrow();
  });

  it("drops unknown fields and fills in the default agent", () => {
    const parsed = parseEvent('{"session_id": "s", "ts": 1.5, "kind": "error", "message": "m", "extra": 1}');
    expect(toJson(parsed)).toEqual({
      session_id: "s",
      agent_id: "main",
      ts: 1.5,
      kind: "error",
      message: "m",
    });
    expect(keyPaths(parsed)).toEqual(["session_id", "agent_id", "ts", "kind", "message"]);
  });

  it("checks the literal fields of reviews", () => {
    const finding = { area: "design", status: "concern", reason: "r" };
    expect(GuidelineFinding.safeParse(finding).success).toBe(true);
    expect(GuidelineFinding.safeParse({ ...finding, area: "content" }).success).toBe(false);
    expect(ReleaseFinding.safeParse({ ...finding, area: "content" }).success).toBe(true);
    expect(ReleaseFinding.safeParse({ ...finding, status: "fine" }).success).toBe(false);
    const review = { ...BASE, stage: "listing", verdict: "ok", summary: "s" };
    expect(GuidelineReview.safeParse({ ...review, kind: "guideline_review" }).success).toBe(true);
    expect(ReleaseReview.safeParse({ ...review, kind: "release_review" }).success).toBe(false);
  });

  it("re-exports Todo from the events module, as events.Todo in Python", () => {
    expect(TodoFromEvents).toBe(Todo);
  });
});
