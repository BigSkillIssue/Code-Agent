// The template engine (card U39): feature blocks, placeholders, line ends and how template files are found.
// Ports tests/test_app_template.py::test_feature_blocks, ::test_an_unknown_placeholder_is_a_template_bug and
// ::test_templates_are_package_data (re-cast: the templates are read from <repo>/src/forge/templates during the
// migration, decision 4), plus the engine rules of src/forge/app_template.py the port note lists (section 2).
// Expected API: test/factory/API.md.
import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import {
  appFiles,
  blocks,
  encoded,
  PlaceholderError,
  render,
  TEMPLATE_ROOT,
  TemplateError,
  TemplatesNotFoundError,
  templateFiles,
} from "../../src/factory/index.js";
import { PYTHON_TEMPLATES, text } from "./golden-data.js";

const BLOCK = "a\n@@if payments@@\npaid\n@@else@@\nfree\n@@end@@\nb\n";

describe("feature blocks", () => {
  it("keeps the part for the features asked for", () => {
    // test_feature_blocks
    expect(render(BLOCK, {}, ["payments"])).toBe("a\npaid\nb\n");
    expect(render(BLOCK, {})).toBe("a\nfree\nb\n");
    expect(render("@@if payments@@\nx\n@@end@@\n", {})).toBe("");
    expect(() => render("@@if paymnts@@\nx\n@@end@@\n", {})).toThrow(TemplateError);
    expect(() => render("@@if payments@@\nx\n", {})).toThrow(TemplateError);
  });

  it("words its errors as Python does", () => {
    expect(() => blocks("@@if paymnts@@\nx\n@@end@@\n", [])).toThrow(
      "a nested block or an unknown feature: @@if paymnts@@",
    );
    expect(() => blocks("@@if payments@@\n@@if apple@@\n@@end@@\n@@end@@\n", ["apple"])).toThrow(
      "a nested block or an unknown feature: @@if apple@@",
    );
    expect(() => blocks("@@if payments@@\nx\n", ["payments"])).toThrow("a block is not closed with @@end@@");
  });

  it("finds markers on lines of their own, whatever the spaces around them", () => {
    const text = "  @@if payments@@  \nx\n\t@@else@@\ny\n @@end@@";
    expect(blocks(text, ["payments"])).toBe("x\n");
    expect(blocks(text, [])).toBe("y\n");
    expect(blocks("keep @@if payments@@ inline\n", [])).toBe("keep @@if payments@@ inline\n");
  });

  it("keeps an @@else@@ or @@end@@ outside a block as an ordinary line", () => {
    expect(blocks("a\n@@end@@\n@@else@@\n", [])).toBe("a\n@@end@@\n@@else@@\n");
  });

  it("accepts any collection of features and keeps line ends as they are", () => {
    expect(blocks(BLOCK, new Set(["payments"]))).toBe("a\npaid\nb\n");
    expect(blocks("a\r\n@@if apple@@\r\nb\r\n@@end@@\r\nc", ["apple"])).toBe("a\r\nb\r\nc");
  });
});

describe("placeholders", () => {
  it("fills known placeholders and treats an unknown one as a template bug", () => {
    // test_an_unknown_placeholder_is_a_template_bug
    expect(render("@@name@@ and @@title@@", { name: "a", title: "A" })).toBe("a and A");
    expect(() => render("@@nope@@", { name: "a" })).toThrow(PlaceholderError);
  });

  it("names the unknown placeholder", () => {
    try {
      render("x @@nope@@ y", { name: "a" });
      expect.unreachable("render accepted an unknown placeholder");
    } catch (error) {
      expect(error).toBeInstanceOf(PlaceholderError);
      expect((error as PlaceholderError).placeholder).toBe("nope");
      expect((error as Error).name).toBe("PlaceholderError");
    }
  });

  it("puts values in literally, once, and only for lowercase names", () => {
    expect(render("@@name@@", { name: "$& $1 $$ $`" })).toBe("$& $1 $$ $`");
    expect(render("@@name@@", { name: "@@title@@", title: "T" })).toBe("@@title@@");
    expect(render("@@Name@@ @@na-me@@", {})).toBe("@@Name@@ @@na-me@@");
    expect(render("@@if payments@@\n@@name@@\n@@end@@\n", {})).toBe("");
  });
});

describe("encoded", () => {
  it("writes CRLF only into Windows batch files, as UTF-8 without a BOM", () => {
    expect(Buffer.from(encoded("android/gradlew.bat", "a\nb\n")).toString("latin1")).toBe("a\r\nb\r\n");
    expect(Buffer.from(encoded("android/gradlew", "a\nb\n")).toString("latin1")).toBe("a\nb\n");
    expect(Buffer.from(encoded("x.cmd", "a\n")).toString("latin1")).toBe("a\n");
    expect(Buffer.from(encoded("X.BAT", "a\n")).toString("latin1")).toBe("a\n");
    expect([...encoded("README.md", "Café\n")]).toEqual([0x43, 0x61, 0x66, 0xc3, 0xa9, 0x0a]);
  });
});

