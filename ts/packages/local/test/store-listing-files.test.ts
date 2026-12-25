// The files of the store listing (card U41c; Python: apple_listing.save_listing and apple_flow.save_screen). They are
// written into the project, where sandboxed commands can plant links, so both go through writeBelow, which only
// @forge/local has: hence these tests are here and not next to the models' in packages/core/test/factory. Ports the
// file part of tests/test_apple_listing.py::test_after_the_approval_forge_drafts_the_listing_and_has_it_reviewed and
// the screenshots' names of test_apple_pipeline.py. Expected API: packages/core/test/factory/API-U41c.md.
import {
  chmodSync,
  existsSync,
  linkSync,
  lstatSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { type ApplePlatform, type AppleScreen, LISTING, ListingDraft, StoreListing } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { saveListing, saveScreen } from "../src/apple/store-files.js";
import * as local from "../src/index.js";
import { canSymlink } from "./support/links.js";
import { makeRoot, removeRoot } from "./support/processes.js";

const WINDOWS = process.platform === "win32";
const LINKS = canSymlink();
const GOLDEN = JSON.parse(
  readFileSync(
    fileURLToPath(new URL("../../../../contracts/golden/apple/listing.json", import.meta.url)),
    "utf8",
  ),
) as { valid: { name: string; input: unknown; listing_json: string }[] };
const TALLY = StoreListing.parse({
  name: "Tally",
  description: "Count things.",
  primary_category: "UTILITIES",
});
// The first bytes of a PNG: not valid UTF-8, so a text conversion on the way would change them
const PNG = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0xff, 0xfe, 0x80]);

let home = "";
let root = "";
let outside = "";

/** A path in the project by its POSIX name. */
function at(rel: string): string {
  return join(root, ...rel.split("/"));
}

/** A screenshot of the app. */
function screen(platform: string, dark = false, dataB64 = PNG.toString("base64")): AppleScreen {
  return {
    platform: platform as ApplePlatform,
    device: "a device",
    dark,
    image: { type: "image", media_type: "image/png", data_b64: dataB64 },
  };
}

beforeEach(() => {
  home = makeRoot("forge-store-");
  root = join(home, "project");
  outside = join(home, "outside");
  mkdirSync(root);
  mkdirSync(outside);
});

afterEach(() => {
  removeRoot(home);
});

describe("the package entry", () => {
  it("exports both writers from @forge/local", () => {
    expect(local.saveListing).toBe(saveListing);
    expect(local.saveScreen).toBe(saveScreen);
  });
});

describe("saveListing", () => {
  it("makes the folders and writes the listing, which reads back with the URLs left to the user", async () => {
    // test_after_the_approval_forge_drafts_the_listing_and_has_it_reviewed
    const draft = ListingDraft.parse({ ...TALLY, support_url: "https://made-up.example/support" });
    await saveListing(root, StoreListing.parse(draft));
    expect(LISTING).toBe(".forge/out/apple/listing.json");
    const saved = StoreListing.parse(JSON.parse(readFileSync(at(LISTING), "utf8")));
    expect(saved.name).toBe("Tally");
    expect(saved.support_url).toBe(""); // never invented
  });

  it("writes the same bytes as Python for every golden listing", async () => {
    expect(GOLDEN.valid).toHaveLength(39);
    for (const { name, input, listing_json } of GOLDEN.valid) {
      await saveListing(root, StoreListing.parse(input));
      expect(readFileSync(at(LISTING)).equals(Buffer.from(listing_json, "utf8")), name).toBe(true);
    }
    expect(readdirSync(at(".forge/out/apple"))).toEqual(["listing.json"]); // no temp file left
  });

  it("replaces the old file instead of writing into it", async () => {
    // a second name of the old file still has the old text, so a reader never sees half a listing
    mkdirSync(at(".forge/out/apple"), { recursive: true });
    writeFileSync(at(LISTING), "old", "utf8");
    linkSync(at(LISTING), join(home, "second-name.json"));
    await saveListing(root, TALLY);
    expect(readFileSync(join(home, "second-name.json"), "utf8")).toBe("old");
    expect(JSON.parse(readFileSync(at(LISTING), "utf8"))).toEqual(TALLY);
  });

  it.skipIf(WINDOWS)("keeps the old file's mode (Windows has none)", async () => {
    await saveListing(root, TALLY);
    chmodSync(at(LISTING), 0o600);
    await saveListing(root, TALLY);
    expect(statSync(at(LISTING)).mode & 0o777).toBe(0o600);
  });
});

