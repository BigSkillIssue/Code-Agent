// A job that ends while jobOutput reads its log: the answer must not pair the exit code with the half log
// read before the end, or a caller that polls until exit_code is set loses the last lines (API.md, "Review
// round 2"). Deterministic: the read is wrapped, so the job ends exactly between the read and the answer. Since D3
// of docs/umbau/review-phase2.md logs are read with readFileBelow, before with readBelow: both are wrapped.
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { Command, SandboxPolicy } from "@forge/core";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { LocalExecutor } from "../src/index.js";
import { allGone, makeRoot, nodeArgv, removeRoot } from "./support/processes.js";

/** Runs once, after the next log was read and before jobOutput gets it. */
const hook = vi.hoisted(() => ({ afterRead: null as (() => Promise<void>) | null }));

vi.mock("../src/runtime/nofollow.js", async (original) => {
  type Use<T> = (fd: number, size: number) => Promise<T>;
  type ReadFileBelow = <T>(base: string, path: string, use: Use<T>) => Promise<T>;
  type Nofollow = typeof import("../src/runtime/nofollow.js") & { readFileBelow?: ReadFileBelow };
  const real = await original<Nofollow>();
  /** Runs the hook between what `read` gave and whoever asked for it. */
  const hooked = async <T>(read: Promise<T>): Promise<T> => {
    const data = await read;
    const run = hook.afterRead;
    hook.afterRead = null;
    await run?.();
    return data;
  };
  const readFileBelow: ReadFileBelow = (base, path, use) => {
    if (real.readFileBelow === undefined) {
      throw new Error("not implemented: readFileBelow");
    }
    return hooked(real.readFileBelow(base, path, use));
  };
  return {
    ...real,
    readFileBelow,
    readBelow: (base: string, path: string) => hooked(real.readBelow(base, path)),
  };
});

const POLICY = SandboxPolicy.parse({ mode: "full-access" });

let root = "";
let executor: LocalExecutor;

beforeEach(() => {
  root = makeRoot("forge-race-");
  executor = new LocalExecutor(root);
});

afterEach(async () => {
  hook.afterRead = null;
  await executor.close();
  removeRoot(root);
});

it("jobOutput never shows an exit code with an incomplete log", { timeout: 20_000 }, async () => {
  // Prints "first", and once the file `go` is there "second"; then it ends with 7.
  const code = [
    "const { existsSync } = require('node:fs');",
    "console.log('first');",
    "setInterval(() => {",
    "  if (existsSync('go')) { console.log('second'); process.exit(7); }",
    "}, 10);",
  ].join("\n");
  const { pid } = await executor.run(Command.parse({ argv: nodeArgv(code), cwd: root }), POLICY, true);
  await vi.waitFor(async () => expect((await executor.jobOutput("j1")).stdout).toBe("first"), 5000);

  // Watched from outside: asking the executor here would forbid it to answer one question about a log at a time.
  let ended = false;
  hook.afterRead = async () => {
    writeFileSync(join(root, "go"), "");
    ended = await allGone([pid ?? 0]);
    await sleep(200); // Node reaped it, so its exit event is under way
  };
  const raced = await executor.jobOutput("j1");
  expect(ended).toBe(true); // before the raced answer was made
  expect(raced.stdout).toBe("first");
  expect(raced.exit_code).toBeNull();

  const after = await executor.jobOutput("j1");
  expect(after.exit_code).toBe(7);
  expect(after.stdout).toBe("first\nsecond");
  expect(after.total_lines).toBe(2);
});
