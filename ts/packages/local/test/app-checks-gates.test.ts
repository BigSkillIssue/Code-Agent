// The gates of `forge app check` one by one (card U40b, Python: src/forge/app_checks.py), beyond the ported
// tests in app-checks.test.ts: manifest, secrets, lockfiles, database and the Python service, with every summary
// and fix text and what stops a service's gates, and the deliberate deviation of decisions 4/7 (package.json or
// package-lock.json that is no valid JSON, also with a BOM; docs/umbau/u40b-port-note.md). The web gate, the
// commands' environment, the commit, the clock and the report file are in app-checks-web.test.ts.
// Expected API: test/API-U40b.md.
import { readdirSync, readFileSync, rmSync, unlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import {
  type AppCheckReport,
  CommandResult,
  type GateResult,
  loadManifest,
  reportText,
  SNAPSHOT_CHECK,
} from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { checkApp } from "../src/index.js";
import { makeRoot, removeRoot } from "./support/processes.js";
import {
  editPackage,
  type FakePostgres,
  failWhen,
  fakePostgres,
  first,
  gateOf,
  newProduct,
  POLICY,
  printWhen,
  statuses,
} from "./support/product.js";
import { type Answer, ScriptedExecutor } from "./support/scripted-executor.js";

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
  home = makeRoot("forge-app-gates-");
  product = await newProduct(home);
  pg = fakePostgres(home);
});

afterEach(() => {
  removeRoot(home);
});

describe("the texts of passing gates", () => {
  it("are Python's", async () => {
    const { report } = await runCheck();
    expect(report.gates.map((g) => [g.gate, g.service, g.status, g.summary, g.fix, g.output])).toEqual([
      ["manifest", "", "passed", "forge.app.toml is valid", "", ""],
      ["secrets", "", "passed", "no secrets in the files", "", ""],
      ["lockfiles", "", "passed", "every service is locked", "", ""],
      ["database", "", "passed", "a throwaway PostgreSQL is running", "", ""],
      ["migrations", "api", "passed", "migrations apply and match the models", "", ""],
      ["openapi", "api", "passed", "openapi.json matches the API", "", ""],
      ["server-tests", "api", "passed", "the tests passed", "", ""],
      ["web", "web", "passed", "installed, tested and built", "", ""],
    ]);
  });

  it("report each gate to onGate as it is recorded", async () => {
    const seen: GateResult[] = [];
    const executor = new ScriptedExecutor();
    const report = await checkApp(product, executor, POLICY, {
      onGate: (gate) => seen.push(gate),
      deps: { postgres: pg.deps },
    });
    expect(seen).toEqual(report.gates);
  });
});

describe("manifest", () => {
  it("names every problem and stops before the other gates", async () => {
    writeFileSync(at("forge.app.toml"), 'name = "Bad Name"\n', "utf8");
    const problems = await loadManifest(product);
    if (!Array.isArray(problems)) {
      throw new Error("the manifest should be broken");
    }
    const { report } = await runCheck();
    expect(report.gates).toEqual([
      {
        gate: "manifest",
        service: "",
        status: "failed",
        summary: `forge.app.toml has ${problems.length} problem(s)`,
        fix: "fix forge.app.toml",
        output: problems.map((p) => `${p.field || "forge.app.toml"}: ${p.message}`).join("\n"),
        seconds: 0,
      },
    ]);
    expect(report.ok).toBe(false);
  });

  it("names the file when it cannot be read", async () => {
    unlinkSync(at("forge.app.toml"));
    const { report } = await runCheck();
    expect(report.gates[0]?.output).toBe(
      "forge.app.toml: cannot read forge.app.toml: No such file or directory",
    );
    expect(report.gates[0]?.summary).toBe("forge.app.toml has 1 problem(s)");
  });
});

describe("secrets", () => {
  it("counts the findings and says how to get rid of them", async () => {
    writeFileSync(at(".env"), "SECRET=1\n", "utf8");
    writeFileSync(at("deploy.pem"), "x\n", "utf8");
    const { report } = await runCheck();
    const gate = gateOf(report, "secrets");
    expect(gate.summary).toBe("2 secret(s) in the files");
    expect(gate.fix).toBe(
      "remove them (and from git history if committed), rotate them, list their names under `secrets` in " +
        "forge.app.toml and set the values in Forge Web",
    );
    expect(gate.output).toBe(".env: an environment file\ndeploy.pem: a key or certificate file");
  });
});

