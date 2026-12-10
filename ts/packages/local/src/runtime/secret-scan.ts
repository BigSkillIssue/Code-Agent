// Secrets in a project's files (Python: runtime/secret_scan.py::scan_secrets); the patterns are the core's.
// Unlike Python a link is never followed (decision 15): a link to a file outside would make the scan read,
// and report on, someone else's file. A link is checked by its name only.
import { lstat } from "node:fs/promises";
import { basename, relative, sep } from "node:path";
import {
  SECRET_LOCKFILES,
  SECRET_MAX_BYTES,
  type SecretFinding,
  scanText,
  secretFileFindings,
} from "@forge/core";
import { readBelow } from "./nofollow.js";
import { projectFiles } from "./project-files.js";

const STRICT_UTF8 = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true });

/** The text of a regular file worth reading, or null: a link, a lockfile, too big, not UTF-8, unreadable. */
async function readableText(root: string, path: string): Promise<string | null> {
  if (SECRET_LOCKFILES.has(basename(path))) {
    return null;
  }
  try {
    const info = await lstat(path);
    if (!info.isFile() || info.size > SECRET_MAX_BYTES) {
      return null;
    }
    // readBelow refuses a link planted in the path after the check above.
    return STRICT_UTF8.decode(await readBelow(root, path));
  } catch {
    return null; // binary, unreadable or a link: only its name is checked
  }
}

/** Secrets in the project's files (tracked and untracked, ignored files left out), in Python's path order. */
export async function scanSecrets(root: string): Promise<SecretFinding[]> {
  const findings: SecretFinding[] = [];
  for (const path of await projectFiles(root, { hidden: true })) {
    const rel = relative(root, path).split(sep).join("/");
    findings.push(...secretFileFindings(rel, basename(path)));
    const text = await readableText(root, path);
    if (text !== null) {
      findings.push(...scanText(rel, text));
    }
  }
  return findings;
}
