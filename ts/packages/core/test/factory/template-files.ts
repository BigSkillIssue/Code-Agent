// Test helper (no tests here): the products the template tests read, made once per test file (Python's
// module-scoped fixtures), and readers for their files.
import { parse as parseToml } from "smol-toml";
import { expect } from "vitest";
import { type AppManifest, appFiles, parseManifest } from "../../src/factory/index.js";
import { below, fileOf, text } from "./golden-data.js";

export type Files = Map<string, Uint8Array>;
export type JsonObject = Record<string, unknown>;

/** The text of one file of a product. */
export function read(files: Files, path: string): string {
  return text(fileOf(files, path));
}

/** A JSON object from a file of a product. */
export function json(files: Files, path: string): JsonObject {
  return JSON.parse(read(files, path)) as JsonObject;
}

/** A TOML document from a file of a product. */
export function toml(files: Files, path: string): JsonObject {
  return parseToml(read(files, path)) as JsonObject;
}

/** The manifest of a product; fails the test when it does not load. */
export function manifestOf(files: Files): AppManifest {
  const result = parseManifest(read(files, "forge.app.toml"));
  if (Array.isArray(result)) {
    throw new Error(`the manifest did not load: ${JSON.stringify(result)}`);
  }
  return result;
}

/** A value below an object by keys, as `data["a"]["b"]`. */
export function at(data: unknown, ...keys: string[]): unknown {
  let value = data;
  for (const key of keys) {
    value = (value as JsonObject | undefined)?.[key];
  }
  return value;
}

/** Stands in for `isinstance(yaml.safe_load(text), dict)`: no tabs in indents, every top-level line a key. */
export function expectYamlMapping(path: string, source: string): void {
  const lines = source.split("\n").filter((line) => line.trim() !== "" && !line.trimStart().startsWith("#"));
  expect(lines.length, path).toBeGreaterThan(0);
  for (const line of lines) {
    expect(/^ *\t/.test(line), `${path}: tab in indent: ${line}`).toBe(false);
    if (!/^\s/.test(line) && line !== "---") {
      expect(line, path).toMatch(/^("[^"]+"|'[^']+'|[A-Za-z_][\w.-]*):(\s|$)/);
    }
  }
}

/** Python's `text.count("{") == text.count("}")` for Kotlin and C# sources. */
export function expectBalancedBraces(path: string, source: string): void {
  expect(source.split("{").length, path).toBe(source.split("}").length);
}

const cache = new Map<string, Promise<Files>>();

/** appFiles for these options, made once per test file (Python's module-scoped fixtures). */
export function made(name: string, features: string[], title?: string, appsDomain?: string): Promise<Files> {
  const key = JSON.stringify([name, features, title, appsDomain]);
  const found = cache.get(key);
  if (found !== undefined) {
    return found;
  }
  const fresh = appFiles({ name, features, title, appsDomain });
  cache.set(key, fresh);
  return fresh;
}

/** The `android/` folder of a product (test_android_template.py's android()). */
export async function android(...features: string[]): Promise<Files> {
  return below(
    await made("tally-notes", ["android", ...features], "Tally Notes", "apps.forge.test"),
    "android/",
  );
}

/** The `windows/` folder of a product (test_windows_template.py's windows()). */
export async function windows(...features: string[]): Promise<Files> {
  return below(
    await made("tally-notes", ["windows", ...features], "Tally Notes", "apps.forge.test"),
    "windows/",
  );
}

/** The `apple/` folder of the product `shop` (test_apple_template.py's product_apple). */
export async function apple(...features: string[]): Promise<Files> {
  return below(await made("shop", ["apple", ...features], undefined, "apps.forge.test"), "apple/");
}

/** One target's block in an XcodeGen spec whose targets are all named `<app>_...` (split in the Python tests). */
export function targetBlock(spec: string, app: string, target: string): string {
  const start = spec.indexOf(`\n  ${target}:\n`);
  if (start < 0) {
    throw new Error(`the spec has no target ${target}`);
  }
  const rest = spec.slice(start + `\n  ${target}:\n`.length);
  const end = rest.indexOf(`\n  ${app}_`);
  return end < 0 ? rest : rest.slice(0, end);
}
