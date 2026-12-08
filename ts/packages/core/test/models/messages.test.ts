// Port of tests/test_messages.py (message part): round trips, text joining, usage sums; plus Python's defaults
// and key order for the provider models of providers/base.py.
import { describe, expect, it } from "vitest";
import type { z } from "zod";
import {
  addUsage,
  Capabilities,
  ChatRequest,
  ImagePart,
  imagePart,
  Message,
  messageText,
  Role,
  StreamItem,
  TextPart,
  ToolCall,
  ToolResult,
  ToolSpec,
  textMessage,
  textPart,
  Usage,
} from "../../src/models/index.js";
import { keyPaths, toJson } from "./json-shape.js";
import {
  CALL,
  MESSAGE,
  MESSAGE_PYTHON_JSON,
  RESULT,
  RESULT_PYTHON_JSON,
  USAGE,
  USAGE_PYTHON_JSON,
} from "./samples.js";

/** One model of test_messages.MODELS: its schema, the constructor input and Python's model_dump_json(). */
interface ModelCase {
  readonly name: string;
  readonly schema: z.ZodType;
  readonly input: unknown;
  readonly python: string;
}

// Same order and values as MODELS in tests/test_messages.py.
const MODELS: readonly ModelCase[] = [
  {
    name: "TextPart",
    schema: TextPart,
    input: { type: "text", text: "hi" },
    python: '{"type":"text","text":"hi"}',
  },
  {
    name: "ImagePart",
    schema: ImagePart,
    input: { type: "image", media_type: "image/png", data_b64: "aGk=" },
    python: '{"type":"image","media_type":"image/png","data_b64":"aGk="}',
  },
  {
    name: "ToolCall",
    schema: ToolCall,
    input: CALL,
    python: '{"id":"call_1","name":"read_file","arguments":{"path":"src/app.py","limit":10}}',
  },
  { name: "ToolResult (error)", schema: ToolResult, input: RESULT, python: RESULT_PYTHON_JSON },
  {
    name: "ToolResult (images)",
    schema: ToolResult,
    input: {
      call_id: "c2",
      ok: true,
      text: "ok",
      images: [{ type: "image", media_type: "image/png", data_b64: "" }],
    },
    python:
      '{"call_id":"c2","ok":true,"text":"ok","spill_path":null,"code":null,' +
      '"images":[{"type":"image","media_type":"image/png","data_b64":""}]}',
  },
  { name: "Message (tool calls)", schema: Message, input: MESSAGE, python: MESSAGE_PYTHON_JSON },
  {
    name: "Message (tool result)",
    schema: Message,
    input: { role: "tool", tool_result: RESULT },
    python: `{"role":"tool","parts":[],"tool_calls":[],"tool_result":${RESULT_PYTHON_JSON},"reasoning":null}`,
  },
  {
    name: "Message (text and image)",
    schema: Message,
    input: {
      role: "user",
      parts: [
        { type: "text", text: "x" },
        { type: "image", media_type: "image/jpeg", data_b64: "" },
      ],
    },
    python:
      '{"role":"user","parts":[{"type":"text","text":"x"},{"type":"image","media_type":"image/jpeg",' +
      '"data_b64":""}],"tool_calls":[],"tool_result":null,"reasoning":null}',
  },
  { name: "Usage", schema: Usage, input: USAGE, python: USAGE_PYTHON_JSON },
];

describe("message models", () => {
  // test_message_models_round_trip
  it.each(MODELS)("$name round-trips through JSON", ({ schema, input }) => {
    const model = schema.parse(input);
    const again = schema.parse(JSON.parse(JSON.stringify(model)));
    expect(again).toStrictEqual(model);
  });

  it.each(MODELS)("$name writes what Python writes, in Python's key order", ({ schema, input, python }) => {
    const model = schema.parse(input);
    expect(toJson(model)).toEqual(JSON.parse(python));
    expect(keyPaths(model)).toEqual(keyPaths(JSON.parse(python)));
  });

  it("keeps a tool-call message unchanged through a round trip", () => {
    // test_tool_call_message_survives_round_trip_unchanged
    const dumped = JSON.stringify(Message.parse(MESSAGE));
    const again = Message.parse(JSON.parse(dumped));
    expect(again.tool_calls[0]?.arguments).toEqual({ path: "src/app.py", limit: 10 });
    expect(JSON.stringify(again)).toBe(dumped);
    expect(dumped).toBe(MESSAGE_PYTHON_JSON);
  });

  it("joins the text parts of a message and skips images", () => {
    // test_message_text_joins_text_parts
    const msg = Message.parse({
      role: "user",
      parts: [
        { type: "text", text: "a" },
        { type: "image", media_type: "x", data_b64: "" },
        { type: "text", text: "b" },
      ],
    });
    expect(messageText(msg)).toBe("a\nb");
    expect(messageText(Message.parse({ role: "tool" }))).toBe("");
  });

  it("adds usages field by field", () => {
    // test_usage_adds_up
    const usage = Usage.parse(USAGE);
    const total = addUsage(usage, Usage.parse({ input_tokens: 1, output_tokens: 1, cost_usd: 0.5 }));
    expect([total.input_tokens, total.output_tokens, total.cached_tokens]).toEqual([11, 6, 2]);
    expect(total.cost_usd).toBeCloseTo(0.501);
    expect(usage).toEqual(Usage.parse(USAGE));
  });
});

