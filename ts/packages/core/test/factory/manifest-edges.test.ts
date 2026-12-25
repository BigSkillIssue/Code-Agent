// The app manifest at its edges (card U39, review follow-up; B1 and B2 of docs/umbau/review-phase2.md): keys named
// like JavaScript's object internals, pydantic's lax coercion of the int and bool fields, names ending in a newline,
// read errors, a BOM, values of the wrong type and a service's folders. Every expected value and text comes from Python
// (src/forge/app_manifest.py, pydantic 2) unless a comment marks a deliberate deviation. Expected API:
// test/factory/API.md and docs/umbau/phase2-round1-api.md.
import { chmod, mkdtemp, rm, symlink, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import {
  type AppManifest,
  loadManifest,
  MANIFEST,
  type ManifestProblem,
  parseManifest,
} from "../../src/factory/index.js";

const ON_WINDOWS = process.platform === "win32";
const AS_ROOT = typeof process.getuid === "function" && process.getuid() === 0;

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
    throw new Error(`the manifest loaded but should not: ${JSON.stringify(result)}`);
  }
  return result;
}

/** A manifest that must load. */
function manifestOf(text: string): AppManifest {
  const result = parseManifest(text);
  if (Array.isArray(result)) {
    throw new Error(`the manifest did not load: ${JSON.stringify(result)}`);
  }
  return result;
}

/** One problem without a line, as Forge and pydantic report them. */
function problem(field: string, message: string): ManifestProblem {
  return { field, message, line: null };
}

/** True when nothing was added to Object.prototype. */
function prototypeIsClean(): boolean {
  return !("polluted" in {}) && Object.keys(Object.prototype).length === 0;
}

describe("keys named like object internals (decision 1)", () => {
  it("checks an env key __proto__ like any other key", () => {
    expect(problems(`${MINIMAL}\n[env]\n"__proto__" = 1\n`)).toEqual([
      problem("env.__proto__", "Input should be a valid string"),
    ]);
    expect(problems(`${MINIMAL}\n[env]\n"__proto__" = 1\nLOG_LEVEL = "info"\n`)).toEqual([
      problem("env.__proto__", "Input should be a valid string"),
    ]);
    expect(problems(`${MINIMAL}\n[env]\n__proto__ = "x"\n`)).toEqual([
      problem("env.__proto__", "__proto__: use A-Z, 0-9 and _"),
    ]);
    expect(problems(`${MINIMAL}\n[env]\nconstructor = "x"\n`)).toEqual([
      problem("env.constructor", "constructor: use A-Z, 0-9 and _"),
    ]);
    expect(prototypeIsClean()).toBe(true);
  });

  it("refuses __proto__ tables and keys without polluting Object.prototype", () => {
    expect(problems(`${MINIMAL}\n[env.__proto__]\npolluted = "yes"\n`)).toEqual([
      problem("env.__proto__", "Input should be a valid string"),
    ]);
    expect(problems(`${MINIMAL}\n[__proto__]\npolluted = "yes"\n`)).toEqual([
      problem("__proto__", "unknown key"),
    ]);
    expect(problems(`${MINIMAL}__proto__ = "x"\n`)).toEqual([problem("services.0.__proto__", "unknown key")]);
    expect(prototypeIsClean()).toBe(true);
  });
});

describe("pydantic's lax mode for int and bool fields (decision 2)", () => {
  it.each([
    ['"3000"', 3000],
    ['"03000"', 3000],
  ])("takes port = %s as %i", (value, port) => {
    expect(manifestOf(MINIMAL.replace("port = 3000", `port = ${value}`)).services[0]?.port).toBe(port);
  });

  it.each([
    ["true", "Input should be greater than or equal to 1024"],
    ["false", "Input should be greater than or equal to 1024"],
    ["3.0", "Input should be greater than or equal to 1024"],
    ['"3.5"', "Input should be a valid integer, unable to parse string as an integer"],
    ['"three"', "Input should be a valid integer, unable to parse string as an integer"],
  ])("refuses port = %s as Python does", (value, message) => {
    expect(problems(MINIMAL.replace("port = 3000", `port = ${value}`))).toEqual([
      problem("services.0.port", message),
    ]);
  });

  it.each([
    ['"yes"', true],
    ['"true"', true],
    ['"on"', true],
    ['"1"', true],
    ["1", true],
    ['"no"', false],
    ["0", false],
  ])("takes digital_goods = %s as %s", (value, wanted) => {
    expect(manifestOf(`${MINIMAL}\n[payments]\ndigital_goods = ${value}\n`).payments.digital_goods).toBe(
      wanted,
    );
  });

  it.each(['"maybe"', "2"])("refuses digital_goods = %s as Python does", (value) => {
    expect(problems(`${MINIMAL}\n[payments]\ndigital_goods = ${value}\n`)).toEqual([
      problem("payments.digital_goods", "Input should be a valid boolean, unable to interpret input"),
    ]);
  });

  it("coerces max_gb and daily_limit as Python does", () => {
    expect(manifestOf(`${MINIMAL}\n[storage]\nmax_gb = true\n`).storage).toEqual({ max_gb: 1 });
    expect(manifestOf(`${MINIMAL}\n[storage]\nmax_gb = "5"\n`).storage).toEqual({ max_gb: 5 });
    expect(manifestOf(`${MINIMAL}\n[mail]\ndaily_limit = "200"\n`).mail).toEqual({ daily_limit: 200 });
    expect(manifestOf(`${MINIMAL}\n[mail]\ndaily_limit = true\n`).mail).toEqual({ daily_limit: 1 });
    expect(problems(`${MINIMAL}\n[storage]\nmax_gb = false\n`)).toEqual([
      problem("storage.max_gb", "Input should be greater than or equal to 1"),
    ]);
    expect(problems(`${MINIMAL}\n[storage]\nmax_gb = 5.5\n`)).toEqual([
      problem("storage.max_gb", "Input should be a valid integer, got a number with a fractional part"),
    ]);
  });
});

