// What the executor starts for a command: its own argv, or a one-shot shell for a script. A script too long
// for a command line (Linux: 128 KiB per argument, Windows: 32 767 characters in all) is saved to a file in
// the executor's scratch folder first, so a script of any size runs; stdin stays closed for its commands.
import { randomBytes } from "node:crypto";
import { rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import type { Command } from "@forge/core";
import type { Scratch } from "../runtime/scratch.js";
import { findShell, INLINE_SCRIPT_BYTES, oneShotArgv, scriptFile, scriptFileArgv } from "../runtime/shell.js";

/** The argv to start and the script file to remove once the process has ended (or null). */
export interface Prepared {
  readonly argv: string[];
  readonly temp: string | null;
}

/** The argv for `cmd`; null when its shell is not installed. An empty argv is a caller's bug and throws. */
export async function prepare(cmd: Command, scratch: Scratch): Promise<Prepared | null> {
  if (cmd.script !== null && cmd.shell !== "none") {
    const exe = await findShell(cmd.shell);
    if (exe === null) {
      return null;
    }
    if (Buffer.byteLength(cmd.script, "utf8") <= INLINE_SCRIPT_BYTES) {
      return { argv: oneShotArgv(cmd.shell, exe, cmd.script), temp: null };
    }
    const { ext, data } = scriptFile(cmd.shell, cmd.script);
    const temp = join(await scratch.folder(), `script-${randomBytes(6).toString("hex")}${ext}`);
    await writeFile(temp, data, { flag: "wx", mode: 0o600 });
    return { argv: scriptFileArgv(cmd.shell, exe, temp), temp };
  }
  if (cmd.argv === null || cmd.argv.length === 0) {
    throw new Error("a command needs argv, or a script with a shell"); // as in Python
  }
  return { argv: [...cmd.argv], temp: null };
}

/** Removes a script file once its process has ended; a missing one is fine. */
export async function removeTemp(temp: string | null): Promise<void> {
  if (temp !== null) {
    await rm(temp, { force: true }).catch(() => undefined);
  }
}
