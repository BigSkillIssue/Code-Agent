// Only regular files are read (D1 of docs/umbau/review-phase2.md; no Python counterpart): a named pipe in the place
// of a file blocked one of libuv's four threads for good. Job logs and the files `forge app check` reads. The
// manifest's own part is in core/test/factory/manifest-read.test.ts. Names: docs/umbau/phase2-round1b-api.md.
import { lstatSync, mkdirSync, readFileSync, rmSync, unlinkSync, writeFileSync } from "node:fs";
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import type { AppCheckReport } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { checkApp, readBelow } from "../src/index.js";
import { answered, makeFifo } from "./support/fifo.js";
import { type QuietJob, quietJob } from "./support/job-log.js";
import { makeRoot, removeRoot } from "./support/processes.js";
import { fakePostgres, gateOf, newProduct, POLICY } from "./support/product.js";
import { type Answer, ScriptedExecutor } from "./support/scripted-executor.js";

const WINDOWS = process.platform === "win32";

let root = "";

beforeEach(() => {
  root = makeRoot("forge-regular-");
});

afterEach(() => {
  removeRoot(root);
});

/** The error a promise rejects with (fails the test when it resolves). */
async function failure(promise: Promise<unknown>): Promise<Error> {
  try {
    await promise;
  } catch (error) {
    return error as Error;
  }
  throw new Error("expected the call to fail");
}

describe("readBelow", () => {
  it.skipIf(WINDOWS)(
    "refuses a named pipe at once (skipped on Windows: no named pipes in folders)",
    async () => {
      const pipe = join(root, "pipe");
      makeFifo(pipe);
      const error = await failure(answered(readBelow(root, pipe), pipe));
      expect(error.message).toBe(`${pipe} is not a regular file`);
      expect(error.name).toBe("NotAFileError");
    },
  );

  it.skipIf(WINDOWS)(
    "five named pipes do not stop the reading of other files (skipped on Windows: no named pipes in folders)",
    async () => {
      const pipe = join(root, "pipe");
      const other = join(root, "other.txt");
      makeFifo(pipe);
      writeFileSync(other, "still here\n");
      const reads = Promise.allSettled(Array.from({ length: 5 }, () => readBelow(root, pipe)));
      const both = Promise.all([readFile(other, "utf8"), reads]);
      expect((await answered(both, pipe))[0]).toBe("still here\n");
    },
  );

  it.skipIf(WINDOWS)("refuses a folder the same way (skipped on Windows: opening it fails)", async () => {
    const folder = join(root, "folder");
    mkdirSync(folder);
    const error = await failure(readBelow(root, folder));
    expect(error.message).toBe(`${folder} is not a regular file`);
  });

  it("still reads a regular file, also an empty one", async () => {
    writeFileSync(join(root, "a.txt"), "text\n");
    writeFileSync(join(root, "empty"), "");
    expect((await readBelow(root, join(root, "a.txt"))).toString()).toBe("text\n");
    expect(await readBelow(root, join(root, "empty"))).toHaveLength(0);
  });
});

describe.skipIf(WINDOWS)(
  "a named pipe in a job log's place (skipped on Windows: no named pipes in folders)",
  () => {
    let job: QuietJob;

    beforeEach(async () => {
      job = await quietJob(root);
      unlinkSync(job.log);
      makeFifo(job.log);
    });

    afterEach(async () => {
      await job.executor.close();
    });

    it("jobOutput says so and goes on answering", { timeout: 15_000 }, async () => {
      for (let i = 0; i < 5; i++) {
        const answer = await answered(job.executor.jobOutput(job.id), job.log);
        expect(answer).toMatchObject({
          exit_code: null,
          stdout: "",
          stderr: `cannot read the job log: ${job.log} is not a regular file`,
          total_lines: null,
          job_id: job.id,
        });
      }
    });

    it("jobStop stops the job all the same", { timeout: 15_000 }, async () => {
      const stopped = await answered(job.executor.jobStop(job.id), job.log);
      expect(stopped.exit_code).toBe(-15);
      expect(stopped.stderr).toBe(`SIGTERM\ncannot read the job log: ${job.log} is not a regular file`);
    });
  },
);

describe.skipIf(WINDOWS)("forge app check (skipped on Windows: no named pipes in folders)", () => {
  let product = "";

  beforeEach(async () => {
    product = await newProduct(root);
  });

  /** Checks the product; fails when a pipe at `fifo` holds the check up. */
  async function check(
    fifo: string,
    answer?: Answer,
  ): Promise<{ report: AppCheckReport; executor: ScriptedExecutor }> {
    const executor = new ScriptedExecutor(answer);
    const deps = { postgres: fakePostgres(root).deps };
    return { report: await answered(checkApp(product, executor, POLICY, { deps }), fifo, 5000), executor };
  }

  it("a manifest that is a named pipe fails its gate", { timeout: 15_000 }, async () => {
    const manifest = join(product, "forge.app.toml");
    rmSync(manifest);
    makeFifo(manifest);
    const { report } = await check(manifest);
    expect(report.ok).toBe(false);
    expect(gateOf(report, "manifest")).toMatchObject({
      status: "failed",
      output: "forge.app.toml: cannot read forge.app.toml: Not a regular file",
    });
  });

  it("a package.json swapped for a named pipe while another client installs", {
    timeout: 15_000,
  }, async () => {
    // The clients are looked up once, before the first one's gate: its npm runs before the second is read.
    const service = `\n[[services]]\nname = "admin"\nruntime = "static"\nroot = "admin"\nport = 8090\n`;
    const toml = join(product, "forge.app.toml");
    writeFileSync(toml, `${readFileSync(toml, "utf8")}${service}`);
    mkdirSync(join(product, "admin"));
    const pkg = join(product, "admin", "package.json");
    writeFileSync(pkg, "{}");
    const { report } = await check(pkg, (cmd) => {
      if (ScriptedExecutor.words(cmd).slice(0, 2).join(" ") === "npm ci" && cmd.cwd.endsWith("web")) {
        rmSync(pkg);
        makeFifo(pkg);
      }
      return undefined;
    });
    expect(gateOf(report, "web (admin)")).toMatchObject({
      status: "failed",
      summary: "admin/package.json is not valid JSON",
      fix: "fix package.json in admin",
    });
  });

  it("a types file the generator swaps for a named pipe fails the gate and is put back", {
    timeout: 15_000,
  }, async () => {
    const types = join(product, "web", "src", "api", "schema.d.ts");
    const shipped = readFileSync(types);
    const { report, executor } = await check(types, (cmd) => {
      if (ScriptedExecutor.words(cmd).join(" ") === "npm run api:types") {
        rmSync(types);
        makeFifo(types);
      }
      return undefined;
    });
    expect(gateOf(report, "web (web)")).toMatchObject({
      status: "failed",
      summary: "the API types differ from openapi.json",
    });
    expect(executor.ran("npm", "test")).toEqual([]);
    expect(lstatSync(types).isFile()).toBe(true);
    expect(readFileSync(types).equals(shipped)).toBe(true);
  });
});
