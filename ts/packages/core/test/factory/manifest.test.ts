// The app manifest (card U39): `forge.app.toml` describes a product for hosting; every problem in it is reported
// as a value, and secrets are named, never given. Ports all 11 tests of tests/test_app_manifest.py and compares
// the zod schemas with contracts/schemas/app/*.json (as test/models/contracts.test.ts does for the U10 models).
// Texts Forge words itself are checked word for word; of zod's schema errors only the dotted field is checked,
// as Python checks it (decisions 2 and 3 of docs/umbau/u39-port-note.md). Expected API: test/factory/API.md.
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import { z } from "zod";
import * as factory from "../../src/factory/index.js";
import { loadManifest, MANIFEST, type ManifestProblem, parseManifest } from "../../src/factory/index.js";
import { CONTRACTS_DIR, type Json, readJson } from "../models/json-shape.js";
import { normalizeSchema, topLevelDefaults } from "../models/schema-normalize.js";
import { factorySchema } from "./schema-shape.js";

const FULL = `version = 1
name = "tally"
resource_class = "medium"
clients = ["web", "apple"]
secrets = ["SMTP_RELAY_TOKEN"]

[env]
LOG_LEVEL = "info"

[[services]]
name = "api"
runtime = "python3.12"
root = "server"
command = ["uvicorn", "app.main:app", "--host", "0.0.0.0", "--port", "8000"]
port = 8000
health = "/healthz"
route = "/api"

[[services]]
name = "web"
runtime = "static"
root = "web"
build = ["npm", "run", "build"]
port = 8080
route = "/"

[database]
engine = "postgres16"

[storage]
max_gb = 5

[mail]
daily_limit = 500

[payments]
kind = "relay"
`;

const MINIMAL = `name = "notes"

[[services]]
name = "api"
runtime = "node22"
command = ["node", "server.js"]
port = 3000
`;

/** The problems of a manifest that must not load. */
function problems(text: string): ManifestProblem[] {
  const result = parseManifest(text);
  if (!Array.isArray(result)) {
    throw new Error("the manifest loaded but should not");
  }
  return result;
}

/** The fields the problems of a manifest name. */
function fields(text: string): string[] {
  return problems(text).map((problem) => problem.field);
}

/** A manifest that must load. */
function manifestOf(text: string): factory.AppManifest {
  const result = parseManifest(text);
  if (Array.isArray(result)) {
    throw new Error(`the manifest did not load: ${JSON.stringify(result)}`);
  }
  return result;
}

/** Forge's own text for a secret written into the manifest. */
function secretText(name: string): string {
  return (
    `${name} looks like a secret: secrets lists names only, never values; ` +
    `add "${name}" to secrets and set its value in Forge Web`
  );
}

describe("loading manifests", () => {
  it("loads a full manifest", () => {
    // test_a_full_manifest_loads
    const manifest = manifestOf(FULL);
    expect(manifest.services.map((service) => service.name)).toEqual(["api", "web"]);
    expect(manifest.services[0]?.command[0]).toBe("uvicorn");
    expect(manifest.services[1]?.route).toBe("/");
    expect(manifest.database?.engine).toBe("postgres16");
    expect(manifest.storage?.max_gb).toBe(5);
    expect(manifest.mail?.daily_limit).toBe(500);
    expect(manifest.payments.kind).toBe("relay");
    expect(manifest.secrets).toEqual(["SMTP_RELAY_TOKEN"]);
    expect(manifest.clients).toEqual(["web", "apple"]);
  });

  it("gives a minimal manifest the defaults", () => {
    // test_a_minimal_manifest_gets_the_defaults
    const manifest = manifestOf(MINIMAL);
    expect(manifest.resource_class).toBe("small");
    expect(manifest.services[0]?.health).toBe("/healthz");
    expect(manifest.services[0]?.root).toBe(".");
    expect(manifest.database).toBeNull();
    expect(manifest.mail).toBeNull();
    expect(manifest.storage).toBeNull();
    expect(manifest.clients).toEqual(["web"]);
    expect(manifest.payments.kind).toBe("none");
  });

  it("is the whole model with every default, as pydantic's model_dump gives it", () => {
    expect(manifestOf(MINIMAL)).toEqual({
      version: 1,
      name: "notes",
      resource_class: "small",
      services: [
        {
          name: "api",
          runtime: "node22",
          root: ".",
          command: ["node", "server.js"],
          build: [],
          output: "dist",
          port: 3000,
          health: "/healthz",
          route: null,
        },
      ],
      database: null,
      storage: null,
      mail: null,
      env: {},
      secrets: [],
      clients: ["web"],
      payments: { kind: "none", digital_goods: false },
    });
  });

  it("fills the defaults of an empty [database], [storage] and [mail] table", () => {
    const manifest = manifestOf(`${MINIMAL}\n[database]\n\n[storage]\n\n[mail]\n`);
    expect(manifest.database).toEqual({ engine: "postgres16" });
    expect(manifest.storage).toEqual({ max_gb: 1 });
    expect(manifest.mail).toEqual({ daily_limit: 200 });
  });
});

