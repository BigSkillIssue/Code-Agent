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
import { codeOf } from "../runtime/folder-below.js";
import { LinkError, NotAFileError, readBelow, unlinkBelow, writeBelow } from "../runtime/nofollow.js";
import { type Checker, isFile } from "./checker.js";

// Strict, and keeping a byte order mark so that parseJsonObject refuses it as Python's json.loads does.
const STRICT_UTF8 = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true });

/** True for what the product may put in a file's place: a link on the way, a named pipe, a folder, a device. */
function isNoFile(error: unknown): boolean {
  return error instanceof LinkError || error instanceof NotAFileError;
}

/** The text of a JSON file inside `root`; "" (no valid JSON) when it is gone, no regular file or not UTF-8. */
export async function readJsonText(root: string, path: string): Promise<string> {
  try {
    return STRICT_UTF8.decode(await readBelow(root, path));
  } catch (error) {
    if (isNoFile(error) || codeOf(error) === "ENOENT" || error instanceof TypeError) {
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
  const types = await generatedTypes(checker, join(checker.root, service.root), output);
  if (types === "differ") {
    checker.record("web", "failed", "the API types differ from openapi.json", {
      service,
      fix: `run \`npm run api:types\` in ${service.root} and commit the generated types`,
      started,
    });
  } else if (types === "not written") {
    checker.record("web", "failed", `\`api:types\` did not write ${output}`, {
      service,
      fix: `name the file after --output of api:types in ${service.root} without quotes, and commit it`,
      started,
    });
  }
  return types === "same";
}

/** Whether a path is absolute or has a `..` part; a Windows drive (`C:x`) counts as absolute. */
function leavesFolder(path: string): boolean {
  return parse(path).root !== "" || path.split(/[\\/]/).includes("..");
}

/**
 * What generating the API types again does to their file: nothing, a change, or it is not there afterwards (then
 * the script writes elsewhere, and nothing was compared). The file is put back either way; one that was missing
 * before is removed again (Python leaves an empty file, which makes the tree dirty; decision 11 of U40b).
 */
async function generatedTypes(
  checker: Checker,
  folder: string,
  output: string,
): Promise<"same" | "differ" | "not written"> {
  const target = join(folder, output);
  const before = await readTypes(checker.root, target);
  if (before === "not a file") {
    return "differ"; // nothing that could be put back, so the generator does not run
  }
  try {
    const result = await checker.run(["npm", "run", "api:types"], folder);
    const after = await readTypes(checker.root, target);
    if (failed(result) || after === "not a file") {
      return "differ";
    }
    if (after === null) {
      return "not written";
    }
    // Python compares b"" for a missing file, so one that was missing and is empty now counts as the same.
    return after.equals(before ?? Buffer.alloc(0)) ? "same" : "differ";
  } finally {
    await putBack(checker.root, target, before);
  }
}

/** The types file's bytes, null when it is missing, "not a file" for a link on the way or anything else. */
async function readTypes(root: string, target: string): Promise<Buffer | null | "not a file"> {
  const info = await lstat(target).catch(() => null);
  if (info !== null && !info.isFile()) {
    return "not a file";
  }
  try {
    return await readBelow(root, target);
  } catch (error) {
    if (isNoFile(error)) {
      return "not a file"; // put there since the look above
    }
    if (codeOf(error) === "ENOENT") {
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
