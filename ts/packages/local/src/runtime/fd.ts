// Raw file descriptors as promises: nofollow hands them out (job logs become a child's stdout), and a
// FileHandle would close its descriptor when it is garbage-collected.
import { close, fchmod, fstat, open, read, readFile, type Stats, write } from "node:fs";
import { promisify } from "node:util";

const openAsync = promisify(open);
const closeAsync = promisify(close);
const writeAsync = promisify(write);
const fstatAsync = promisify(fstat);
const fchmodAsync = promisify(fchmod);
const readFileAsync = promisify(readFile);
const readAsync = promisify(read);

/** Opens `path` with numeric flags; the descriptor is the caller's to close. */
export function openFd(path: string, flags: number, mode = 0o666): Promise<number> {
  return openAsync(path, flags, mode);
}

/** Closes a descriptor. */
export function closeFd(fd: number): Promise<void> {
  return closeAsync(fd);
}

/** Writes all of `data` to a descriptor. */
export async function writeAllFd(fd: number, data: Uint8Array): Promise<void> {
  let done = 0;
  while (done < data.length) {
    const { bytesWritten } = await writeAsync(fd, data, done, data.length - done);
    done += bytesWritten;
  }
}

/** The status of an open descriptor. */
export function statFd(fd: number): Promise<Stats> {
  return fstatAsync(fd);
}

/** Sets the permission bits of an open descriptor (POSIX). */
export function chmodFd(fd: number, mode: number): Promise<void> {
  return fchmodAsync(fd, mode);
}

/** Everything left to read from a descriptor. */
export function readAllFd(fd: number): Promise<Buffer> {
  return readFileAsync(fd);
}

/** The `length` bytes from `position` on, fewer when the file ends before. */
export async function readFd(fd: number, position: number, length: number): Promise<Buffer> {
  const bytes = Buffer.alloc(Math.max(0, length));
  let done = 0;
  while (done < bytes.length) {
    const { bytesRead } = await readAsync(fd, bytes, done, bytes.length - done, position + done);
    if (bytesRead === 0) {
      break;
    }
    done += bytesRead;
  }
  return bytes.subarray(0, done);
}
