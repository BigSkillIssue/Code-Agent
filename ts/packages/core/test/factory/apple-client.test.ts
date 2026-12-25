// The Apple app of a full-stack product (card U41a): the standalone app plus the client of the product's server
// (src/forge/apple_client.py and app_template.apple_app). Ports the two product tests at the end of
// tests/test_apple_template.py; the golden products (every file byte for byte) are in golden.test.ts. Expected values
// without a golden file come from the Python functions. Expected API: test/factory/API-U41a.md.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import {
  appleApp,
  appleFiles,
  clientFiles,
  plistXml,
  TemplateError,
  withApiPackages,
} from "../../src/factory/index.js";
import { startsWithShebang } from "./content-hash.js";
import { GOLDEN_DIR, text } from "./golden-data.js";
import { apple, type Files, read, targetBlock } from "./template-files.js";

const URLS = ["https://t.staging.apps.test", "https://t.apps.test"] as const;
const USES = "      - package: OpenAPIRuntime\n      - package: OpenAPIURLSession\n";

/** A snapshot of an API whose operations have these tags. */
function snapshot(...tags: string[]): Uint8Array {
  return new TextEncoder().encode(JSON.stringify({ paths: { "/x": { get: { tags } } } }));
}

/** The generator's settings of a client that sells digital goods, for an API with these tags. */
function config(...tags: string[]): string {
  return read(clientFiles("Tally", "com.example.t", URLS, tags, true), "openapi-generator-config.yaml");
}

/** The lines of the Swift files that are no comments. */
function codeLines(files: Files): string[] {
  return [...files]
    .filter(([path]) => path.endsWith(".swift"))
    .flatMap(([, data]) => text(data).split("\n"))
    .filter((line) => !line.trim().startsWith("//"));
}

describe("a product's Apple client", () => {
  it("is generated from the snapshot and points at staging", async () => {
    // test_a_products_apple_client_is_generated_from_the_snapshot_and_points_at_staging
    const app = await apple();
    const script = read(app, "generate-api.sh");
    expect(script).toContain("swift-openapi-generator generate");
    expect(script).toContain("../server/openapi.json");
    expect(script).toContain("--config openapi-generator-config.yaml");
    expect(script).toContain("--output-directory Shared/API");
    const settings = read(app, "openapi-generator-config.yaml");
    expect(settings).toContain("- types");
    expect(settings).toContain("- client");
    expect(settings).not.toContain("filter:");
    const server = read(app, "Shared/APIServer.swift");
    expect(server).toContain('staging = URL(string: "https://shop.staging.apps.forge.test")!');
    expect(server).toContain('production = URL(string: "https://shop.apps.forge.test")!');
    const spec = read(app, "project.yml");
    expect(spec).toContain("swift-openapi-runtime");
    expect(spec).toContain("swift-openapi-urlsession");
    expect(spec).not.toContain("swift-openapi-generator"); // no Xcode plug-in to trust
    for (const target of ["Shop_iOS", "Shop_macOS", "Shop_watchOS"]) {
      const block = targetBlock(spec, "Shop", target);
      expect(block, target).toContain("- package: OpenAPIRuntime");
      expect(block, target).toContain("- package: OpenAPIURLSession");
    }
    expect(spec).toContain("com.apple.security.network.client: true");
    expect(read(app, "macOS/Shop.entitlements")).toContain("com.apple.security.network.client");
    expect(read(app, "APIGenerator/Package.swift")).toContain("swift-openapi-generator");
    expect(app.has("Shared/Store.swift")).toBe(false);
  });

  it("switches to StoreKit without a web checkout for digital goods", async () => {
    // test_digital_goods_switch_the_apple_app_to_storekit_without_a_web_checkout
    const app = await apple("payments", "digital_goods");
    const store = read(app, "Shared/Store.swift");
    expect(store).toContain("import StoreKit");
    expect(store).toContain("Transaction.updates");
    expect(store).toContain("product.purchase()");
    expect(store).toContain("case .verified");
    const settings = read(app, "openapi-generator-config.yaml");
    const tags = settings.split("tags: [")[1]?.split("]")[0]?.split(", ");
    expect(tags).toEqual(["account", "auth", "moderation"]); // the web checkout's tag is left out
    const code = codeLines(app);
    expect(code.length).toBeGreaterThan(50);
    expect(code.filter((line) => line.toLowerCase().includes("checkout") || line.includes("/api/"))).toEqual(
      [],
    );
    const web = await apple("payments"); // physical goods or services: the web checkout may stay
    expect(read(web, "openapi-generator-config.yaml")).not.toContain("filter:");
    expect(web.has("Shared/Store.swift")).toBe(false);
  });
});

