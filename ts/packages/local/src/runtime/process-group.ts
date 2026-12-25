// Signals to a POSIX process group and whether anything of it still lives. A group outlives its leader when
// a child ignores SIGTERM or runs on in the background, so stopping a tree checks the group, not only the
// leader. Orphans are reparented to PID 1, which in some containers never reaps them: zombies do not count.
import { existsSync } from "node:fs";
import { readdir, readFile } from "node:fs/promises";

/** Sends a signal to the process group `pid` leads (POSIX); tests inject their own. */
export type SignalGroup = (pid: number, signal: NodeJS.Signals) => void;

/** The real thing: `process.kill(-pid, signal)`. */
export const killProcessGroup: SignalGroup = (pid, signal) => {
  process.kill(-pid, signal);
};

/** Sends `signal` through `signalGroup`; a group that is gone (ESRCH) or not ours to signal (EPERM) is fine. */
function sendToGroup(signalGroup: SignalGroup, pid: number, signal: NodeJS.Signals): void {
  try {
    signalGroup(pid, signal);
  } catch (error) {
    const code = (error as NodeJS.ErrnoException | null)?.code;
    if (code !== "ESRCH" && code !== "EPERM") {
      throw error;
    }
  }
}

// Linux lists every process with its group and state under /proc (absent on macOS, where launchd reaps).
const PROC = process.platform === "linux" && existsSync("/proc/self/stat");

/** True when a process in /proc is in group `pgid` and is no zombie. */
async function liveMemberInProc(pgid: number): Promise<boolean> {
  const names = await readdir("/proc").catch((): string[] => []);
  for (const name of names.filter((entry) => /^[0-9]+$/.test(entry))) {
    const stat = await readFile(`/proc/${name}/stat`, "utf8").catch(() => "");
    // "pid (comm) state ppid pgrp ...": comm may hold spaces and parentheses, so split after the last ")".
    const fields = stat.slice(stat.lastIndexOf(")") + 2).split(" ");
    if (Number(fields[2]) === pgid && fields[0] !== "Z" && fields[0] !== "X") {
      return true;
    }
  }
  return false;
}

/** True while a live (not zombie) process is in the group `pgid`. */
async function groupAlive(pgid: number): Promise<boolean> {
  try {
    process.kill(-pgid, 0);
  } catch {
    return false; // ESRCH: gone; EPERM: not ours, so not ours to stop either
  }
  return PROC ? liveMemberInProc(pgid) : true;
}

/**
 * The group of one started process. Once it was seen empty it is never asked about or signalled again: the
 * system may have given its number to somebody else's processes.
 */
export class ProcessGroup {
  private gone = false;

  /** The group `pid` leads, signalled through `signalGroup`. */
  constructor(
    private readonly pid: number,
    private readonly signalGroup: SignalGroup = killProcessGroup,
  ) {}

  /** Looks whether anything of the group still lives; false for good once it does not. */
  async alive(): Promise<boolean> {
    if (!this.gone && !(await groupAlive(this.pid))) {
      this.gone = true;
    }
    return !this.gone; // also when another look, begun later, saw it empty meanwhile
  }

  /** Sends `signal` to the group unless it is gone. */
  send(signal: NodeJS.Signals): void {
    if (!this.gone) {
      sendToGroup(this.signalGroup, this.pid, signal);
    }
  }

  /** Waits up to `ms` until nothing of the group lives; true when it is gone. */
  async goneWithin(ms: number): Promise<boolean> {
    const deadline = Date.now() + ms;
    while (await this.alive()) {
      if (Date.now() >= deadline) {
        return false;
      }
      await new Promise((resolve) => setTimeout(resolve, Math.min(50, Math.max(1, deadline - Date.now()))));
    }
    return true;
  }
}