describe("lockfiles", () => {
  it("names each missing lockfile with the command that makes it", async () => {
    unlinkSync(at("server/uv.lock"));
    unlinkSync(at("web/package-lock.json"));
    const { report } = await runCheck();
    const gate = gateOf(report, "lockfiles");
    expect(gate).toMatchObject({
      status: "failed",
      summary: "lockfiles are missing or out of date",
      fix: "make and commit the lockfiles named below",
      output: [
        "server/uv.lock is missing (run `uv lock` in server)",
        "web/package-lock.json is missing (run `npm install` in web)",
      ].join("\n"),
    });
  });

  it("names a lock that differs from package.json in its devDependencies", async () => {
    editPackage(product, (pkg) => {
      pkg.devDependencies = { ...pkg.devDependencies, "left-pad": "1.3.0" };
    });
    const { report } = await runCheck();
    expect(gateOf(report, "lockfiles").output).toBe(
      "web/package-lock.json differs from package.json (run `npm install`)",
    );
  });

  it("reports a package.json that is no valid JSON in lockfiles and web instead of crashing (decision 4)", async () => {
    writeFileSync(at("web/package.json"), "{ not json", "utf8");
    const { report, executor } = await runCheck();
    expect(report.ok).toBe(false);
    expect(gateOf(report, "lockfiles").output).toBe("web/package.json is not valid JSON");
    expect(gateOf(report, "web (web)")).toMatchObject({
      status: "failed",
      summary: "web/package.json is not valid JSON",
      fix: "fix package.json in web",
      output: "",
    });
    expect(executor.ran("npm")).toEqual([]);
  });

  it("refuses a package.json with a byte order mark as Python's json.loads does (decisions 4 and 7)", async () => {
    writeFileSync(at("web/package.json"), `\uFEFF${readFileSync(at("web/package.json"), "utf8")}`, "utf8");
    const { report, executor } = await runCheck();
    expect(gateOf(report, "lockfiles").output).toBe("web/package.json is not valid JSON");
    expect(gateOf(report, "web (web)").summary).toBe("web/package.json is not valid JSON");
    expect(executor.ran("npm")).toEqual([]);
  });

  it("counts a package.json that is JSON but no object as invalid (orchestrator answer 3)", async () => {
    for (const notObject of ["[]", '"x"', "null", "1"]) {
      writeFileSync(at("web/package.json"), notObject, "utf8");
      const { report, executor } = await runCheck();
      expect(gateOf(report, "lockfiles").output, notObject).toBe("web/package.json is not valid JSON");
      expect(gateOf(report, "web (web)"), notObject).toMatchObject({
        status: "failed",
        summary: "web/package.json is not valid JSON",
        fix: "fix package.json in web",
        output: "",
      });
      expect(executor.ran("npm"), notObject).toEqual([]);
    }
  });

  it("counts a package-lock.json that is JSON but no object as invalid (orchestrator answer 3)", async () => {
    for (const notObject of ["[]", '"x"', "null", "1"]) {
      writeFileSync(at("web/package-lock.json"), notObject, "utf8");
      const { report } = await runCheck();
      expect(gateOf(report, "lockfiles").output, notObject).toBe("web/package-lock.json is not valid JSON");
    }
  });

  it("reports a package-lock.json that is no valid JSON, also with a BOM (decision 4)", async () => {
    const lock = readFileSync(at("web/package-lock.json"), "utf8");
    for (const broken of ["{ not json", `\uFEFF${lock}`]) {
      writeFileSync(at("web/package-lock.json"), broken, "utf8");
      const { report } = await runCheck();
      expect(gateOf(report, "lockfiles")).toMatchObject({
        status: "failed",
        output: "web/package-lock.json is not valid JSON",
      });
      expect(gateOf(report, "web (web)").status).toBe("passed");
    }
  });
});