describe("template files of the repository", () => {
  it("reads <repo>/src/forge/templates by default", () => {
    expect(resolve(TEMPLATE_ROOT)).toBe(resolve(PYTHON_TEMPLATES));
  });

  it("has the server's files, turns dot- into . and drops the .tmpl suffix", async () => {
    // test_templates_are_package_data
    const files = await templateFiles();
    expect(files.has("server/app/main.py")).toBe(true);
    expect(files.has(".github/workflows/ci.yml")).toBe(true);
    expect(files.has(".gitignore")).toBe(true);
    for (const path of files.keys()) {
      expect(path.startsWith("dot-") || path.includes("/dot-"), path).toBe(false);
      expect(path.endsWith(".tmpl") || path.includes("\\") || path.startsWith("+"), path).toBe(false);
    }
    expect(
      text((await appFiles({ name: "x" })).get("forge.app.toml")).startsWith("# How Forge Web hosts X."),
    ).toBe(true);
  });

  it("adds a feature's own files and replaces the base file in its place", async () => {
    const base = [...(await templateFiles()).keys()];
    const paid = await templateFiles({ features: ["payments"] });
    expect([...paid.keys()].slice(0, base.length)).toEqual(base);
    expect([...paid.keys()].slice(base.length)).toEqual([
      "server/app/payments.py",
      "server/migrations/versions/0002_payments.py",
      "server/tests/fake_relay.py",
      "server/tests/test_payments.py",
      "web/src/pages/Payments.test.tsx",
      "web/src/pages/Pricing.tsx",
      "web/src/pages/Purchases.tsx",
    ]);
    expect(paid.get("server/openapi.json")).not.toBe((await templateFiles()).get("server/openapi.json"));
  });

  it("refuses features that do not exist, sorted, before reading anything", async () => {
    // test_feature_blocks (template_files(features=["coffee"]))
    await expect(templateFiles({ features: ["coffee"] })).rejects.toThrow(TemplateError);
    await expect(templateFiles({ features: ["coffee"] })).rejects.toThrow("no such feature: coffee");
    await expect(templateFiles({ features: ["zzz", "payments", "aaa"] })).rejects.toThrow(
      "no such feature: aaa, zzz",
    );
  });

  it("reads the Android and Windows templates, with the Android feature's files", async () => {
    const android = await templateFiles({ kind: "android" });
    expect(android.has("gradlew.bat")).toBe(true);
    expect(android.has(".gitattributes")).toBe(true);
    expect(android.has("gradle/wrapper/gradle-wrapper.jar")).toBe(false); // not a template: copied as bytes
    expect(android.has("app/src/main/java/app/Store.kt")).toBe(false);
    const goods = await templateFiles({ kind: "android", features: ["digital_goods"] });
    expect(goods.has("app/src/main/java/app/Store.kt")).toBe(true);
    const windows = await templateFiles({ kind: "windows", features: ["payments"] });
    expect(windows.has(".config/dotnet-tools.json")).toBe(true);
    expect(windows.has("App/App.ico")).toBe(false); // drawn by icon(), not a template
  });
});

describe("template files of another root", () => {
  let root = "";

  beforeAll(async () => {
    root = await mkdtemp(join(tmpdir(), "forge-u39-templates-"));
    const put = async (relative: string, content: string): Promise<void> => {
      const path = join(root, ...relative.split("/"));
      await mkdir(join(path, ".."), { recursive: true });
      await writeFile(path, content, "utf8");
    };
    await put("kit/b.txt.tmpl", "base b\r\nsecond\rthird\n");
    await put("kit/a.txt.tmpl", "base a\n");
    await put("kit/notes.txt", "not a template\n");
    await put("kit/dot-config/dot-tool.json.tmpl", "{}\n");
    await put("kit/+payments/b.txt.tmpl", "paid b\n");
    await put("kit/+payments/c.txt.tmpl", "paid c\n");
    await mkdir(join(root, "empty"), { recursive: true });
  });

  afterAll(async () => {
    await rm(root, { recursive: true, force: true });
  });

  it("sorts entries, reads line ends as LF and skips files that are not templates", async () => {
    const files = await templateFiles({ kind: "kit", templateRoot: root });
    // sorted by the entry's own name, so dot-config comes after b.txt.tmpl
    expect([...files.entries()]).toEqual([
      ["a.txt", "base a\n"],
      ["b.txt", "base b\nsecond\nthird\n"],
      [".config/.tool.json", "{}\n"],
    ]);
  });

  it("lets a feature replace a file in its place and add its own", async () => {
    const files = await templateFiles({ kind: "kit", features: ["payments"], templateRoot: root });
    expect([...files.entries()]).toEqual([
      ["a.txt", "base a\n"],
      ["b.txt", "paid b\n"],
      [".config/.tool.json", "{}\n"],
      ["c.txt", "paid c\n"],
    ]);
    // a feature without a folder of its own needs only blocks
    const apple = await templateFiles({ kind: "kit", features: ["apple"], templateRoot: root });
    expect([...apple.keys()]).toEqual(["a.txt", "b.txt", ".config/.tool.json"]);
  });

  it("refuses a kind without templates", async () => {
    // Python says this for an empty folder; for a missing one its iterdir() raises a bare FileNotFoundError
    // ("[Errno 2] ..."). The port gives both the same error and text (the request is the same).
    for (const kind of ["x", "empty"]) {
      const found = templateFiles({ kind, templateRoot: root });
      await expect(found).rejects.toThrow(TemplatesNotFoundError);
      await expect(templateFiles({ kind, templateRoot: root })).rejects.toThrow(
        `no templates for '${kind}' in the forge package`,
      );
    }
  });
});
