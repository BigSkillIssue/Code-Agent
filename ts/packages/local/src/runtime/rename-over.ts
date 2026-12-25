// Renaming a file over another one that may be busy. POSIX replaces an open or just replaced file at once.
// Windows (libuv: MoveFileExW with MOVEFILE_REPLACE_EXISTING) refuses while someone else has the target
// open: two writers replacing the same file, a virus scanner or an indexer. That is over in milliseconds, so
// the rename is tried again there for a short, bounded time.
import { lstat, rename } from "node:fs/promises";
import { codeOf } from "./folder-below.js";

/** How long a refused rename is tried again on Windows. */
export const RENAME_RETRY_MS = 2000;

// ERROR_ACCESS_DENIED is EPERM in libuv, ERROR_SHARING_VIOLATION is EBUSY; EACCES comes from a few others.
const BUSY: ReadonlySet<string | undefined> = new Set(["EPERM", "EACCES", "EBUSY"]);
const FIRST_PAUSE_MS = 5;
const LONGEST_PAUSE_MS = 100;

/** Settings of renameOver; tests replace them. */
export interface RenameOptions {
  /** How long to try again; default RENAME_RETRY_MS on Windows and 0 (never) elsewhere. */
  retryMs?: number;
  /** The rename itself; default node:fs. */
  rename?: (from: string, to: string) => Promise<void>;
}

/** False when a rename over `path` is refused for good: a folder, or a file marked read-only. */
async function mayBeReplaced(path: string): Promise<boolean> {
  return lstat(path).then(
    (info) => !info.isDirectory() && (info.mode & 0o200) !== 0,
    () => true, // just being replaced by another writer
  );
}

/** Renames `from` over `to`; on Windows a busy target is tried again, each time after `beforeRetry`. */
export async function renameOver(
  from: string,
  to: string,
  beforeRetry: () => Promise<void>,
  options: RenameOptions = {},
): Promise<void> {
  const move = options.rename ?? rename;
  const deadline = Date.now() + (options.retryMs ?? (process.platform === "win32" ? RENAME_RETRY_MS : 0));
  for (let pause = FIRST_PAUSE_MS; ; pause = Math.min(pause * 2, LONGEST_PAUSE_MS)) {
    try {
      return await move(from, to);
    } catch (error) {
      if (!BUSY.has(codeOf(error)) || Date.now() >= deadline || !(await mayBeReplaced(to))) {
        throw error;
      }
    }
    // Of random length, so that writers that collided do not collide again in step.
    await new Promise((resolve) => setTimeout(resolve, pause * (0.5 + Math.random())));
    await beforeRetry();
  }
}
