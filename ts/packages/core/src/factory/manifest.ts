// The app manifest (Python: app_manifest.py): `forge.app.toml` describes a product Forge built for hosting.
// Hosting reads only this file. Secrets are listed by name; their values live in Forge Web's vault and never in
// the product. Every problem in a manifest is reported as a value, not only the first one.
// Keys are in Python's field order; list and object defaults are factories so that no two parses share one.
import { constants } from "node:fs";
import { open, stat } from "node:fs/promises";
import { join } from "node:path";
import { parse as parseToml, TomlError } from "smol-toml";
import { z } from "zod";
import { compareCodePoints } from "../models/pystr.js";
import { issueProblems, problem } from "./manifest-issues.js";
import { coerceLax, datesAsTexts, isTable } from "./manifest-lax.js";
import { pyRepr, SLUG } from "./names.js";
import { oncePerValue } from "./pydantic-text.js";

/** The manifest's file name in a product folder. */
export const MANIFEST = "forge.app.toml";
const ENV_NAME = /^[A-Z][A-Z0-9_]*$/;
const SECRET_LIKE = /SECRET|TOKEN|PASSWORD|PASSWD|PRIVATE|_KEY$|^KEY$/;
const RESERVED = ["PORT", "DATABASE_URL"]; // hosting sets these for every service
const PATH = /^\//;
// Absolute on any system: the product is built on one and hosted on another.
const ABSOLUTE = /^(?:[/\\]|[A-Za-z]:)/;
// Forge's own text for a named pipe, a device or a socket where the manifest belongs.
const NOT_REGULAR = "Not a regular file";
// The libc texts Python's OSError.strerror gives for the errors a reader meets.
const STRERROR: Readonly<Record<string, string>> = {
  ENOENT: "No such file or directory",
  EACCES: "Permission denied",
  EISDIR: "Is a directory",
  ENOTDIR: "Not a directory",
  EPERM: "Operation not permitted",
  ELOOP: "Too many levels of symbolic links",
  ENXIO: NOT_REGULAR, // a socket: it cannot even be opened
};
// Without it, opening a named pipe waits for a writer and holds one of Node's few file threads (absent on Windows).
const NONBLOCK: number = constants.O_NONBLOCK ?? 0;
// tomllib's text for a byte order mark, which it does not skip (smol-toml does).
const BOM_PROBLEM = "not valid TOML: Invalid statement (at line 1, column 1)";

/** One process of the product: an API, a worker or the built web client. */
export const Service = z.strictObject({
  name: z.string().regex(new RegExp(SLUG)),
  runtime: z.enum(["python3.12", "node22", "static"]),
  root: z.string().default("."),
  command: z.array(z.string()).default(() => []),
  build: z.array(z.string()).default(() => []),
  output: z.string().default("dist"),
  port: z.int().min(1024).max(65535),
  health: z.string().regex(PATH).default("/healthz"),
  route: z.string().regex(PATH).nullable().default(null),
});
/** One process of the product: an API, a worker or the built web client. */
export type Service = z.infer<typeof Service>;

/** The product's own PostgreSQL database. */
export const Database = z.strictObject({
  engine: z.literal("postgres16").default("postgres16"),
});
/** The product's own PostgreSQL database. */
export type Database = z.infer<typeof Database>;

/** Files the product keeps for its users. */
export const Storage = z.strictObject({
  max_gb: z.int().min(1).max(100).default(1),
});
/** Files the product keeps for its users. */
export type Storage = z.infer<typeof Storage>;

/** Mail the product sends, always through Forge Web's relay. */
export const Mail = z.strictObject({
  daily_limit: z.int().min(1).max(10000).default(200),
});
/** Mail the product sends, always through Forge Web's relay. */
export type Mail = z.infer<typeof Mail>;

/** How the product takes money from its users. */
export const Payments = z.strictObject({
  kind: z.enum(["none", "relay"]).default("none"),
  digital_goods: z.boolean().default(false),
});
/** How the product takes money from its users. */
export type Payments = z.infer<typeof Payments>;