describe("names ending in a newline (decision 3, extends decision 5)", () => {
  // Deliberate deviation: Python's `$` matches before a final "\n", so it calls "API_KEY\n" a secret
  // (SECRET_LIKE `_KEY$`) and accepts "LOG_LEVEL\n" and the secret "SMTP\n". TS refuses all three by their form.
  it("refuses env names with a final newline by their form, not as secrets", () => {
    expect(problems(`${MINIMAL}\n[env]\n"API_KEY\\n" = "x"\n`)).toEqual([
      problem("env.API_KEY\n", "API_KEY\n: use A-Z, 0-9 and _"),
    ]);
    expect(problems(`${MINIMAL}\n[env]\n"LOG_LEVEL\\n" = "x"\n`)).toEqual([
      problem("env.LOG_LEVEL\n", "LOG_LEVEL\n: use A-Z, 0-9 and _"),
    ]);
  });

  it("refuses secret names with a final newline", () => {
    const text = MINIMAL.replace('name = "notes"', 'name = "notes"\nsecrets = ["SMTP\\n"]');
    expect(problems(text)).toEqual([problem("secrets.0", "SMTP\n: use A-Z, 0-9 and _")]);
  });
});

describe("a value of the wrong type (B1 of docs/umbau/review-phase2.md)", () => {
  // zod also measures the length of anything that has one; pydantic stops at the type. Texts and fields are
  // pydantic's (measured with 20 wrong values for each of the manifest's fields).
  const HEAD = 'name = "notes"\n';

  it.each(['""', "{}", "{length = 0}", '{length = ""}', "5", "1979-05-27"])(
    "is reported once for services = %s",
    (value) => {
      expect(problems(`${HEAD}services = ${value}\n`)).toEqual([
        problem("services", "Input should be a valid list"),
      ]);
    },
  );

  it("still has its length checked when the type is right", () => {
    expect(problems(`${HEAD}services = []\n`)).toEqual([
      problem("services", "List should have at least 1 item after validation, not 0"),
    ]);
  });

  it("does not hide the other problems next to it", () => {
    const text = 'name = 5\ncolour = 1\nflavour = 2\nservices = ""\nclients = ["web", 1, "fax"]\n';
    const client = "Input should be 'web', 'apple', 'android' or 'windows'";
    expect(problems(`${text}[env]\nA = 1\nB = 2\n`)).toEqual([
      problem("clients.1", client),
      problem("clients.2", client),
      problem("colour", "unknown key"),
      problem("env.A", "Input should be a valid string"),
      problem("env.B", "Input should be a valid string"),
      problem("flavour", "unknown key"),
      problem("name", "Input should be a valid string"),
      problem("services", "Input should be a valid list"),
    ]);
  });
});

describe("a date where a table belongs (review-phase2.md, addition to B1)", () => {
  // zod takes a JavaScript Date for an object; pydantic does not take a Python date for a dictionary.
  const DATES = ["1979-05-27", "1979-05-27T07:32:00Z", "1979-05-27T07:32:00", "07:32:00"];
  const tables = { database: "Database", storage: "Storage", mail: "Mail", payments: "Payments" };
  const cases = Object.entries(tables).flatMap(([key, model]) => DATES.map((date) => ({ key, model, date })));

  it.each(cases)("is refused for $key = $date", ({ key, model, date }) => {
    expect(problems(`${key} = ${date}\n${MINIMAL}`)).toEqual([
      problem(key, `Input should be a valid dictionary or instance of ${model}`),
    ]);
  });

  it.each(DATES)("is refused for a service and for env, too: %s", (date) => {
    expect(problems(`name = "notes"\nservices = [${date}]\n`)).toEqual([
      problem("services.0", "Input should be a valid dictionary or instance of Service"),
    ]);
    expect(problems(`env = ${date}\n${MINIMAL}`)).toEqual([
      problem("env", "Input should be a valid dictionary"),
    ]);
  });
});

