// The web gate of `forge app check` and what every gate shares (card U40b, Python: src/forge/app_checks.py),
// continuing app-checks-gates.test.ts: install, API types, tests and build; the commands' environment, timeout
// and folder; the commit; the clock; the report file. Deliberate deviations of the orchestrator's decisions
// (docs/umbau/u40b-port-note.md): 10 (only the variables Forge sets), 11 (typesMatch removes a types file that
// was missing before), 2 (checks.json with Python's field order). Expected API: test/API-U40b.md.
import {
  existsSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  symlinkSync,
  unlinkSync,
  writeFileSync,
} from "node:fs";
import { join } from "node:path";
import type { AppCheckReport } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { checkApp, saveReport } from "../src/index.js";
import { canSymlink } from "./support/links.js";
import { makeRoot, removeRoot } from "./support/processes.js";
import {
  answers,
  editPackage,
  type FakePostgres,
  failWhen,
  fakePostgres,
  first,
  gateOf,
  newProduct,
  npmCommands,
  POLICY,
  printWhen,
  statuses,
  withEnv,
} from "./support/product.js";
import { type Answer, ScriptedExecutor } from "./support/scripted-executor.js";

const HASH = "0123456789abcdef0123456789abcdef01234567";
const LINKS = canSymlink();

let home = "";
let product = "";
let pg: FakePostgres;

/** Checks the product with a scripted executor and the fake PostgreSQL. */
async function runCheck(answer?: Answer): Promise<{ report: AppCheckReport; executor: ScriptedExecutor }> {
  const executor = new ScriptedExecutor(answer);
  const report = await checkApp(product, executor, POLICY, { deps: { postgres: pg.deps } });
  return { report, executor };
}

/** A file of the product, by its POSIX path. */
function at(rel: string): string {
  return join(product, ...rel.split("/"));
}

beforeEach(async () => {
  home = makeRoot("forge-app-web-");
  product = await newProduct(home);
  pg = fakePostgres(home);
});

afterEach(() => {
  removeRoot(home);
});

describe("web", () => {
  it("names the failed command and stops there", async () => {
    const { report, executor } = await runCheck(failWhen(["npm", "ci"], "npm ERR! missing lock"));
    expect(gateOf(report, "web (web)")).toMatchObject({
      status: "failed",
      summary: "`npm ci --no-audit --no-fund` failed",
      fix: "run `npm install` in web and commit package-lock.json",
      output: "npm ERR! missing lock",
    });
    expect(npmCommands(executor)).toEqual(["npm ci --no-audit --no-fund"]);
  });

  it("runs install, API types, tests and build in that order, in the client's folder", async () => {
    const { executor } = await runCheck();
    expect(npmCommands(executor)).toEqual([
      "npm ci --no-audit --no-fund",
      "npm run api:types",
      "npm test",
      "npm run build",
    ]);
    const failing = await runCheck(failWhen(["npm", "run", "build"], "error TS2322"));
    expect(gateOf(failing.report, "web (web)")).toMatchObject({
      summary: "`npm run build` failed",
      fix: "fix the build of web (errors below)",
      output: "error TS2322",
    });
  });

  it("only installs a client without test and build scripts", async () => {
    editPackage(product, (pkg) => {
      pkg.scripts = { dev: "vite" };
    });
    const { report, executor } = await runCheck();
    expect(gateOf(report, "web (web)").status).toBe("passed");
    expect(npmCommands(executor)).toEqual(["npm ci --no-audit --no-fund"]);
  });

  it("is no gate for a service without package.json", async () => {
    unlinkSync(at("web/package.json"));
    const { report, executor } = await runCheck();
    expect(Object.keys(statuses(report))).not.toContain("web (web)");
    expect(executor.ran("npm")).toEqual([]);
  });

  it("fails changed API types without output and puts the old bytes back", async () => {
    const types = at("web/src/api/schema.d.ts");
    writeFileSync(types, "export interface paths {}\r\n// shipped\r\n", "utf8");
    const shipped = readFileSync(types);
    const { report } = await runCheck((cmd) => {
      if (ScriptedExecutor.words(cmd).join(" ") === "npm run api:types") {
        writeFileSync(types, "export interface paths { x: 1 }\n", "utf8");
      }
      return undefined;
    });
    expect(gateOf(report, "web (web)")).toMatchObject({
      status: "failed",
      summary: "the API types differ from openapi.json",
      fix: "run `npm run api:types` in web and commit the generated types",
      output: "",
    });
    expect(readFileSync(types).equals(shipped)).toBe(true);
  });

  it("counts a failing type generator as changed types", async () => {
    const { report, executor } = await runCheck(
      failWhen(["npm", "run", "api:types"], "cannot read openapi.json"),
    );
    expect(gateOf(report, "web (web)")).toMatchObject({
      status: "failed",
      summary: "the API types differ from openapi.json",
      output: "",
    });
    expect(executor.ran("npm", "test")).toEqual([]);
  });

  it("removes a types file that was missing before and is made by the generator (decision 11)", async () => {
    const types = at("web/src/api/schema.d.ts");
    unlinkSync(types);
    const { report } = await runCheck((cmd) => {
      if (ScriptedExecutor.words(cmd).join(" ") === "npm run api:types") {
        writeFileSync(types, "export interface paths {}\n", "utf8");
      }
      return undefined;
    });
    expect(gateOf(report, "web (web)").summary).toBe("the API types differ from openapi.json");
    expect(existsSync(types)).toBe(false);
  });

  it("fails when the generator makes no types file, and leaves no empty one behind (decision 11, D10)", async () => {
    const types = at("web/src/api/schema.d.ts");
    unlinkSync(types);
    const { report } = await runCheck();
    // "passed" before D10 of docs/umbau/review-phase2.md: nothing was compared.
    expect(gateOf(report, "web (web)")).toMatchObject({
      status: "failed",
      summary: "`api:types` did not write src/api/schema.d.ts",
    });
    expect(existsSync(types)).toBe(false);
  });

  it("cannot compare types when api:types names no --output, and does not run it", async () => {
    editPackage(product, (pkg) => {
      pkg.scripts = { ...pkg.scripts, "api:types": "openapi-typescript ../server/openapi.json" };
    });
    const { report, executor } = await runCheck();
    expect(gateOf(report, "web (web)").status).toBe("passed");
    expect(executor.ran("npm", "run", "api:types")).toEqual([]);
  });
});

