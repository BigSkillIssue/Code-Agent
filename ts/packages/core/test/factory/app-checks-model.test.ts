// The pure part of `forge app check` (card U40b, Python: src/forge/app_checks.py): the report models, `tail`,
// `failed`, `report_text`, the JSON of checks.json and the texts and lists the gates are built from. The gates
// themselves run in @forge/local (test/app-checks*.test.ts there). Expected API: ts/packages/local/test/API-U40b.md.
// Python has no unit test of its own for these helpers; the cases follow the code, and the texts are Python's
// character for character. Deliberate deviations (orchestrator decisions in docs/umbau/u40b-port-note.md):
// decision 2 (checks.json is JSON.stringify with Python's field order), decision 4 (a package.json or
// package-lock.json that is no valid JSON, also with a BOM, is reported instead of crashing), decision 13 (cuts
// count code points).
import { describe, expect, it } from "vitest";
import {
  AppCheckReport,
  CommandResult,
  failed,
  formatReportJson,
  GateResult,
  INSTALL_TIMEOUT_S,
  npmLockProblems,
  OUTPUT_TAIL,
  REPORT_PATH,
  RUN_TIMEOUT_S,
  reportText,
  SNAPSHOT_CHECK,
  secretsOutput,
  tail,
  typesTarget,
  webSteps,
} from "../../src/index.js";

/** A finished command's result. */
function result(fields: {
  exit_code?: number | null;
  stdout?: string;
  stderr?: string;
  timed_out?: boolean;
}) {
  return CommandResult.parse({ exit_code: 0, stdout: "", stderr: "", ...fields });
}

/** A gate's result with Python's defaults for the fields not given. */
function gate(fields: Record<string, unknown>): GateResult {
  return GateResult.parse(fields);
}

describe("constants", () => {
  it("are Python's", () => {
    expect(REPORT_PATH).toBe(".forge/out/app/checks.json");
    expect(INSTALL_TIMEOUT_S).toBe(900);
    expect(RUN_TIMEOUT_S).toBe(900);
    expect(OUTPUT_TAIL).toBe(3000);
  });

  it("keeps the API snapshot check byte for byte", () => {
    expect(SNAPSHOT_CHECK).toBe(
      "import sys\nfrom app.openapi_snapshot import SNAPSHOT, current, render\n" +
        "sys.exit(0 if SNAPSHOT.read_text(encoding='utf-8') == render(current()) else 1)",
    );
  });
});

describe("GateResult and AppCheckReport", () => {
  it("fill Python's defaults", () => {
    expect(gate({ gate: "manifest", status: "passed", summary: "forge.app.toml is valid" })).toEqual({
      gate: "manifest",
      service: "",
      status: "passed",
      summary: "forge.app.toml is valid",
      fix: "",
      output: "",
      seconds: 0,
    });
    expect(AppCheckReport.parse({ ok: true })).toEqual({
      ok: true,
      commit: "",
      dirty: false,
      checked_at: 0,
      gates: [],
    });
  });

  it("know only three statuses", () => {
    for (const status of ["passed", "failed", "skipped"]) {
      expect(GateResult.safeParse({ gate: "web", status, summary: "x" }).success).toBe(true);
    }
    expect(GateResult.safeParse({ gate: "web", status: "ok", summary: "x" }).success).toBe(false);
  });
});

describe("failed", () => {
  it("is true unless the command ran to the end and exited 0", () => {
    expect(failed(result({ exit_code: 0 }))).toBe(false);
    expect(failed(result({ exit_code: 1 }))).toBe(true);
    expect(failed(result({ exit_code: -15 }))).toBe(true);
    expect(failed(result({ exit_code: null }))).toBe(true);
    expect(failed(result({ exit_code: 0, timed_out: true }))).toBe(true);
  });
});

