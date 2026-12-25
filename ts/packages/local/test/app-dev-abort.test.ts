// Aborting `forge app dev` and cleaning up after failures (card U40b, review round 1, orchestrator decisions 4, 5
// and 8): withRunningProduct and runDev take the signal in their options and check it before every step and every
// service; after an abort no further command runs, what was started is stopped, and runDev returns 0. stopAll
// stops every job and PostgreSQL even when one stop fails, then throws the first error; an error of `fn` wins over
// one of the clean-up. Python has no such tests (asyncio cancels the task instead). Expected API: test/API-U40b.md.
import type { CommandResult } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { type AppDeps, type Product, runDev, withRunningProduct } from "../src/index.js";
import { makeRoot, removeRoot } from "./support/processes.js";
import { type FakePostgres, fakePostgres, last, newProduct, POLICY } from "./support/product.js";
import { type Answer, ScriptedExecutor } from "./support/scripted-executor.js";

let home = "";
let product = "";
let pg: FakePostgres;

beforeEach(async () => {
  home = makeRoot("forge-app-abort-");
  product = await newProduct(home);
  pg = fakePostgres(home);
});

afterEach(() => {
  removeRoot(home);
});

/** An answer that aborts `stop` when a command starting with these words runs (the command itself succeeds). */
function abortOn(stop: AbortController, words: string[]): Answer {
  return (cmd) => {
    if (ScriptedExecutor.words(cmd).slice(0, words.length).join(" ") === words.join(" ")) {
      stop.abort();
    }
    return undefined;
  };
}

/** Each command that ran, as its words joined by spaces, without PostgreSQL's own. */
function ranWords(executor: ScriptedExecutor): string[] {
  const postgres = new Set(["initdb", "pg_ctl", "createdb"]);
  return executor.commands
    .map((cmd) => ScriptedExecutor.words(cmd))
    .filter((words) => !postgres.has(words[0] ?? ""))
    .map((words) => words.slice(0, 4).join(" "));
}

/** Calls withRunningProduct with the fake PostgreSQL; the value of `fn` and what `fn` was given. */
async function running<T>(
  executor: ScriptedExecutor,
  fn: (product: Product | null) => Promise<T> | T,
  options: { signal?: AbortSignal; deps?: AppDeps; show?: (line: string) => void } = {},
): Promise<{ value: T; given: (Product | null)[] }> {
  const given: (Product | null)[] = [];
  const value = await withRunningProduct(
    product,
    executor,
    POLICY,
    options.show ?? (() => {}),
    (handed) => {
      given.push(handed);
      return fn(handed);
    },
    { deps: options.deps ?? { postgres: pg.deps }, ...(options.signal ? { signal: options.signal } : {}) },
  );
  return { value, given };
}

/** A ScriptedExecutor whose jobStop throws `errors[jobId]` for the jobs named there (after recording the try). */
class FailingStops extends ScriptedExecutor {
  readonly tried: string[] = [];

  constructor(private readonly errors: Record<string, Error>) {
    super();
  }

  override async jobStop(jobId: string): Promise<CommandResult> {
    this.tried.push(jobId);
    const error = this.errors[jobId];
    if (error !== undefined) {
      throw error;
    }
    return super.jobStop(jobId);
  }
}

describe("aborting the start (decision 5)", () => {
  it("runDev: an abort during `uv sync` runs nothing after it, cleans up and returns 0", {
    timeout: 10_000,
  }, async () => {
    const stop = new AbortController();
    const executor = new ScriptedExecutor(abortOn(stop, ["uv", "sync"]));
    const code = await runDev(product, executor, POLICY, () => {}, stop.signal, {
      deps: { postgres: pg.deps },
    });
    expect(code).toBe(0);
    expect(ranWords(executor)).toEqual(["uv sync --locked"]);
    expect(executor.ran("uv", "run")).toEqual([]);
    expect(executor.ran("npm")).toEqual([]);
    expect(executor.jobs.size).toBe(0);
    expect(last(executor.ran("pg_ctl")).argv?.at(-1)).toBe("stop");
  });

  it("withRunningProduct: an abort during `uv sync` hands over no product and runs nothing after it", async () => {
    const stop = new AbortController();
    const executor = new ScriptedExecutor(abortOn(stop, ["uv", "sync"]));
    const { given } = await running(executor, (handed) => handed, { signal: stop.signal });
    expect(given).toEqual([null]);
    expect(ranWords(executor)).toEqual(["uv sync --locked"]);
    expect(executor.jobs.size).toBe(0);
    expect(last(executor.ran("pg_ctl")).argv?.at(-1)).toBe("stop");
  });

  it("stops the services already started when the abort comes during a later one", async () => {
    const stop = new AbortController();
    const executor = new ScriptedExecutor(abortOn(stop, ["npm", "ci"]));
    const { given } = await running(executor, (handed) => handed, { signal: stop.signal });
    expect(given).toEqual([null]);
    expect(executor.ran("npm", "run", "dev")).toEqual([]);
    expect(executor.jobs.size).toBe(1);
    expect(executor.stopped).toEqual(["job1"]);
    expect(last(executor.ran("pg_ctl")).argv?.at(-1)).toBe("stop");
  });

  it("runs no step after an abort while the database starts", async () => {
    const stop = new AbortController();
    const show = (line: string): void => {
      if (line.startsWith("database:")) {
        stop.abort();
      }
    };
    const executor = new ScriptedExecutor();
    const { given } = await running(executor, (handed) => handed, { signal: stop.signal, show });
    expect(given).toEqual([null]);
    expect(ranWords(executor)).toEqual([]);
    expect(last(executor.ran("pg_ctl")).argv?.at(-1)).toBe("stop");
  });

  it("withRunningProduct: an already aborted signal runs no command at all", async () => {
    const executor = new ScriptedExecutor();
    const { given } = await running(executor, (handed) => handed, { signal: AbortSignal.abort() });
    expect(given).toEqual([null]);
    expect(executor.commands).toEqual([]);
  });
});

describe("cleaning up after failures (decisions 4 and 8)", () => {
  it("stops every other job and PostgreSQL when one stop fails, then throws that error", async () => {
    const executor = new FailingStops({ job1: new Error("EPERM kill job1") });
    await expect(running(executor, () => "done")).rejects.toThrow("EPERM kill job1");
    expect(executor.tried).toEqual(["job1", "job2"]);
    expect(executor.stopped).toEqual(["job2"]);
    expect(last(executor.ran("pg_ctl")).argv?.at(-1)).toBe("stop");
  });

  it("throws the first of several stop errors", async () => {
    const executor = new FailingStops({ job1: new Error("first"), job2: new Error("second") });
    await expect(running(executor, () => "done")).rejects.toThrow("first");
    expect(executor.tried).toEqual(["job1", "job2"]);
    expect(last(executor.ran("pg_ctl")).argv?.at(-1)).toBe("stop");
  });

  it("lets the error of fn win over an error of the clean-up", async () => {
    const executor = new FailingStops({ job1: new Error("B: stop failed") });
    await expect(
      running(executor, () => {
        throw new Error("A: screenshots failed");
      }),
    ).rejects.toThrow("A: screenshots failed");
    expect(executor.stopped).toEqual(["job2"]);
    expect(last(executor.ran("pg_ctl")).argv?.at(-1)).toBe("stop");
  });
});