describe("schema problems", () => {
  it("names missing fields and wrong types", () => {
    // test_missing_fields_and_wrong_types_are_named
    expect(fields('[[services]]\nname = "api"\nruntime = "node22"\ncommand = ["x"]\n')).toEqual([
      "name",
      "services.0.port",
    ]);
    expect(fields(MINIMAL.replace("port = 3000", 'port = "three"'))).toEqual(["services.0.port"]);
    expect(fields('name = "notes"\n')).toEqual(["services"]);
    expect(fields(`colour = 1\n${MINIMAL}`)).toEqual(["colour"]);
  });

  it("calls a key the manifest does not know an unknown key", () => {
    expect(problems(`colour = 1\n${MINIMAL}`)).toEqual([
      { field: "colour", message: "unknown key", line: null },
    ]);
    expect(problems(`${MINIMAL}flavour = "x"\n`)).toEqual([
      { field: "services.0.flavour", message: "unknown key", line: null },
    ]);
  });

  it("refuses an unknown runtime and names the known ones", () => {
    // test_an_unknown_runtime_is_refused
    const found = problems(MINIMAL.replace("node22", "ruby3"));
    expect(found.map((problem) => problem.field)).toEqual(["services.0.runtime"]);
    expect(found[0]?.message).toContain("python3.12");
  });
});

describe("secrets", () => {
  it("refuses a secret with a value and never repeats the value", () => {
    // test_a_secret_with_a_value_is_refused
    let found = problems(`${MINIMAL}\n[secrets]\nSTRIPE_KEY = "sk_live_123"\n`);
    expect(found.map((problem) => problem.field)).toEqual(["secrets.STRIPE_KEY"]);
    expect(found[0]?.message).toContain("names only");
    expect(found[0]?.message).not.toContain("sk_live_123");
    expect(found).toEqual([{ field: "secrets.STRIPE_KEY", message: secretText("STRIPE_KEY"), line: null }]);
    found = problems(`${MINIMAL}\n[env]\nAPI_TOKEN = "abc"\nDB_PASSWORD = "x"\n`);
    expect(found.map((problem) => problem.field)).toEqual(["env.API_TOKEN", "env.DB_PASSWORD"]);
    expect(found[0]?.message).toContain("secrets");
    expect(found[0]?.message).not.toContain("abc");
    expect(found.map((problem) => problem.message)).toEqual([
      secretText("API_TOKEN"),
      secretText("DB_PASSWORD"),
    ]);
  });
});

describe("services", () => {
  it("refuses two services on one port", () => {
    // test_two_services_on_one_port_are_refused
    const found = problems(FULL.replace("port = 8080", "port = 8000"));
    expect(found.map((problem) => problem.field)).toEqual(["services.1.port"]);
    expect(found[0]?.message).toContain("'api'");
    expect(found[0]?.message).toBe("port 8000 is already used by service 'api'");
  });

  it("checks health paths, commands, names, ports and routes", () => {
    // test_service_rules
    expect(fields(`${MINIMAL}health = "healthz"\n`)).toEqual(["services.0.health"]);
    expect(fields(MINIMAL.replace('command = ["node", "server.js"]\n', ""))).toEqual(["services.0.command"]);
    expect(fields(MINIMAL.replace('name = "api"', 'name = "API"'))).toEqual(["services.0.name"]);
    expect(fields(MINIMAL.replace("port = 3000", "port = 80"))).toEqual(["services.0.port"]);
    const two = FULL.replace('name = "web"', 'name = "api"').replace('route = "/"', 'route = "/api"');
    expect(fields(two)).toEqual(["services.1.name", "services.1.route"]);
    expect(fields(FULL.replace('route = "/"', 'route = "web"'))).toEqual(["services.1.route"]);
  });

  it("words the service rules as Python does", () => {
    expect(problems(MINIMAL.replace('command = ["node", "server.js"]\n', ""))).toEqual([
      { field: "services.0.command", message: "a node22 service needs a command to start it", line: null },
    ]);
    const two = FULL.replace('name = "web"', 'name = "api"').replace('route = "/"', 'route = "/api"');
    expect(problems(two)).toEqual([
      { field: "services.1.name", message: "name used twice", line: null },
      { field: "services.1.route", message: "route /api is already served by 'api'", line: null },
    ]);
  });
});

