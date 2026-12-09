// A new full-stack product (`forge app new`; Python: app_template.app_files and write_app): a FastAPI server on
// PostgreSQL with its docs, CI and the manifest hosting reads, and the Apple, Android and Windows apps asked for.
import { chmod, mkdir, readdir, stat, writeFile } from "node:fs/promises";
import { dirname, join } from "node:path";
import { androidApp } from "./android.js";
import { encoded, FolderNotEmptyError, KIND, render, TEMPLATE_ROOT, templateFiles } from "./engine.js";
import { APPS_DOMAIN, titleOf } from "./names.js";
import { windowsApp } from "./windows.js";

/** Python's apple_app: the product's Apple app, its paths already in `apple/` (the real one comes with U41a). */
export type AppleApp = (
  name: string,
  title: string,
  snapshot: Uint8Array,
  features: readonly string[],
  appsDomain: string,
) => Promise<Map<string, Uint8Array>> | Map<string, Uint8Array>;

/** What a product is made of. */
export interface AppOptions {
  name: string;
  title?: string | null | undefined; // missing, null or "": titleOf(name)
  features?: Iterable<string> | undefined;
  appsDomain?: string | undefined;
  templateRoot?: string | undefined;
  appleApp?: AppleApp | undefined; // called once when features include "apple"
}

const APPS = ["apple", "android", "windows"]; // the clients besides the web, in the manifest's order
const SNAPSHOT = "server/openapi.json";

/** The product's files as {relative POSIX path: bytes}, in Python's order. */
export async function appFiles(options: AppOptions): Promise<Map<string, Uint8Array>> {
  const { name } = options;
  const features = [...(options.features ?? [])];
  const title = options.title || titleOf(name);
  const appsDomain = options.appsDomain ?? APPS_DOMAIN;
  const templateRoot = options.templateRoot ?? TEMPLATE_ROOT;
  const clients = ["web", ...APPS.filter((client) => features.includes(client))];
  const values = { name, title, clients: clients.map((client) => `"${client}"`).join(", ") };
  const files = new Map<string, Uint8Array>();
  for (const [path, text] of await templateFiles({ kind: KIND, features, templateRoot })) {
    files.set(path, encoded(path, render(text, values, features)));
  }
  const snapshot = files.get(SNAPSHOT);
  if (features.includes("apple")) {
    if (options.appleApp === undefined) {
      throw new Error("the Apple app is not ported yet (U41a): pass appleApp");
    }
    addAll(files, await options.appleApp(name, title, snapshotOf(snapshot), features, appsDomain));
  }
  if (features.includes("android")) {
    addAll(files, await androidApp(name, title, snapshotOf(snapshot), features, appsDomain, templateRoot));
  }
  if (features.includes("windows")) {
    addAll(files, await windowsApp(name, title, features, appsDomain, templateRoot));
  }
  return files;
}

/** The server's API snapshot, which every app's client is made from. */
function snapshotOf(snapshot: Uint8Array | undefined): Uint8Array {
  if (snapshot === undefined) {
    throw new Error(`the full-stack templates have no ${SNAPSHOT}`);
  }
  return snapshot;
}

/** Adds the files of an app to the product's (Python's `files |= app`). */
function addAll(files: Map<string, Uint8Array>, app: ReadonlyMap<string, Uint8Array>): void {
  for (const [path, data] of app) {
    files.set(path, data);
  }
}

/** Writes the product into `folder`, which must be missing or empty; returns the files written. */
export async function writeApp(folder: string, options: AppOptions): Promise<string[]> {
  if (await holdsFiles(folder)) {
    throw new FolderNotEmptyError(`${folder} already exists and is not empty`);
  }
  const written: string[] = [];
  for (const [relative, data] of await appFiles(options)) {
    const path = join(folder, ...relative.split("/"));
    await mkdir(dirname(path), { recursive: true });
    await writeFile(path, data);
    if (data[0] === 0x23 && data[1] === 0x21) {
      // "#!": a script, such as the Gradle wrapper's
      await chmod(path, (await stat(path)).mode | 0o111);
    }
    written.push(path);
  }
  return written;
}

/** True when a folder exists and holds anything (a missing folder holds nothing). */
async function holdsFiles(folder: string): Promise<boolean> {
  try {
    return (await readdir(folder)).length > 0;
  } catch (error) {
    if (error instanceof Error && "code" in error && error.code === "ENOENT") {
      return false;
    }
    throw error;
  }
}