describe.each(["root", "output"] as const)("a service's %s (B2 of docs/umbau/review-phase2.md)", (field) => {
  // Deliberate deviation: Python takes any text, although hosting mounts `<release>/<root>/<output>` into the
  // service's container (its wire model refuses such a folder, but only when the product is deployed). The contract
  // keeps both fields plain strings, so the rule is one of Forge's own, not of the schema.
  const withFolder = (value: string): string => `${MINIMAL}${field} = '${value}'\n`;
  const refusal = (shown: string): string =>
    `${shown} is not a folder inside the product: use a relative path without ..`;

  it.each([
    ["..", "'..'"],
    ["../other", "'../other'"],
    ["web/../../other", "'web/../../other'"],
    ["web/..", "'web/..'"],
    ["/", "'/'"],
    ["/etc", "'/etc'"],
    ["..\\other", "'..\\\\other'"],
    ["web\\..\\..", "'web\\\\..\\\\..'"],
    ["\\Windows", "'\\\\Windows'"],
    ["\\\\host\\share", "'\\\\\\\\host\\\\share'"],
    ["C:\\Windows", "'C:\\\\Windows'"],
    ["C:/Windows", "'C:/Windows'"],
    ["c:web", "'c:web'"],
  ])("is refused as %s on every system", (value, shown) => {
    expect(problems(withFolder(value))).toEqual([problem(`services.0.${field}`, refusal(shown))]);
  });

  it.each([".", "server", "./web", "web/", "apps/web", "..web", "web..", "a..b/c", ".web", "Meine App"])(
    "may be %s",
    (value) => {
      expect(manifestOf(withFolder(value)).services[0]?.[field]).toBe(value);
    },
  );

  it("is reported next to the service's other problems, for each service", () => {
    const second = MINIMAL.slice(MINIMAL.indexOf("[[services]]")).replace('name = "api"', 'name = "web"');
    expect(problems(`${withFolder("../a")}\n${second}${field} = "/b"\n`)).toEqual([
      problem(`services.0.${field}`, refusal("'../a'")),
      ...[
        problem("services.1.port", "port 3000 is already used by service 'api'"),
        problem(`services.1.${field}`, refusal("'/b'")),
      ].sort((a, b) => (a.field < b.field ? -1 : 1)), // the report is sorted by field
    ]);
  });
});

describe("a byte order mark (decision 6)", () => {
  it("is refused like Python's tomllib refuses it, on line 1", () => {
    const found = problems(`﻿${MINIMAL}`);
    expect(found).toHaveLength(1);
    expect(found[0]?.field).toBe("");
    expect(found[0]?.line).toBe(1);
    expect(found[0]?.message.startsWith("not valid TOML: ")).toBe(true);
  });
});

describe("loadManifest's read errors (decision 4)", () => {
  let folder = "";

  afterEach(async () => {
    if (folder !== "") {
      await chmod(folder, 0o755).catch(() => undefined);
      await rm(folder, { recursive: true, force: true });
      folder = "";
    }
  });

  /** A fresh temporary folder, removed after the test. */
  async function fresh(): Promise<string> {
    folder = await mkdtemp(join(tmpdir(), "forge-u39-edges-"));
    return folder;
  }

  it("names neither the path nor Node's message for a missing file", async () => {
    const root = await fresh();
    expect(await loadManifest(root)).toEqual([
      problem("", "cannot read forge.app.toml: No such file or directory"),
    ]);
    expect(await loadManifest(join(root, MANIFEST))).toEqual([
      problem("", "cannot read forge.app.toml: No such file or directory"),
    ]);
  });

  it.skipIf(ON_WINDOWS)("reports a symlink loop as Python does (POSIX)", async () => {
    const root = await fresh();
    await symlink(MANIFEST, join(root, MANIFEST));
    expect(await loadManifest(root)).toEqual([
      problem("", "cannot read forge.app.toml: Too many levels of symbolic links"),
    ]);
  });

  it.skipIf(ON_WINDOWS || AS_ROOT)(
    "reports a file it may not read as Python does (POSIX, not as root)",
    async () => {
      const root = await fresh();
      await writeFile(join(root, MANIFEST), MINIMAL, "utf8");
      await chmod(join(root, MANIFEST), 0o000);
      expect(await loadManifest(root)).toEqual([
        problem("", "cannot read forge.app.toml: Permission denied"),
      ]);
    },
  );

  it("refuses a file that starts with a BOM", async () => {
    const root = await fresh();
    await writeFile(join(root, MANIFEST), `﻿${MINIMAL}`, "utf8");
    const found = await loadManifest(root);
    expect(Array.isArray(found)).toBe(true);
    expect(Array.isArray(found) ? found.map((p) => [p.field, p.line]) : []).toEqual([["", 1]]);
  });
});