/** Everything hosting needs to know about a product. */
export const AppManifest = z.strictObject({
  version: z.literal(1).default(1),
  name: z.string().regex(new RegExp(SLUG)),
  resource_class: z.enum(["small", "medium", "large"]).default("small"),
  services: z.array(Service).min(1),
  database: Database.nullable().default(null),
  storage: Storage.nullable().default(null),
  mail: Mail.nullable().default(null),
  env: z.record(z.string(), z.string()).default(() => ({})),
  secrets: z.array(z.string()).default(() => []),
  clients: z.array(z.enum(["web", "apple", "android", "windows"])).default(() => ["web" as const]),
  payments: Payments.default(() => ({ kind: "none" as const, digital_goods: false })),
});
/** Everything hosting needs to know about a product. */
export type AppManifest = z.infer<typeof AppManifest>;

/** One thing wrong in a manifest, named by its field. */
export const ManifestProblem = z.object({
  field: z.string(),
  message: z.string(),
  line: z.int().nullable().default(null),
});
/** One thing wrong in a manifest, named by its field. */
export type ManifestProblem = z.infer<typeof ManifestProblem>;

/** The manifest in a file or in a product folder, or its problems. */
export async function loadManifest(path: string): Promise<AppManifest | ManifestProblem[]> {
  const file = (await isFolder(path)) ? join(path, MANIFEST) : path;
  let data: Uint8Array | string;
  try {
    data = await readRegular(file);
  } catch (error) {
    // Never Node's own message: it names the path, which the report must not show.
    const code = error instanceof Error && "code" in error ? String(error.code) : "";
    data = STRERROR[code] ?? (code || "unknown error");
  }
  if (typeof data === "string") {
    return [problem("", `cannot read ${MANIFEST}: ${data}`)];
  }
  // Python reads in text mode: strict UTF-8 with line ends as LF. A BOM is kept, as Python's "utf-8" keeps it,
  // so that parseManifest refuses it as tomllib does.
  const text = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(data);
  return parseManifest(text.replace(/\r\n?/g, "\n"));
}

/** The bytes of a regular file, or why it is none; a product may hold anything under the manifest's name. */
async function readRegular(file: string): Promise<Uint8Array | string> {
  const handle = await open(file, constants.O_RDONLY | NONBLOCK);
  try {
    const info = await handle.stat();
    if (info.isDirectory()) {
      return "Is a directory";
    }
    return info.isFile() ? await handle.readFile() : NOT_REGULAR;
  } finally {
    await handle.close();
  }
}

/** True when a path is a folder. */
async function isFolder(path: string): Promise<boolean> {
  try {
    return (await stat(path)).isDirectory();
  } catch {
    return false;
  }
}

/** The manifest in a TOML text, or every problem in it. */
export function parseManifest(text: string): AppManifest | ManifestProblem[] {
  const data = parsedToml(text);
  if (Array.isArray(data)) {
    return data;
  }
  const problems = secretValues(data);
  const env = takeEnv(data);
  datesAsTexts(data);
  coerceLax(data);
  const checked = AppManifest.safeParse(data);
  const issues = checked.success ? [] : oncePerValue(checked.error.issues);
  const schema = issues.flatMap((issue) => issueProblems(issue, data));
  schema.push(...(env?.problems ?? []));
  if (!checked.success || schema.length > 0) {
    return sortedProblems([...problems, ...schema]);
  }
  const manifest = env === null ? checked.data : { ...checked.data, env: env.values };
  problems.push(...serviceProblems(manifest), ...nameProblems(manifest));
  return problems.length > 0 ? sortedProblems(problems) : manifest;
}

/** The TOML text as data, or its one syntax problem. */
function parsedToml(text: string): Record<string, unknown> | ManifestProblem[] {
  if (text.startsWith("\uFEFF")) {
    return [{ field: "", message: BOM_PROBLEM, line: 1 }];
  }
  try {
    return parseToml(text);
  } catch (error) {
    if (error instanceof TomlError) {
      // smol-toml's first line, with the place as tomllib words it ("at line 3, column 12")
      const reason = `${error.message.split("\n")[0]} (at line ${error.line}, column ${error.column})`;
      return [{ field: "", message: `not valid TOML: ${reason}`, line: error.line }];
    }
    throw error;
  }
}

/**
 * The env table checked by its own keys, taken out of the data. zod's record drops a key such as `__proto__`,
 * which pydantic checks like any other, so the values are checked here and zod sees an empty table.
 */
