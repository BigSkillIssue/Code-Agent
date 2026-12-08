// Test helpers (no tests here): reading the contract files and comparing JSON with Python's dumps.
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

/** A parsed JSON value. */
export type Json = null | boolean | number | string | Json[] | { [key: string]: Json };

/** A parsed JSON object. */
export type JsonObject = { [key: string]: Json };

/** The repository's `contracts/` folder (test/models -> test -> core -> packages -> ts -> root). */
export const CONTRACTS_DIR = fileURLToPath(new URL("../../../../../contracts/", import.meta.url));

/** Reads and parses a JSON file. */
export function readJson(path: string): Json {
  return JSON.parse(readFileSync(path, "utf8")) as Json;
}

/** True for a JSON object (not an array, not null). */
export function isJsonObject(value: unknown): value is JsonObject {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

/** The value of a key when `value` is a JSON object, else undefined. */
export function field(value: Json | undefined, key: string): Json | undefined {
  return isJsonObject(value) ? value[key] : undefined;
}

/** A value as the JSON a reader would get: `JSON.parse(JSON.stringify(value))`. */
export function toJson(value: unknown): Json {
  return JSON.parse(JSON.stringify(value)) as Json;
}

/**
 * Every object key path in the order `JSON.stringify` writes it, e.g. `["role", "parts", "parts.0.type"]`.
 * Python's `model_dump_json` writes fields in declaration order, so equal lists mean equal key order.
 */
export function keyPaths(value: unknown, prefix = ""): string[] {
  const paths: string[] = [];
  if (Array.isArray(value)) {
    value.forEach((item, index) => {
      paths.push(...keyPaths(item, `${prefix}${index}.`));
    });
  } else if (isJsonObject(value)) {
    for (const [key, item] of Object.entries(value)) {
      paths.push(`${prefix}${key}`, ...keyPaths(item, `${prefix}${key}.`));
    }
  }
  return paths;
}