describe("tail", () => {
  it("joins stdout and stderr, each without trailing space, and leaves out an empty one", () => {
    expect(tail(result({ stdout: "  out  \n\n", stderr: "err\n" }))).toBe("  out\nerr");
    expect(tail(result({ stdout: "", stderr: "only err\n" }))).toBe("only err");
    expect(tail(result({ stdout: "only out", stderr: " \n\t" }))).toBe("only out");
    expect(tail(result({}))).toBe("");
  });

  it("keeps the last 3000 characters", () => {
    const text = `${"a".repeat(10)}${"b".repeat(3000)}`;
    expect(tail(result({ stdout: text }))).toBe("b".repeat(3000));
    expect(tail(result({ stdout: "x".repeat(1000), stderr: "y".repeat(2500) }))).toBe(
      `${"x".repeat(499)}\n${"y".repeat(2500)}`,
    );
  });

  it("counts code points, so an emoji is never cut in half (decision 13)", () => {
    const cut = tail(result({ stdout: `x${"😀".repeat(3000)}` }));
    expect([...cut]).toHaveLength(3000);
    expect(cut).toBe("😀".repeat(3000));
    expect(cut.isWellFormed()).toBe(true);
  });
});

describe("reportText", () => {
  it("says passed and lists every gate with its status padded to seven", () => {
    const report = AppCheckReport.parse({
      ok: true,
      gates: [
        { gate: "manifest", status: "passed", summary: "forge.app.toml is valid" },
        { gate: "openapi", service: "api", status: "skipped", summary: "no app/openapi_snapshot.py" },
        { gate: "web", service: "web", status: "passed", summary: "installed, tested and built" },
      ],
    });
    expect(reportText(report)).toBe(
      [
        "app check: passed",
        "PASSED  manifest: forge.app.toml is valid",
        "SKIPPED openapi (api): no app/openapi_snapshot.py",
        "PASSED  web (web): installed, tested and built",
      ].join("\n"),
    );
  });

  it("counts the failed gates and shows each fix and the end of its output", () => {
    const report = AppCheckReport.parse({
      ok: false,
      gates: [
        { gate: "manifest", status: "passed", summary: "forge.app.toml is valid" },
        {
          gate: "database",
          status: "failed",
          summary: "PostgreSQL is not installed (no initdb found)",
          fix: "install PostgreSQL 16",
        },
        {
          gate: "web",
          service: "web",
          status: "failed",
          summary: "`npm test` failed",
          fix: "make the tests in web pass (output below)",
          output: "FAIL src/App.test.tsx\r\n  expected 1\rto be 2\n",
        },
      ],
    });
    expect(reportText(report)).toBe(
      [
        "app check: failed (2 gate(s))",
        "PASSED  manifest: forge.app.toml is valid",
        "FAILED  database: PostgreSQL is not installed (no initdb found)",
        "        fix: install PostgreSQL 16",
        "FAILED  web (web): `npm test` failed",
        "        fix: make the tests in web pass (output below)",
        "        | FAIL src/App.test.tsx",
        "        |   expected 1",
        "        | to be 2",
      ].join("\n"),
    );
  });

  it("shows only the last 40 lines of a failed gate's output", () => {
    const output = Array.from({ length: 45 }, (_, i) => `line ${i + 1}`).join("\n");
    const report = AppCheckReport.parse({
      ok: false,
      gates: [
        { gate: "server-tests", service: "api", status: "failed", summary: "1 failed", fix: "f", output },
      ],
    });
    const lines = reportText(report).split("\n");
    expect(lines.slice(0, 3)).toEqual([
      "app check: failed (1 gate(s))",
      "FAILED  server-tests (api): 1 failed",
      "        fix: f",
    ]);
    expect(lines.slice(3)).toEqual(Array.from({ length: 40 }, (_, i) => `        | line ${i + 6}`));
  });

  it("splits the output where Python's splitlines does, also at \\x0b and U+2028 (orchestrator answer 4)", () => {
    const report = AppCheckReport.parse({
      ok: false,
      gates: [
        { gate: "web", service: "web", status: "failed", summary: "s", fix: "f", output: "a\x0bb\u2028c\n" },
      ],
    });
    expect(reportText(report).split("\n").slice(3)).toEqual(["        | a", "        | b", "        | c"]);
  });

  it("shows no output lines for a skipped or passed gate", () => {
    const report = AppCheckReport.parse({
      ok: true,
      gates: [{ gate: "migrations", service: "api", status: "skipped", summary: "s", fix: "f", output: "o" }],
    });
    expect(reportText(report)).toBe("app check: passed\nSKIPPED migrations (api): s");
  });
});

