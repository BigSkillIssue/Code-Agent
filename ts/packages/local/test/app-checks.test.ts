// Port of tests/test_app_checks.py (card U40b, Python: src/forge/app_checks.py): the fixed gates over a
// product from the template, run against a ScriptedExecutor; every failed gate names its fix. Python replaces
// find_bin_dir, os.geteuid and shutil.which with monkeypatch; here they are injected (`deps`). Expected API:
// test/API-U40b.md. More cases per gate, and the deliberate deviations, are in app-checks-gates.test.ts.
//
// Ported (same cases, same texts):
// - test_every_gate_passes, test_the_database_is_thrown_away (POSIX only, as in Python),
//   test_each_gate_fails_alone_and_names_its_fix (all 9 cases), test_without_postgres_the_server_gates_are_skipped,
//   test_a_given_database_is_used_as_it_is, test_changed_api_types_fail_and_the_file_is_put_back,
//   test_a_committed_secret_fails, test_missing_lockfiles_fail, test_a_broken_manifest_stops_the_check,
//   test_the_report_is_saved, test_programs_found_with_windows_names_still_count.
// Not ported here, and why:
// - test_secret_patterns, test_example_env_files_are_fine: the secret scan is U40a's (core/test/secrets and
//   local/test/secret-scan.test.ts port them); this card only reports its findings.
// - test_the_tool_is_offered_only_in_products, test_the_tool_reports_and_saves: the `app_check` tool belongs to
//   the Forge Web card (decision 9); this card delivers checkApp, reportText and saveReport, which the tool wraps.
// - test_forge_app_check_prints_and_exits: the `forge app check` command; the TypeScript CLI is not part of U40b.
// - The PostgreSQL tests of tests/test_app_dev.py (start/stop, failures, root, newest version) are U40a's
//   local/test/postgres.test.ts (decision 14).
import { existsSync, readFileSync, unlinkSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { AppCheckReport, reportText } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { checkApp, saveReport } from "../src/index.js";
import { makeRoot, removeRoot } from "./support/processes.js";
import {
  envOf,
  type FakePostgres,
  failWhen,
  fakePostgres,
  first,
  gateOf,
  last,
  newProduct,
  POLICY,
  statuses,
} from "./support/product.js";
import { type Answer, ScriptedExecutor } from "./support/scripted-executor.js";

const WINDOWS = process.platform === "win32";
// The throwaway database: a Unix socket, or localhost on Windows.
const LOCAL = WINDOWS ? "postgresql://forge@127.0.0.1:" : "postgresql://forge@/app?host=";

let home = "";
let product = "";
let pg: FakePostgres;

/** Checks the product with a scripted executor and the fake PostgreSQL (Python: run_check). */
async function runCheck(answer?: Answer): Promise<{ report: AppCheckReport; executor: ScriptedExecutor }> {
  const executor = new ScriptedExecutor(answer);
  const report = await checkApp(product, executor, POLICY, { deps: { postgres: pg.deps } });
  return { report, executor };
}

beforeEach(async () => {
  home = makeRoot("forge-app-check-");
  product = await newProduct(home);
  pg = fakePostgres(home);
});

afterEach(() => {
  removeRoot(home);
});

describe("checkApp", () => {
  it("passes every gate", async () => {
    // Python: test_every_gate_passes.
    const { report, executor } = await runCheck();
    expect(report.ok, reportText(report)).toBe(true);
    expect(statuses(report)).toEqual({
      manifest: "passed",
      secrets: "passed",
      lockfiles: "passed",
      database: "passed",
      "migrations (api)": "passed",
      "openapi (api)": "passed",
      "server-tests (api)": "passed",
      "web (web)": "passed",
    });
    expect(report.gates.map((g) => g.gate)).toEqual([
      "manifest",
      "secrets",
      "lockfiles",
      "database",
      "migrations",
      "openapi",
      "server-tests",
      "web",
    ]);
    const tests = first(executor.ran("uv", "run", "--locked", "pytest"));
    expect(tests.cwd).toBe(join(product, "server"));
    expect(envOf(tests, "TEST_DATABASE_URL")?.startsWith(LOCAL)).toBe(true);
    const upgrade = first(executor.ran("uv", "run", "--locked", "alembic", "upgrade", "head"));
    expect(envOf(upgrade, "DATABASE_URL")).toBe(envOf(tests, "TEST_DATABASE_URL"));
    expect(executor.ran("uv", "run", "--locked", "alembic", "check")).not.toHaveLength(0);
    for (const words of [
      ["npm", "ci"],
      ["npm", "run", "api:types"],
      ["npm", "test"],
      ["npm", "run", "build"],
    ]) {
      expect(first(executor.ran(...words)).cwd).toBe(join(product, "web"));
    }
  });

  it.skipIf(WINDOWS)("throws the database away (skipped on Windows: localhost, not a socket)", async () => {
    // Python: test_the_database_is_thrown_away.
    const { executor } = await runCheck();
    const initdb = first(executor.ran("initdb")).argv ?? [];
    const data = initdb[initdb.indexOf("-D") + 1] ?? "";
    expect(data).not.toBe("");
    expect(initdb).toContain("--auth=trust");
    const start = first(executor.ran("pg_ctl")).argv ?? [];
    expect(start[start.indexOf("-o") + 1]).toContain("listen_addresses=''"); // socket only, no TCP
    expect((last(executor.ran("pg_ctl")).argv ?? []).at(-1)).toBe("stop");
    expect(existsSync(dirname(data))).toBe(false);
  });

  // Python: test_each_gate_fails_alone_and_names_its_fix.
  it.each([
    [["uv", "sync"], "server-tests (api)", "uv lock"],
    [["uv", "run", "--locked", "alembic", "upgrade"], "migrations (api)", "failing migration"],
    [["uv", "run", "--locked", "alembic", "check"], "migrations (api)", "--autogenerate"],
    [["uv", "run", "--locked", "python"], "openapi (api)", "app.openapi_snapshot"],
    [["uv", "run", "--locked", "pytest"], "server-tests (api)", "make the tests"],
    [["npm", "ci"], "web (web)", "npm install"],
    [["npm", "test"], "web (web)", "make the tests"],
    [["npm", "run", "build"], "web (web)", "fix the build"],
    [["initdb"], "database", "throwaway database"],
  ])("fails only the gate of %j and names its fix", async (words, gate, fix) => {
    const { report } = await runCheck(failWhen(words));
    expect(report.ok).toBe(false);
    const failedGates = Object.entries(statuses(report))
      .filter(([, status]) => status === "failed")
      .map(([name]) => name);
    expect(failedGates).toEqual([gate]);
    const result = gateOf(report, gate);
    expect(result.fix).toContain(fix);
    expect(reportText(report)).toContain(`fix: ${result.fix}`);
  });

  it("skips the server gates without PostgreSQL", async () => {
    // Python: test_without_postgres_the_server_gates_are_skipped.
    const executor = new ScriptedExecutor();
    const report = await checkApp(product, executor, POLICY, {
      deps: { postgres: fakePostgres(home, false).deps },
    });
    const status = statuses(report);
    expect(gateOf(report, "database").status).toBe("failed");
    expect(report.gates[3]?.fix).toContain("install PostgreSQL");
    expect(status["server-tests (api)"]).toBe("skipped");
    expect(status["web (web)"]).toBe("passed");
  });

  it("uses a given database as it is", async () => {
    // Python: test_a_given_database_is_used_as_it_is (no fake PostgreSQL: none is started).
    const executor = new ScriptedExecutor();
    const report = await checkApp(product, executor, POLICY, { databaseUrl: "postgresql://x@db/test" });
    expect(report.ok, reportText(report)).toBe(true);
    expect(executor.ran("initdb")).toEqual([]);
    expect(envOf(first(executor.ran("uv", "run", "--locked", "pytest")), "TEST_DATABASE_URL")).toBe(
      "postgresql://x@db/test",
    );
  });

  it("fails changed API types and puts the file back", async () => {
    // Python: test_changed_api_types_fail_and_the_file_is_put_back.
    const types = join(product, "web", "src", "api", "schema.d.ts");
    const shipped = readFileSync(types);
    const regenerate: Answer = (cmd) => {
      if (ScriptedExecutor.words(cmd).slice(0, 3).join(" ") === "npm run api:types") {
        writeFileSync(types, "export interface paths {}\n", "utf8");
      }
      return undefined;
    };
    const { report, executor } = await runCheck(regenerate);
    expect(statuses(report)["web (web)"]).toBe("failed");
    expect(report.gates.at(-1)?.fix).toContain("npm run api:types");
    expect(readFileSync(types).equals(shipped)).toBe(true);
    expect(executor.ran("npm", "test")).toEqual([]);
  });

  it("fails a committed secret and never shows it", async () => {
    // Python: test_a_committed_secret_fails.
    const key = `sk_live_${"4eC39HqLyjWDarjtT1zdp7dc"}`;
    writeFileSync(join(product, "server", "app", "billing.py"), `KEY = "${key}"\n`, "utf8");
    writeFileSync(join(product, ".env"), "SECRET=1\n", "utf8");
    const { report } = await runCheck();
    const gate = gateOf(report, "secrets");
    expect(gate.status).toBe("failed");
    expect(gate.output).toContain("server/app/billing.py:1: a Stripe live key");
    expect(gate.output).toContain(".env: an environment file");
    expect(JSON.stringify(report)).not.toContain(key);
    expect(readFileSync(await saveReport(product, report), "utf8")).not.toContain(key);
  });

  it("fails missing and outdated lockfiles", async () => {
    // Python: test_missing_lockfiles_fail.
    unlinkSync(join(product, "server", "uv.lock"));
    const packagePath = join(product, "web", "package.json");
    const pkg = JSON.parse(readFileSync(packagePath, "utf8"));
    pkg.dependencies["left-pad"] = "1.3.0";
    writeFileSync(packagePath, JSON.stringify(pkg), "utf8");
    const { report } = await runCheck();
    const gate = gateOf(report, "lockfiles");
    expect(gate.status).toBe("failed");
    expect(gate.output).toContain("server/uv.lock is missing");
    expect(gate.output).toContain("web/package-lock.json differs");
  });

  it("stops the check at a broken manifest", async () => {
    // Python: test_a_broken_manifest_stops_the_check.
    writeFileSync(join(product, "forge.app.toml"), 'name = "Bad Name"\n', "utf8");
    const { report, executor } = await runCheck();
    expect(report.gates.map((g) => g.gate)).toEqual(["manifest"]);
    expect(report.gates[0]?.output).toContain("name");
    expect(executor.commands.every((cmd) => ScriptedExecutor.words(cmd)[0] === "git")).toBe(true);
  });

  it("counts programs found with Windows names", async () => {
    // Python: test_programs_found_with_windows_names_still_count. On Windows `which` answers `C:\...\npm.CMD`.
    const which = async (name: string): Promise<string | null> =>
      `C:/Tools/${name}.${name === "npm" ? "CMD" : "EXE"}`;
    const executor = new ScriptedExecutor(failWhen(["npm", "test"]));
    const report = await checkApp(product, executor, POLICY, { deps: { postgres: pg.deps, which } });
    expect(statuses(report)["web (web)"]).toBe("failed");
    expect(first(executor.ran("npm", "ci")).argv?.[0]).toBe("C:/Tools/npm.CMD");
  });
});

describe("saveReport", () => {
  it("saves the report in .forge/out/app/checks.json", async () => {
    // Python: test_the_report_is_saved.
    const report = AppCheckReport.parse({ ok: true, commit: "abc", gates: [] });
    const path = await saveReport(product, report);
    expect(path).toBe(join(product, ".forge", "out", "app", "checks.json"));
    expect(JSON.parse(readFileSync(path, "utf8")).commit).toBe("abc");
  });
});
