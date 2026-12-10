// Whether this machine lets the tests make symbolic links: Windows needs developer mode or admin rights
// (Python's tests skip every link test on win32; these tests run them wherever links can be made).
import { mkdtempSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

/** True when a file link and a folder link can be made here. */
export function canSymlink(): boolean {
  const probe = mkdtempSync(join(tmpdir(), "forge-link-probe-"));
  try {
    writeFileSync(join(probe, "file.txt"), "x");
    symlinkSync(join(probe, "file.txt"), join(probe, "file-link"), "file");
    symlinkSync(probe, join(probe, "dir-link"), "dir");
    return true;
  } catch {
    return false;
  } finally {
    rmSync(probe, { recursive: true, force: true });
  }
}
