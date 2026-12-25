// The template engine of `forge app new` (Python: app_template.py). Templates live in
// `templates/<kind>/**.tmpl`; a path part `dot-x` becomes `.x`, the files of a feature live in
// `templates/<kind>/+<feature>/` and are added (or replace the file of the same path) only when it is asked for,
// lines between `@@if <feature>@@` and `@@end@@` (with an optional `@@else@@`) are kept only with it, and
// `@@name@@` is replaced by a value.
import type { Dirent } from "node:fs";
import { readdir, readFile, stat } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { compareCodePoints, pyStrip } from "../models/pystr.js";
import { FEATURES } from "./names.js";

/** The kind of template `forge app new` writes. */
export const KIND = "fullstack";
const SUFFIX = ".tmpl";
const OPTIONAL = "+"; // the folder of a feature's own files: templates/<kind>/+<feature>/
const PLACEHOLDER = /@@([a-z_]+)@@/g;

// The one place the default root is found: the Python Forge's templates, read unchanged during the migration.
// The module sits in <repo>/ts/packages/core/src/factory, or one folder deeper once built into dist/.
const UP = import.meta.url.includes("/dist/src/factory/") ? "../../../../../../" : "../../../../../";
/** The Python Forge's templates (<repo>/src/forge/templates), the default root of every template. */
export const TEMPLATE_ROOT = fileURLToPath(new URL(`${UP}src/forge/templates`, import.meta.url));

/** A bug in a template or a request the engine refuses (Python's ValueError). */
export class TemplateError extends Error {
  override name = "TemplateError";
}

/** A placeholder in a template with no value (Python's KeyError in render()). */
export class PlaceholderError extends Error {
  override name = "PlaceholderError";
  /** The placeholder's name, e.g. "nope" for @@nope@@. */
  readonly placeholder: string;

  constructor(placeholder: string) {
    super(`'${placeholder}'`); // Python's KeyError reads as the key's repr
    this.placeholder = placeholder;
  }
}

/** A kind without templates (Python's FileNotFoundError). */
export class TemplatesNotFoundError extends Error {
  override name = "TemplatesNotFoundError";
}

/** A folder a product cannot be written into because it holds files (Python's FileExistsError). */
export class FolderNotEmptyError extends Error {
  override name = "FolderNotEmptyError";
}

/** Options of templateFiles. */
export interface TemplateOptions {
  kind?: string | undefined;
  features?: Iterable<string> | undefined;
  templateRoot?: string | undefined;
}

/** Every template file of a kind with the files of the features asked for, as {path in the product: text}. */
export async function templateFiles(options: TemplateOptions = {}): Promise<Map<string, string>> {
  const kind = options.kind ?? KIND;
  const features = [...(options.features ?? [])];
  const known: readonly string[] = FEATURES;
  const unknown = [...new Set(features.filter((feature) => !known.includes(feature)))].sort(
    compareCodePoints,
  );
  if (unknown.length > 0) {
    throw new TemplateError(`no such feature: ${unknown.join(", ")}`);
  }
  const root = join(options.templateRoot ?? TEMPLATE_ROOT, kind);
  const files = new Map<string, string>();
  // Python's iterdir() fails on a missing folder; both mean the same here: no templates for this kind.
  if (await isFolder(root)) {
    await collect(root, "", files);
  }
  if (files.size === 0) {
    throw new TemplatesNotFoundError(`no templates for '${kind}' in the forge package`);
  }
  for (const feature of [...features].sort(compareCodePoints)) {
    const own = join(root, OPTIONAL + feature);
    if (await isFolder(own)) {
      // a feature may need no files of its own, only blocks
      await collect(own, "", files);
    }
  }
  return files;
}

/** True when a path is a folder (following links, as Python's is_dir()). */
async function isFolder(path: string): Promise<boolean> {
  try {
    return (await stat(path)).isDirectory();
  } catch {
    return false;
  }
}

