// Named pipes in the place of files Forge reads (D1 of docs/umbau/review-phase2.md). Reading one the plain way
// blocks a libuv thread until somebody writes, so a red test has to let such readers go: `answered` does.
import { execFileSync } from "node:child_process";
import { closeSync, constants, openSync } from "node:fs";
import { setTimeout as sleep } from "node:timers/promises";

/** Makes a named pipe (POSIX). */
export function makeFifo(path: string): void {
  execFileSync("mkfifo", [path]);
}

/** Wakes everyone who waits for a writer of the pipe; they read its end. Synchronous: libuv's threads may all wait. */
function release(fifo: string): void {
  try {
    closeSync(openSync(fifo, constants.O_WRONLY | constants.O_NONBLOCK));
  } catch {
    // ENXIO: nobody waits; ENOENT: the pipe is gone
  }
}

/** What `work` gives or throws; an error when it takes longer than `ms`, after its readers of `fifo` were let go. */
export async function answered<T>(work: Promise<T>, fifo: string, ms = 2000): Promise<T> {
  let settled = false;
  const watched = work.finally(() => {
    settled = true;
  });
  watched.catch(() => undefined);
  const late = Symbol("late");
  const first = await Promise.race([watched, sleep(ms, late)]);
  if (first !== late) {
    return first as T;
  }
  for (let i = 0; i < 300 && !settled; i++) {
    release(fifo); // again and again: a reader may only come once a thread is free
    await sleep(10);
  }
  throw new Error(`still waiting after ${ms} ms: a named pipe blocks a thread`);
}
