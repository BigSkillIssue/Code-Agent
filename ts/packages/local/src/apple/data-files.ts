// The files the Xcode builder writes into its data folder: a private log for each program, the Mac app's log and
// the pictures. The builds that run there are somebody else's code with the same user's rights, so nothing here
// follows a link they may have planted (runtime/nofollow.ts), and every file is made anew.
import { constants as bufferConstants } from "node:buffer";
import { randomBytes } from "node:crypto";
import { constants, read } from "node:fs";
import { mkdir, readdir, rm } from "node:fs/promises";
import { dirname, join } from "node:path";
import { promisify } from "node:util";
import { AppleBuildError } from "@forge/core";
import { closeFd, readAllFd, statFd } from "../runtime/fd.js";
import { codeOf, lastPart, withFolderBelow } from "../runtime/folder-below.js";
import { openBelow, unlinkBelow } from "../runtime/nofollow.js";

const readAt = promisify(read);
// Read as well as written: the log is read through the descriptor it was made with, never by its name again.
const NEW_FILE = constants.O_RDWR | constants.O_CREAT | constants.O_EXCL;
const PRIVATE = 0o600;
// Without it, opening a named pipe planted at a picture's place would wait for ever (absent on Windows).
const NONBLOCK: number = constants.O_NONBLOCK ?? 0;
const PICTURE_LIMIT = 50 * 1024 * 1024; // bytes

/** Runs `use` with the descriptor of a new, private log in `<data>/logs/`, which is gone afterwards. */
export async function withLog<T>(data: string, use: (fd: number) => Promise<T>): Promise<T> {
  await mkdir(data, { recursive: true });
  const path = join(data, "logs", `${randomBytes(16).toString("hex")}.log`);
  const fd = await openBelow(data, path, NEW_FILE, PRIVATE);
  try {
    return await use(fd);
  } finally {
    await closeFd(fd);
    // Its failure must not hide how the program ended (the reason of an abort, for example).
    await unlinkBelow(data, path).catch(() => undefined);
  }
}

/**
 * The whole text of a log, broken UTF-8 replaced. An AppleBuildError when it is longer than a string can be;
 * `program` is the one that wrote it.
 */
export async function readLog(fd: number, program: string): Promise<string> {
  const { size } = await statFd(fd);
  if (size > bufferConstants.MAX_STRING_LENGTH) {
    throw new AppleBuildError(`${program} printed more than Forge can read`);
  }
  const bytes = Buffer.alloc(size);
  let done = 0;
  while (done < size) {
    // By position: the program shares the descriptor's own offset, which is at the log's end now.
    const { bytesRead } = await readAt(fd, bytes, done, size - done, done);
    if (bytesRead === 0) {
      break; // cut shorter meanwhile by something the program left behind
    }
    done += bytesRead;
  }
  return bytes.toString("utf8", 0, done);
}

/** Removes whatever is at `path` below `data`, a link itself and never its target; makes the folder for it. */
export async function clearPlace(data: string, path: string): Promise<void> {
  await mkdir(data, { recursive: true });
  await withFolderBelow(data, dirname(path), true, (folder) =>
    rm(folder.entry(lastPart(path)), { recursive: true, force: true }),
  );
}

/** Removes every app in `folder` below `data`, a link itself and never its target; a missing folder has none. */
export async function clearApps(data: string, folder: string): Promise<void> {
  try {
    await withFolderBelow(data, folder, false, async (products) => {
      const names = await readdir(products.entry("."));
      for (const name of names.filter((entry) => entry.endsWith(".app"))) {
        await rm(products.entry(name), { recursive: true, force: true });
      }
    });
  } catch (error) {
    if (codeOf(error) !== "ENOENT") {
      throw error;
    }
  }
}

/** Opens a new, private file at `path` below `data`, in place of whatever was there; the caller closes it. */
export async function openAnew(data: string, path: string): Promise<number> {
  await clearPlace(data, path);
  return openBelow(data, path, NEW_FILE, PRIVATE);
}

/** The bytes of a picture a tool wrote to `path` below `data`; an AppleBuildError for none or a huge one. */
export async function readPicture(data: string, path: string): Promise<Buffer> {
  const missing = new AppleBuildError("the screenshot was not written");
  const fd = await openBelow(data, path, constants.O_RDONLY | NONBLOCK).catch((error: unknown) => {
    throw codeOf(error) === "ENOENT" ? missing : error;
  });
  try {
    const info = await statFd(fd);
    if (!info.isFile()) {
      throw missing;
    }
    if (info.size > PICTURE_LIMIT) {
      throw new AppleBuildError("the screenshot is larger than 50 MB");
    }
    return await readAllFd(fd);
  } finally {
    await closeFd(fd);
  }
}
