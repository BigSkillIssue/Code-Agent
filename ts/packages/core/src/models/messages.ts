// The internal message format every provider adapter translates to and from (Python: providers/base.py).
// Keys are in Python's field order, because zod writes them in shape order and prompts and session files
// depend on it. Discriminators (`type`) have no default: the contract requires them when reading.
import { z } from "zod";

/** Who wrote a message. */
export const Role = z.enum(["system", "user", "assistant", "tool"]);
/** Who wrote a message. */
export type Role = z.infer<typeof Role>;

/** Plain text inside a message. */
export const TextPart = z.object({
  type: z.literal("text"),
  text: z.string(),
});
/** Plain text inside a message. */
export type TextPart = z.infer<typeof TextPart>;

/** An image inside a message, base64 encoded. */
export const ImagePart = z.object({
  type: z.literal("image"),
  media_type: z.string(),
  data_b64: z.string(),
});
/** An image inside a message, base64 encoded. */
export type ImagePart = z.infer<typeof ImagePart>;

/** A model's request to run one tool. */
export const ToolCall = z.object({
  id: z.string(),
  name: z.string(),
  arguments: z.record(z.string(), z.unknown()),
});
/** A model's request to run one tool. */
export type ToolCall = z.infer<typeof ToolCall>;

/** What a tool returned, as the model will see it. */
export const ToolResult = z.object({
  call_id: z.string(),
  ok: z.boolean(),
  text: z.string(),
  spill_path: z.string().nullable().default(null),
  code: z.string().nullable().default(null),
  images: z.array(ImagePart).default(() => []),
});
/** What a tool returned, as the model will see it. */
export type ToolResult = z.infer<typeof ToolResult>;

/** One turn of a conversation in the provider-neutral format. */
export const Message = z.object({
  role: Role,
  parts: z.array(z.discriminatedUnion("type", [TextPart, ImagePart])).default(() => []),
  tool_calls: z.array(ToolCall).default(() => []),
  tool_result: ToolResult.nullable().default(null),
  reasoning: z.string().nullable().default(null),
});
/** One turn of a conversation in the provider-neutral format. */
export type Message = z.infer<typeof Message>;

/** Token counts and cost of one or more model calls. */
export const Usage = z.object({
  input_tokens: z.int().default(0),
  output_tokens: z.int().default(0),
  cached_tokens: z.int().default(0),
  cost_usd: z.number().default(0),
});
/** Token counts and cost of one or more model calls. */
export type Usage = z.infer<typeof Usage>;

/** A tool as the model sees it: name, description and JSON Schema of its arguments. */
export const ToolSpec = z.object({
  name: z.string(),
  description: z.string(),
  parameters: z.record(z.string(), z.unknown()),
});
/** A tool as the model sees it: name, description and JSON Schema of its arguments. */
export type ToolSpec = z.infer<typeof ToolSpec>;

/** What a model can do and what it costs (costs in USD per 1M tokens). */
export const Capabilities = z.object({
  context_window: z.int().default(32_000),
  max_output: z.int().default(4_096),
  tools: z.boolean().default(true),
  parallel_tools: z.boolean().default(false),
  vision: z.boolean().default(false),
  reasoning: z.boolean().default(false),
  prompt_cache: z.boolean().default(false),
  web_search: z.boolean().default(false),
  cost_in: z.number().default(0),
  cost_out: z.number().default(0),
});
/** What a model can do and what it costs (costs in USD per 1M tokens). */
export type Capabilities = z.infer<typeof Capabilities>;

/** One model call. */
export const ChatRequest = z.object({
  model: z.string(),
  system: z.string(),
  messages: z.array(Message),
  tools: z.array(ToolSpec).default(() => []),
  max_output: z.int().nullable().default(null),
  temperature: z.number().nullable().default(null),
  reasoning_effort: z.enum(["low", "medium", "high"]).nullable().default(null),
  json_schema: z.record(z.string(), z.unknown()).nullable().default(null),
});
/** One model call. */
export type ChatRequest = z.infer<typeof ChatRequest>;

/** What `stream()` yields: text deltas and finished tool calls, then one item with `done`. */
export const StreamItem = z.object({
  delta: z.string().default(""),
  tool_call: ToolCall.nullable().default(null),
  done: Message.nullable().default(null),
  usage: Usage.nullable().default(null),
});
/** What `stream()` yields: text deltas and finished tool calls, then one item with `done`. */
export type StreamItem = z.infer<typeof StreamItem>;

/** A text part with its discriminator filled in. */
export function textPart(text: string): TextPart {
  return TextPart.parse({ type: "text", text });
}

/** An image part with its discriminator filled in. */
export function imagePart(mediaType: string, dataB64: string): ImagePart {
  return ImagePart.parse({ type: "image", media_type: mediaType, data_b64: dataB64 });
}

/** A message holding a single text part. */
export function textMessage(role: Role, text: string): Message {
  return Message.parse({ role, parts: [textPart(text)] });
}

/** All text parts of a message joined by newlines; images are skipped. */
export function messageText(message: Message): string {
  return message.parts.flatMap((part) => (part.type === "text" ? [part.text] : [])).join("\n");
}

/** The field-by-field sum of two usages, as a new object. */
export function addUsage(a: Usage, b: Usage): Usage {
  return {
    input_tokens: a.input_tokens + b.input_tokens,
    output_tokens: a.output_tokens + b.output_tokens,
    cached_tokens: a.cached_tokens + b.cached_tokens,
    cost_usd: a.cost_usd + b.cost_usd,
  };
}
