// Port of tests/test_app_dev.py (card U40b, Python: src/forge/app_dev.py): the product runs as hosting would
// run it, every service's output in one stream, and everything stops together. A ScriptedExecutor runs
// nothing; PostgreSQL is "installed" through `deps.postgres` (Python's fake_postgres fixture). Python's
// asyncio.Event is an AbortSignal here (decision 12). Expected API: test/API-U40b.md.
//
// Ported (same cases, same texts): test_the_product_runs_on_a_throwaway_database,
// test_a_service_that_stops_stops_everything, test_a_failed_install_starts_nothing,
// test_a_broken_manifest_starts_nothing. The four PostgreSQL tests of the file are U40a's
// (local/test/postgres.test.ts, decision 14).
// Added: withRunningProduct (decision 5: it cleans up also when `fn` throws), the shown lines and the
// environment of each service (decision 10), a service that cannot start, a job already gone, followed output
// shown once, and the code point cut of a failed step (decision 13). waitHealthy is in app-dev-health.test.ts,
// aborting and cleaning up after failures in app-dev-abort.test.ts.
import { mkdirSync, readdirSync, unlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import {
  type Command,
  CommandResult,
  JobNotFoundError,
  POSTGRES_INSTALL_HINT,
  type SandboxPolicy,
} from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { type AppDeps, type Product, runDev, withRunningProduct } from "../src/index.js";
import { makeRoot, removeRoot } from "./support/processes.js";
import {
  envOf,
  type FakePostgres,
  fakePostgres,
  first,
  last,
  newProduct,
  POLICY,
  withEnv,
} from "./support/product.js";
import { type Answer, ScriptedExecutor } from "./support/scripted-executor.js";

const WINDOWS = process.platform === "win32";
const LOCAL = WINDOWS ? "postgresql://forge@127.0.0.1:" : "postgresql://forge@/";
// The template's command as it runs in development: on this machine only (D5 of docs/umbau/review-phase2.md).
const UVICORN =
  "uvicorn app.main:create_app --factory --host 127.0.0.1 --port 8000 --proxy-headers " +
  "--forwarded-allow-ips 127.0.0.1";

let home = "";
let product = "";
let pg: FakePostgres;

/**
 * Runs `forge app dev` until a line containing `until` is shown (Python: dev_until); the exit code and the
 * lines. Vitest's test timeout plays Python's wait_for(…, 10).
 */
async function devUntil(
  executor: ScriptedExecutor,
  until: string,
  options: { databaseUrl?: string; deps?: AppDeps } = {},
): Promise<{ code: number; shown: string[] }> {
  const shown: string[] = [];
  const stop = new AbortController();
  const show = (line: string): void => {
    shown.push(line);
    if (line.includes(until)) {
      stop.abort();
    }
  };
  const code = await runDev(product, executor, POLICY, show, stop.signal, {
    deps: { postgres: pg.deps },
    ...options,
  });
  return { code, shown };
}

/** The commands started in the background (Python: cwd set and a timeout over an hour). */
function background(executor: ScriptedExecutor): Command[] {
  return executor.commands.filter((cmd) => cmd.cwd && cmd.timeout_s > 3600);
}

beforeEach(async () => {
  home = makeRoot("forge-app-dev-");
  product = await newProduct(home);
  pg = fakePostgres(home);
});

afterEach(() => {
  removeRoot(home);
});

describe("runDev", () => {
  it("runs the product on a throwaway database", { timeout: 10_000 }, async () => {
    // Python: test_the_product_runs_on_a_throwaway_database.
    const lines = { uv: ["INFO:     Uvicorn running on http://0.0.0.0:8000"], npm: ["VITE ready"] };
    const executor = new ScriptedExecutor(undefined, lines);
    const { code, shown } = await devUntil(executor, "VITE ready");
    expect(code).toBe(0);
    const migrate = first(executor.ran("uv", "run", "--locked", "alembic", "upgrade", "head"));
    expect(envOf(migrate, "DATABASE_URL")?.startsWith(LOCAL)).toBe(true);
    const [api, web, ...more] = background(executor);
    expect(more).toEqual([]);
    expect(api?.argv?.slice(1, 5)).toEqual(["run", "--locked", "uvicorn", "app.main:create_app"]);
    expect(envOf(api, "PORT")).toBe("8000");
    expect(envOf(api, "APP_URL")).toBe("http://localhost:8080");
    expect(envOf(api, "DATABASE_URL")).toBe(envOf(migrate, "DATABASE_URL"));
    expect(web?.argv?.slice(1)).toEqual(["run", "dev", "--", "--port", "8080", "--strictPort"]);
    expect(envOf(web, "API_URL")).toBe("http://localhost:8000");
    expect(shown).toContain("[api] INFO:     Uvicorn running on http://0.0.0.0:8000");
    expect(shown).toContain("[web] VITE ready");
    expect(executor.stopped).toEqual(["job1", "job2"]);
    expect(last(executor.ran("pg_ctl")).argv?.at(-1)).toBe("stop");
  });

  it("stops everything when a service stops", { timeout: 10_000 }, async () => {
    // Python: test_a_service_that_stops_stops_everything.
    const executor = new ScriptedExecutor(undefined, { uv: ["Traceback: boom"] });
    executor.ended.add("job1");
    const { code, shown } = await devUntil(executor, "never");
    expect(code).toBe(1);
    expect(shown).toContain("[api] Traceback: boom");
    expect(shown.some((line) => line.includes("[api] stopped (exit 1)"))).toBe(true);
    expect(shown).toContain("[api] stopped (exit 1); stopping everything");
    expect(executor.stopped).toEqual(["job1", "job2"]);
  });

  it("starts nothing after a failed install", { timeout: 10_000 }, async () => {
    // Python: test_a_failed_install_starts_nothing.
    const answer: Answer = (cmd) =>
      ScriptedExecutor.words(cmd).slice(0, 2).join(" ") === "uv sync"
        ? CommandResult.parse({ exit_code: 2, stdout: "", stderr: "lockfile out of date" })
        : undefined;
    const executor = new ScriptedExecutor(answer);
    const { code, shown } = await devUntil(executor, "never");
    expect(code).toBe(1);
    expect(shown.some((line) => line.includes("lockfile out of date"))).toBe(true);
    expect(shown).toContain("[api] failed:\nlockfile out of date");
    expect(executor.jobs.size).toBe(0);
    expect(last(executor.ran("pg_ctl")).argv?.at(-1)).toBe("stop");
  });

  it("starts nothing with a broken manifest", { timeout: 10_000 }, async () => {
    // Python: test_a_broken_manifest_starts_nothing.
    writeFileSync(join(product, "forge.app.toml"), "name = 1\n", "utf8");
    const executor = new ScriptedExecutor();
    const { code, shown } = await devUntil(executor, "never");
    expect(code).toBe(1);
    expect(executor.commands).toEqual([]);
    expect(shown.some((line) => line.startsWith("forge.app.toml: name"))).toBe(true);
  });

  it("says where to open the product and shows each line of output once", { timeout: 10_000 }, async () => {
    const executor = new ScriptedExecutor(undefined, { uv: ["INFO: started"], npm: ["VITE ready"] });
    const stop = new AbortController();
    const shown: string[] = [];
    const run = runDev(product, executor, POLICY, (line) => shown.push(line), stop.signal, {
      deps: { postgres: pg.deps },
    });
    await sleep(500);
    executor.jobs.get("job1")?.push("INFO: GET /api/healthz 200");
    await sleep(1000); // at least three polls of 300 ms
    stop.abort();
    expect(await run).toBe(0);
    expect(shown).toContain("open http://localhost:8080 (ctrl+c stops everything)");
    expect(shown.filter((line) => line === "[api] INFO: started")).toHaveLength(1);
    expect(shown.filter((line) => line === "[web] VITE ready")).toHaveLength(1);
    expect(shown.filter((line) => line === "[api] INFO: GET /api/healthz 200")).toHaveLength(1);
    expect(executor.stopped).toEqual(["job1", "job2"]);
  });

  it("starts nothing when the signal is already aborted (orchestrator decision 5, review round 1)", {
    timeout: 10_000,
  }, async () => {
    const executor = new ScriptedExecutor(undefined, { uv: ["INFO: started"] });
    const code = await runDev(product, executor, POLICY, () => {}, AbortSignal.abort(), {
      deps: { postgres: pg.deps },
    });
    expect(code).toBe(0);
    expect(executor.commands).toEqual([]);
    expect(executor.jobs.size).toBe(0);
    expect(executor.stopped).toEqual([]);
  });
});

describe("withRunningProduct", () => {
  /** Runs the product, calls `fn` with it and returns the shown lines and fn's value. */
  async function running<T>(
    executor: ScriptedExecutor,
    fn: (product: Product | null) => Promise<T> | T,
    options: { databaseUrl?: string; deps?: AppDeps } = {},
  ): Promise<{ value: T; shown: string[] }> {
    const shown: string[] = [];
    const value = await withRunningProduct(product, executor, POLICY, (line) => shown.push(line), fn, {
      deps: { postgres: pg.deps },
      ...options,
    });
    return { value, shown };
  }

  it("hands over the running services in manifest order and stops them afterwards", async () => {
    const executor = new ScriptedExecutor();
    const { value, shown } = await running(executor, (running) => {
      expect(executor.stopped).toEqual([]);
      return running;
    });
    expect(value?.manifest.name).toBe("tally");
    expect(value?.services).toEqual([
      { name: "api", jobId: "job1", line: 0 },
      { name: "web", jobId: "job2", line: 0 },
    ]);
    expect(shown[0]?.startsWith(`database: a throwaway PostgreSQL (${LOCAL}`)).toBe(true);
    expect(shown[0]?.endsWith(")")).toBe(true);
    expect(executor.stopped).toEqual(["job1", "job2"]);
    expect(last(executor.ran("pg_ctl")).argv?.at(-1)).toBe("stop");
    expect(readdirSync(pg.scratch).filter((name) => name.startsWith("forge-pg-"))).toEqual([]);
  });

  it("cleans up when fn throws (decision 5)", async () => {
    const executor = new ScriptedExecutor();
    await expect(
      running(executor, () => {
        throw new Error("screenshots failed");
      }),
    ).rejects.toThrow("screenshots failed");
    expect(executor.stopped).toEqual(["job1", "job2"]);
    expect(last(executor.ran("pg_ctl")).argv?.at(-1)).toBe("stop");
  });

  it("shows each step and start, with the bare program names", async () => {
    const executor = new ScriptedExecutor();
    const { shown } = await running(executor, () => undefined, { databaseUrl: "postgresql://x@db/test" });
    expect(shown).toEqual([
      "[api] uv sync --locked",
      "[api] uv run --locked alembic upgrade head",
      `[api] uv run --locked ${UVICORN} (port 8000)`,
      "[web] npm ci --no-audit",
      "[web] npm run dev -- --port 8080 --strictPort (port 8080)",
    ]);
    expect(executor.ran("initdb")).toEqual([]);
  });

  it("gives each service only the variables Forge sets (decision 10)", async () => {
    await withEnv({ DATABASE_URL: "postgresql://caller@elsewhere/db" }, async () => {
      const url = "postgresql://x@db/test";
      const executor = new ScriptedExecutor();
      await running(executor, () => undefined, { databaseUrl: url });
      const api = { PORT: "8000", APP_URL: "http://localhost:8080" };
      const apiEnv = {
        ...api,
        STORAGE_DIR: join(product, ".forge", "dev", "storage", "api"),
        DATABASE_URL: url,
      };
      const webEnv = { PORT: "8080", APP_URL: "http://localhost:8080", API_URL: "http://localhost:8000" };
      expect(
        executor.commands.map((cmd) => [ScriptedExecutor.words(cmd).slice(0, 3).join(" "), cmd.env]),
      ).toEqual([
        ["uv sync --locked", apiEnv],
        ["uv run --locked", apiEnv],
        ["uv run --locked", apiEnv],
        ["npm ci --no-audit", webEnv],
        ["npm run dev", webEnv],
      ]);
      expect(executor.commands.map((cmd) => [cmd.cwd, cmd.timeout_s])).toEqual([
        [join(product, "server"), 900],
        [join(product, "server"), 900],
        [join(product, "server"), 24 * 3600],
        [join(product, "web"), 900],
        [join(product, "web"), 24 * 3600],
      ]);
    });
  });

  it("does not migrate without alembic.ini and does not install with node_modules", async () => {
    unlinkSync(join(product, "server", "alembic.ini"));
    mkdirSync(join(product, "web", "node_modules"));
    const executor = new ScriptedExecutor();
    await running(executor, () => undefined);
    expect(executor.ran("uv", "run", "--locked", "alembic")).toEqual([]);
    expect(executor.ran("npm", "ci")).toEqual([]);
    expect(background(executor)).toHaveLength(2);
  });

  it("starts the programs which finds, as Windows names them", async () => {
    const which = async (name: string): Promise<string | null> =>
      `C:/Tools/${name}.${name === "npm" ? "CMD" : "EXE"}`;
    const executor = new ScriptedExecutor();
    const { shown } = await running(executor, () => undefined, { deps: { postgres: pg.deps, which } });
    expect(first(executor.ran("uv", "sync")).argv?.[0]).toBe("C:/Tools/uv.EXE");
    expect(first(executor.ran("npm", "ci")).argv?.[0]).toBe("C:/Tools/npm.CMD");
    expect(first(executor.ran("npm", "run", "dev")).argv?.[0]).toBe("C:/Tools/npm.CMD");
    expect(shown).toContain("[web] npm ci --no-audit");
  });

  it("names a service that could not start and stops the ones that did", async () => {
    class NoNpmJobs extends ScriptedExecutor {
      override async run(cmd: Command, policy: SandboxPolicy, isBackground = false): Promise<CommandResult> {
        if (isBackground && ScriptedExecutor.words(cmd)[0] === "npm") {
          this.commands.push(cmd);
          return CommandResult.parse({ exit_code: 127, stdout: "", stderr: "cannot start npm: ENOENT\n" });
        }
        return super.run(cmd, policy, isBackground);
      }
    }
    const executor = new NoNpmJobs();
    const { value, shown } = await running(executor, (running) => running);
    expect(value).toBeNull();
    expect(shown).toContain("[web] could not start: cannot start npm: ENOENT");
    expect(executor.stopped).toEqual(["job1"]);
    expect(last(executor.ran("pg_ctl")).argv?.at(-1)).toBe("stop");
  });

  it("ignores a job that is already gone when it stops everything", async () => {
    class Forgetful extends ScriptedExecutor {
      override async jobStop(jobId: string): Promise<CommandResult> {
        if (jobId === "job1") {
          throw new JobNotFoundError(jobId, ["job2"]);
        }
        return super.jobStop(jobId);
      }
    }
    const executor = new Forgetful();
    const { value } = await running(executor, () => "done");
    expect(value).toBe("done");
    expect(executor.stopped).toEqual(["job2"]);
    expect(last(executor.ran("pg_ctl")).argv?.at(-1)).toBe("stop");
  });

  it("says what to do when PostgreSQL is missing, and starts nothing", async () => {
    const executor = new ScriptedExecutor();
    const { value, shown } = await running(executor, (running) => running, {
      deps: { postgres: fakePostgres(home, false).deps },
    });
    expect(value).toBeNull();
    expect(shown).toEqual([
      `error: PostgreSQL is not installed (no initdb found)\nhint: ${POSTGRES_INSTALL_HINT}`,
    ]);
    expect(executor.commands).toEqual([]);
  });

  it("names the manifest's problems, `file` for the file itself", async () => {
    unlinkSync(join(product, "forge.app.toml"));
    const executor = new ScriptedExecutor();
    const { value, shown } = await running(executor, (running) => running);
    expect(value).toBeNull();
    expect(shown).toEqual(["forge.app.toml: file: cannot read forge.app.toml: No such file or directory"]);
  });

  it("shows the last 3000 characters of a failed step, counted in code points (decision 13)", async () => {
    const answer: Answer = (cmd) =>
      ScriptedExecutor.words(cmd).slice(0, 2).join(" ") === "uv sync"
        ? CommandResult.parse({ exit_code: 1, stdout: `  x${"😀".repeat(3000)}  `, stderr: "" })
        : undefined;
    const executor = new ScriptedExecutor(answer);
    const { value, shown } = await running(executor, (running) => running, {
      databaseUrl: "postgresql://x@db/t",
    });
    expect(value).toBeNull();
    expect(shown.at(-1)).toBe(`[api] failed:\n${"😀".repeat(3000)}`);
  });
});
