// Reaching a folder below a trusted base without following a link on the way (Python: runtime/nofollow.py
// folder_below, _parts, _enter, _check_parts). Node has no openat/dir_fd, so the walk differs by OS:
//
// - Linux: every folder is opened with O_NOFOLLOW|O_DIRECTORY relative to its parent's descriptor, through
//   `/proc/self/fd/<fd>/<name>`. The kernel resolves the descriptor itself, so a link planted after a step
//   cannot redirect the next one: as race-free as Python's dir_fd.
// - macOS: each level is opened by its absolute path with O_NOFOLLOW|O_DIRECTORY, and the end is checked once
//   more with realpath. Weaker: a folder swapped for a link between that check and the file operation is
//   not noticed (a race window, which Python's dir_fd does not have).
// - Windows: there is no O_NOFOLLOW; each level is checked with lstat (which reports junctions as links,
//   too), then the end with realpath, as Python's best effort with the same race window.
import { constants, existsSync } from "node:fs";
import { lstat, mkdir, realpath } from "node:fs/promises";
import { join, parse, sep } from "node:path";
import { closeFd, openFd } from "./fd.js";

/** A path below the trusted folder runs through a symbolic link (or leaves the folder). */
export class LinkError extends Error {
  readonly code: "ELOOP" | "ENOTDIR" | "EMLINK" | "EXDEV";

  /** A refusal with the errno name that caused it. */
  constructor(code: "ELOOP" | "ENOTDIR" | "EMLINK" | "EXDEV", message: string) {
    super(message);
    this.name = "LinkError";
    this.code = code;
  }
}

/** Windows and macOS have neither flag everywhere; 0 leaves them out, as Python's getattr does. */
export const NOFOLLOW: number = constants.O_NOFOLLOW ?? 0;
const DIRECTORY: number = constants.O_DIRECTORY ?? 0;
const WINDOWS = process.platform === "win32";

/** A folder reached below the base: how to name an entry in it for the file system calls. */
export interface Folder {
  /** The path of `name` in this folder, as the system calls take it. */
  entry(name: string): string;
  /** True when entries are reached by descriptor, so O_NOFOLLOW guards the last part too. */
  readonly byDescriptor: boolean;
}

/** The error code of a Node error, if any. */
export function codeOf(error: unknown): string | undefined {
  return (error as NodeJS.ErrnoException | null)?.code;
}

/** A path's root and its parts, without empty and `.` parts (pathlib drops them too). */
function split(path: string): { root: string; parts: string[] } {
  const root = parse(path).root;
  const parts = path
    .slice(root.length)
    .split(WINDOWS ? /[\\/]/ : "/")
    .filter((part) => part !== "" && part !== ".");
  return { root, parts };
}

/** Compares names as the file system does by default (Windows and macOS ignore case). */
function samePart(a: string, b: string): boolean {
  return WINDOWS || process.platform === "darwin" ? a.toLowerCase() === b.toLowerCase() : a === b;
}

/** `folder` relative to `base`, or null when `base` is no lexical prefix of it. */
function relativeParts(base: string, folder: string): string[] | null {
  const outer = split(base);
  const inner = split(folder);
  if (!samePart(outer.root, inner.root) || outer.parts.length > inner.parts.length) {
    return null;
  }
  return outer.parts.every((part, i) => samePart(part, inner.parts[i] ?? ""))
    ? inner.parts.slice(outer.parts.length)
    : null;
}

/** The names from `base` down to `folder`; LinkError (EXDEV) when `folder` is outside `base`. */
export async function partsBelow(base: string, folder: string): Promise<string[]> {
  // Lexical, as Python's relative_to: relative to the base as given or to its real path, without `..`.
  const real = await realpath(base).catch(() => base);
  for (const candidate of [base, real]) {
    const parts = relativeParts(candidate, folder);
    if (parts !== null && !parts.includes("..")) {
      return parts;
    }
  }
  throw new LinkError("EXDEV", `${folder} is outside ${base}`);
}

/** Turns an errno of a link into a LinkError; other errors stay Node's own. */
function asLinkError(error: unknown, message: string): unknown {
  const code = codeOf(error);
  if (code === "ELOOP" || code === "ENOTDIR" || code === "EMLINK") {
    return new LinkError(code, message);
  }
  return error;
}