describe("clientFiles", () => {
  it("adds the client's files after the app's, in Python's order", () => {
    const own = [...appleFiles("Tally", "com.example.t").keys()];
    const generator = [
      "openapi-generator-config.yaml",
      "generate-api.sh",
      "APIGenerator/Package.swift",
      "APIGenerator/Sources/APIGenerator/Empty.swift",
      "Shared/APIServer.swift",
    ];
    expect([...clientFiles("Tally", "com.example.t", URLS, ["auth"], false).keys()]).toEqual([
      ...own,
      ...generator,
    ]);
    expect([...clientFiles("Tally", "com.example.t", URLS, ["auth"], true).keys()]).toEqual([
      ...own,
      "Shared/Store.swift",
      ...generator,
    ]);
  });

  it("lists the API's tags without payments, sorted by code point", () => {
    expect(config("zeta", "payments", "Auth", "account")).toMatch(
      /\nfilter:\n {2}tags: \[Auth, account, zeta\]\n$/,
    );
  });

  it("writes an empty list when no tag is left", () => {
    expect(config()).toMatch(/\nfilter:\n {2}tags: \[\]\n$/);
    expect(config("payments")).toMatch(/\nfilter:\n {2}tags: \[\]\n$/);
  });

  it("names the store's product after the bundle id", () => {
    const files = clientFiles("Tally", "com.example.t", URLS, [], true);
    expect(read(files, "Shared/Store.swift")).toContain('static let productIDs = ["com.example.t.pro"]');
  });

  it("lets the Mac app reach the network", () => {
    const files = clientFiles("Tally", "com.example.t", URLS, [], false);
    expect(read(files, "macOS/Tally.entitlements")).toBe(
      plistXml({ "com.apple.security.app-sandbox": true, "com.apple.security.network.client": true }),
    );
  });

  it("keeps the app's .gitignore and README and adds its own part at the end", () => {
    const own = appleFiles("Tally", "com.example.t");
    const plain = clientFiles("Tally", "com.example.t", URLS, [], false);
    const store = clientFiles("Tally", "com.example.t", URLS, [], true);
    expect(read(plain, ".gitignore")).toBe(`${read(own, ".gitignore")}APIGenerator/.build/\n`);
    const readme = read(plain, "README.md");
    expect(readme.startsWith(`${read(own, "README.md")}\n## The server's API\n`)).toBe(true);
    expect(readme).not.toContain("StoreKit");
    expect(read(store, "README.md").startsWith(`${readme}\n## In-app purchases\n`)).toBe(true);
  });

  it("has one script, generate-api.sh, with its line ends escaped for the shell", () => {
    const files = clientFiles("Tally", "com.example.t", URLS, [], true);
    const scripts = [...files].filter(([, data]) => startsWithShebang(data)).map(([path]) => path);
    expect(scripts).toEqual(["generate-api.sh"]);
    const script = read(files, "generate-api.sh");
    expect(script).toContain('cd "$(dirname "$0")"\n');
    expect(script).toContain("swift-openapi-generator generate \\\n    --config ");
  });
});

