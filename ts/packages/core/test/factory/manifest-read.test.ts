// `loadManifest` reads regular files only (D1 of docs/umbau/review-phase2.md; no Python counterpart): a
// `forge.app.toml` that is a named pipe blocked one of libuv's threads for good. The text is new, in the form of
// the others (docs/umbau/phase2-round1b-api.md).
import { execFileSync } from "node:child_process";
import { closeSync, constants, mkdirSync, mkdtempSync, openSync, rmSync, symlinkSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { loadManifest, MANIFEST } from "../../src/factory/index.js";

const ON_WINDOWS = process.platform === "win32";
const NOT_REGULAR = [{ field: "", message: "cannot read forge.app.toml: Not a regular file", line: null }];

let root = "";
let manifest = "";

beforeEach(() => {
  root = mkdtempSync(join(tmpdir(), "forge-manifest-"));
  manifest = join(root, MANIFEST);
});

afterEach(() => {
  rmSync(root, { recursive: true, force: true });
});

/** Lets a reader go that waits for a writer of the pipe (it reads the end of the file). */
function release(fifo: string): void {
  try {
    closeSync(openSync(fifo, constants.O_WRONLY | constants.O_NONBLOCK));
  } catch {
    // nobody waits
  }
}

describe("loadManifest and what is no regular file", () => {
  it.skipIf(ON_WINDOWS)(
    "names a named pipe a problem at once (skipped on Windows: no named pipes in folders)",
    async () => {
      execFileSync("mkfifo", [manifest]);
      for (const path of [root, manifest]) {
        const load = loadManifest(path);
        const first = await Promise.race([load, sleep(2000, "still waiting")]);
        if (first === "still waiting") {
          release(manifest);
          await load;
        }
        expect(first).toEqual(NOT_REGULAR);
      }
    },
  );

  it.skipIf(ON_WINDOWS)("reads no device behind a link (skipped on Windows: no /dev/null)", async () => {
    symlinkSync("/dev/null", manifest);
    expect(await loadManifest(root)).toEqual(NOT_REGULAR);
  });

  it.skipIf(ON_WINDOWS)("keeps Python's text for a folder (skipped on Windows: another error)", async () => {
    mkdirSync(manifest);
    expect(await loadManifest(root)).toEqual([
      { field: "", message: "cannot read forge.app.toml: Is a directory", line: null },
    ]);
  });
});
