// Writing a product to disk (card U39): writeApp's refusals from contracts/golden/templates/rejections.json
// (write_app), the executable bit on scripts, CRLF only in batch files, and the hook for the Apple app, whose default
// is the real one (U41a).
// Ports the writeApp parts of tests/test_app_template.py::test_new_refuses_a_folder_in_use_and_a_bad_name and
// the file checks of test_forge_app_new_android / test_forge_app_new_windows (their CLI part has no TS CLI yet;
// writeApp is what `forge app new` calls). Expected API: test/factory/API.md and API-U41a.md.
import { mkdir, mkdtemp, readFile, rm, stat, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, relative, sep } from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import {
  type AppleApp,
  appFiles,
  appleApp,
  FolderNotEmptyError,
  loadManifest,
  nameProblem,
  TemplateError,
  writeApp,
} from "../../src/factory/index.js";
import { startsWithShebang } from "./content-hash.js";
import { fileOf, type Rejections, readGolden, text } from "./golden-data.js";

const ON_WINDOWS = process.platform === "win32";
const REJECTIONS = readGolden<Rejections>("rejections.json").write_app;
const ERRORS: Record<string, new (...args: never[]) => Error> = {
  ValueError: TemplateError,
  FileExistsError: FolderNotEmptyError,
};
/** The features each golden refusal asks for (scripts/export_golden_templates.py, rejections()). */
const FEATURES_OF: Record<string, string[]> = {
  unknown_feature: ["nope"],
  unknown_features_sorted: ["zzz", "aaa"],
  folder_not_empty: [],
};

let home = "";

beforeEach(async () => {
  home = await mkdtemp(join(tmpdir(), "forge-u39-write-"));
});

afterEach(async () => {
  await rm(home, { recursive: true, force: true });
});

describe("refusals (rejections.json, write_app)", () => {
  it("has the three golden cases", () => {
    expect(REJECTIONS.map((rejection) => rejection.case)).toEqual(Object.keys(FEATURES_OF));
  });

  it.each(REJECTIONS)("$case: $error $message", async ({ case: label, error, message }) => {
    const root = join(home, "product");
    if (label === "folder_not_empty") {
      await mkdir(root);
      await writeFile(join(root, "x.txt"), "x", "utf8");
    }
    const written = writeApp(root, { name: "tally-notes", title: null, features: FEATURES_OF[label] ?? [] });
    const expected = ERRORS[error];
    if (expected === undefined) {
      throw new Error(`no TypeScript error for ${error}`);
    }
    await expect(written).rejects.toThrow(expected);
    await expect(
      writeApp(root, { name: "tally-notes", features: FEATURES_OF[label] ?? [] }).catch((thrown: Error) =>
        thrown.message.replaceAll(root, "<folder>"),
      ),
    ).resolves.toBe(message);
  });

  it("leaves a folder in use as it was", async () => {
    // test_new_refuses_a_folder_in_use_and_a_bad_name (write_app part; the CLI's name check is nameProblem)
    const taken = join(home, "taken");
    await mkdir(taken);
    await writeFile(join(taken, "file.txt"), "mine", "utf8");
    await expect(writeApp(taken, { name: "taken" })).rejects.toThrow(FolderNotEmptyError);
    expect(await readFile(join(taken, "file.txt"), "utf8")).toBe("mine");
    expect(nameProblem("Bad_Name")).toBeTruthy();
  });
});

describe("writing", () => {
  it("writes every file of appFiles into a missing folder and returns their paths", async () => {
    const root = join(home, "shop");
    const written = await writeApp(root, { name: "shop", features: ["android"] });
    const files = await appFiles({ name: "shop", features: ["android"] });
    expect(written.map((path) => relative(root, path).split(sep).join("/"))).toEqual([...files.keys()]);
    for (const [path, data] of files) {
      expect(Buffer.compare(await readFile(join(root, ...path.split("/"))), Buffer.from(data)), path).toBe(0);
    }
  });

  it("writes into an empty folder", async () => {
    const root = join(home, "empty");
    await mkdir(root);
    const written = await writeApp(root, { name: "empty" });
    expect(written.length).toBeGreaterThan(30);
  });

  it("writes an Android app with its wrapper script and the clients in the manifest", async () => {
    // test_forge_app_new_android, without the CLI
    const shop = join(home, "shop");
    await writeApp(shop, { name: "shop", features: ["android"] });
    expect(await readFile(join(shop, "forge.app.toml"), "utf8")).toContain('clients = ["web", "android"]');
    expect((await stat(join(shop, "android", "gradlew"))).isFile()).toBe(true);
    const manifest = await loadManifest(shop);
    expect(Array.isArray(manifest) ? manifest : manifest.clients).toEqual(["web", "android"]);
  });

  it("writes a Windows app with its icon and LF project files", async () => {
    // test_forge_app_new_windows, without the CLI
    const shop = join(home, "shop");
    await writeApp(shop, { name: "shop", features: ["windows"] });
    expect(await readFile(join(shop, "forge.app.toml"), "utf8")).toContain('clients = ["web", "windows"]');
    expect((await stat(join(shop, "windows", "App", "App.csproj"))).isFile()).toBe(true);
    const ico = await readFile(join(shop, "windows", "App", "App.ico"));
    expect(ico.subarray(0, 4).toString("hex")).toBe("00000100");
    expect((await readFile(join(shop, "windows", "App.slnx"), "latin1")).includes("\r\n")).toBe(false);
  });

  it.skipIf(ON_WINDOWS)("makes exactly the files that start with #! executable (POSIX)", async () => {
    // test_forge_app_new_android: gradlew.stat().st_mode & 0o100
    const shop = join(home, "shop");
    const written = await writeApp(shop, { name: "shop", features: ["android", "windows", "payments"] });
    const scripts: string[] = [];
    for (const path of written) {
      const data = await readFile(path);
      const mode = (await stat(path)).mode;
      const label = relative(shop, path).split(sep).join("/");
      expect({ label, executable: (mode & 0o111) !== 0 }).toEqual({
        label,
        executable: startsWithShebang(data),
      });
      if (startsWithShebang(data)) {
        expect(mode & 0o111, label).toBe(0o111);
        scripts.push(label);
      }
    }
    expect(scripts).toEqual(["android/gradlew"]);
  });

  it("writes CRLF only into the batch file", async () => {
    const shop = join(home, "shop");
    const written = await writeApp(shop, { name: "shop", features: ["android", "windows"] });
    const crlf: string[] = [];
    for (const path of written) {
      if ((await readFile(path)).includes("\r\n") && !path.endsWith(".ico") && !path.endsWith(".jar")) {
        crlf.push(relative(shop, path).split(sep).join("/"));
      }
    }
    expect(crlf).toEqual(["android/gradlew.bat"]);
  });
});