/** Adds the template files below a folder to `files`; a file of a path already there keeps its place. */
async function collect(folder: string, prefix: string, files: Map<string, string>): Promise<void> {
  const entries = await readdir(folder, { withFileTypes: true });
  entries.sort((a, b) => compareCodePoints(a.name, b.name));
  for (const entry of entries) {
    if (entry.name.startsWith(OPTIONAL)) {
      continue; // a feature's files: added by templateFiles when asked for
    }
    const name = entry.name.startsWith("dot-") ? `.${entry.name.slice(4)}` : entry.name;
    const path = join(folder, entry.name);
    if (await isFolderEntry(entry, path)) {
      await collect(path, `${prefix}${name}/`, files);
    } else if (name.endsWith(SUFFIX)) {
      files.set(prefix + name.slice(0, -SUFFIX.length), await readTemplate(path));
    }
  }
}

/** True for a folder entry, following a link as Python's is_dir() does. */
function isFolderEntry(entry: Dirent, path: string): Promise<boolean> | boolean {
  return entry.isSymbolicLink() ? isFolder(path) : entry.isDirectory();
}

/** True when a folder exists and holds anything (a missing folder holds nothing). */
export async function holdsFiles(folder: string): Promise<boolean> {
  try {
    return (await readdir(folder)).length > 0;
  } catch (error) {
    if (error instanceof Error && "code" in error && error.code === "ENOENT") {
      return false;
    }
    throw error;
  }
}

/** A template's text, its line ends read as LF whatever the checkout gave it (Python's text mode). */
async function readTemplate(path: string): Promise<string> {
  // fatal: invalid UTF-8 is a template bug, as in Python; ignoreBOM keeps a BOM as Python's utf-8 does.
  const text = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(await readFile(path));
  return text.replace(/\r\n?/g, "\n");
}

/** A rendered file's bytes: UTF-8 with LF line ends, except the CRLF a Windows batch file needs. */
export function encoded(path: string, text: string): Uint8Array {
  return new TextEncoder().encode(path.endsWith(".bat") ? text.replaceAll("\n", "\r\n") : text);
}

/** The text with its feature blocks resolved and its placeholders filled; an unknown one is a template bug. */
export function render(
  text: string,
  values: Readonly<Record<string, string>>,
  features: Iterable<string> = [],
): string {
  return blocks(text, features).replace(PLACEHOLDER, (_found, key: string) => {
    const value = Object.hasOwn(values, key) ? values[key] : undefined;
    if (value === undefined) {
      throw new PlaceholderError(key);
    }
    return value;
  });
}

/** The text with each `@@if feature@@ ... [@@else@@ ...] @@end@@` block resolved. */
export function blocks(text: string, features: Iterable<string>): string {
  const asked = new Set(features);
  const known: readonly string[] = FEATURES;
  const kept: string[] = [];
  let block: { asked: boolean; inElse: boolean } | null = null;
  for (const line of splitLines(text)) {
    const marker = pyStrip(line);
    if (marker.startsWith("@@if ") && marker.endsWith("@@")) {
      const feature = marker.slice(5, -2);
      if (block !== null || !known.includes(feature)) {
        throw new TemplateError(`a nested block or an unknown feature: ${marker}`);
      }
      block = { asked: asked.has(feature), inElse: false };
    } else if (marker === "@@else@@" && block !== null) {
      block.inElse = true;
    } else if (marker === "@@end@@" && block !== null) {
      block = null;
    } else if (block === null || block.asked !== block.inElse) {
      kept.push(line);
    }
  }
  if (block !== null) {
    throw new TemplateError("a block is not closed with @@end@@");
  }
  return kept.join("");
}

// Python's str.splitlines() line ends, among them the file, group and record separators \x1c-\x1e on purpose;
// "\r\n" counts as one. Only the match at the very end can be empty.
const ENDS = "\\n\\r\\v\\f\\x1c-\\x1e\\x85\\u2028\\u2029";
const LINE = new RegExp(`[^${ENDS}]*(?:\\r\\n|[${ENDS}])?`, "g");

/** The lines of a text with their ends, as Python's `str.splitlines(keepends=True)`. */
function splitLines(text: string): string[] {
  return (text.match(LINE) ?? []).filter((line) => line !== "");
}
