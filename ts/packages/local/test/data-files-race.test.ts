// A build's scripts can put a file at a name in the data folder just before Forge opens it (decision A7 of
// docs/umbau/review-phase2.md): the files Forge makes there are opened with O_EXCL, so Forge never writes into, or
// reads from, one that somebody else holds open. The moment in between is made here with a replaced `openBelow`.
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { openAnew, withLog } from "../src/apple/data-files.js";
import { makeRoot, removeRoot } from "./support/processes.js";

const planted: string[] = [];

vi.mock("../src/runtime/nofollow.js", async (importOriginal) => {
  const real = await importOriginal<typeof import("../src/runtime/nofollow.js")>();
  const openBelow: typeof real.openBelow = async (base, path, flags, mode) => {
    mkdirSync(dirname(path), { recursive: true });
    writeFileSync(path, "planted");
    planted.push(path);
    return real.openBelow(base, path, flags, mode);
  };
  return { ...real, openBelow };
});

describe("a file planted at the last moment", () => {
  let data = "";

  beforeEach(() => {
    data = makeRoot("forge-data-race-");
    planted.length = 0;
  });

  afterEach(() => {
    removeRoot(data);
  });

  it("is not taken for the Mac app's log", async () => {
    const log = join(data, "shots", "macos.log");
    await expect(openAnew(data, log)).rejects.toMatchObject({ code: "EEXIST" });
    expect(planted).toEqual([log]);
    expect(readFileSync(log, "utf8")).toBe("planted");
  });

  it("is not taken for a program's log", async () => {
    let ran = false;
    const step = withLog(data, async () => {
      ran = true;
    });
    await expect(step).rejects.toMatchObject({ code: "EEXIST" });
    expect(ran).toBe(false);
    expect(planted.map(dirname)).toEqual([join(data, "logs")]);
  });
});
