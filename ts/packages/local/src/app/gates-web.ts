// The gate of the web clients (Python: app_checks.py::web_gate): install from the lockfile, generated API
// types unchanged, tests and build, in that order; the first failure ends the gate. npm runs in the sandbox but
// this code does not, so it touches the product's files only through nofollow.ts: a link planted by a script (or
// checked in) must not make Forge read or write elsewhere.
import { lstat } from "node:fs/promises";
import { join, parse } from "node:path";
import {
  type AppManifest,
  failed,
  INSTALL_TIMEOUT_S,
  parseJsonObject,
  type Service,
  tail,
  typesTarget,
  webSteps,
} from "@forge/core";
import { LinkError, readBelow, unlinkBelow, writeBelow } from "../runtime/nofollow.js";
import { type Checker, isFile } from "./checker.js";

// Strict, and keeping a byte order mark so that parseJsonObject refuses it as Python's json.loads does.
const STRICT_UTF8 = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true });

/** The text of a JSON file inside `root`; "" (no valid JSON) when it is a link or not UTF-8. */
export async function readJsonText(root: string, path: string): Promise<string> {
  try {
    return STRICT_UTF8.decode(await readBelow(root, path));
  } catch (error) {
    if (error instanceof LinkError || error instanceof TypeError) {
      return ""; // TypeError: not UTF-8
    }
    throw error;
  }
}

/** Services built with npm (a package.json in their folder). */
export async function webServices(root: string, manifest: AppManifest): Promise<Service[]> {
  const found: Service[] = [];
  for (const service of manifest.services) {
    if (await isFile(join(root, service.root, "package.json"))) {
      found.push(service);
    }
  }
  return found;
}

/** The scripts of a package.json, empty when it has none. */
function scriptsOf(pkg: Record<string, unknown>): Record<string, unknown> {
  const { scripts = {} } = pkg;
  return typeof scripts === "object" && scripts !== null && !Array.isArray(scripts)
    ? (scripts as Record<string, unknown>)
    : {};
}

/** Install, generated API types, tests and build of one web client. */
export async function webGate(checker: Checker, service: Service): Promise<void> {
  const folder = join(checker.root, service.root);
  const pkg = parseJsonObject(await readJsonText(checker.root, join(folder, "package.json")));
  if (pkg === null) {
    checker.record("web", "failed", `${service.root}/package.json is not valid JSON`, {
      service,
      fix: `fix package.json in ${service.root}`,
    });
    return;
  }
  const scripts = scriptsOf(pkg);
  const started = checker.clock();
  const steps = webSteps(scripts, service.root);
  for (const [index, { argv, fix }] of steps.entries()) {
    const result = await checker.run(argv, folder, INSTALL_TIMEOUT_S);
    if (failed(result)) {
      const summary = `\`${argv.join(" ")}\` failed`;
      checker.record("web", "failed", summary, { service, fix, output: tail(result), started });
      return;
    }
    if (index === 0 && !(await typesStep(checker, service, scripts, started))) {
      return;
    }
  }
  checker.record("web", "passed", "installed, tested and built", { service, started });
}

/** Whether the generated API types are up to date, or cannot be checked; records the failed gate if not. */
async function typesStep(
  checker: Checker,
  service: Service,
  scripts: Record<string, unknown>,
  started: number,
): Promise<boolean> {
  const script = Object.hasOwn(scripts, "api:types") ? scripts["api:types"] : null;
  const output = typeof script === "string" ? typesTarget(script) : null;
  if (output === null) {
    return true; // no such script, or no telling where its types go
  }
  if (leavesFolder(output)) {
    checker.record("web", "failed", `\`api:types\` writes outside the product (${output})`, {
      service,
      fix: `point --output of api:types at a file inside ${service.root}`,
      started,
    });
    return false;
  }
  if (!(await typesMatch(checker, join(checker.root, service.root), output))) {
    checker.record("web", "failed", "the API types differ from openapi.json", {
      service,
      fix: `run \`npm run api:types\` in ${service.root} and commit the generated types`,
      started,
    });
    return false;
  }
  return true;
}

/** Whether a path is absolute or has a `..` part; a Windows drive (`C:x`) counts as absolute. */
function leavesFolder(path: string): boolean {
  return parse(path).root !== "" || path.split(/[\\/]/).includes("..");
}

/**
 * Whether regenerating the API types changes nothing. The file is put back either way; one that was missing
 * before is removed again (Python leaves an empty file, which makes the tree dirty; decision 11 of U40b).
 */
async function typesMatch(checker: Checker, folder: string, output: string): Promise<boolean> {
  const target = join(folder, output);
  const before = await readTypes(checker.root, target);
  if (before === "not a file") {
    return false; // nothing that could be put back, so the generator does not run
  }
  try {
    const result = await checker.run(["npm", "run", "api:types"], folder);
    const after = await readTypes(checker.root, target);
    if (failed(result) || after === "not a file") {
      return false;
    }
    // Python compares b"" for a missing file, so missing and empty count as the same.
    return (before ?? Buffer.alloc(0)).equals(after ?? Buffer.alloc(0));
  } finally {
    await putBack(checker.root, target, before);
  }
}

/** The types file's bytes, null when it is missing, "not a file" for a link on the way or anything else. */
async function readTypes(root: string, target: string): Promise<Buffer | null | "not a file"> {
  const info = await lstat(target).catch(() => null);
  if (info !== null && !info.isFile()) {
    return "not a file"; // never opened: reading a named pipe would wait forever
  }
  try {
    return await readBelow(root, target);
  } catch (error) {
    if (error instanceof LinkError) {
      return "not a file";
    }
    if ((error as NodeJS.ErrnoException).code === "ENOENT") {
      return null;
    }
    throw error;
  }
}

/** Restores the types file as it was (gone when it was missing), never through a link. */
async function putBack(root: string, target: string, before: Buffer | null): Promise<void> {
  const info = await lstat(target).catch(() => null);
  if (info?.isDirectory()) {
    return; // a folder in its place cannot be replaced by a file; the gate has failed on it already
  }
  try {
    if (before === null) {
      await unlinkBelow(root, target);
    } else {
      await writeBelow(root, target, before);
    }
  } catch (error) {
    if (!(error instanceof LinkError)) {
      throw error;
    }
    // A folder on the way became a link: writing there would leave the product. The gate has failed on it.
  }
}
