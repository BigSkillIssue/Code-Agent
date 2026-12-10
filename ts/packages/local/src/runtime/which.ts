// Finding programs (Python: runtime/proc.py::which, i.e. shutil.which) and turning an argv list into what
// `spawn` can start: since CVE-2024-27980 Node refuses `.cmd`/`.bat` files without a shell on Windows, so
// those go through cmd.exe with every argument quoted against cmd's own parsing.
import { constants } from "node:fs";
import { access, stat } from "node:fs/promises";
import { delimiter, extname, join, sep, win32 } from "node:path";

/** An environment as `process.env` has it. */
export type Env = Record<string, string | undefined>;

/** A variable of `env`; names are case-insensitive on Windows, as there. */
export function envValue(env: Env, name: string): string | undefined {
  if (process.platform !== "win32") {
    return env[name];
  }
  const key = Object.keys(env).find((candidate) => candidate.toUpperCase() === name.toUpperCase());
  return key === undefined ? undefined : env[key];
}

/** True for an existing file this process may run (on Windows: any existing file that is no folder). */
async function runnable(path: string): Promise<boolean> {
  try {
    const info = await stat(path);
    if (info.isDirectory()) {
      return false;
    }
    if (process.platform !== "win32") {
      await access(path, constants.X_OK);
    }
    return true;
  } catch {
    return false;
  }
}

/** The file names to try for `program`: on Windows with each PATHEXT extension, as Python 3.12 does. */
function candidates(program: string, env: Env): string[] {
  if (process.platform !== "win32") {
    return [program];
  }
  const source = envValue(env, "PATHEXT") || ".COM;.EXE;.BAT;.CMD;.VBS;.JS;.WS;.MSC";
  const extensions = source.split(delimiter).filter((ext) => ext !== "");
  const own = extname(program).toUpperCase();
  const withExt = extensions.map((ext) => `${program}${ext}`);
  // The name as given comes first when its extension is a PATHEXT one, else last.
  return extensions.some((ext) => ext.toUpperCase() === own) ? [program, ...withExt] : [...withExt, program];
}

/**
 * Python's `shutil.which`: a name with a path separator is checked as it is; otherwise the first runnable
 * match in `env.PATH`. Unlike Python on Windows, the current folder is never searched first.
 */
export async function which(program: string, env: Env = process.env): Promise<string | null> {
  const names = candidates(program, env);
  if (program.includes("/") || program.includes(sep)) {
    for (const name of names) {
      if (await runnable(name)) {
        return name;
      }
    }
    return null;
  }
  const folders = (envValue(env, "PATH") ?? "").split(delimiter).filter((folder) => folder !== "");
  for (const folder of folders) {
    for (const name of names) {
      const full = join(folder, name);
      if (await runnable(full)) {
        return full;
      }
    }
  }
  return null;
}

/** What `spawn` gets: the program, its arguments and whether Node must pass them on unquoted. */
export interface Spawnable {
  readonly file: string;
  readonly args: string[];
  readonly verbatim: boolean;
}

// Characters a batch argument may hold without quotes (Rust's std, the BatBadBut fix); all other ASCII
// symbols and control characters force quotes.
const UNQUOTED = /^[A-Za-z0-9#$*+\-./:?@\\_]$/;

/** True when a batch argument must be quoted: empty, ending in `\\`, or with a symbol or control character. */
function needsQuotes(arg: string): boolean {
  if (arg === "" || arg.endsWith("\\")) {
    return true; // an empty one would vanish; a trailing \\ would escape the closing quote of `"%~1"`
  }
  return [...arg].some((c) => {
    const code = c.codePointAt(0) ?? 0;
    return (code < 0x80 && !UNQUOTED.test(c)) || code < 0x20 || (code >= 0x7f && code <= 0x9f);
  });
}

/** One argument of a batch file, quoted for cmd.exe and then for the program's own parsing. */
function batchArgument(arg: string): string {
  const quote = needsQuotes(arg);
  let out = quote ? '"' : "";
  let backslashes = 0;
  for (const c of arg) {
    if (c === "\\") {
      backslashes++;
    } else {
      if (c === '"') {
        out += `${"\\".repeat(backslashes)}"`; // 2n backslashes, then "" as the escaped quote
      } else if (c === "%") {
        out += "%%cd:~,"; // `%%cd:~,%` expands to nothing, so %VAR% is never expanded
      }
      backslashes = 0;
    }
    out += c;
  }
  return quote ? `${out}${"\\".repeat(backslashes)}"` : out;
}

// The variable's name in a constant: TypeScript wants index access on process.env, Biome wants no string key.
const SYSTEM_ROOT = "SystemRoot";

/** cmd.exe of this Windows, from Forge's own SystemRoot (never a command's env, never ComSpec). */
export function cmdExe(): string {
  return win32.join(process.env[SYSTEM_ROOT] ?? "C:\\Windows", "System32", "cmd.exe");
}

/**
 * How to start `argv`: on Windows a `.cmd`/`.bat` program runs as `cmd.exe /d /s /c "..."` with quoted
 * arguments; null when that cannot be done safely (a line break or NUL in an argument, a `"` in the name,
 * a name ending in dots or spaces). `_env` is the child's environment: it never chooses cmd.exe.
 */
export function spawnable(argv: readonly string[], _env: Env = process.env): Spawnable | null {
  const [program = "", ...args] = argv;
  // Windows drops trailing dots and spaces from file names, so `x.cmd.` would run x.cmd as well.
  const trimmed = program.replace(/[. ]+$/, "");
  const batch = [".cmd", ".bat"].includes(extname(trimmed).toLowerCase());
  if (process.platform !== "win32" || !batch) {
    return { file: program, args, verbatim: false };
  }
  if (
    trimmed !== program ||
    program.includes('"') ||
    args.some((arg) => /[\r\n]/.test(arg) || arg.includes("\0"))
  ) {
    return null;
  }
  const line = [`"${program}"`, ...args.map(batchArgument)].join(" ");
  // /e:ON for the %cd:~,% trick, /v:OFF so that ! stays a plain character, /s to strip the outer quotes.
  return { file: cmdExe(), args: ["/e:ON", "/v:OFF", "/d", "/s", "/c", `"${line}"`], verbatim: true };
}