describe("the Apple app's hook", () => {
  /** A stand-in for apple_app that records its call and returns two files, one of them a script. */
  function fakeApple(calls: unknown[][]): AppleApp {
    return (name, title, snapshot, features, appsDomain) => {
      calls.push([name, title, Buffer.from(snapshot).toString("utf8"), [...features], appsDomain]);
      return new Map([
        ["apple/project.yml", new TextEncoder().encode("name: x\n")],
        ["apple/generate-api.sh", new TextEncoder().encode("#!/bin/sh\necho\n")],
      ]);
    };
  }

  it("is called once with the product, its API snapshot and the features, and adds its files", async () => {
    const calls: unknown[][] = [];
    const files = await appFiles({
      name: "shop",
      title: "My Shop",
      features: ["payments", "apple"],
      appsDomain: "apps.test",
      appleApp: fakeApple(calls),
    });
    const snapshot = text(fileOf(files, "server/openapi.json"));
    expect(calls).toEqual([["shop", "My Shop", snapshot, ["payments", "apple"], "apps.test"]]);
    expect(text(fileOf(files, "apple/project.yml"))).toBe("name: x\n");
    expect(text(fileOf(files, "forge.app.toml"))).toContain('clients = ["web", "apple"]');
    const keys = [...files.keys()];
    expect(keys.indexOf("apple/project.yml")).toBeGreaterThan(keys.indexOf("server/openapi.json"));
  });

  it("is not called without the apple feature", async () => {
    const calls: unknown[][] = [];
    const files = await appFiles({ name: "shop", features: ["android"], appleApp: fakeApple(calls) });
    expect(calls).toEqual([]);
    expect([...files.keys()].filter((path) => path.startsWith("apple/"))).toEqual([]);
  });

  it("puts the Apple files before the Android and Windows ones, as Python's dict does", async () => {
    const files = await appFiles({
      name: "shop",
      features: ["windows", "android", "apple"],
      appleApp: fakeApple([]),
    });
    const tops = [...new Set([...files.keys()].map((path) => path.split("/")[0]))];
    const apps = tops.filter((top) => top === "apple" || top === "android" || top === "windows");
    expect(apps).toEqual(["apple", "android", "windows"]);
  });

  it.skipIf(ON_WINDOWS)("lets writeApp make its scripts executable too (POSIX)", async () => {
    const shop = join(home, "shop");
    await writeApp(shop, { name: "shop", features: ["apple"], appleApp: fakeApple([]) });
    expect((await stat(join(shop, "apple", "generate-api.sh"))).mode & 0o111).toBe(0o111);
    expect((await stat(join(shop, "apple", "project.yml"))).mode & 0o111).toBe(0);
  });

  it("is the real Apple app when none is given", async () => {
    const options = {
      name: "tally-notes",
      title: "My Notes",
      features: ["payments", "apple", "digital_goods"],
      appsDomain: "apps.test",
    };
    const files = await appFiles(options);
    const snapshot = fileOf(files, "server/openapi.json");
    const expected = await appleApp("tally-notes", "My Notes", snapshot, options.features, "apps.test");
    const found = [...files].filter(([path]) => path.startsWith("apple/"));
    expect(found.map(([path]) => path)).toEqual([...expected.keys()]);
    for (const [path, data] of found) {
      expect(Buffer.compare(Buffer.from(data), Buffer.from(fileOf(expected, path))), path).toBe(0);
    }
    expect(files.has("apple/Shared/MyNotesApp.swift")).toBe(true);
  });

  it("may also be given as undefined, which is the real one too", async () => {
    const files = await appFiles({ name: "shop", features: ["apple"], appleApp: undefined });
    expect(text(fileOf(files, "apple/project.yml"))).toContain("\nname: Shop\n");
  });

  it.skipIf(ON_WINDOWS)(
    "makes exactly generate-api.sh of the real Apple app executable (POSIX)",
    async () => {
      const shop = join(home, "shop");
      const scripts: string[] = [];
      for (const path of await writeApp(shop, { name: "shop", features: ["apple"] })) {
        if (((await stat(path)).mode & 0o111) !== 0) {
          scripts.push(relative(shop, path).split(sep).join("/"));
        }
      }
      expect(scripts).toEqual(["apple/generate-api.sh"]);
    },
  );
});
