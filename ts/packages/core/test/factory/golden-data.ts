// Test helper (no tests here): where the repository's templates and golden template files are, and the shape
// of a golden manifest (contracts/golden/templates/README.md).
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

/** The repository root (test/factory -> test -> core -> packages -> ts -> root). */
export const REPO_ROOT = fileURLToPath(new URL("../../../../../", import.meta.url));

/** contracts/golden/templates. */
export const GOLDEN_DIR = join(REPO_ROOT, "contracts", "golden", "templates");

/** The Python Forge's templates, which the TypeScript engine reads unchanged. */
export const PYTHON_TEMPLATES = join(REPO_ROOT, "src", "forge", "templates");

/** One file of a generated product as a golden manifest lists it. */
export interface GoldenFile {
  readonly path: string;
  readonly executable: boolean;
  readonly binary: boolean;
  readonly crlf: boolean;
  readonly size?: number;
  readonly sha256?: string;
  readonly content_sha256?: string;
  readonly bytes_size?: number;
  readonly bytes_sha256?: string;
}

/** What every golden manifest lists, whichever command it is of. */
export interface GoldenTree {
  readonly totals: { readonly files: number; readonly bytes_without_images: number };
  readonly files: GoldenFile[];
}

/** A golden manifest of `forge app new`. */
export interface GoldenManifest extends GoldenTree {
  readonly inputs: {
    readonly name: string;
    readonly title: string;
    readonly apps_domain: string;
    readonly features: string[];
  };
  readonly reachable_from_cli_flags: boolean;
}

/** A golden manifest of `forge apple new`: the standalone Apple app. */
export interface GoldenAppleManifest extends GoldenTree {
  readonly inputs: { readonly name: string; readonly bundle_id: string };
}

/** A validator's answer in rejections.json: `null` means the input is accepted. */
export interface Rejection {
  readonly input: string[];
  readonly problem: string | null;
}

/** An error `write_app` raises in rejections.json, with the folder written as `<folder>`. */
export interface WriteAppRejection {
  readonly case: string;
  readonly error: string;
  readonly message: string;
}

/** contracts/golden/templates/rejections.json. */
export interface Rejections {
  readonly app_names: Rejection[];
  readonly app_titles: Rejection[];
  readonly apple_names: Rejection[];
  readonly apple_bundle_ids: Rejection[];
  readonly write_app: WriteAppRejection[];
}

/** Reads and parses a JSON file below contracts/golden/templates. */
export function readGolden<T>(relative: string): T {
  return JSON.parse(readFileSync(join(GOLDEN_DIR, ...relative.split("/")), "utf8")) as T;
}

/** Every generated file below contracts/golden/templates (index.json's list). */
export function goldenIndex(): string[] {
  return readGolden<{ files: string[] }>("index.json").files;
}

/** UTF-8 text of bytes (the templates' output is always UTF-8 outside images and the JAR). */
export function text(data: Uint8Array | undefined): string {
  if (data === undefined) {
    throw new Error("no such file in the product");
  }
  return new TextDecoder("utf-8", { fatal: true }).decode(data);
}

/** The files below a prefix such as `android/`, by their path in that folder. */
export function below(files: ReadonlyMap<string, Uint8Array>, prefix: string): Map<string, Uint8Array> {
  const found = new Map<string, Uint8Array>();
  for (const [path, data] of files) {
    if (path.startsWith(prefix)) {
      found.set(path.slice(prefix.length), data);
    }
  }
  return found;
}

/** The bytes of one file of a product; fails the test when the file is missing. */
export function fileOf(files: ReadonlyMap<string, Uint8Array>, path: string): Uint8Array {
  const data = files.get(path);
  if (data === undefined) {
    throw new Error(`the product has no file ${path}`);
  }
  return data;
}