describe("commands", () => {
  it("get only the variables Forge sets, which win over the caller's environment (decision 10)", async () => {
    const caller = {
      DATABASE_URL: "postgresql://caller@elsewhere/db",
      TEST_DATABASE_URL: "postgresql://caller@x/t",
    };
    await withEnv(caller, async () => {
      const url = "postgresql://x@db/test";
      const executor = new ScriptedExecutor();
      await checkApp(product, executor, POLICY, { databaseUrl: url });
      const envs = executor.commands.map((cmd) => [
        ScriptedExecutor.words(cmd).slice(0, 5).join(" "),
        cmd.env,
      ]);
      expect(envs).toEqual([
        ["git rev-parse HEAD", {}], // before and after the gates (D6 of docs/umbau/review-phase2.md)
        ["uv sync --locked", {}],
        ["uv run --locked alembic upgrade", { DATABASE_URL: url }],
        ["uv run --locked alembic check", { DATABASE_URL: url }],
        ["uv run --locked python -c", {}],
        ["uv run --locked pytest -q", { TEST_DATABASE_URL: url }],
        ["npm ci --no-audit --no-fund", {}],
        ["npm run api:types", {}],
        ["npm test", {}],
        ["npm run build", {}],
        ["git rev-parse HEAD", {}],
        ["git status --porcelain", {}],
      ]);
    });
  });

  it("may run 900 seconds each, git 30, in the service's folder or the product", async () => {
    const executor = new ScriptedExecutor();
    await checkApp(product, executor, POLICY, { databaseUrl: "postgresql://x@db/test" });
    for (const cmd of executor.commands) {
      const git = ScriptedExecutor.words(cmd)[0] === "git";
      expect(cmd.timeout_s).toBe(git ? 30 : 900);
      expect(cmd.cwd).toBe(git ? product : at(ScriptedExecutor.words(cmd)[0] === "npm" ? "web" : "server"));
    }
  });

  it("keep the program's name when which finds nothing", async () => {
    const executor = new ScriptedExecutor();
    await checkApp(product, executor, POLICY, { deps: { postgres: pg.deps, which: async () => null } });
    expect(first(executor.ran("npm", "ci")).argv?.[0]).toBe("npm");
    expect(first(executor.ran("uv", "sync")).argv?.[0]).toBe("uv");
  });
});