describe("saveScreen", () => {
  it("saves each screenshot under its platform and mode", async () => {
    // the seven pictures of test_apple_pipeline.py's run, plus the watch's light one
    const platforms = ["ios", "ipados", "macos", "watchos"];
    for (const platform of platforms) {
      for (const dark of [false, true]) {
        const data = Buffer.concat([PNG, Buffer.from(`${platform} ${dark}`, "utf8")]);
        await saveScreen(root, screen(platform, dark, data.toString("base64")));
      }
    }
    expect(readdirSync(at(".forge/out/apple")).sort()).toEqual(
      platforms.flatMap((platform) => [`${platform}-dark.png`, `${platform}-light.png`]),
    );
    const watch = readFileSync(at(".forge/out/apple/watchos-dark.png"));
    expect(watch.equals(Buffer.concat([PNG, Buffer.from("watchos true", "utf8")]))).toBe(true);
  });

  it("replaces the last picture and leaves the listing alone", async () => {
    await saveListing(root, TALLY);
    await saveScreen(
      root,
      screen("ios", true, Buffer.from("old, and longer than the new one").toString("base64")),
    );
    await saveScreen(root, screen("ios", true));
    expect(readFileSync(at(".forge/out/apple/ios-dark.png")).equals(PNG)).toBe(true);
    expect(readdirSync(at(".forge/out/apple")).sort()).toEqual(["ios-dark.png", "listing.json"]);
  });

  it("decodes base64 with line breaks, as Python does", async () => {
    const wrapped = PNG.toString("base64").replace(/.{4}/g, "$&\n");
    await saveScreen(root, screen("macos", false, wrapped));
    expect(readFileSync(at(".forge/out/apple/macos-light.png")).equals(PNG)).toBe(true);
  });

  it.each([
    ["../../../../outside/evil"],
    ["ios/../../../../../outside/evil"],
    ["../app/desktop"],
    ["tvos"],
    [""],
  ])("refuses the platform %j and makes nothing", async (platform) => {
    await expect(saveScreen(root, screen(platform))).rejects.toThrow();
    expect(readdirSync(root)).toEqual([]);
    expect(readdirSync(outside)).toEqual([]);
  });
});

describe.skipIf(!LINKS)("planted links (skipped where links cannot be made)", () => {
  const WRITERS = [
    { name: "saveListing", file: "listing.json", save: () => saveListing(root, TALLY) },
    { name: "saveScreen", file: "ios-light.png", save: () => saveScreen(root, screen("ios")) },
  ];
  const FOLDERS = [".forge", ".forge/out", ".forge/out/apple"];

  it.each(WRITERS.flatMap((writer) => FOLDERS.map((folder) => ({ ...writer, folder }))))(
    "$name never writes through $folder",
    async ({ folder, save }) => {
      mkdirSync(join(at(folder), ".."), { recursive: true });
      symlinkSync(outside, at(folder), "dir");
      await expect(save()).rejects.toBeInstanceOf(local.LinkError);
      expect(readdirSync(outside)).toEqual([]);
      expect(lstatSync(at(folder)).isSymbolicLink()).toBe(true);
    },
  );

  it.each(WRITERS)("$name replaces a link in the file's place, never its target", async ({ file, save }) => {
    const target = join(outside, "secret.txt");
    writeFileSync(target, "secret", "utf8");
    mkdirSync(at(".forge/out/apple"), { recursive: true });
    const path = at(`.forge/out/apple/${file}`);
    symlinkSync(target, path, "file");
    await save();
    expect(readFileSync(target, "utf8")).toBe("secret");
    expect(lstatSync(path).isFile()).toBe(true);
  });

  it.each(WRITERS)("$name makes nothing where a dangling link points", async ({ file, save }) => {
    const target = join(outside, "not-there");
    mkdirSync(at(".forge/out/apple"), { recursive: true });
    symlinkSync(target, at(`.forge/out/apple/${file}`), "file");
    await save();
    expect(existsSync(target)).toBe(false);
    expect(lstatSync(at(`.forge/out/apple/${file}`)).isFile()).toBe(true);
  });
});
