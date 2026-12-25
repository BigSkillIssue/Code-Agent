// The parts of `forge app check` that are only text (Python: app_checks.py): what is wrong with a web client's
// lockfile, where its generated API types go, the steps of the web gate and the lines naming found secrets.
// Reading the files and running the commands is @forge/local's.
import { pySplit } from "../models/pystr.js";
import type { SecretFinding } from "../secrets/secret-scan.js";

/** A JSON object as parsed. */
export type JsonObject = Record<string, unknown>;

/** One step of the web gate and the fix it names when it fails. */
export interface WebStep {
  argv: string[];
  fix: string;
}

/** True for a JSON object (not an array or null). */
function isObject(value: unknown): value is JsonObject {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

/**
 * The object in a JSON text, or null when the text is no JSON object. A byte order mark makes it invalid, as
 * for Python's json.loads; Python crashes on invalid JSON, Forge reports it (decision 4 of U40b).
 */
export function parseJsonObject(text: string): JsonObject | null {
  if (text.startsWith("\ufeff")) {
    return null; // JSON.parse refuses it too; said here so the rule does not hang on that
  }
  try {
    const value: unknown = JSON.parse(text);
    return isObject(value) ? value : null;
  } catch {
    return null;
  }
}

// Far beyond any real package.json, and far from the end of the stack. Python's own limit is about the same.
const DEEPEST = 1000;

/**
 * Whether two JSON values are equal as Python compares dicts: deep, the order of keys ignored. Values nested
 * deeper than DEEPEST count as different.
 */
function jsonEqual(left: unknown, right: unknown, depth = 0): boolean {
  if (depth > DEEPEST) {
    return false;
  }
  if (Array.isArray(left) || Array.isArray(right)) {
    return (
      Array.isArray(left) &&
      Array.isArray(right) &&
      left.length === right.length &&
      left.every((item, i) => jsonEqual(item, right[i], depth + 1))
    );
  }
  if (isObject(left) && isObject(right)) {
    const keys = Object.keys(left);
    return (
      keys.length === Object.keys(right).length &&
      keys.every((key) => Object.hasOwn(right, key) && jsonEqual(left[key], right[key], depth + 1))
    );
  }
  return left === right;
}

/** The value under `key`, or an empty object when there is none (Python's `.get(key, {})`). */
function field(data: JsonObject, key: string): unknown {
  return Object.hasOwn(data, key) ? data[key] : {};
}

/** The lock's own entry for the project, `packages[""]`; empty when the lock has none. */
function lockRoot(lock: JsonObject): JsonObject {
  const packages = field(lock, "packages");
  // Python would crash on a `packages` that is no object; an empty entry makes the lock differ instead.
  const own = isObject(packages) ? field(packages, "") : {};
  return isObject(own) ? own : {};
}

/** What is wrong with a web client's package-lock.json (`lockJson` null: there is none). */
export function npmLockProblems(root: string, packageJson: string, lockJson: string | null): string[] {
  if (lockJson === null) {
    return [`${root}/package-lock.json is missing (run \`npm install\` in ${root})`];
  }
  const pkg = parseJsonObject(packageJson);
  if (pkg === null) {
    return [`${root}/package.json is not valid JSON`];
  }
  const lock = parseJsonObject(lockJson);
  if (lock === null) {
    return [`${root}/package-lock.json is not valid JSON`];
  }
  const locked = lockRoot(lock);
  for (const key of ["dependencies", "devDependencies"]) {
    if (!jsonEqual(field(pkg, key), field(locked, key))) {
      return [`${root}/package-lock.json differs from package.json (run \`npm install\`)`];
    }
  }
  return [];
}

/** Where the `api:types` script writes the types: the word after `--output`, or null when it names none. */
export function typesTarget(script: string): string | null {
  const words = pySplit(script);
  const at = words.indexOf("--output");
  return at === -1 ? null : (words[at + 1] ?? null);
}

/** The web gate's commands for a client with these package.json scripts, each with its fix. */
export function webSteps(scripts: Readonly<Record<string, unknown>>, root: string): WebStep[] {
  const steps: WebStep[] = [
    {
      argv: ["npm", "ci", "--no-audit", "--no-fund"],
      fix: `run \`npm install\` in ${root} and commit package-lock.json`,
    },
  ];
  if (Object.hasOwn(scripts, "test")) {
    steps.push({ argv: ["npm", "test"], fix: `make the tests in ${root} pass (output below)` });
  }
  if (Object.hasOwn(scripts, "build")) {
    steps.push({ argv: ["npm", "run", "build"], fix: `fix the build of ${root} (errors below)` });
  }
  return steps;
}

/** One line per found secret: its file, its line unless the whole file is meant, and its kind. */
export function secretsOutput(findings: readonly SecretFinding[]): string {
  return findings.map((f) => `${f.path}${f.line ? `:${f.line}` : ""}: ${f.kind}`).join("\n");
}
