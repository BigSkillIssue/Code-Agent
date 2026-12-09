// The Android app of a full-stack product (Python: android_template.py and app_template.android_app): Kotlin and
// Jetpack Compose from `templates/android/`, rendered like the full-stack template, with the Kotlin sources moved
// into the package's folder and Gradle's own wrapper jar copied as it is, checked against its checksum.
import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { compareCodePoints } from "../models/pystr.js";
import { encoded, render, TEMPLATE_ROOT, TemplateError, templateFiles } from "./engine.js";
import { packageOf } from "./names.js";

/** The kind of the Android app's templates. */
export const ANDROID_KIND = "android";
const SOURCES = ["app/src/main/java/app/", "app/src/test/java/app/"]; // moved to the package's folder
/** Gradle's wrapper jar, below the Android app and below its templates. */
export const WRAPPER = "gradle/wrapper/gradle-wrapper.jar";
/** The published checksum of Gradle 8.14.3's wrapper jar. */
export const WRAPPER_SHA256 = "7d3a4ac4de1c32b59bc6a4eb8ecb8e612ccd0cf1ae1e99f66902da64df296172";
const WEB_TAGS = ["payments"]; // sold through Google Play instead when the app sells digital goods

/** A template path with the Kotlin sources in their package's folder. */
export function placed(path: string, packageName: string): string {
  for (const prefix of SOURCES) {
    if (path.startsWith(prefix)) {
      const tree = prefix.slice(0, -"app/".length);
      return `${tree}${packageName.replaceAll(".", "/")}/${path.slice(prefix.length)}`;
    }
  }
  return path;
}

/** The API's tags the app's client keeps when it sells digital goods (`a|b|c`). */
export function appTags(apiTags: readonly string[]): string {
  return apiTags
    .filter((tag) => !WEB_TAGS.includes(tag))
    .sort(compareCodePoints)
    .join("|");
}

/** Gradle's wrapper jar, checked against its published checksum. */
export async function wrapperJar(templateRoot: string = TEMPLATE_ROOT): Promise<Uint8Array> {
  const data = await readFile(join(templateRoot, ANDROID_KIND, ...WRAPPER.split("/")));
  if (createHash("sha256").update(data).digest("hex") !== WRAPPER_SHA256) {
    throw new TemplateError("the Gradle wrapper in Forge's templates is not Gradle's own");
  }
  return data;
}

/** The product's Android app, in `android/`: a client of its server's API (`snapshot` is server/openapi.json). */
export async function androidApp(
  name: string,
  title: string,
  snapshot: Uint8Array,
  features: Iterable<string>,
  appsDomain: string,
  templateRoot: string = TEMPLATE_ROOT,
): Promise<Map<string, Uint8Array>> {
  const packageName = packageOf(name);
  const values = {
    name,
    title,
    package: packageName,
    staging: `https://${name}.staging.${appsDomain}`,
    production: `https://${name}.${appsDomain}`,
    app_tags: appTags(apiTags(snapshot)),
  };
  const own = [...features].filter((feature) => feature === "digital_goods");
  const made = new Map<string, Uint8Array>();
  const templates = await templateFiles({ kind: ANDROID_KIND, features: own, templateRoot });
  for (const [path, text] of templates) {
    made.set(placed(path, packageName), encoded(path, render(text, values, own)));
  }
  made.set(WRAPPER, await wrapperJar(templateRoot));
  return new Map([...made].map(([path, data]) => [`android/${path}`, data]));
}

/** The tags of the operations in an API snapshot, without repeats, sorted. */
export function apiTags(snapshot: Uint8Array | string): string[] {
  const text = typeof snapshot === "string" ? snapshot : new TextDecoder().decode(snapshot);
  const parsed: unknown = JSON.parse(text);
  if (!isObject(parsed) || !Object.hasOwn(parsed, "paths")) {
    throw new TemplateError("the API snapshot has no 'paths'"); // Python: KeyError('paths')
  }
  const tags = new Set<string>();
  for (const path of valuesOf(field(parsed, "paths"))) {
    for (const operation of valuesOf(path)) {
      const found = field(operation, "tags");
      for (const tag of Array.isArray(found) ? found : []) {
        tags.add(String(tag));
      }
    }
  }
  return [...tags].sort(compareCodePoints);
}

/** The value of a key of a JSON object, or undefined for anything else. */
function field(value: unknown, key: string): unknown {
  return isObject(value) ? value[key] : undefined;
}

/** The values of a JSON object, or none for anything else. */
function valuesOf(value: unknown): unknown[] {
  return isObject(value) ? Object.values(value) : [];
}

/** True for a JSON object (not an array, not null). */
function isObject(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}
