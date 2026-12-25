// What the templates write (card U39): the full-stack product, its Android app and its Windows app, read through
// appFiles instead of the CLI. Ports tests/test_app_template.py, tests/test_android_template.py and
// tests/test_windows_template.py. Python's `product` fixture (`forge app new tally-notes`) is appFiles({name:
// "tally-notes"}), `paid_product` (`--payments`) is appFiles({name: "shop", features: ["payments"]}).
//
// Left out or re-cast, with reasons:
// - test_every_python_file_compiles: compile() needs Python; only its count (at least 15 .py files) is kept.
//   The same goes for the compile step of test_every_paid_file_is_filled_in_and_parses.
// - test_every_toml_json_and_yaml_file_parses: TOML with smol-toml, JSON with JSON.parse; YAML has no parser
//   here (AGENTS.md rule 9), so a structural text check stands in for "parses to a mapping" (decision 9).
// - test_a_title_can_be_given and test_new_refuses_a_folder_in_use_and_a_bad_name: the CLI's checks are
//   titleProblem/nameProblem, the rest is appFiles/writeApp (see write-app.test.ts).
// - tests/test_android_template.py and tests/test_windows_template.py: see templates-apps.test.ts.
// - test_an_apple_app_is_written_only_when_asked_for: `--digital-goods` is the CLI's shorthand for the features
//   payments, apple and digital_goods (contracts/golden/templates/README.md), which appFiles gets here.
import { parse as parseToml } from "smol-toml";
import { beforeAll, describe, expect, it } from "vitest";
import { apiTags, appTags, TemplateError, titleProblem } from "../../src/factory/index.js";
import { fileOf, text } from "./golden-data.js";
import {
  at,
  expectYamlMapping,
  type Files,
  type JsonObject,
  json,
  made,
  manifestOf,
  read,
  toml,
} from "./template-files.js";

const EXPECTED = [
  ".github/workflows/ci.yml",
  ".gitignore",
  "README.md",
  "docs/migrations.md",
  "docs/runbook.md",
  "forge.app.toml",
  "server/.python-version",
  "server/Dockerfile",
  "server/alembic.ini",
  "server/app/account.py",
  "server/app/auth.py",
  "server/app/csrf.py",
  "server/app/main.py",
  "server/app/moderation.py",
  "server/app/ratelimit.py",
  "server/migrations/env.py",
  "server/migrations/script.py.mako",
  "server/migrations/versions/0001_initial_schema.py",
  "server/openapi.json",
  "server/pyproject.toml",
  "server/tests/conftest.py",
  "server/uv.lock",
  "docker-compose.yml",
  "web/index.html",
  "web/package-lock.json",
  "web/package.json",
  "web/src/App.test.tsx",
  "web/src/App.tsx",
  "web/src/api/client.ts",
  "web/src/api/schema.d.ts",
  "web/src/components/Layout.tsx",
  "web/src/pages/Account.tsx",
  "web/tsconfig.json",
  "web/vite.config.ts",
];

const PAYMENT_FILES = [
  "server/app/payments.py",
  "server/migrations/versions/0002_payments.py",
  "server/tests/fake_relay.py",
  "server/tests/test_payments.py",
  "web/src/pages/Pricing.tsx",
  "web/src/pages/Purchases.tsx",
  "web/src/pages/Payments.test.tsx",
];