describe("message builders", () => {
  it("builds a message holding one text part", () => {
    const msg = textMessage("user", "fix the login bug");
    expect(toJson(msg)).toEqual({
      role: "user",
      parts: [{ type: "text", text: "fix the login bug" }],
      tool_calls: [],
      tool_result: null,
      reasoning: null,
    });
    expect(messageText(msg)).toBe("fix the login bug");
  });

  it("fills in the part discriminator", () => {
    expect(textPart("hi")).toStrictEqual(TextPart.parse({ type: "text", text: "hi" }));
    expect(imagePart("image/png", "aGk=")).toStrictEqual(
      ImagePart.parse({ type: "image", media_type: "image/png", data_b64: "aGk=" }),
    );
  });
});

describe("reading messages", () => {
  it("requires the type of a part (decision 1: strict like the contract)", () => {
    expect(TextPart.safeParse({ text: "x" }).success).toBe(false);
    expect(Message.safeParse({ role: "user", parts: [{ text: "x" }] }).success).toBe(false);
    expect(Message.safeParse({ role: "user", parts: [{ type: "video", text: "x" }] }).success).toBe(false);
  });

  it("drops unknown keys like pydantic does", () => {
    const result = ToolResult.parse({ ...RESULT, legacy: 1 });
    expect(toJson(result)).toEqual(JSON.parse(RESULT_PYTHON_JSON));
  });

  it("knows the four roles", () => {
    for (const role of ["system", "user", "assistant", "tool"]) {
      expect(Role.parse(role)).toBe(role);
    }
    expect(Role.safeParse("bot").success).toBe(false);
    expect(Message.safeParse({}).success).toBe(false);
  });

  it("requires the fields pydantic requires", () => {
    expect(ToolCall.safeParse({ id: "c", name: "n" }).success).toBe(false);
    expect(ToolResult.safeParse({ call_id: "c", ok: true }).success).toBe(false);
    expect(ImagePart.safeParse({ type: "image", media_type: "image/png" }).success).toBe(false);
  });
});

describe("provider models have Python's defaults", () => {
  it("Capabilities", () => {
    const python =
      '{"context_window":32000,"max_output":4096,"tools":true,"parallel_tools":false,"vision":false,' +
      '"reasoning":false,"prompt_cache":false,"web_search":false,"cost_in":0.0,"cost_out":0.0}';
    expect(toJson(Capabilities.parse({}))).toEqual(JSON.parse(python));
    expect(keyPaths(Capabilities.parse({}))).toEqual(keyPaths(JSON.parse(python)));
  });

  it("ChatRequest", () => {
    const python =
      '{"model":"m","system":"s","messages":[],"tools":[],"max_output":null,"temperature":null,' +
      '"reasoning_effort":null,"json_schema":null}';
    const request = ChatRequest.parse({ model: "m", system: "s", messages: [] });
    expect(toJson(request)).toEqual(JSON.parse(python));
    expect(keyPaths(request)).toEqual(keyPaths(JSON.parse(python)));
    expect(ChatRequest.safeParse({ model: "m", system: "s" }).success).toBe(false);
    expect(
      ChatRequest.safeParse({ model: "m", system: "s", messages: [], reasoning_effort: "max" }).success,
    ).toBe(false);
  });

  it("StreamItem", () => {
    const python = '{"delta":"","tool_call":null,"done":null,"usage":null}';
    expect(toJson(StreamItem.parse({}))).toEqual(JSON.parse(python));
    expect(keyPaths(StreamItem.parse({}))).toEqual(keyPaths(JSON.parse(python)));
  });

  it("ToolSpec keeps its JSON Schema as given", () => {
    const python =
      '{"name":"read_file","description":"Read a file.","parameters":{"type":"object","properties":{}}}';
    const spec = ToolSpec.parse(JSON.parse(python));
    expect(toJson(spec)).toEqual(JSON.parse(python));
    expect(ToolSpec.safeParse({ name: "read_file", description: "Read a file." }).success).toBe(false);
  });
});