describe("database", () => {
  it("fails with PostgreSQL's own error and hint when a step fails", async () => {
    const { report } = await runCheck((cmd) =>
      ScriptedExecutor.words(cmd)[0] === "initdb"
        ? CommandResult.parse({ exit_code: 1, stdout: "", stderr: "could not bind socket\n" })
        : undefined,
    );
    expect(gateOf(report, "database")).toMatchObject({
      status: "failed",
      summary: "initdb failed: could not bind socket",
      fix: "fix what it says, or pass --database-url with a throwaway database",
    });
    for (const gate of ["migrations (api)", "openapi (api)", "server-tests (api)"]) {
      expect(gateOf(report, gate)).toMatchObject({
        status: "skipped",
        summary: "no database (see the database gate)",
      });
    }
  });

  it("is not a gate when the manifest asks for no database; the server gates get no URL", async () => {
    const toml = readFileSync(at("forge.app.toml"), "utf8");
    const without = toml.replace('[database]\nengine = "postgres16"\n', "");
    expect(without).not.toBe(toml);
    writeFileSync(at("forge.app.toml"), without, "utf8");
    const { report, executor } = await runCheck();
    expect(report.ok, reportText(report)).toBe(true);
    expect(Object.keys(statuses(report))).not.toContain("database");
    expect(executor.ran("initdb")).toEqual([]);
    expect(first(executor.ran("uv", "run", "--locked", "alembic", "upgrade")).env).toEqual({});
    expect(first(executor.ran("uv", "run", "--locked", "pytest")).env).toEqual({});
  });

  it("is not a gate without a Python service", async () => {
    writeFileSync(
      at("forge.app.toml"),
      'version = 1\nname = "tally"\n\n[[services]]\nname = "web"\nruntime = "static"\nroot = "web"\n' +
        'port = 8080\nhealth = "/"\nroute = "/"\n\n[database]\nengine = "postgres16"\n',
      "utf8",
    );
    const { report, executor } = await runCheck();
    expect(Object.keys(statuses(report))).toEqual(["manifest", "secrets", "lockfiles", "web (web)"]);
    expect(executor.ran("initdb")).toEqual([]);
    expect(executor.ran("uv")).toEqual([]);
  });

  it("is stopped even when a gate throws", async () => {
    const boom: Answer = (cmd) => {
      if (ScriptedExecutor.words(cmd).slice(0, 4).join(" ") === "uv run --locked pytest") {
        throw new Error("executor broke");
      }
      return undefined;
    };
    const executor = new ScriptedExecutor(boom);
    await expect(checkApp(product, executor, POLICY, { deps: { postgres: pg.deps } })).rejects.toThrow(
      "executor broke",
    );
    expect(executor.ran("pg_ctl").at(-1)?.argv?.at(-1)).toBe("stop");
    expect(readdirSync(pg.scratch).filter((name) => name.startsWith("forge-pg-"))).toEqual([]);
  });
});