describe("withApiPackages", () => {
  it("turns the app's project.yml into the golden product's", () => {
    const own = read(appleFiles("TallyNotes", "com.example.tallynotes"), "project.yml");
    const golden = join(GOLDEN_DIR, "sample", "fullstack-all", "apple", "project.yml.golden");
    expect(withApiPackages(own)).toBe(readFileSync(golden, "utf8"));
  });

  it("adds the packages before the first targets only and to every target with the app's sources", () => {
    const before = [
      "a",
      "targets:",
      "  t:",
      "    sources: [Shared]",
      "    dependencies:",
      "      - target: w",
      "    x: 1",
      "  u:",
      "    sources: [Shared]",
      "    y: 2",
      "  v:",
      "    sources: [Tests]",
      "    dependencies:",
      "      - target: t",
      "targets:",
      "",
    ].join("\n");
    const after = [
      "a",
      "packages:  # what the generated client of the server's API (Shared/API) needs to run",
      "  OpenAPIRuntime:",
      "    url: https://github.com/apple/swift-openapi-runtime",
      "    from: 1.7.0",
      "  OpenAPIURLSession:",
      "    url: https://github.com/apple/swift-openapi-urlsession",
      "    from: 1.0.2",
      "targets:",
      "  t:",
      "    sources: [Shared]",
      "    dependencies:",
      "      - target: w",
      `${USES}    x: 1`,
      "  u:",
      "    sources: [Shared]",
      "    dependencies:",
      `${USES}    y: 2`,
      "  v:",
      "    sources: [Tests]",
      "    dependencies:",
      "      - target: t",
      "targets:",
      "",
    ].join("\n");
    expect(withApiPackages(before)).toBe(after);
  });

  it("leaves a spec without targets or the app's sources as it is", () => {
    expect(withApiPackages("name: x\n")).toBe("name: x\n");
    expect(withApiPackages("name: x\nsources: [Shared]\n")).toBe("name: x\nsources: [Shared]\n");
  });
});

describe("appleApp", () => {
  it("names the app after the title and the bundle after the slug, below apple/", async () => {
    const files = await appleApp("9-lives", "9 Lives", snapshot("auth"), ["apple"], "apps.test");
    expect([...files.keys()].filter((path) => !path.startsWith("apple/"))).toEqual([]);
    expect(files.has("apple/Shared/App9LivesApp.swift")).toBe(true);
    const spec = read(files, "apple/project.yml");
    expect(spec).toContain("\nname: App9Lives\n");
    // Unlike an Android package, a bundle id may have a part that starts with a digit
    expect(spec).toContain("PRODUCT_BUNDLE_IDENTIFIER: com.example.9lives\n");
    const server = read(files, "apple/Shared/APIServer.swift");
    expect(server).toContain('"https://9-lives.staging.apps.test"');
    expect(server).toContain('"https://9-lives.apps.test"');
  });

  it("takes every dash out of the slug for the bundle id", async () => {
    const files = await appleApp("my-app-2-go", "iOS Notes", snapshot(), [], "apps.test");
    expect(read(files, "apple/project.yml")).toContain("PRODUCT_BUNDLE_IDENTIFIER: com.example.myapp2go\n");
    expect(files.has("apple/Shared/IosNotesApp.swift")).toBe(true);
  });

  it("reads the tags from the snapshot when the app sells digital goods", async () => {
    const api = snapshot("shop", "payments", "auth");
    const sells = await appleApp("t", "T", api, ["apple", "digital_goods"], "apps.test");
    expect(read(sells, "apple/openapi-generator-config.yaml")).toContain("\n  tags: [auth, shop]\n");
    expect(sells.has("apple/Shared/Store.swift")).toBe(true);
    const paid = await appleApp("t", "T", api, ["apple", "payments"], "apps.test");
    expect(read(paid, "apple/openapi-generator-config.yaml")).not.toContain("tags:");
    expect(paid.has("apple/Shared/Store.swift")).toBe(false);
  });

  it("refuses a snapshot without paths, digital goods or not (Python: KeyError('paths'))", async () => {
    const empty = new TextEncoder().encode("{}");
    await expect(async () => appleApp("t", "T", empty, ["apple"], "apps.test")).rejects.toThrow(
      TemplateError,
    );
  });
});
