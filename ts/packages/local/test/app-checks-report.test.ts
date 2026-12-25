// What the report of `forge app check` may claim (D6, D10, D11 and D12 of docs/umbau/review-phase2.md): the commit
// it was made on, types that were really generated, and a failed gate instead of an exception. Continues
// app-checks-web.test.ts and app-checks-gates.test.ts. New texts: docs/umbau/phase2-round1b-api.md.
import { existsSync, lstatSync, mkdirSync, readFileSync, rmSync, unlinkSync, writeFileSync } from "node:fs";
import { isAbsolute, join, relative } from "node:path";
import { type AppCheckReport, type Command, CommandResult } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { checkApp } from "../src/index.js";
import { makeRoot, removeRoot } from "./support/processes.js";
import {
  answers,
  editPackage,
  type FakePostgres,
  fakePostgres,
  gateOf,
  newProduct,
  npmCommands,
  POLICY,
  printWhen,
  statuses,
} from "./support/product.js";
import { type Answer, ScriptedExecutor } from "./support/scripted-executor.js";

const FIRST = "0123456789abcdef0123456789abcdef01234567";
const SECOND = "89abcdef0123456789abcdef0123456789abcdef";
const DIFFER = "the API types differ from openapi.json";

let home = "";
let product = "";
let pg: FakePostgres;

beforeEach(async () => {
  home = makeRoot("forge-app-report-");
  product = await newProduct(home);
  pg = fakePostgres(home);
});

afterEach(() => {
  removeRoot(home);
});

/** Checks the product (at `root`) with a scripted executor and the fake PostgreSQL. */
async function runCheck(
  answer?: Answer,
  root = product,
): Promise<{ report: AppCheckReport; executor: ScriptedExecutor }> {
  const executor = new ScriptedExecutor(answer);
  const report = await checkApp(root, executor, POLICY, { deps: { postgres: pg.deps } });
  return { report, executor };
}

/** A file of the product, by its POSIX path. */
function at(rel: string): string {
  return join(product, ...rel.split("/"));
}

/** An answer that runs `act` when the command starts with these words; the command succeeds. */
function on(words: string, act: () => void): Answer {
  return (cmd: Command) => {
    if (ScriptedExecutor.words(cmd).join(" ").startsWith(words)) {
      act();
    }
    return undefined;
  };
}

/** Adds a second web client, `admin`, whose gate comes after the first one's. */
function addAdmin(): string {
  const toml = at("forge.app.toml");
  const service = `\n[[services]]\nname = "admin"\nruntime = "static"\nroot = "admin"\nport = 8090\n`;
  writeFileSync(toml, `${readFileSync(toml, "utf8")}${service}`);
  mkdirSync(at("admin"));
  writeFileSync(at("admin/package.json"), "{}");
  return at("admin/package.json");
}

describe("the commit (D6)", () => {
  /** A repository whose HEAD moves when a command with these words runs. */
  function moving(words: string): Answer {
    let head = FIRST;
    return answers(
      on(words, () => {
        head = SECOND;
      }),
      (cmd) => printWhen(["git", "rev-parse", "HEAD"], `${head}\n`)(cmd),
    );
  }

  it.each(["uv sync", "npm test", "npm run build"])(
    "is the one the check began on when another came during `%s`",
    async (words) => {
      const { report } = await runCheck(moving(words));
      expect(report).toMatchObject({ ok: true, commit: FIRST, dirty: true });
    },
  );

  it("is asked before anything else, and again after the gates", async () => {
    const { report, executor } = await runCheck(printWhen(["git", "rev-parse", "HEAD"], `${FIRST}\n`));
    expect(report).toMatchObject({ commit: FIRST, dirty: false });
    const words = executor.commands.map((cmd) => ScriptedExecutor.words(cmd).join(" "));
    expect(words[0]).toBe("git rev-parse HEAD");
    expect(words.slice(-2)).toEqual(["git rev-parse HEAD", "git status --porcelain"]);
    expect(words.filter((line) => line.startsWith("git "))).toHaveLength(3);
  });

  it("does not claim a clean tree when HEAD has no answer after the gates", async () => {
    let gone = false;
    const { report } = await runCheck(
      answers(
        on("npm run build", () => {
          gone = true;
        }),
        (cmd) =>
          ScriptedExecutor.words(cmd)[1] === "rev-parse"
            ? CommandResult.parse({ exit_code: gone ? 128 : 0, stdout: gone ? "" : `${FIRST}\n`, stderr: "" })
            : undefined,
      ),
    );
    expect(report).toMatchObject({ commit: FIRST, dirty: true });
  });

  it("is also in the report of a broken manifest", async () => {
    writeFileSync(at("forge.app.toml"), "name = 1\n");
    const { report } = await runCheck(printWhen(["git", "rev-parse", "HEAD"], `${FIRST}\n`));
    expect(report).toMatchObject({ ok: false, commit: FIRST, dirty: false });
  });

  it.each([
    ["fails without a word", { exit_code: 128, stdout: "", stderr: "" }],
    ["fails on stderr only", { exit_code: 128, stdout: "", stderr: "fatal: index broken" }],
    ["runs out of time", { exit_code: null, stdout: "", stderr: "", timed_out: true }],
  ])("the tree counts as dirty when git status %s (D12)", async (_label, result) => {
    const { report } = await runCheck(
      answers(printWhen(["git", "rev-parse", "HEAD"], `${FIRST}\n`), (cmd) =>
        ScriptedExecutor.words(cmd)[1] === "status" ? CommandResult.parse(result) : undefined,
      ),
    );
    expect(report).toMatchObject({ commit: FIRST, dirty: true });
  });
});

