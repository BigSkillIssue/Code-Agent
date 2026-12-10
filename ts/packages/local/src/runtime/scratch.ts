// A private temp folder for Forge's own files (Python: runtime/sandbox.py::scratch_dir), such as scripts too
// long for a command line. Each owner (an executor) has its own, made on first use with mkdtemp's mode 0700
// and removed by its owner; no state lives in the module.
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

/** One scratch folder below `root`, made on demand and removed by `remove()`. */
export class Scratch {
  private made: Promise<string> | null = null;

  /** A scratch folder that will live below `root` (default: the OS temp folder). */
  constructor(private readonly root: string = tmpdir()) {}

  /** The folder, made on first use. */
  folder(): Promise<string> {
    this.made ??= mkdtemp(join(this.root, "forge-scratch-"));
    return this.made;
  }

  /** Removes the folder if it was made; the next `folder()` makes a new one. */
  async remove(): Promise<void> {
    const made = this.made;
    this.made = null;
    const folder = made === null ? null : await made.catch(() => null);
    if (folder !== null) {
      await rm(folder, { recursive: true, force: true, maxRetries: 3 }).catch(() => undefined);
    }
  }
}
