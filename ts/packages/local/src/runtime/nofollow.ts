// Read and write files below a trusted folder without following a symbolic link on the way (Python:
// runtime/nofollow.py). Forge writes its own files (job logs, reports, caches) and the model's changes
// outside the command sandbox, but sandboxed commands can write there too and could plant a link that sends
// one of these writes, or a read, somewhere else. A planted link makes the operation fail instead. How the
// folders are reached, and how race-free that is per OS, is described in folder-below.ts.
import { randomBytes } from "node:crypto";
import { constants } from "node:fs";
import { lstat, symlink, unlink } from "node:fs/promises";
import { chmodFd, closeFd, openFd, readAllFd, statFd, writeAllFd } from "./fd.js";
import {
  codeOf,
  type Folder,
  LinkError,
  lastPart,
  NOFOLLOW,
  parentOf,
  withFolderBelow,
} from "./folder-below.js";
import { renameOver } from "./rename-over.js";

export { LinkError } from "./folder-below.js";

const WINDOWS = process.platform === "win32";
// Opening a named pipe waits for its other end, and each wait holds one of Node's four file threads for good: a
// few pipes stop every file operation. With this flag it does not wait. Windows has neither the flag nor such pipes.
const NONBLOCK: number = constants.O_NONBLOCK ?? 0;
// What opening says to a socket (Linux: ENXIO, macOS: the next two), to a pipe nobody reads (ENXIO), and to a
// folder opened for writing.
const NOT_OPENABLE: ReadonlySet<string | undefined> = new Set(["ENXIO", "EOPNOTSUPP", "ENOTSUP", "EISDIR"]);

/** Something else than a regular file (a named pipe, a folder, a device) is where a file is read or written. */
export class NotAFileError extends Error {
  /** A refusal naming the path. */
  constructor(path: string) {
    super(`${path} is not a regular file`);
    this.name = "NotAFileError";
  }
}

/** Opens `name` in `folder` without following a link there either; `path` names it in errors. */
async function openIn(
  folder: Folder,
  name: string,
  path: string,
  flags: number,
  mode = 0o666,
): Promise<number> {
  const entry = folder.entry(name);
  if (NOFOLLOW === 0) {
    // Windows: no O_NOFOLLOW, so the last part is checked first (Python's best effort, with a race window).
    const isLink = await lstat(entry).then(
      (info) => info.isSymbolicLink(),
      () => false,
    );
    if (isLink) {
      throw new LinkError("ELOOP", `${path} is a link`);
    }
    return openFd(entry, flags, mode);
  }
  try {
    return await openFd(entry, flags | NOFOLLOW, mode);
  } catch (error) {
    const code = codeOf(error);
    if (code === "ELOOP" || code === "ENOTDIR" || code === "EMLINK") {
      throw new LinkError(code, `${path} is a link`);
    }
    throw error;
  }
}

/** Runs `use` with `name` in `folder` open and its size; a NotAFileError at once for anything but a regular file. */
async function withRegularFile<T>(
  folder: Folder,
  path: string,
  flags: number,
  use: (fd: number, size: number) => Promise<T>,
): Promise<T> {
  const fd = await openIn(folder, lastPart(path), path, flags | NONBLOCK).catch((error: unknown) => {
    throw NOT_OPENABLE.has(codeOf(error)) ? new NotAFileError(path) : error;
  });
  try {
    const info = await statFd(fd);
    if (!info.isFile()) {
      throw new NotAFileError(path);
    }
    return await use(fd, info.size);
  } finally {
    await closeFd(fd);
  }
}

/** Permission bits of an existing regular file, so a rewrite keeps them (e.g. +x); null otherwise. */
async function modeOf(folder: Folder, name: string): Promise<number | null> {
  try {
    const info = await lstat(folder.entry(name));
    return info.isFile() ? info.mode & 0o7777 : null;
  } catch (error) {
    if (codeOf(error) === "ENOENT") {
      return null;
    }
    throw error;
  }
}

/** Deletes `name` in `folder`; a missing one is fine. */
async function unlinkIn(folder: Folder, name: string): Promise<void> {
  await unlink(folder.entry(name)).catch((error: unknown) => {
    if (codeOf(error) !== "ENOENT") {
      throw error;
    }
  });
}

