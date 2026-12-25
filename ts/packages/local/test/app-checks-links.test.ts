// The web gate never leaves the product and never follows links (card U40b, review round 1, orchestrator
// decisions 1 and 7). typesMatch refuses an `--output` outside the product (absolute or with `..`) before running
// `npm run api:types`, reads, puts back and removes the types file only through readBelow, writeBelow and
// unlinkBelow (a LinkError counts as "the API types differ from openapi.json"), and puts the file back in a
// `finally`. The lockfiles and web gates read package.json and package-lock.json only through readBelow; a link
// counts as invalid. Python follows links here; these are deliberate corrections. Expected API: test/API-U40b.md.
import {
  existsSync,
  lstatSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  renameSync,
  rmSync,
  symlinkSync,
  unlinkSync,
  writeFileSync,
} from "node:fs";
import { join } from "node:path";
import type { AppCheckReport } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { checkApp } from "../src/index.js";
import { canSymlink } from "./support/links.js";
import { makeRoot, removeRoot } from "./support/processes.js";
import {
  editPackage,
  type FakePostgres,
  fakePostgres,
  gateOf,
  newProduct,
  npmCommands,
  POLICY,
} from "./support/product.js";
import { type Answer, ScriptedExecutor } from "./support/scripted-executor.js";

const LINKS = canSymlink();
const DIFFER = "the API types differ from openapi.json";

let home = "";
let product = "";
let outside = "";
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

/** An answer that runs `act` when `npm run api:types` runs (what a sandboxed generator may do in the project). */
function onTypes(act: () => void): Answer {
  return (cmd) => {
    if (ScriptedExecutor.words(cmd).join(" ") === "npm run api:types") {
      act();
    }
    return undefined;
  };
}

/** Every regular file below `folder` (links are not followed). */
function regularFiles(folder: string): string[] {
  return readdirSync(folder, { recursive: true, withFileTypes: true })
    .filter((entry) => entry.isFile())
    .map((entry) => join(entry.parentPath, entry.name));
}

beforeEach(async () => {
  home = makeRoot("forge-app-links-");
  product = await newProduct(home);
  outside = join(home, "outside");
  mkdirSync(outside);
  pg = fakePostgres(home);
});

afterEach(() => {
  removeRoot(home);
});

describe("an --output outside the product (decision 1)", () => {
  it.each([
    ["an absolute path", () => join(outside, "schema.d.ts")],
    ["a path up out of the client", () => "../x.d.ts"],
    ["a path with .. inside", () => "src/../../x.d.ts"],
  ])("%s fails the web gate without running api:types", async (_label, output) => {
    const target = output();
    editPackage(product, (pkg) => {
      pkg.scripts = {
        ...pkg.scripts,
        "api:types": `openapi-typescript ../server/openapi.json --output ${target}`,
      };
    });
    const { report, executor } = await runCheck();
    expect(gateOf(report, "web (web)")).toMatchObject({
      status: "failed",
      summary: `\`api:types\` writes outside the product (${target})`,
      fix: "point --output of api:types at a file inside web",
      output: "",
    });
    expect(executor.ran("npm", "run", "api:types")).toEqual([]);
    expect(npmCommands(executor)).toEqual(["npm ci --no-audit --no-fund"]);
    expect(readdirSync(outside)).toEqual([]);
  });
});

describe("the types file is put back in a finally (decision 1)", () => {
  it("also when the executor throws during api:types", async () => {
    const types = at("web/src/api/schema.d.ts");
    const shipped = readFileSync(types);
    const executor = new ScriptedExecutor((cmd) => {
      if (ScriptedExecutor.words(cmd).join(" ") === "npm run api:types") {
        writeFileSync(types, "half written\n", "utf8");
        throw new Error("executor broke");
      }
      return undefined;
    });
    await expect(checkApp(product, executor, POLICY, { deps: { postgres: pg.deps } })).rejects.toThrow(
      "executor broke",
    );
    expect(readFileSync(types).equals(shipped)).toBe(true);
  });
});

describe.skipIf(!LINKS)("links (decisions 1 and 7; skipped where links cannot be made)", () => {
  it("never writes through a types file the generator swapped for a link", async () => {
    const types = at("web/src/api/schema.d.ts");
    const victim = join(outside, "victim.txt");
    writeFileSync(victim, "original victim\n", "utf8");
    const { report } = await runCheck(
      onTypes(() => {
        unlinkSync(types);
        symlinkSync(victim, types, "file");
      }),
    );
    expect(readFileSync(victim, "utf8")).toBe("original victim\n");
    expect(gateOf(report, "web (web)")).toMatchObject({ status: "failed", summary: DIFFER });
  });

  it("never removes a file through a folder the generator swapped for a link", async () => {
    const keep = join(outside, "keep.d.ts");
    writeFileSync(keep, "keep me\n", "utf8");
    editPackage(product, (pkg) => {
      pkg.scripts = {
        ...pkg.scripts,
        "api:types": "openapi-typescript ../server/openapi.json --output src/gen/keep.d.ts",
      };
    });
    const { report } = await runCheck(
      onTypes(() => {
        rmSync(at("web/src/gen"), { recursive: true, force: true });
        symlinkSync(outside, at("web/src/gen"), "dir");
      }),
    );
    expect(readFileSync(keep, "utf8")).toBe("keep me\n");
    expect(gateOf(report, "web (web)")).toMatchObject({ status: "failed", summary: DIFFER });
  });

  it("never copies what a checked-in link points at into the product", async () => {
    const secret = join(outside, "id_ed25519");
    writeFileSync(secret, "PRIVATE KEY of the developer\n", "utf8");
    const types = at("web/src/api/schema.d.ts");
    unlinkSync(types);
    symlinkSync(secret, types, "file");
    const { report } = await runCheck(
      onTypes(() => {
        unlinkSync(types);
        writeFileSync(types, "export interface paths {}\n", "utf8");
      }),
    );
    expect(gateOf(report, "web (web)")).toMatchObject({ status: "failed", summary: DIFFER });
    for (const file of regularFiles(product)) {
      expect(readFileSync(file, "utf8"), file).not.toContain("PRIVATE KEY");
    }
    expect(readFileSync(secret, "utf8")).toBe("PRIVATE KEY of the developer\n");
  });

  it("counts a package.json that is a link as invalid in lockfiles and web", async () => {
    const real = join(outside, "package.json");
    renameSync(at("web/package.json"), real);
    symlinkSync(real, at("web/package.json"), "file");
    expect(lstatSync(at("web/package.json")).isSymbolicLink()).toBe(true);
    const { report, executor } = await runCheck();
    expect(gateOf(report, "lockfiles").output).toBe("web/package.json is not valid JSON");
    expect(gateOf(report, "web (web)")).toMatchObject({
      status: "failed",
      summary: "web/package.json is not valid JSON",
      fix: "fix package.json in web",
    });
    expect(executor.ran("npm")).toEqual([]);
  });

  it("counts a package-lock.json that is a link as invalid in lockfiles", async () => {
    const real = join(outside, "package-lock.json");
    renameSync(at("web/package-lock.json"), real);
    symlinkSync(real, at("web/package-lock.json"), "file");
    const { report } = await runCheck();
    expect(gateOf(report, "lockfiles")).toMatchObject({
      status: "failed",
      output: "web/package-lock.json is not valid JSON",
    });
    expect(existsSync(real)).toBe(true);
  });
});
