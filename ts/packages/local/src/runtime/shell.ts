// The shells a script runs in and the environment every command gets (Python: runtime/shell.py find_shell,
// one_shot_argv, shell_env and runtime/proc.py QUIET_ENV). Only one-shot shells: persistent sessions are
// not part of the TypeScript executor (decision 1 of docs/umbau/u40a-port-note.md).
import { existsSync } from "node:fs";
import { type Env, envValue, which } from "./which.js";

/** The shells a script can run in. */
export type ShellKind = "bash" | "powershell";

/** No colours, no pagers, CI mode: what every command sees. */
export const QUIET_ENV: Readonly<Record<string, string>> = {
  NO_COLOR: "1",
  TERM: "dumb",
  CI: "1",
  PAGER: "cat",
  GIT_PAGER: "cat",
};

/** Git for Windows' bash; C:\Windows\System32\bash.exe is WSL, which cannot use Windows paths. */
export const GIT_BASH = "C:/Program Files/Git/bin/bash.exe";

// PowerShell commands (not model text): UTF-8 without BOM, no progress bars, no colours.
const POWERSHELL_INIT =
  "[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false); " +
  "$OutputEncoding = [Text.UTF8Encoding]::new($false); " +
  "$ProgressPreference = 'SilentlyContinue'; " +
  "if ($PSStyle) { $PSStyle.OutputRendering = 'PlainText' }";

/**
 * The executable for a shell kind, or null when it is not installed. $FORGE_BASH / $FORGE_POWERSHELL pick a
 * specific one, or `none` to act as if the shell were missing.
 */
export async function findShell(kind: ShellKind, env: Env = process.env): Promise<string | null> {
  const override = envValue(env, kind === "bash" ? "FORGE_BASH" : "FORGE_POWERSHELL");
  if (override) {
    return override.toLowerCase() === "none" ? null : which(override, env);
  }
  const windows = process.platform === "win32";
  if (kind === "powershell") {
    return (await which("pwsh", env)) ?? (windows ? which("powershell.exe", env) : null);
  }
  if (windows) {
    if (existsSync(GIT_BASH)) {
      return GIT_BASH;
    }
    const found = await which("bash", env);
    return found !== null && !found.toLowerCase().includes("system32") ? found : null;
  }
  return which("bash", env);
}

/** The command line that runs one script in a fresh shell. */
export function oneShotArgv(kind: ShellKind, exe: string, script: string): string[] {
  if (kind === "bash") {
    return [exe, "--noprofile", "--norc", "-c", script];
  }
  const flags = ["-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command"];
  return [exe, ...flags, `${POWERSHELL_INIT}; ${script}`];
}

/**
 * Scripts longer than this many bytes run from a file: Windows' command line holds 32 767 characters, and
 * Linux takes at most 128 KiB in one argument.
 */
export const INLINE_SCRIPT_BYTES = process.platform === "win32" ? 8 * 1024 : 100 * 1024;

/** The command line that runs a script saved in `file` (for scripts over INLINE_SCRIPT_BYTES). */
export function scriptFileArgv(kind: ShellKind, exe: string, file: string): string[] {
  if (kind === "bash") {
    // Git Bash reads Windows paths with forward slashes; stdin stays closed for the script's commands.
    return [exe, "--noprofile", "--norc", process.platform === "win32" ? file.replaceAll("\\", "/") : file];
  }
  return [exe, "-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", file];
}

/** The file name extension and bytes of a script file for `kind`. */
export function scriptFile(kind: ShellKind, script: string): { ext: string; data: Buffer } {
  if (kind === "bash") {
    return { ext: ".sh", data: Buffer.from(script, "utf8") };
  }
  // Windows PowerShell 5.1 reads a .ps1 without BOM in the ANSI code page.
  const bom = Buffer.from([0xef, 0xbb, 0xbf]);
  return { ext: ".ps1", data: Buffer.concat([bom, Buffer.from(`${POWERSHELL_INIT}\n${script}`, "utf8")]) };
}

/**
 * The environment of a command: Forge's own without the `hidden` variables (its model keys), then
 * QUIET_ENV, then `extra` (the command's own).
 */
export function shellEnv(extra: Readonly<Record<string, string>>, hidden: ReadonlySet<string>): Env {
  // Windows names variables case-insensitively, so hiding compares upper case there.
  const fold = (name: string): string => (process.platform === "win32" ? name.toUpperCase() : name);
  const hiddenNames = new Set([...hidden].map(fold));
  const base: Env = {};
  for (const [name, value] of Object.entries(process.env)) {
    if (!hiddenNames.has(fold(name))) {
      base[name] = value;
    }
  }
  return { ...base, ...QUIET_ENV, ...extra };
}
