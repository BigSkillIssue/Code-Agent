// `forge app dev` with a log that comes in several answers or cannot be read, a `show` that throws, and an abort at
// the very end of the start (D3, D9 and D12 of docs/umbau/review-phase2.md). Continues app-dev.test.ts and
// app-dev-abort.test.ts; the rules: docs/umbau/phase2-round1b-api.md.
import { CommandResult } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { type Product, runDev, withRunningProduct } from "../src/index.js";
import { makeRoot, removeRoot } from "./support/processes.js";
import { type FakePostgres, fakePostgres, last, newProduct, POLICY } from "./support/product.js";
import { ScriptedExecutor } from "./support/scripted-executor.js";

let home = "";
let product = "";
let pg: FakePostgres;

beforeEach(async () => {
  home = makeRoot("forge-app-follow-");
  product = await newProduct(home);
  pg = fakePostgres(home);
});

afterEach(() => {
  removeRoot(home);
});

/** An executor that gives at most `most` lines of a job's log at once, as LocalExecutor does from 4 MiB on. */
class InPieces extends ScriptedExecutor {
  constructor(
    jobLines: Record<string, string[]>,
    private readonly most: number,
  ) {
    super(undefined, jobLines);
  }

  override async jobOutput(jobId: string, sinceLine = 0): Promise<CommandResult> {
    const all = await super.jobOutput(jobId, sinceLine);
    const lines = this.jobs.get(jobId)?.slice(sinceLine, sinceLine + this.most) ?? [];
    const next = sinceLine + lines.length;
    const left = (all.total_lines ?? 0) - next;
    const stderr = left > 0 ? `[left out: ${left} line(s), 1 bytes; read on from line ${next}]` : "";
    return { ...all, stdout: lines.join("\n"), stderr };
  }
}

/** An executor whose jobs' logs cannot be read. */
class Unreadable extends ScriptedExecutor {
  asked = 0;

  override async jobOutput(jobId: string, _sinceLine = 0): Promise<CommandResult> {
    this.asked += 1;
    const stderr = `cannot read the job log: ${jobId} is not a regular file`;
    return CommandResult.parse({ exit_code: null, stdout: "", stderr, job_id: jobId });
  }
}

/** Runs `forge app dev` until `enough(shown)`; the exit code and the lines. */
async function dev(
  executor: ScriptedExecutor,
  enough: (shown: string[]) => boolean,
): Promise<{ code: number; shown: string[] }> {
  const shown: string[] = [];
  const stop = new AbortController();
  const show = (line: string): void => {
    shown.push(line);
    if (enough(shown)) {
      stop.abort();
    }
  };
  const poll = setInterval(() => enough(shown) && stop.abort(), 50);
  try {
    const code = await runDev(product, executor, POLICY, show, stop.signal, { deps: { postgres: pg.deps } });
    return { code, shown };
  } finally {
    clearInterval(poll);
  }
}

describe("following a log that comes in several answers (D3)", () => {
  // A blank line in the middle and one alone at the end of an answer count as lines, too.
  const LINES = ["a", "", "b", "c", "d", "", "e", "f"];

  it("shows every line once, in order", { timeout: 10_000 }, async () => {
    const executor = new InPieces({ uv: LINES }, 3);
    const { code, shown } = await dev(executor, (lines) => lines.includes("[api] f"));
    expect(code).toBe(0);
    const api = shown.filter((line) => /^\[api\] [a-z]$/.test(line));
    expect(api).toEqual(["a", "b", "c", "d", "e", "f"].map((line) => `[api] ${line}`));
    expect(shown.filter((line) => line.includes("left out"))).toEqual([]);
  });

  it("shows the rest of the log of a service that has stopped", { timeout: 10_000 }, async () => {
    const executor = new InPieces({ uv: LINES }, 3);
    executor.ended.add("job1");
    const { code, shown } = await dev(executor, () => false);
    expect(code).toBe(1);
    expect(shown.filter((line) => /^\[api\] [a-z]$/.test(line))).toHaveLength(6);
    expect(shown.at(-1)).toBe("[api] stopped (exit 1); stopping everything");
  });
});

it("says once that a log cannot be read, and the product runs on (D3)", { timeout: 10_000 }, async () => {
  const executor = new Unreadable();
  const { code, shown } = await dev(executor, () => executor.asked >= 8);
  expect(code).toBe(0);
  expect(shown.filter((line) => line.includes("cannot read"))).toEqual([
    "[api] cannot read the job log: job1 is not a regular file",
    "[web] cannot read the job log: job2 is not a regular file",
  ]);
  expect(executor.stopped).toEqual(["job1", "job2"]);
});

describe("a show that throws (D9)", () => {
  /** Starts the product with a `show` that throws at the first line that `matches`. */
  async function throwAt(executor: ScriptedExecutor, matches: RegExp): Promise<void> {
    const show = (line: string): void => {
      if (matches.test(line)) {
        throw new Error("EPIPE: the terminal is gone");
      }
    };
    const options = { deps: { postgres: pg.deps } };
    await expect(withRunningProduct(product, executor, POLICY, show, () => "done", options)).rejects.toThrow(
      "EPIPE: the terminal is gone",
    );
    expect(last(executor.ran("pg_ctl")).argv?.at(-1)).toBe("stop");
  }

  it("leaves no service running whose start it was told", async () => {
    const executor = new ScriptedExecutor();
    await throwAt(executor, /^\[api\] .*\(port 8000\)$/);
    expect(executor.stopped).toEqual(["job1"]);
  });

  it("stops every service, also when the last start is the one that throws", async () => {
    const executor = new ScriptedExecutor();
    await throwAt(executor, /^\[web\] .*\(port 8080\)$/);
    expect(executor.stopped).toEqual(["job1", "job2"]);
  });

  it("stops the database whose start it was told", async () => {
    const executor = new ScriptedExecutor();
    await throwAt(executor, /^database: /);
    expect(executor.jobs.size).toBe(0);
  });
});

it("an abort while the last service starts hands over no product and stops them all (D12)", async () => {
  const stop = new AbortController();
  const executor = new ScriptedExecutor();
  const given: (Product | null)[] = [];
  const show = (line: string): void => {
    if (line.startsWith("[web]") && line.endsWith("(port 8080)")) {
      stop.abort();
    }
  };
  await withRunningProduct(product, executor, POLICY, show, (handed) => given.push(handed), {
    deps: { postgres: pg.deps },
    signal: stop.signal,
  });
  expect(given).toEqual([null]);
  expect(executor.jobs.size).toBe(2);
  expect(executor.stopped).toEqual(["job1", "job2"]);
});