describe("formatReportJson (checks.json, decision 2)", () => {
  it("writes Python's fields in Python's order, indented by two, with a final line end", () => {
    // Keys given in another order: the file still follows the model.
    const report = AppCheckReport.parse({
      gates: [
        {
          seconds: 3.2,
          output: "boom",
          fix: "make the tests in web pass (output below)",
          summary: "`npm test` failed",
          status: "failed",
          service: "web",
          gate: "web",
        },
        { status: "passed", gate: "manifest", summary: "forge.app.toml is valid" },
      ],
      checked_at: 1_700_000_000.5,
      dirty: true,
      commit: "abc",
      ok: false,
    });
    const text = formatReportJson(report);
    expect(text).toBe(
      `${JSON.stringify(
        {
          ok: false,
          commit: "abc",
          dirty: true,
          checked_at: 1_700_000_000.5,
          gates: [
            {
              gate: "web",
              service: "web",
              status: "failed",
              summary: "`npm test` failed",
              fix: "make the tests in web pass (output below)",
              output: "boom",
              seconds: 3.2,
            },
            {
              gate: "manifest",
              service: "",
              status: "passed",
              summary: "forge.app.toml is valid",
              fix: "",
              output: "",
              seconds: 0,
            },
          ],
        },
        null,
        2,
      )}\n`,
    );
    const parsed = JSON.parse(text);
    expect(Object.keys(parsed)).toEqual(["ok", "commit", "dirty", "checked_at", "gates"]);
    expect(Object.keys(parsed.gates[0])).toEqual([
      "gate",
      "service",
      "status",
      "summary",
      "fix",
      "output",
      "seconds",
    ]);
    expect(AppCheckReport.parse(parsed)).toEqual(report);
  });
});

describe("npmLockProblems", () => {
  const lock = (dependencies: object, devDependencies?: object): string =>
    JSON.stringify({
      name: "web",
      lockfileVersion: 3,
      packages: { "": { name: "web", dependencies, ...(devDependencies ? { devDependencies } : {}) } },
    });

  it("names a missing package-lock.json", () => {
    expect(npmLockProblems("web", "{}", null)).toEqual([
      "web/package-lock.json is missing (run `npm install` in web)",
    ]);
  });

  it("finds nothing when the dependencies match, in any key order", () => {
    const pkg = JSON.stringify({ dependencies: { react: "19.3.0", "react-dom": "19.3.0" } });
    expect(npmLockProblems("web", pkg, lock({ "react-dom": "19.3.0", react: "19.3.0" }))).toEqual([]);
  });

  it("treats missing dependency lists and a lock without packages as empty", () => {
    expect(npmLockProblems("web", "{}", JSON.stringify({ lockfileVersion: 3 }))).toEqual([]);
    expect(npmLockProblems("web", JSON.stringify({ name: "web" }), lock({}))).toEqual([]);
  });

  it("names a lock that differs from package.json, once", () => {
    const differs = ["web/package-lock.json differs from package.json (run `npm install`)"];
    const pkg = { dependencies: { react: "19.3.0" }, devDependencies: { vitest: "4.0.0" } };
    expect(
      npmLockProblems("web", JSON.stringify(pkg), lock({ react: "19.2.0" }, { vitest: "4.0.0" })),
    ).toEqual(differs);
    expect(
      npmLockProblems("web", JSON.stringify(pkg), lock({ react: "19.3.0" }, { vitest: "3.0.0" })),
    ).toEqual(differs);
    expect(npmLockProblems("web", JSON.stringify(pkg), lock({ react: "19.0.0" }, {}))).toEqual(differs);
    expect(npmLockProblems("web", JSON.stringify(pkg), lock({ react: "19.3.0" }))).toEqual(differs);
  });

  it("keeps the service root as the manifest gives it", () => {
    expect(npmLockProblems(".", "{}", null)).toEqual([
      "./package-lock.json is missing (run `npm install` in .)",
    ]);
  });

  it("reports a package.json or package-lock.json that is no valid JSON instead of crashing (decision 4)", () => {
    expect(npmLockProblems("web", "{ not json", lock({}))).toEqual(["web/package.json is not valid JSON"]);
    expect(npmLockProblems("web", "{}", "{ not json")).toEqual(["web/package-lock.json is not valid JSON"]);
    expect(npmLockProblems("web", "{ not json", "{ not json")).toEqual([
      "web/package.json is not valid JSON",
    ]);
  });

  it("refuses a byte order mark as Python's json.loads does (decisions 4 and 7)", () => {
    expect(npmLockProblems("web", "\uFEFF{}", lock({}))).toEqual(["web/package.json is not valid JSON"]);
    expect(npmLockProblems("web", "{}", `\uFEFF${lock({})}`)).toEqual([
      "web/package-lock.json is not valid JSON",
    ]);
  });

  it("counts JSON that is no object as invalid JSON (orchestrator answer 3)", () => {
    for (const notObject of ["[]", '"x"', "null", "1"]) {
      expect(npmLockProblems("web", notObject, lock({})), notObject).toEqual([
        "web/package.json is not valid JSON",
      ]);
      expect(npmLockProblems("web", "{}", notObject), notObject).toEqual([
        "web/package-lock.json is not valid JSON",
      ]);
    }
  });
});

