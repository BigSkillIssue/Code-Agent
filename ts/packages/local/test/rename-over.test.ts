// renameOver (src/runtime/rename-over.ts): a rename over a busy file is tried again for a bounded time
// (API.md, "Review round 2"). Python's os.replace has no counterpart. The rename is injected, so that the
// refusals of Windows can be tested on every OS.
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { rename } from "node:fs/promises";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { LinkError } from "../src/index.js";
import { renameOver } from "../src/runtime/rename-over.js";
import { makeRoot, removeRoot } from "./support/processes.js";

let tmp = "";
let from = "";
let to = "";
/** What happened, in order. */
let calls: string[] = [];

beforeEach(() => {
  tmp = makeRoot("forge-rename-");
  from = join(tmp, "new.tmp");
  to = join(tmp, "x.txt");
  writeFileSync(from, "new");
  writeFileSync(to, "old");
  calls = [];
});

afterEach(() => {
  removeRoot(tmp);
});

/** An error as Node's rename throws it. */
function refusal(code: string): Error {
  return Object.assign(new Error(`${code}: rename`), { code });
}

/** A rename that is refused with `code` the first `times` times, then does its work. */
function refusing(code: string, times = Number.POSITIVE_INFINITY) {
  let left = times;
  return async (source: string, target: string): Promise<void> => {
    calls.push("rename");
    if (left-- > 0) {
      throw refusal(code);
    }
    await rename(source, target);
  };
}

const beforeRetry = async (): Promise<void> => {
  calls.push("beforeRetry");
};

it("renames over a file at once, without beforeRetry", async () => {
  await renameOver(from, to, beforeRetry);
  expect(readFileSync(to, "utf8")).toBe("new");
  expect(existsSync(from)).toBe(false);
  expect(calls).toEqual([]);
});

describe("a busy target", () => {
  it.each(["EPERM", "EACCES", "EBUSY"])("%s three times, then success", async (code) => {
    await renameOver(from, to, beforeRetry, { retryMs: 10_000, rename: refusing(code, 3) });
    expect(calls).toEqual([
      "rename",
      ...["beforeRetry", "rename"],
      ...["beforeRetry", "rename"],
      ...["beforeRetry", "rename"],
    ]);
    expect(readFileSync(to, "utf8")).toBe("new");
    expect(existsSync(from)).toBe(false);
  });

  it("retryMs 0 makes exactly one attempt", async () => {
    const renamed = renameOver(from, to, beforeRetry, { retryMs: 0, rename: refusing("EPERM") });
    await expect(renamed).rejects.toMatchObject({ code: "EPERM" });
    expect(calls).toEqual(["rename"]);
  });

  it.skipIf(process.platform === "win32")(
    "is not tried again by default on POSIX (skipped on Windows: 2 s there)",
    async () => {
      const renamed = renameOver(from, to, beforeRetry, { rename: refusing("EPERM") });
      await expect(renamed).rejects.toMatchObject({ code: "EPERM" });
      expect(calls).toEqual(["rename"]);
    },
  );

  it("that stays busy ends with its error after retryMs", async () => {
    const started = Date.now();
    const renamed = renameOver(from, to, beforeRetry, { retryMs: 300, rename: refusing("EBUSY") });
    await expect(renamed).rejects.toMatchObject({ code: "EBUSY" });
    const ms = Date.now() - started;
    expect(ms).toBeGreaterThanOrEqual(300);
    expect(ms).toBeLessThan(3000);
    expect(calls.length).toBeGreaterThan(3);
    expect(calls.at(-1)).toBe("rename");
    expect(readFileSync(to, "utf8")).toBe("old");
  });

  it("an error from beforeRetry (a planted link) reaches the caller and ends the attempts", async () => {
    const link = new LinkError("ELOOP", "folder is a link");
    const planted = async (): Promise<void> => {
      calls.push("beforeRetry");
      throw link;
    };
    const renamed = renameOver(from, to, planted, { retryMs: 10_000, rename: refusing("EPERM") });
    await expect(renamed).rejects.toBe(link);
    expect(calls).toEqual(["rename", "beforeRetry"]);
    expect(readFileSync(to, "utf8")).toBe("old");
  });
});

describe("errors that waiting does not cure come at once", () => {
  it("a folder in the target's place", async () => {
    const folder = join(tmp, "folder");
    mkdirSync(folder);
    const renamed = renameOver(from, folder, beforeRetry, { retryMs: 10_000, rename: refusing("EPERM") });
    await expect(renamed).rejects.toMatchObject({ code: "EPERM" });
    expect(calls).toEqual(["rename"]);
  });

  it("another error (ENOENT)", async () => {
    const renamed = renameOver(from, to, beforeRetry, { retryMs: 10_000, rename: refusing("ENOENT") });
    await expect(renamed).rejects.toMatchObject({ code: "ENOENT" });
    expect(calls).toEqual(["rename"]);
  });
});