describe("the commit", () => {
  it("is HEAD, and dirty when git status lists changes", async () => {
    const clean = await runCheck(printWhen(["git", "rev-parse", "HEAD"], `${HASH}\n`));
    expect(clean.report).toMatchObject({ commit: HASH, dirty: false });
    const changed = await runCheck(
      answers(
        printWhen(["git", "rev-parse", "HEAD"], `${HASH}\n`),
        printWhen(["git", "status"], " M web/x.ts\n"),
      ),
    );
    expect(changed.report).toMatchObject({ commit: HASH, dirty: true });
    expect(first(changed.executor.ran("git", "status")).argv?.slice(1)).toEqual(["status", "--porcelain"]);
  });

  it("is empty and dirty outside a repository, without asking git status", async () => {
    const { report, executor } = await runCheck(
      failWhen(["git", "rev-parse"], "fatal: not a git repository"),
    );
    expect(report).toMatchObject({ commit: "", dirty: true, ok: true });
    expect(executor.ran("git", "status")).toEqual([]);
  });

  it("counts the tree as dirty when git status fails (review round 1, decision 6)", async () => {
    const { report } = await runCheck(
      answers(
        printWhen(["git", "rev-parse", "HEAD"], `${HASH}\n`),
        failWhen(["git", "status"], "fatal: index broken"),
      ),
    );
    expect(report).toMatchObject({ commit: HASH, dirty: true });
  });
});

describe("the clock (deps.now, milliseconds since the epoch)", () => {
  it("stamps the report in seconds", async () => {
    const executor = new ScriptedExecutor();
    const report = await checkApp(product, executor, POLICY, {
      deps: { postgres: pg.deps, now: () => 1_700_000_000_250 },
    });
    expect(report.checked_at).toBe(1_700_000_000.25);
    expect(report.gates.every((g) => g.seconds === 0)).toBe(true);
  });

  it("times the gates that run commands, rounded to a tenth of a second", async () => {
    let clock = 1_700_000_000_000;
    const now = (): number => {
      clock += 1234.5678;
      return clock;
    };
    const executor = new ScriptedExecutor();
    const report = await checkApp(product, executor, POLICY, { deps: { postgres: pg.deps, now } });
    for (const gate of report.gates) {
      expect(Math.round(gate.seconds * 10) / 10).toBe(gate.seconds);
      const timed = ["migrations", "openapi", "server-tests", "web"].includes(gate.gate);
      expect(gate.seconds > 0, `${gate.gate}: ${gate.seconds}`).toBe(timed);
    }
  });
});

describe("saveReport", () => {
  it("writes the whole report with Python's field order (decision 2)", async () => {
    const { report } = await runCheck(failWhen(["npm", "test"]));
    const path = await saveReport(product, report);
    const text = readFileSync(path, "utf8");
    expect(text.endsWith("}\n")).toBe(true);
    expect(text.startsWith('{\n  "ok": false,\n  "commit": ')).toBe(true);
    const saved = JSON.parse(text);
    expect(Object.keys(saved)).toEqual(["ok", "commit", "dirty", "checked_at", "gates"]);
    for (const gate of saved.gates) {
      expect(Object.keys(gate)).toEqual(["gate", "service", "status", "summary", "fix", "output", "seconds"]);
    }
    expect(saved).toEqual(JSON.parse(JSON.stringify(report)));
    expect(typeof saved.checked_at).toBe("number");
  });

  it("replaces an older report", async () => {
    const { report } = await runCheck();
    await saveReport(product, { ...report, commit: "old" });
    const path = await saveReport(product, report);
    expect(JSON.parse(readFileSync(path, "utf8")).commit).toBe(report.commit);
  });

  it.skipIf(!LINKS)(
    "never follows a link planted in .forge (skipped where links cannot be made)",
    async () => {
      const outside = join(home, "outside");
      mkdirSync(outside);
      symlinkSync(outside, at(".forge"), "dir");
      const { report } = await runCheck();
      await expect(saveReport(product, report)).rejects.toThrow();
      expect(readdirSync(outside)).toEqual([]);
    },
  );
});