describe("the full-stack product (test_app_template.py)", () => {
  let product: Files = new Map();
  let paid: Files = new Map();

  beforeAll(async () => {
    product = await made("tally-notes", []);
    paid = await made("shop", ["payments"]);
  });

  it("has its parts", () => {
    // test_the_product_has_its_parts
    expect(EXPECTED.filter((path) => !product.has(path))).toEqual([]);
  });

  it("leaves no placeholder", () => {
    // test_no_placeholder_is_left
    for (const [path, data] of product) {
      expect(text(data).includes("@@"), path).toBe(false);
    }
    expect(read(product, "README.md").startsWith("# Tally Notes\n")).toBe(true);
    expect(read(product, "forge.app.toml")).toContain('name = "tally-notes"');
  });

  it("has the server's Python files (compiling them needs Python: left out)", () => {
    // test_every_python_file_compiles, count only
    expect([...product.keys()].filter((path) => path.endsWith(".py")).length).toBeGreaterThanOrEqual(15);
  });

  it("parses every TOML, JSON and YAML file", () => {
    // test_every_toml_json_and_yaml_file_parses
    for (const [path, data] of product) {
      const source = text(data);
      if (path.endsWith(".toml") || path.endsWith("/uv.lock") || path === "uv.lock") {
        expect(() => parseToml(source), path).not.toThrow();
      } else if (path.endsWith(".json")) {
        expect(() => JSON.parse(source), path).not.toThrow();
      } else if (path.endsWith(".yml") || path.endsWith(".yaml")) {
        expectYamlMapping(path, source);
      }
    }
  });

  it("describes itself in a valid manifest", () => {
    // test_the_manifest_is_valid
    const manifest = manifestOf(product);
    const api = manifest.services[0];
    expect([api?.runtime, api?.root, api?.route, api?.health]).toEqual([
      "python3.12",
      "server",
      "/api",
      "/healthz",
    ]);
    expect(product.has(`${api?.root}/pyproject.toml`)).toBe(true);
    expect(manifest.database).not.toBeNull();
  });

  it("counts the visitor's address behind the proxy", () => {
    // test_the_server_counts_the_visitors_address_behind_the_proxy
    const command = manifestOf(product).services[0]?.command ?? [];
    expect(command).toContain("--proxy-headers");
    expect(command[command.indexOf("--forwarded-allow-ips") + 1]).toBe("*");
    expect(read(product, "server/Dockerfile")).toContain("--proxy-headers --forwarded-allow-ips='*'");
    const readme = read(product, "README.md");
    expect(readme).toContain("X-Forwarded-For");
    expect(readme).toContain("behind a proxy");
    expect(read(product, "server/app/main.py")).toContain('app.middleware("http")(same_origin_only)');
  });

  it("names the product in its API snapshot", () => {
    // test_the_api_snapshot_names_the_product
    const schema = json(product, "server/openapi.json");
    expect(at(schema, "info", "title")).toBe("Tally Notes");
    for (const path of ["/api/auth/signup", "/api/account/export", "/api/reports", "/api/blocks"]) {
      expect(Object.keys(at(schema, "paths") as JsonObject)).toContain(path);
    }
  });

  it("pins the server's packages", () => {
    // test_the_server_pins_its_packages
    for (const requirement of at(
      toml(product, "server/pyproject.toml"),
      "project",
      "dependencies",
    ) as string[]) {
      expect(requirement).toContain("==");
    }
    const locked = new Set(
      (at(toml(product, "server/uv.lock"), "package") as JsonObject[]).map((p) => at(p, "name")),
    );
    for (const name of ["fastapi", "sqlalchemy", "alembic", "psycopg", "argon2-cffi"]) {
      expect(locked.has(name), name).toBe(true);
    }
  });

  it("keeps Unix line ends", () => {
    // test_files_keep_unix_line_endings
    for (const [path, data] of product) {
      expect(Buffer.from(data).includes("\r\n"), path).toBe(false);
    }
  });

  it("takes a given title and the CLI's checks refuse a bad one", async () => {
    // test_a_title_can_be_given
    const notes = await made("notes", [], "My Notes");
    expect(read(notes, "README.md").startsWith("# My Notes\n")).toBe(true);
    expect(titleProblem("Bad <title>")).toBeTruthy();
  });

  it("serves the web client as a static service at the root", () => {
    // test_the_web_client_is_a_static_service_at_the_root
    const web = manifestOf(product).services[1];
    expect([web?.name, web?.runtime, web?.root, web?.output, web?.route]).toEqual([
      "web",
      "static",
      "web",
      "dist",
      "/",
    ]);
    expect(web?.build.at(-1)).toBe("npm ci && npm run build");
  });

  it("pins the web client's packages", () => {
    // test_the_web_client_pins_its_packages
    const pkg = json(product, "web/package.json");
    const versions = {
      ...(at(pkg, "dependencies") as JsonObject),
      ...(at(pkg, "devDependencies") as JsonObject),
    };
    for (const name of ["react", "vite", "vitest", "typescript", "openapi-fetch"]) {
      expect(Object.keys(versions)).toContain(name);
    }
    for (const [name, version] of Object.entries(versions)) {
      expect(/^[0-9]/.test(String(version)), `${name} is not pinned: ${String(version)}`).toBe(true);
    }
    const lock = json(product, "web/package-lock.json");
    expect(at(lock, "packages", "", "dependencies")).toEqual(at(pkg, "dependencies"));
    expect(at(lock, "packages", "", "devDependencies")).toEqual(at(pkg, "devDependencies"));
  });

  it.each([
    ["tally-notes", "Tally Notes", "/api/auth/signup"],
    ["shop", "Shop", "/api/payments/checkout"],
  ])("types the client of %s from its API snapshot", (name, title, path) => {
    // test_the_typed_client_matches_the_api_snapshot, test_the_paid_typed_client_matches_its_api_snapshot
    const files = name === "shop" ? paid : product;
    const schema = json(files, "server/openapi.json");
    expect(at(schema, "info", "title")).toBe(title);
    expect(Object.keys(at(schema, "paths") as JsonObject)).toContain(path);
    const types = read(files, "web/src/api/schema.d.ts");
    for (const found of Object.keys(at(schema, "paths") as JsonObject)) {
      expect(types, found).toContain(`"${found}": {`);
    }
    for (const found of Object.keys(at(schema, "components", "schemas") as JsonObject)) {
      expect(types, found).toContain(`${found}: {`);
    }
  });

  it("links the legal pages on every page", () => {
    // test_every_page_links_the_legal_pages
    const layout = read(product, "web/src/components/Layout.tsx");
    expect(layout).toContain('<a href="/impressum">');
    expect(layout).toContain('<a href="/datenschutz">');
    expect(read(product, "web/index.html")).toContain("<title>Tally Notes</title>");
  });

  it("writes the payments module only when asked for", () => {
    // test_the_payments_module_is_written_only_when_asked_for
    for (const path of PAYMENT_FILES) {
      expect(product.has(path), path).toBe(false);
      expect(paid.has(path), path).toBe(true);
    }
    expect([manifestOf(product).payments.kind, manifestOf(paid).payments.kind]).toEqual(["none", "relay"]);
    expect(read(paid, "server/app/main.py")).toContain("app.include_router(payments.router)");
    expect(read(product, "server/app/main.py")).not.toContain("payments");
    const routes = read(paid, "web/src/App.tsx");
    expect(routes).toContain('path="pricing"');
    expect(routes).toContain('path="purchases"');
  });

  it("holds no Stripe key or package in the paid product", () => {
    // test_the_paid_product_holds_no_stripe_key_or_package
    const all = [...paid.values()].map((data) => text(data)).join("\n");
    for (const secret of ["sk_live_", "sk_test_", "rk_live_", "whsec_", "STRIPE_SECRET"]) {
      expect(all.includes(secret), secret).toBe(false);
    }
    const deps = at(toml(paid, "server/pyproject.toml"), "project", "dependencies") as string[];
    expect(deps.filter((dep) => dep.toLowerCase().startsWith("stripe"))).toEqual([]);
    expect(read(paid, "server/uv.lock")).not.toContain('name = "stripe"');
    const web = json(paid, "web/package.json");
    const names = [
      ...Object.keys(at(web, "dependencies") as JsonObject),
      ...Object.keys(at(web, "devDependencies") as JsonObject),
    ];
    expect(names.filter((name) => name.includes("stripe"))).toEqual([]);
    const settings = read(paid, "server/app/settings.py");
    expect(settings).toContain("PAYMENTS_RELAY_URL");
    expect(settings).toContain("PAYMENTS_RELAY_TOKEN");
  });

  it("fills in every paid file and parses its JSON and TOML (Python's compile() left out)", () => {
    // test_every_paid_file_is_filled_in_and_parses
    for (const [path, data] of paid) {
      const source = text(data);
      expect(source.includes("@@"), path).toBe(false);
      if (path.endsWith(".json")) {
        expect(() => JSON.parse(source), path).not.toThrow();
      } else if (path.endsWith(".toml")) {
        expect(() => parseToml(source), path).not.toThrow();
      }
    }
  });

  it("writes no Apple app unless asked for", () => {
    // test_an_apple_app_is_written_only_when_asked_for (first line)
    expect([...product.keys()].filter((path) => path.startsWith("apple/"))).toEqual([]);
  });

  it("writes the Apple app with relay payments and the staging URL for digital goods", async () => {
    // test_an_apple_app_is_written_only_when_asked_for (after `forge app new shop --digital-goods`)
    const shop = await made("shop", ["payments", "apple", "digital_goods"]);
    const manifest = manifestOf(shop);
    expect(manifest.clients).toEqual(["web", "apple"]);
    expect([manifest.payments.kind, manifest.payments.digital_goods]).toEqual(["relay", true]);
    expect(shop.has("apple/project.yml")).toBe(true);
    expect([...shop.keys()].some((path) => path.startsWith("apple/Shared/"))).toBe(true);
    expect(shop.has("server/app/payments.py")).toBe(true); // the web still sells
    const server = read(shop, "apple/Shared/APIServer.swift");
    expect(server).toContain("https://shop.staging.apps.example.com"); // until --apps-domain is given
  });
});

describe("the API's tags", () => {
  it("reads the snapshot's operation tags, sorted once, and keeps the app's without payments", async () => {
    const paid = await made("shop", ["payments"]);
    const tags = apiTags(fileOf(paid, "server/openapi.json"));
    expect(tags).toEqual([...new Set(tags)].sort());
    expect(tags).toContain("payments");
    expect(appTags(tags)).toBe(tags.filter((tag) => tag !== "payments").join("|"));
    expect(appTags(["payments", "auth", "account", "moderation"])).toBe("account|auth|moderation");
    expect(
      apiTags('{"paths": {"/a": {"get": {"tags": ["b", "a"]}, "post": {}}, "/b": {"put": {"tags": ["a"]}}}}'),
    ).toEqual(["a", "b"]);
  });
});

describe("an API snapshot without paths", () => {
  it("is a template bug (Python: KeyError('paths'))", () => {
    expect(() => apiTags("{}")).toThrow(TemplateError);
    expect(() => apiTags(new TextEncoder().encode('{"openapi": "3.1.0"}'))).toThrow(TemplateError);
  });
});
