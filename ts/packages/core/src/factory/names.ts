// Names of a product and what follows from them: its slug and title checks, the title made from a slug, the
// Swift name, the Android package and the Windows namespace (Python: app_template.py, android_template.py,
// windows_template.py).

/** The optional parts of a product, in the engine's order (`forge app new --...`). */
export const FEATURES = ["payments", "apple", "android", "windows", "digital_goods"] as const;

/** Forge Web's domain for hosted apps, until one is given. */
export const APPS_DOMAIN = "apps.example.com";

/** A product's slug, shared with the app manifest's `name` (Python: app_manifest.SLUG). */
export const SLUG = "^[a-z][a-z0-9-]{0,39}$";

// Stricter than Python's re `$`, which also matches before a trailing "\n": the name goes into paths.
const NAME = new RegExp(SLUG);
// Safe in code, JSON, TOML and HTML.
const TITLE = /^[A-Za-z0-9][A-Za-z0-9 -]{0,59}$/;

// What Python's str.isprintable() refuses: control, format, surrogate, private, unassigned and separator
// characters (the plain space is printable).
const NOT_PRINTABLE = /[\p{Cc}\p{Cf}\p{Cs}\p{Co}\p{Cn}\p{Zl}\p{Zp}\p{Zs}]/u;
const ESCAPES: Readonly<Record<string, string>> = { "\\": "\\\\", "\n": "\\n", "\r": "\\r", "\t": "\\t" };

/** A string as Python's `repr()` writes it, so that messages read as in the Python Forge. */
export function pyRepr(text: string): string {
  const quote = text.includes("'") && !text.includes('"') ? '"' : "'";
  let out = quote;
  for (const char of text) {
    const escaped = ESCAPES[char];
    if (escaped !== undefined) {
      out += escaped;
    } else if (char === quote) {
      out += `\\${quote}`;
    } else if (char !== " " && NOT_PRINTABLE.test(char)) {
      out += hexEscape(char.codePointAt(0) ?? 0);
    } else {
      out += char;
    }
  }
  return out + quote;
}

/** Python's escape of a character repr() cannot print: \xhh, \uhhhh or \Uhhhhhhhh. */
function hexEscape(code: number): string {
  if (code < 0x100) {
    return `\\x${code.toString(16).padStart(2, "0")}`;
  }
  if (code < 0x10000) {
    return `\\u${code.toString(16).padStart(4, "0")}`;
  }
  return `\\U${code.toString(16).padStart(8, "0")}`;
}

/** Why a product name cannot be used, or null. */
export function nameProblem(name: string): string | null {
  if (NAME.test(name)) {
    return null;
  }
  return `${pyRepr(name)} is not a product name: lowercase letters, digits and dashes, 1-40 long`;
}

/** Why a product title cannot be used, or null. */
export function titleProblem(title: string): string | null {
  if (TITLE.test(title)) {
    return null;
  }
  return `${pyRepr(title)} is not a title: letters, digits, spaces and dashes, 1-60 long`;
}

/** A human title from a slug: "tally-notes" -> "Tally Notes". */
export function titleOf(name: string): string {
  return name
    .split("-")
    .filter((part) => part !== "")
    .map(capitalize)
    .join(" ");
}

/**
 * The word with its first character upper case and the rest lower case, as Python's `str.capitalize()` for ASCII
 * (the names given are checked slugs and titles; Python title-cases some non-ASCII first letters differently).
 */
function capitalize(word: string): string {
  const [first = "", ...rest] = word;
  return first.toUpperCase() + rest.join("").toLowerCase();
}

/** True when a text starts with an ASCII letter (the inputs here are ASCII, so this is Python's isalpha()). */
function startsWithLetter(text: string): boolean {
  return /^[A-Za-z]/.test(text);
}

/** The Apple app's Swift name: "Tally Notes" -> "TallyNotes", "9 Lives" -> "App9Lives" (at most 30 long). */
export function swiftNameOf(title: string): string {
  const words = title.split(/[ -]+/).filter((part) => part !== "");
  const name = words.map(capitalize).join("").slice(0, 30);
  return startsWithLetter(name) ? name : `App${name}`.slice(0, 30);
}

/** The Android app's package and application id: tally-notes -> com.example.tallynotes. */
export function packageOf(name: string): string {
  const part = name.toLowerCase().replace(/[^a-z0-9]/g, "");
  return `com.example.${startsWithLetter(part) ? part : `app${part}`}`;
}

/** The Windows app's C# namespace and package name: "Tally Notes" -> "TallyNotes". */
export function namespaceOf(title: string): string {
  const words = title.split(/[^A-Za-z0-9]+/).filter((part) => part !== "");
  const name = words
    .map((word) => word.slice(0, 1).toUpperCase() + word.slice(1))
    .join("")
    .slice(0, 40);
  return startsWithLetter(name) ? name : `App${name}`.slice(0, 40);
}
