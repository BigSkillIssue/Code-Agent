// A job that ends while jobOutput reads its log: the answer must not pair the exit code with the half log
// read before the end, or a caller that polls until exit_code is set loses the last lines (API.md, "Review
// round 2"). Deterministic: readBelow is wrapped, so the job ends exactly between the read and the answer.
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { Command, SandboxPolicy } from "@forge/core";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { LocalExecutor } from "../src/index.js";
import { finishedJob } from "./support/jobs.js";
import { makeRoot, nodeArgv, removeRoot } from "./support/processes.js";

/** Runs once, after the next log was read and before jobOutput gets it. */
const hook = vi.hoisted(() => ({ afterRead: null as (() => Promise<void>) | null }));

vi.mock("../src/runtime/nofollow.js", async (original) => {
  const real = await original<typeof import("../src/runtime/nofollow.js")>();
  return {
    ...real,
    readBelow: async (base: string, path: string): Promise<Buffer> => {
      const data = await real.readBelow(base, path);
      const run = hook.afterRead;
      hook.afterRead = null;
      await run?.();
      return data;
    },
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
  await executor.run(Command.parse({ argv: nodeArgv(code), cwd: root }), POLICY, true);
  await vi.waitFor(async () => expect((await executor.jobOutput("j1")).stdout).toBe("first"), 5000);

  let duringRead: number | null = null;
  hook.afterRead = async () => {
    writeFileSync(join(root, "go"), "");
    duringRead = (await finishedJob(executor, "j1")).exit_code;
  };
  const raced = await executor.jobOutput("j1");
  expect(duringRead).toBe(7); // the job ended, and the executor knew, before the raced answer was made
  expect(raced.stdout).toBe("first");
  expect(raced.exit_code).toBeNull();

  const after = await executor.jobOutput("j1");
  expect(after.exit_code).toBe(7);
  expect(after.stdout).toBe("first\nsecond");
  expect(after.total_lines).toBe(2);
});
