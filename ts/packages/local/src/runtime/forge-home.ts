// The folder for user-level Forge files (Python: config.py::forge_home).
import { homedir } from "node:os";
import { join } from "node:path";

// In a constant: TypeScript wants index access on process.env, Biome wants no string key.
const FORGE_HOME = "FORGE_HOME";

/** Folder for user-level Forge files: $FORGE_HOME, else (also when it is empty) ~/.forge. */
export function forgeHome(): string {
  return process.env[FORGE_HOME] || join(homedir(), ".forge");
}