/** Writes `data` to the open temp file and sets its mode (POSIX), then closes it. */
async function fillTemp(
  fd: number,
  data: Uint8Array,
  keep: number | null,
  executable?: boolean,
): Promise<void> {
  try {
    if (!WINDOWS) {
      let mode = keep ?? (await statFd(fd)).mode & 0o7777;
      if (executable !== undefined) {
        mode = executable ? mode | ((mode & 0o444) >> 2) : mode & ~0o111;
      }
      await chmodFd(fd, mode);
    }
    await writeAllFd(fd, data);
  } finally {
    await closeFd(fd);
  }
}

/** Replaces `name` in `folder` through a fresh temp file and a rename; no temp file is left on failure. */
async function replaceIn(
  base: string,
  folder: Folder,
  path: string,
  data: Uint8Array,
  executable?: boolean,
): Promise<void> {
  const name = lastPart(path);
  const temp = `.${name}.forge-${randomBytes(4).toString("hex")}.tmp`;
  // Windows keeps no mode, and looking at a file another writer is just replacing can fail there.
  const keep = WINDOWS ? null : await modeOf(folder, name);
  const fd = await openIn(folder, temp, path, constants.O_WRONLY | constants.O_CREAT | constants.O_EXCL);
  try {
    await fillTemp(fd, data, keep, executable);
    // The rename replaces a link in `name` itself, never the link's target (Python's os.replace).
    await renameOver(folder.entry(temp), folder.entry(name), () =>
      // The wait before another try must not widen the window for a planted link: the folders are checked anew.
      withFolderBelow(base, parentOf(path), false, async () => undefined),
    );
  } catch (error) {
    await unlinkIn(folder, temp);
    throw error;
  }
}

/**
 * Writes `path` inside `base` atomically, keeping an existing file's mode, or appends to it; `executable`
 * true or false sets or clears the execute bits. Missing folders are made. A named pipe is replaced like a
 * file; appending to anything but a regular file is a NotAFileError.
 */
export async function writeBelow(
  base: string,
  path: string,
  data: Uint8Array | string,
  options: { append?: boolean; executable?: boolean } = {},
): Promise<void> {
  const bytes = typeof data === "string" ? Buffer.from(data, "utf8") : data;
  await withFolderBelow(base, parentOf(path), true, async (folder) => {
    if (options.append === true) {
      const flags = constants.O_WRONLY | constants.O_CREAT | constants.O_APPEND;
      return withRegularFile(folder, path, flags, (fd) => writeAllFd(fd, bytes));
    }
    return replaceIn(base, folder, path, bytes, options.executable);
  });
}

/**
 * Runs `use` with the regular file `path` inside `base` open for reading, and its size. Node's ENOENT error when
 * it is missing, a NotAFileError when it is something else.
 */
export function readFileBelow<T>(
  base: string,
  path: string,
  use: (fd: number, size: number) => Promise<T>,
): Promise<T> {
  return withFolderBelow(base, parentOf(path), false, (folder) =>
    withRegularFile(folder, path, constants.O_RDONLY, use),
  );
}

/** The bytes of `path` inside `base`; fails as `readFileBelow` does. */
export function readBelow(base: string, path: string): Promise<Buffer> {
  return readFileBelow(base, path, (fd) => readAllFd(fd));
}

/** Deletes `path` inside `base` if it exists (a link itself is deleted, never its target). */
export async function unlinkBelow(base: string, path: string): Promise<void> {
  try {
    await withFolderBelow(base, parentOf(path), false, (folder) => unlinkIn(folder, lastPart(path)));
  } catch (error) {
    if (codeOf(error) !== "ENOENT") {
      throw error;
    }
  }
}

/** A file descriptor for `path` inside `base` (folders made when `flags` has O_CREAT); the caller closes it. */
export async function openBelow(base: string, path: string, flags: number, mode = 0o666): Promise<number> {
  const create = (flags & constants.O_CREAT) !== 0;
  return withFolderBelow(base, parentOf(path), create, (folder) =>
    openIn(folder, lastPart(path), path, flags, mode),
  );
}

/**
 * Makes `path` inside `base` a link to `target` (replacing a file there); where links cannot be made
 * (Windows without the right), a file holding the target, as git does.
 */
export async function symlinkBelow(base: string, path: string, target: string): Promise<void> {
  await unlinkBelow(base, path);
  const made = await withFolderBelow(base, parentOf(path), true, async (folder) => {
    try {
      await symlink(target, folder.entry(lastPart(path)));
      return true;
    } catch (error) {
      if (!WINDOWS) {
        throw error;
      }
      return false;
    }
  });
  if (!made) {
    await writeBelow(base, path, target);
  }
}
