// Stopping a process together with its children (Python: local/local_executor.py::stop_tree and
// runtime/shell.py::new_process_group). POSIX: the process leads its own group (spawned `detached`, which
// calls setsid), and the whole group gets SIGTERM, then SIGKILL. Windows has no such groups in Node, so
// `taskkill /T` walks the tree, then `/T /F` forces it; `taskkill` without /F only asks politely.
import { type ChildProcess, execFile } from "node:child_process";
import { join } from "node:path";
import { ProcessGroup, type SignalGroup } from "./process-group.js";
import { envValue } from "./which.js";

/** How long a tree gets to end after the polite stop, before the forced one (and after it). */
export const STOP_GRACE_MS = 5000;

/** spawn options that start a process in its own group, so it can be stopped as a tree. */
export function processGroupOptions(): { detached: boolean; windowsHide: true } {
  // On Windows `detached` would mean a new console, not a process group: taskkill /T finds the tree anyway.
  return { detached: process.platform !== "win32", windowsHide: true };
}

/** True once the process has ended (or never started). */
export function hasEnded(child: ChildProcess): boolean {
  return child.pid === undefined || child.exitCode !== null || child.signalCode !== null;
}

/** Waits up to `ms` for the process to end; true when it did. */
export function exitedWithin(child: ChildProcess, ms: number): Promise<boolean> {
  if (hasEnded(child)) {
    return Promise.resolve(true);
  }
  return new Promise((resolve) => {
    const onExit = (): void => {
      clearTimeout(timer);
      resolve(true);
    };
    const timer = setTimeout(() => {
      child.off("exit", onExit);
      resolve(false);
    }, ms);
    child.once("exit", onExit);
  });
}

/** Runs taskkill for the tree of `pid`; its own failure (the tree is gone already) does not matter. */
function taskkill(pid: number, force: boolean): Promise<void> {
  const exe = join(envValue(process.env, "SystemRoot") ?? "C:\\Windows", "System32", "taskkill.exe");
  const args = ["/PID", String(pid), "/T", ...(force ? ["/F"] : [])];
  return new Promise((resolve) => {
    execFile(exe, args, { windowsHide: true, timeout: 60_000 }, () => resolve());
  });
}

/** Stops what is left of a group whose leader has ended: SIGTERM, and SIGKILL after `graceMs`. */
async function stopRemains(group: ProcessGroup, graceMs: number): Promise<void> {
  if (!(await group.alive())) {
    return;
  }
  group.send("SIGTERM");
  if (!(await group.goneWithin(graceMs))) {
    group.send("SIGKILL");
    await group.goneWithin(graceMs);
  }
}

/** POSIX: SIGTERM to the group; SIGKILL when the leader or any other member is still there after `graceMs`. */
async function stopGroup(child: ChildProcess, group: ProcessGroup, graceMs: number): Promise<string> {
  const deadline = Date.now() + graceMs;
  group.send("SIGTERM");
  // The leader may die first while a child ignores SIGTERM: the whole group has to be gone.
  if ((await exitedWithin(child, graceMs)) && (await group.goneWithin(deadline - Date.now()))) {
    return "SIGTERM";
  }
  group.send("SIGKILL");
  await exitedWithin(child, graceMs);
  await group.goneWithin(graceMs);
  return "SIGKILL";
}

/** Windows: taskkill /T, then /T /F after `graceMs`. */
async function stopWindowsTree(child: ChildProcess, pid: number, graceMs: number): Promise<string> {
  await taskkill(pid, false);
  if (await exitedWithin(child, graceMs)) {
    return "taskkill";
  }
  await taskkill(pid, true);
  await exitedWithin(child, graceMs);
  return "taskkill /F";
}

/** How a tree is stopped: the grace time and, on POSIX, how the group is signalled. */
export interface StopOptions {
  graceMs?: number;
  signalGroup?: SignalGroup;
}

/**
 * Stops a process and its children, politely first and forcefully after `graceMs`. `child` was spawned with
 * `processGroupOptions()`. Resolves to how: "SIGTERM", "SIGKILL", "taskkill", "taskkill /F" or
 * "already exited" (on POSIX what is left of its group is stopped then, too).
 */
export async function stopTree(child: ChildProcess, options: StopOptions = {}): Promise<string> {
  const { graceMs = STOP_GRACE_MS, signalGroup } = options;
  return child.pid === undefined
    ? "already exited"
    : stopTreeOf(child, new ProcessGroup(child.pid, signalGroup), graceMs);
}

/** stopTree for a process whose group is watched since its start: an empty one is not signalled again. */
export async function stopTreeOf(child: ChildProcess, group: ProcessGroup, graceMs: number): Promise<string> {
  const windows = process.platform === "win32";
  if (child.pid === undefined || hasEnded(child)) {
    if (!windows) {
      await stopRemains(group, graceMs);
    }
    return "already exited";
  }
  return windows ? stopWindowsTree(child, child.pid, graceMs) : stopGroup(child, group, graceMs);
}