describe("api:types whose file is not there afterwards (D10)", () => {
  /** Lets the api:types script write to `output`, as it stands in package.json. */
  function typesTo(output: string): void {
    editPackage(product, (pkg) => {
      const script = `openapi-typescript ../server/openapi.json --output ${output}`;
      pkg.scripts = { ...pkg.scripts, "api:types": script };
    });
  }

  it.each(['"src/t.ts"', "'src/t.ts'"])("%s in quotes does not go round the gate", async (output) => {
    typesTo(output);
    writeFileSync(at("web/src/t.ts"), "old types\n");
    // The shell npm runs takes the quotes away, so the real file changes and nobody looks.
    const { report, executor } = await runCheck(
      on("npm run api:types", () => writeFileSync(at("web/src/t.ts"), "new types\n")),
    );
    expect(report.ok).toBe(false);
    expect(gateOf(report, "web (web)")).toMatchObject({
      status: "failed",
      summary: `\`api:types\` did not write ${output}`,
      fix: "name the file after --output of api:types in web without quotes, and commit it",
      output: "",
    });
    expect(npmCommands(executor)).toEqual(["npm ci --no-audit --no-fund", "npm run api:types"]);
  });

  it("a generator that removes the file fails the gate, and the file is put back", async () => {
    const types = at("web/src/api/schema.d.ts");
    const shipped = readFileSync(types);
    const { report } = await runCheck(on("npm run api:types", () => unlinkSync(types)));
    expect(gateOf(report, "web (web)")).toMatchObject({
      status: "failed",
      summary: "`api:types` did not write src/api/schema.d.ts",
    });
    expect(readFileSync(types).equals(shipped)).toBe(true);
  });

  it.each(["with", "without"])(
    "a folder in its place fails the gate (D12), %s a file before",
    async (had) => {
      const types = at("web/src/api/schema.d.ts");
      if (had === "without") {
        unlinkSync(types);
      }
      const { report } = await runCheck(
        on("npm run api:types", () => {
          rmSync(types, { force: true });
          mkdirSync(types);
          writeFileSync(join(types, "index.ts"), "x\n");
        }),
      );
      expect(gateOf(report, "web (web)")).toMatchObject({ status: "failed", summary: DIFFER });
      expect(lstatSync(types).isDirectory()).toBe(true);
      expect(existsSync(join(types, "index.ts"))).toBe(true);
    },
  );
});

describe("a failed gate instead of an exception (D11)", () => {
  it("for a package.json nested 100 000 levels deep", async () => {
    const deep = `${"[".repeat(100_000)}1${"]".repeat(100_000)}`;
    writeFileSync(at("web/package.json"), `{"dependencies":{"react":${deep}}}`);
    writeFileSync(at("web/package-lock.json"), `{"packages":{"":{"dependencies":{"react":${deep}}}}}`);
    const { report } = await runCheck();
    expect(gateOf(report, "lockfiles")).toMatchObject({
      status: "failed",
      output: "web/package-lock.json differs from package.json (run `npm install`)",
    });
    expect(gateOf(report, "web (web)").status).toBe("passed");
  });

  it("for a package.json that is gone when its gate comes", async () => {
    const pkg = addAdmin();
    const { report, executor } = await runCheck(on("npm run build", () => rmSync(pkg, { force: true })));
    expect(statuses(report)["web (web)"]).toBe("passed");
    expect(gateOf(report, "web (admin)")).toMatchObject({
      status: "failed",
      summary: "admin/package.json is not valid JSON",
      fix: "fix package.json in admin",
      output: "",
    });
    expect(executor.ran("npm").filter((cmd) => cmd.cwd === at("admin"))).toEqual([]);
  });
});

describe("the checker (D12)", () => {
  it("stops a command that an executor kept as a job after its time ran out", async () => {
    const kept = CommandResult.parse({
      exit_code: null,
      stdout: "...",
      stderr: "",
      timed_out: true,
      job_id: "job7",
    });
    const { report, executor } = await runCheck((cmd) =>
      ScriptedExecutor.words(cmd).join(" ") === "npm test" ? kept : undefined,
    );
    expect(gateOf(report, "web (web)").summary).toBe("`npm test` failed");
    expect(executor.stopped).toEqual(["job7"]);
  });

  it.each([
    ["relative to the current folder", () => relative(process.cwd(), product)],
    ["with .. in it", () => `${home}/other/../tally`],
  ])("takes a product's path %s", async (_label, path) => {
    mkdirSync(join(home, "other"));
    const { report, executor } = await runCheck(undefined, path());
    expect(statuses(report)).toMatchObject({ lockfiles: "passed", "web (web)": "passed" });
    expect(report.ok).toBe(true);
    for (const cmd of executor.commands.filter((one) => !one.cwd.startsWith(pg.scratch))) {
      expect(isAbsolute(cmd.cwd), cmd.cwd).toBe(true);
      expect([product, at("server"), at("web")]).toContain(cmd.cwd);
    }
  });
});