/** Linux: the folder `name` in the folder open as `parent`, opened without following a link. */
async function enterByDescriptor(parent: number, name: string, create: boolean): Promise<number> {
  const path = `/proc/self/fd/${parent}/${name}`;
  const flags = constants.O_RDONLY | DIRECTORY | NOFOLLOW;
  try {
    try {
      return await openFd(path, flags);
    } catch (error) {
      if (codeOf(error) !== "ENOENT" || !create) {
        throw error;
      }
      // Made at the same moment by someone else is fine: opening it checks it.
      await mkdir(path).catch((made: unknown) => {
        if (codeOf(made) !== "EEXIST") {
          throw made;
        }
      });
      return await openFd(path, flags);
    }
  } catch (error) {
    throw asLinkError(error, `${name} is a link or not a folder`);
  }
}

// Linux names an open folder's entries by descriptor through /proc (absent in some containers).
const PROC_FD = process.platform === "linux" && existsSync("/proc/self/fd");

/** Runs `use` with `parts` below `base` opened by descriptor, closing every descriptor afterwards. */
async function withDescriptor<T>(
  base: string,
  parts: readonly string[],
  create: boolean,
  use: (folder: Folder) => Promise<T>,
): Promise<T> {
  let fd = await openFd(base, constants.O_RDONLY | DIRECTORY);
  try {
    for (const name of parts) {
      const child = await enterByDescriptor(fd, name, create);
      await closeFd(fd);
      fd = child;
    }
    const open = fd;
    return await use({ entry: (name) => `/proc/self/fd/${open}/${name}`, byDescriptor: true });
  } finally {
    await closeFd(fd);
  }
}

/** macOS and Windows: checks one level by its absolute path, making it when missing and asked to. */
async function enterByPath(path: string, create: boolean): Promise<void> {
  const exists = await lstat(path).then(
    () => true,
    (error: unknown) => {
      if (codeOf(error) !== "ENOENT" || !create) {
        throw error;
      }
      return false;
    },
  );
  if (!exists) {
    await mkdir(path).catch((made: unknown) => {
      if (codeOf(made) !== "EEXIST") {
        throw made;
      }
    });
  }
  if (NOFOLLOW !== 0) {
    const fd = await openFd(path, constants.O_RDONLY | DIRECTORY | NOFOLLOW).catch((error: unknown) => {
      throw asLinkError(error, `${path} is a link or not a folder`);
    });
    await closeFd(fd);
    return;
  }
  const info = await lstat(path);
  if (info.isSymbolicLink()) {
    throw new LinkError("ELOOP", `${path} is a link`);
  }
  if (!info.isDirectory()) {
    throw new LinkError("ENOTDIR", `${path} is not a folder`);
  }
}

/** macOS and Windows: walks `parts` below `base` by path, then checks the end with realpath. */
async function walkByPath(base: string, parts: readonly string[], create: boolean): Promise<string> {
  let current = base;
  for (const name of parts) {
    current = join(current, name);
    await enterByPath(current, create);
  }
  // A level swapped for a link between the steps shows up here as a different real path.
  const expected = split(join(await realpath(base), ...parts));
  const actual = split(await realpath(current));
  const same =
    samePart(expected.root, actual.root) &&
    expected.parts.length === actual.parts.length &&
    expected.parts.every((part, i) => samePart(part, actual.parts[i] ?? ""));
  if (!same) {
    throw new LinkError("ELOOP", `${current} runs through a link`);
  }
  return current;
}

/**
 * Runs `use` with `folder` (inside `base`) reached without following links, made first when `create`.
 * LinkError when a link is on the way or `folder` is outside `base`; Node's own errors otherwise.
 */
export async function withFolderBelow<T>(
  base: string,
  folder: string,
  create: boolean,
  use: (folder: Folder) => Promise<T>,
): Promise<T> {
  const parts = await partsBelow(base, folder);
  if (PROC_FD) {
    return withDescriptor(base, parts, create, use);
  }
  const path = await walkByPath(base, parts, create);
  return use({ entry: (name) => join(path, name), byDescriptor: false });
}

/** The separator-free last part of a path, as it stands (not normalised). */
export function lastPart(path: string): string {
  return split(path).parts.at(-1) ?? "";
}

/** The path without its last part, as it stands (not normalised), with the native separator. */
export function parentOf(path: string): string {
  const { root, parts } = split(path);
  return root + parts.slice(0, -1).join(sep);
}
