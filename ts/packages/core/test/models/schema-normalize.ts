// Test helper (no tests here): brings a pydantic JSON Schema from contracts/schemas and the output of
// `z.toJSONSchema(schema, { io: "input" })` into one comparable form. The Python files stay the reference;
// only differences that do not change what a reader accepts are removed (docs/umbau/u10-port-note.md, section 4).
import { field, isJsonObject, type Json, type JsonObject } from "./json-shape.js";

/** Keywords that carry no validation meaning here, or that are compared separately (`default`). */
const IGNORED = new Set(["title", "description", "$schema", "$id", "$defs", "discriminator", "default"]);

/** zod adds these bounds to every integer; pydantic does not. */
const INTEGER_BOUND = Number.MAX_SAFE_INTEGER;

const ADDITIONAL = "additionalProperties";

/** Normalizes a whole schema document, resolving `$ref`s against its own `$defs`. */
export function normalizeSchema(schema: Json): Json {
  const defs = field(schema, "$defs");
  return normalizeNode(schema, isJsonObject(defs) ? defs : {});
}

/** The defaults the top-level properties declare, without single-value discriminators (`const`). */
export function topLevelDefaults(schema: Json): JsonObject {
  const found: JsonObject = {};
  const properties = field(schema, "properties");
  if (!isJsonObject(properties)) {
    return found;
  }
  for (const [name, prop] of Object.entries(properties)) {
    if (isJsonObject(prop) && "default" in prop && !("const" in prop)) {
      found[name] = field(prop, "default") ?? null;
    }
  }
  return found;
}

/** Every object node with `properties` anywhere in a schema, with a label for messages. */
export function objectNodes(node: Json, label = ""): Array<[string, JsonObject]> {
  const found: Array<[string, JsonObject]> = [];
  if (Array.isArray(node)) {
    for (const item of node) {
      found.push(...objectNodes(item, label));
    }
  } else if (isJsonObject(node)) {
    if (isJsonObject(field(node, "properties"))) {
      found.push([label, node]);
    }
    for (const [key, value] of Object.entries(node)) {
      found.push(...objectNodes(value, key));
    }
  }
  return found;
}

/** Replaces a `$ref` by its target; keywords next to the `$ref` win over the target's. */
function resolveRef(node: JsonObject, defs: JsonObject): JsonObject {
  const ref = field(node, "$ref");
  if (typeof ref !== "string") {
    return node;
  }
  const target = defs[ref.replace(/^#\/\$defs\//, "")];
  if (!isJsonObject(target)) {
    throw new Error(`unresolved $ref ${ref}`);
  }
  const { $ref: _ref, ...siblings } = node;
  return { ...resolveRef(target, defs), ...siblings };
}

/** `type: ["string", "null"]` (zod) becomes `anyOf: [{type: "string"}, {type: "null"}]` (pydantic). */
function expandTypeList(node: JsonObject): JsonObject {
  const types = field(node, "type");
  if (!Array.isArray(types)) {
    return node;
  }
  const { type: _type, ...rest } = node;
  const alternatives = types.map((type): Json => (type === "null" ? { type } : { ...rest, type }));
  return { anyOf: alternatives };
}

/** A key-sorted JSON text, so that sets of alternatives can be sorted the same way on both sides. */
function canonical(value: Json): string {
  if (Array.isArray(value)) {
    return `[${value.map(canonical).join(",")}]`;
  }
  if (isJsonObject(value)) {
    const keys = Object.keys(value).sort();
    return `{${keys.map((key) => `${JSON.stringify(key)}:${canonical(value[key] ?? null)}`).join(",")}}`;
  }
  return JSON.stringify(value);
}

/** True for zod's `propertyNames: {type: "string"}`, which every JSON object satisfies anyway. */
function isStringKeys(value: Json): boolean {
  return isJsonObject(value) && Object.keys(value).length === 1 && field(value, "type") === "string";
}

/** Normalizes the value of one keyword, or returns undefined to drop it. */
function normalizeKeyword(key: string, value: Json, defs: JsonObject): Json | undefined {
  if (IGNORED.has(key) || (key === "propertyNames" && isStringKeys(value))) {
    return undefined;
  }
  if ((key === "minimum" && value === -INTEGER_BOUND) || (key === "maximum" && value === INTEGER_BOUND)) {
    return undefined;
  }
  if (key === "properties" && isJsonObject(value)) {
    return Object.fromEntries(Object.entries(value).map(([name, prop]) => [name, normalizeNode(prop, defs)]));
  }
  if ((key === "anyOf" || key === "oneOf") && Array.isArray(value)) {
    const alternatives = value.map((item) => normalizeNode(item, defs));
    return alternatives.sort((a, b) => canonical(a).localeCompare(canonical(b)));
  }
  if ((key === "required" || key === "enum") && Array.isArray(value)) {
    return [...value].sort((a, b) => canonical(a).localeCompare(canonical(b)));
  }
  if (key === "items" || key === "additionalProperties") {
    return normalizeNode(value, defs);
  }
  return value;
}

/** Normalizes one schema node and everything below it. */
function normalizeNode(raw: Json, defs: JsonObject): Json {
  if (!isJsonObject(raw)) {
    return raw;
  }
  const node = expandTypeList(resolveRef(raw, defs));
  const out: JsonObject = {};
  for (const [key, value] of Object.entries(node)) {
    const normalized = normalizeKeyword(key, value, defs);
    if (normalized !== undefined) {
      // A union is a set of alternatives: pydantic's oneOf (AnyEvent) and zod's oneOf/anyOf are compared alike.
      out[key === "oneOf" ? "anyOf" : key] = normalized;
    }
  }
  // dict[str, Any]: pydantic writes `additionalProperties: true`, zod's z.record(..., z.unknown()) writes `{}`.
  const extra = field(out, ADDITIONAL);
  if (!("properties" in out) && isJsonObject(extra) && Object.keys(extra).length === 0) {
    out[ADDITIONAL] = true;
  }
  return out;
}