describe("Python service", () => {
  it("stops at a failed install, recorded as server-tests, and runs nothing else in it", async () => {
    const { report, executor } = await runCheck((cmd) =>
      ScriptedExecutor.words(cmd).slice(0, 2).join(" ") === "uv sync"
        ? CommandResult.parse({ exit_code: 2, stdout: "Resolved\n", stderr: "lockfile out of date\n" })
        : undefined,
    );
    expect(report.gates.filter((g) => g.service === "api")).toMatchObject([
      {
        gate: "server-tests",
        status: "failed",
        summary: "the packages could not be installed",
        fix: "run `uv lock` in server and commit uv.lock, or fix pyproject.toml",
        output: "Resolved\nlockfile out of date",
      },
    ]);
    expect(executor.ran("uv", "run")).toEqual([]);
    expect(gateOf(report, "web (web)").status).toBe("passed");
  });

  it("skips migrations without alembic.ini and the API check without app/openapi_snapshot.py", async () => {
    unlinkSync(at("server/alembic.ini"));
    unlinkSync(at("server/app/openapi_snapshot.py"));
    const { report, executor } = await runCheck();
    expect(gateOf(report, "migrations (api)")).toMatchObject({
      status: "skipped",
      summary: "no alembic.ini",
    });
    expect(gateOf(report, "openapi (api)")).toMatchObject({
      status: "skipped",
      summary: "no app/openapi_snapshot.py",
    });
    expect(executor.ran("uv", "run", "--locked", "alembic")).toEqual([]);
    expect(executor.ran("uv", "run", "--locked", "python")).toEqual([]);
    expect(report.ok, "skipped gates count as passed").toBe(true);
  });

  it("names a failing migration and does not check the models then", async () => {
    const { report, executor } = await runCheck(
      failWhen(["uv", "run", "--locked", "alembic", "upgrade"], "sqlalchemy.exc.ProgrammingError"),
    );
    expect(gateOf(report, "migrations (api)")).toMatchObject({
      status: "failed",
      summary: "a migration does not apply",
      fix: "fix the failing migration in server/migrations/versions (error below)",
      output: "sqlalchemy.exc.ProgrammingError",
    });
    expect(executor.ran("uv", "run", "--locked", "alembic", "check")).toEqual([]);
    expect(gateOf(report, "openapi (api)").status).toBe("passed");
    expect(gateOf(report, "server-tests (api)").status).toBe("passed");
  });

  it("names models changed without a migration", async () => {
    const { report } = await runCheck(
      failWhen(["uv", "run", "--locked", "alembic", "check"], "New upgrade ops"),
    );
    expect(gateOf(report, "migrations (api)")).toMatchObject({
      status: "failed",
      summary: "the models changed without a migration",
      fix:
        'add a migration: `uv run alembic revision --autogenerate -m "..."` in server, read it, and follow ' +
        "docs/migrations.md",
      output: "New upgrade ops",
    });
  });

  it("checks the API snapshot with Python's one-liner and no environment", async () => {
    const { report, executor } = await runCheck(failWhen(["uv", "run", "--locked", "python"], "differs"));
    const snapshot = first(executor.ran("uv", "run", "--locked", "python"));
    expect(ScriptedExecutor.words(snapshot)).toEqual([
      "uv",
      "run",
      "--locked",
      "python",
      "-c",
      SNAPSHOT_CHECK,
    ]);
    expect(snapshot.env).toEqual({});
    expect(snapshot.cwd).toBe(at("server"));
    expect(gateOf(report, "openapi (api)")).toMatchObject({
      status: "failed",
      summary: "openapi.json differs from the API",
      fix:
        "run `uv run python -m app.openapi_snapshot` in server, then `npm run api:types` in the web client, " +
        "and commit both",
      output: "differs",
    });
  });

  it("fails a service without tests, without running anything for them", async () => {
    rmSync(at("server/tests"), { recursive: true });
    const { report, executor } = await runCheck();
    expect(gateOf(report, "server-tests (api)")).toEqual({
      gate: "server-tests",
      service: "api",
      status: "failed",
      summary: "the service has no tests",
      fix: "add tests in server/tests",
      output: "",
      seconds: 0,
    });
    expect(executor.ran("uv", "run", "--locked", "pytest")).toEqual([]);
  });

  it("sums the tests up with pytest's last line of stdout", async () => {
    const passed = await runCheck(
      printWhen(["uv", "run", "--locked", "pytest"], "....\n\n12 passed in 3.1s\n\n"),
    );
    expect(gateOf(passed.report, "server-tests (api)").summary).toBe("12 passed in 3.1s");
    const failing = await runCheck(
      printWhen(["uv", "run", "--locked", "pytest"], "F...\nFAILED tests/test_x.py\n1 failed, 3 passed\n", 1),
    );
    expect(gateOf(failing.report, "server-tests (api)")).toMatchObject({
      status: "failed",
      summary: "1 failed, 3 passed",
      fix: "make the tests in server/tests pass (output below)",
      output: "F...\nFAILED tests/test_x.py\n1 failed, 3 passed",
    });
    const silent = await runCheck(failWhen(["uv", "run", "--locked", "pytest"], ""));
    expect(gateOf(silent.report, "server-tests (api)").summary).toBe("the tests failed");
  });
});
