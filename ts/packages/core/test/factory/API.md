# API of `ts/packages/core/src/factory/` (card U39), as the tests in this folder use it

The tests import everything from `../../src/factory/index.js`; `src/index.ts` re-exports it
(`export * from "./factory/index.js"`). The porter implements exactly these names and signatures. Python is
`src/forge/app_template.py`, `android_template.py`, `windows_template.py` and `app_manifest.py`; every
message below is Python's text, character for character.

```ts
// names.ts
export const FEATURES: readonly ["payments", "apple", "android", "windows", "digital_goods"];
export const APPS_DOMAIN: "apps.example.com";
export function nameProblem(name: string): string | null;   // `'<name>' is not a product name: ...`
export function titleProblem(title: string): string | null; // `'<title>' is not a title: ...`
// Decision 5: stricter than Python's `$`: a name ending in "\n" is refused (not null).
export function titleOf(name: string): string;              // "tally-notes" -> "Tally Notes"
export function packageOf(name: string): string;            // "tally-notes" -> "com.example.tallynotes"
export function namespaceOf(title: string): string;         // "Tally Notes" -> "TallyNotes"

// engine.ts
export const TEMPLATE_ROOT: string;  // absolute <repo>/src/forge/templates, resolved once via import.meta.url
export class TemplateError extends Error {}        // name "TemplateError": every Python ValueError here
export class PlaceholderError extends Error {      // name "PlaceholderError": Python's KeyError in render()
  readonly placeholder: string;                    // e.g. "nope" for @@nope@@
}
export class TemplatesNotFoundError extends Error {}  // FileNotFoundError: "no templates for 'x' in the forge package"
export class FolderNotEmptyError extends Error {}     // FileExistsError: "<folder> already exists and is not empty"
export function templateFiles(options?: {
  kind?: string;                 // default "fullstack"
  features?: Iterable<string>;   // unknown ones: TemplateError "no such feature: a, b" (sorted, before reading)
  templateRoot?: string;         // default TEMPLATE_ROOT
}): Promise<Map<string, string>>; // POSIX path in the product -> text (CRLF and CR read as LF)
export function render(text: string, values: Readonly<Record<string, string>>, features?: Iterable<string>): string;
export function blocks(text: string, features: Iterable<string>): string;
export function encoded(path: string, text: string): Uint8Array;  // UTF-8; "\n" -> "\r\n" only for paths ending ".bat"

// png-ico.ts (node:zlib level 9, node:crypto not needed)
export function chunk(kind: string, data: Uint8Array): Uint8Array;  // kind: four ASCII letters, e.g. "IHDR"
export function logo(width: number, height: number): Uint8Array;   // one-colour RGB PNG (0x25, 0x63, 0xEB)
export function icon(): Uint8Array;                                // ICO of PNGs, sizes 16, 24, 32, 48, 256

// android.ts
export function placed(path: string, packageName: string): string;
export function appTags(apiTags: readonly string[]): string;       // sorted, without "payments", joined by "|"
export function wrapperJar(templateRoot?: string): Promise<Uint8Array>;
//   wrong checksum: TemplateError "the Gradle wrapper in Forge's templates is not Gradle's own"
export function androidApp(name: string, title: string, snapshot: Uint8Array, features: Iterable<string>,
  appsDomain: string, templateRoot?: string): Promise<Map<string, Uint8Array>>;  // keys start with "android/"

// windows.ts
export function windowsApp(name: string, title: string, features: Iterable<string>, appsDomain: string,
  templateRoot?: string): Promise<Map<string, Uint8Array>>;                     // keys start with "windows/"

// app-files.ts
export type AppleApp = (name: string, title: string, snapshot: Uint8Array, features: readonly string[],
  appsDomain: string) => Promise<Map<string, Uint8Array>> | Map<string, Uint8Array>;
//   Python's apple_app: returns paths that already start with "apple/"; the real one comes with U41a.
export interface AppOptions {
  name: string;
  title?: string | null | undefined;      // missing, null or "": titleOf(name)
  features?: Iterable<string> | undefined;
  appsDomain?: string | undefined;        // default APPS_DOMAIN
  templateRoot?: string | undefined;      // default TEMPLATE_ROOT
  appleApp?: AppleApp | undefined;        // called once when features include "apple"
}
export function apiTags(snapshot: Uint8Array | string): string[];  // tags of paths.*.*, deduplicated, sorted
//   no `paths` in the snapshot: TemplateError (Python: KeyError('paths'))
export function appFiles(options: AppOptions): Promise<Map<string, Uint8Array>>;  // relative POSIX path -> bytes
export function writeApp(folder: string, options: AppOptions): Promise<string[]>;
//   folder missing or empty, else FolderNotEmptyError `${folder} already exists and is not empty`;
//   returns join(folder, path) of every file written, in appFiles order; files starting "#!" get mode |= 0o111.

// manifest.ts (zod 4; schemas are PascalCase constants with a type of the same name; wire names snake_case)
export const MANIFEST: "forge.app.toml";
export const Service, Database, Storage, Mail, Payments, AppManifest; // z.strictObject, as contracts/schemas/app
export const ManifestProblem;  // z.object({ field: z.string(), message: z.string(), line: int | null = null })
export function parseManifest(text: string): AppManifest | ManifestProblem[];   // problems sorted by (field, message)
export function loadManifest(path: string): Promise<AppManifest | ManifestProblem[]>;  // a file or a folder
//   unreadable: [{ field: "", message: "cannot read forge.app.toml: No such file or directory", line: null }]
//   (ENOENT -> "No such file or directory", EACCES -> "Permission denied", ELOOP -> "Too many levels of symbolic
//   links"); never a path or Node's own message
//   TOML syntax error: one problem { field: "", message: "not valid TOML: <smol-toml's text>", line: <its line> }
```

Problems Forge itself words (exact): `unknown key`, `<NAME> looks like a secret: secrets lists names only, never
values; add "<NAME>" to secrets and set its value in Forge Web`, `name used twice`, `port P is already used by
service 'X'`, `route R is already served by 'X'`, `a <runtime> service needs a command to start it`,
`<NAME>: use A-Z, 0-9 and _`, `<NAME> is set by hosting`, `<NAME> is also in env`. Schema errors of zod only
need the dotted `field` of Python's `loc`; the one text the tests read is the runtime's, which must name the
allowed values (`python3.12` at least). Every problem has `line: null` except the TOML syntax error.

Review follow-up (orchestrator decisions 1-6, tests in manifest-edges.test.ts):

- Keys are checked whatever their name: `env.__proto__` / `env.constructor` give pydantic's or Forge's problem, as
  any other key; parsing never touches Object.prototype.
- pydantic's lax mode for the int fields (`port`, `max_gb`, `daily_limit`) and the bool (`digital_goods`):
  numeric strings ("3000", "03000") and true/false (1/0) become ints, integral floats too; "yes"/"true"/"on"/"1"/1
  and "no"/0 become booleans; refusals keep pydantic's texts ("Input should be a valid integer, unable to parse
  string as an integer", "... got a number with a fractional part", "Input should be a valid boolean, unable to
  interpret input", and the range error after coercion, e.g. `port = true` -> "greater than or equal to 1024").
- Env and secret names ending in "\n" fail the name form (`<NAME>: use A-Z, 0-9 and _`), never "looks like a
  secret" (deliberate deviation from Python's `$`).
- A UTF-8 BOM at the start is a TOML syntax error on line 1 (field "", "not valid TOML: ..."), also via loadManifest.