describe("typesTarget", () => {
  it("is the word after --output of the api:types script", () => {
    expect(typesTarget("openapi-typescript ../server/openapi.json --output src/api/schema.d.ts")).toBe(
      "src/api/schema.d.ts",
    );
    expect(typesTarget("  gen\t--output\n  out.ts  --output other.ts")).toBe("out.ts");
  });

  it("is null when the script names no output", () => {
    expect(typesTarget("openapi-typescript ../server/openapi.json")).toBeNull();
    expect(typesTarget("openapi-typescript ../server/openapi.json --output")).toBeNull();
    expect(typesTarget("openapi-typescript --output=src/api/schema.d.ts")).toBeNull();
    expect(typesTarget("")).toBeNull();
  });
});

describe("webSteps", () => {
  it("installs, then tests and builds when package.json has those scripts", () => {
    expect(
      webSteps({ dev: "vite", build: "vite build", test: "vitest run", "api:types": "x" }, "web"),
    ).toEqual([
      {
        argv: ["npm", "ci", "--no-audit", "--no-fund"],
        fix: "run `npm install` in web and commit package-lock.json",
      },
      { argv: ["npm", "test"], fix: "make the tests in web pass (output below)" },
      { argv: ["npm", "run", "build"], fix: "fix the build of web (errors below)" },
    ]);
  });

  it("only installs when there is neither a test nor a build script", () => {
    expect(webSteps({}, "client")).toEqual([
      {
        argv: ["npm", "ci", "--no-audit", "--no-fund"],
        fix: "run `npm install` in client and commit package-lock.json",
      },
    ]);
    expect(webSteps({ build: "vite build" }, "client").map((step) => step.argv)).toEqual([
      ["npm", "ci", "--no-audit", "--no-fund"],
      ["npm", "run", "build"],
    ]);
  });
});

describe("secretsOutput", () => {
  it("names each finding's file, its line unless the whole file is meant, and its kind", () => {
    expect(
      secretsOutput([
        { path: ".env", line: 0, kind: "an environment file" },
        { path: "server/app/billing.py", line: 1, kind: "a Stripe live key" },
      ]),
    ).toBe(".env: an environment file\nserver/app/billing.py:1: a Stripe live key");
    expect(secretsOutput([])).toBe("");
  });
});
