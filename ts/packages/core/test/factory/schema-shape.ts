// Test helper (no tests here): two differences between zod's and pydantic's JSON Schema of the app manifest that
// do not change what a reader accepts, removed before test/models/schema-normalize.ts compares them.
// - zod writes a regex's source, in which JavaScript escapes "/" ("^\/"); pydantic writes the pattern ("^/").
// - zod types a number literal as "number" (`z.literal(1)`); pydantic types `Literal[1]` as "integer".
import { isJsonObject, type Json } from "../models/json-shape.js";

/** The schema with escaped slashes in patterns unescaped and integer constants typed "integer". */
export function factorySchema(node: Json): Json {
  if (Array.isArray(node)) {
    return node.map(factorySchema);
  }
  if (!isJsonObject(node)) {
    return node;
  }
  const out: { [key: string]: Json } = {};
  for (const [key, value] of Object.entries(node)) {
    out[key] =
      key === "pattern" && typeof value === "string" ? value.replaceAll("\\/", "/") : factorySchema(value);
  }
  const { const: constant, type } = out;
  if (type === "number" && typeof constant === "number" && Number.isInteger(constant)) {
    return { ...out, type: "integer" };
  }
  return out;
}