describe("env and secret names", () => {
  it("refuses malformed, reserved and doubled names", () => {
    // test_env_and_secret_names
    const lower = MINIMAL.replace('name = "notes"', 'name = "notes"\nsecrets = ["lower"]');
    expect(fields(lower)).toEqual(["secrets.0"]);
    const text = MINIMAL.replace('name = "notes"', 'name = "notes"\nsecrets = ["LOG_LEVEL", "PORT"]');
    const found = fields(`${text}\n[env]\nLOG_LEVEL = "info"\nDATABASE_URL = "x"\n`);
    expect(found).toEqual(["env.DATABASE_URL", "secrets.0", "secrets.1"]);
  });

  it("words the name rules as Python does", () => {
    const lower = MINIMAL.replace('name = "notes"', 'name = "notes"\nsecrets = ["lower"]');
    expect(problems(lower)).toEqual([
      { field: "secrets.0", message: "lower: use A-Z, 0-9 and _", line: null },
    ]);
    const text = MINIMAL.replace('name = "notes"', 'name = "notes"\nsecrets = ["LOG_LEVEL", "PORT"]');
    expect(problems(`${text}\n[env]\nLOG_LEVEL = "info"\nDATABASE_URL = "x"\n`)).toEqual([
      { field: "env.DATABASE_URL", message: "DATABASE_URL is set by hosting", line: null },
      { field: "secrets.0", message: "LOG_LEVEL is also in env", line: null },
      { field: "secrets.1", message: "PORT is set by hosting", line: null },
    ]);
  });
});

describe("TOML and the whole report", () => {
  it("names the line of a TOML syntax error", () => {
    // test_a_toml_syntax_error_names_its_line (decision 3: smol-toml's text after Python's prefix)
    const found = problems('name = "notes"\n\n[[services]\n');
    expect(found).toHaveLength(1);
    expect(found[0]?.line).toBe(3);
    expect(found[0]?.field).toBe("");
    expect(found[0]?.message.startsWith("not valid TOML: ")).toBe(true);
  });

  it("reports every problem, sorted by field", () => {
    // test_every_problem_is_reported
    const text = MINIMAL.replace("node22", "ruby3").replace('name = "notes"', 'name = "No Tes"');
    expect(fields(`${text}\n[env]\nAPI_TOKEN = "abc"\n`)).toEqual([
      "env.API_TOKEN",
      "name",
      "services.0.runtime",
    ]);
  });
});

describe("loadManifest", () => {
  let folder = "";

  afterEach(async () => {
    if (folder !== "") {
      await rm(folder, { recursive: true, force: true });
    }
  });

  it("reads a file or a folder", async () => {
    // test_load_reads_a_file_or_a_folder
    folder = await mkdtemp(join(tmpdir(), "forge-u39-manifest-"));
    const missing = await loadManifest(folder);
    expect(Array.isArray(missing)).toBe(true);
    expect(Array.isArray(missing) && missing[0]?.message).toContain(MANIFEST);
    expect(missing).toEqual([
      { field: "", message: "cannot read forge.app.toml: No such file or directory", line: null },
    ]);
    await writeFile(join(folder, MANIFEST), MINIMAL, "utf8");
    expect(Array.isArray(await loadManifest(folder))).toBe(false);
    expect(await loadManifest(join(folder, MANIFEST))).toEqual(manifestOf(MINIMAL));
  });

  it("names the manifest's file", () => {
    expect(MANIFEST).toBe("forge.app.toml");
  });
});

describe("contracts/schemas/app", () => {
  const cases = ["AppManifest", "ManifestProblem"].map((name) => ({
    name,
    contract: readJson(join(CONTRACTS_DIR, "schemas", "app", `${name}.json`)),
  }));

  /** The JSON Schema zod writes for an exported schema, in input mode (as pydantic's validation mode). */
  function zodJson(name: string): Json {
    const schema: unknown = (factory as Record<string, unknown>)[name];
    if (!(schema instanceof z.ZodType)) {
      throw new Error(`src/factory/index.ts exports no zod schema named ${name}`);
    }
    return factorySchema(z.toJSONSchema(schema, { io: "input" }) as Json);
  }

  it.each(cases)("$name: zod accepts what the contract describes", ({ name, contract }) => {
    expect(normalizeSchema(zodJson(name))).toEqual(normalizeSchema(contract));
  });

  it.each(cases)("$name: zod has the contract's defaults", ({ name, contract }) => {
    const zodDefaults = topLevelDefaults(zodJson(name));
    for (const [key, value] of Object.entries(topLevelDefaults(contract))) {
      expect(zodDefaults[key], `${name}.${key}`).toEqual(value);
    }
  });

  it("exports the models of the manifest's tables", () => {
    for (const name of [
      "Service",
      "Database",
      "Storage",
      "Mail",
      "Payments",
      "AppManifest",
      "ManifestProblem",
    ]) {
      expect((factory as Record<string, unknown>)[name], name).toBeInstanceOf(z.ZodType);
    }
  });
});