function takeEnv(
  data: Record<string, unknown>,
): { values: Record<string, string>; problems: ManifestProblem[] } | null {
  const { env } = data;
  if (!isTable(env)) {
    return null; // zod words a missing or wrong env
  }
  // A null prototype: a key named like an object internal is a plain key and never reaches Object.prototype.
  const values: Record<string, string> = Object.create(null);
  const problems: ManifestProblem[] = [];
  for (const [name, value] of Object.entries(env)) {
    if (typeof value === "string") {
      values[name] = value;
    } else {
      problems.push(problem(`env.${name}`, "Input should be a valid string"));
    }
  }
  Object.assign(data, { env: {} });
  return { values, problems };
}

/** Secrets given with a value; such keys are taken out so the rest can still be checked. */
function secretValues(data: Record<string, unknown>): ManifestProblem[] {
  const problems: ManifestProblem[] = [];
  const { secrets, env } = data;
  if (isTable(secrets)) {
    for (const name of Object.keys(secrets)) {
      problems.push(neverValues(`secrets.${name}`, name));
    }
    Object.assign(data, { secrets: Object.keys(secrets) });
  }
  if (isTable(env)) {
    for (const name of Object.keys(env).filter((key) => SECRET_LIKE.test(key))) {
      problems.push(neverValues(`env.${name}`, name));
      delete env[name];
    }
  }
  return problems;
}

/** The problem for a secret written into the manifest (its value is never repeated). */
function neverValues(field: string, name: string): ManifestProblem {
  const message =
    `${name} looks like a secret: secrets lists names only, never values; ` +
    `add "${name}" to secrets and set its value in Forge Web`;
  return problem(field, message);
}

/** Names, ports and routes used twice, and services that cannot be started. */
function serviceProblems(manifest: AppManifest): ManifestProblem[] {
  const problems: ManifestProblem[] = [];
  const names = new Set<string>();
  const ports = new Map<number, string>();
  const routes = new Map<string, string>();
  manifest.services.forEach((service, index) => {
    const at = `services.${index}`;
    if (names.has(service.name)) {
      problems.push(problem(`${at}.name`, "name used twice"));
    }
    names.add(service.name);
    const portUser = ports.get(service.port);
    if (portUser !== undefined) {
      problems.push(problem(`${at}.port`, `port ${service.port} is already used by service '${portUser}'`));
    } else {
      ports.set(service.port, service.name);
    }
    if (service.route !== null) {
      const routeUser = routes.get(service.route);
      if (routeUser !== undefined) {
        problems.push(problem(`${at}.route`, `route ${service.route} is already served by '${routeUser}'`));
      } else {
        routes.set(service.route, service.name);
      }
    }
    problems.push(...folderProblems(service, at));
    if (service.runtime !== "static" && service.command.length === 0) {
      problems.push(problem(`${at}.command`, `a ${service.runtime} service needs a command to start it`));
    }
  });
  return problems;
}

/**
 * The folders of a service that lie outside the product (stricter than Python): hosting mounts them into the
 * service's container, and its host worker refuses them only when the product is deployed.
 */
function folderProblems(service: Service, at: string): ManifestProblem[] {
  const outside = (path: string): boolean => ABSOLUTE.test(path) || path.split(/[/\\]/).includes("..");
  const reason = "is not a folder inside the product: use a relative path without ..";
  return (["root", "output"] as const)
    .filter((field) => outside(service[field]))
    .map((field) => problem(`${at}.${field}`, `${pyRepr(service[field])} ${reason}`));
}

/** Env and secret names that are malformed, reserved or given twice. */
function nameProblems(manifest: AppManifest): ManifestProblem[] {
  const problems: ManifestProblem[] = [];
  for (const name of Object.keys(manifest.env)) {
    problems.push(...badName(`env.${name}`, name));
  }
  manifest.secrets.forEach((name, index) => {
    const field = `secrets.${index}`;
    const found = badName(field, name);
    if (found.length === 0 && Object.hasOwn(manifest.env, name)) {
      found.push(problem(field, `${name} is also in env`));
    }
    problems.push(...found);
  });
  return problems;
}

/** The problem with one variable name, if any. */
function badName(field: string, name: string): ManifestProblem[] {
  if (!ENV_NAME.test(name)) {
    return [problem(field, `${name}: use A-Z, 0-9 and _`)];
  }
  if (RESERVED.includes(name)) {
    return [problem(field, `${name} is set by hosting`)];
  }
  return [];
}

/** Problems in a stable order: by field, then message (code points, as Python's sorted()). */
function sortedProblems(problems: ManifestProblem[]): ManifestProblem[] {
  return [...problems].sort(
    (a, b) => compareCodePoints(a.field, b.field) || compareCodePoints(a.message, b.message),
  );
}
