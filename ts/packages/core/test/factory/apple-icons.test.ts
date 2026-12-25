// The Apple app's placeholder icon (card U41a): colours, gradient, PNG and asset catalog. Ports
// tests/test_apple_template.py::test_icons_are_opaque_pngs_of_the_sizes_the_catalog_names and checks the colours of
// all 256 hues against contracts/golden/templates/icon-colours.json. The bytes of all 1792 images are checked in
// apple-icons-bytes-1 to -4.test.ts, the golden apps' icons in golden.test.ts. Expected values without a golden file
// come from the Python functions (CPython 3.12.3, zlib 1.3). Expected API: test/factory/API-U41a.md.
import { describe, expect, it } from "vitest";
import { appleFiles, catalogJson, gradientPng, iconFiles, pyRound, rgbOf } from "../../src/factory/index.js";
import { sha256 } from "./content-hash.js";
import { fileOf, readGolden, text } from "./golden-data.js";
import type { ColourRow } from "./icon-bytes.js";
import { ICON_HASHES, ICON_SIZES } from "./icon-hashes.js";
import { opaqueRows, pngSize, view } from "./png.js";

const ICONS = "Shared/Assets.xcassets/AppIcon.appiconset";
const COLOURS = readGolden<ColourRow[]>("icon-colours.json");

/** An image of the app icon's catalog. */
interface CatalogImage {
  readonly filename: string;
  readonly idiom: string;
  readonly platform?: string;
  readonly scale?: string;
  readonly size: string;
}

/** The hue byte Python takes from a Swift name: the first byte of its sha256. */
function hueByte(name: string): number {
  return Number.parseInt(sha256(new TextEncoder().encode(name)).slice(0, 2), 16);
}

describe("pyRound", () => {
  it.each([
    [0, 0],
    [0.5, 0],
    [1.5, 2],
    [2.5, 2],
    [3.5, 4],
    [126.5, 126],
    [127.5, 128],
    [254.5, 254],
    [-1.5, -2],
    [-2.5, -2],
  ])("rounds the tie %f to the even %i, as Python's round does", (value, rounded) => {
    expect(pyRound(value)).toBe(rounded);
  });

  it.each([
    [0.49999999999999994, 0],
    [2.4999, 2],
    [2.5001, 3],
    [254.99999999999997, 255],
    [255, 255],
  ])("rounds %d to the nearest %i", (value, rounded) => {
    expect(pyRound(value)).toBe(rounded);
  });
});

describe("the colours", () => {
  it("are the golden ones for every hue byte", () => {
    expect(COLOURS).toHaveLength(256);
    const found = COLOURS.map((_, byte) => [
      ...rgbOf(byte / 255, 0.45, 0.95),
      ...rgbOf(byte / 255, 0.8, 0.55),
    ]);
    expect(found).toEqual(COLOURS);
  });

  it.each([
    ["Tally", 229],
    ["TallyNotes", 195],
    ["NineLives2", 121],
    ["A", 85],
  ])("of %s come from the first byte of its sha256 (%i)", (name, byte) => {
    expect(hueByte(name)).toBe(byte);
    const rows = opaqueRows(fileOf(iconFiles(name), `${ICONS}/icon-16.png`));
    const found = [...(rows.at(0)?.subarray(1, 4) ?? []), ...(rows.at(-1)?.subarray(1, 4) ?? [])];
    expect(found).toEqual(COLOURS[byte]);
  });
});

describe("gradientPng", () => {
  it("rounds a tie in the middle row to the even value, byte for byte as Python", () => {
    const png = gradientPng(3, [0, 1, 2], [1, 2, 3]);
    expect(opaqueRows(png).map((row) => [...row.subarray(0, 4)])).toEqual([
      [0, 0, 1, 2],
      [0, 0, 2, 2],
      [0, 1, 2, 3],
    ]);
    expect(view(png).toString("hex")).toBe(
      "89504e470d0a1a0a0000000d4948445200000003000000030802000000d94a22e800000016494441547" +
        "8da6360606482220626262862646286200001fb00286dd808300000000049454e44ae426082",
    );
  });

  it("draws a single row in the top colour, without dividing by zero", () => {
    expect(view(gradientPng(1, [1, 2, 3], [9, 9, 9])).toString("hex")).toBe(
      "89504e470d0a1a0a0000000d4948445200000001000000010802000000907753de0000000c494441547" +
        "8da636064620600000e0007e99237d40000000049454e44ae426082",
    );
  });

  it("fades from the top to the bottom colour, one colour per row", () => {
    const rows = opaqueRows(gradientPng(64, [242, 133, 133], [140, 28, 28]));
    for (const [y, row] of rows.entries()) {
      const pixel = [242 - (102 * y) / 63, 133 - (105 * y) / 63, 133 - (105 * y) / 63].map(pyRound);
      const expected = Buffer.from([0, ...Array.from({ length: 64 }, () => pixel).flat()]);
      expect(row.equals(expected), `row ${y}`).toBe(true);
    }
  });
});

describe("the hash table (icon-hashes.ts)", () => {
  it("has a hash per hue; only hue 0 and 255 are the same red", () => {
    expect(ICON_HASHES).toHaveLength(256);
    expect(new Set(ICON_HASHES).size).toBe(255);
    expect(ICON_HASHES[0]).toBe(ICON_HASHES[255]);
    expect(ICON_HASHES.every((hash) => /^[0-9a-f]{64}$/.test(hash))).toBe(true);
  });
});

describe("iconFiles", () => {
  it("has every size once, smallest first by number, and the catalog last", () => {
    expect([...iconFiles("Tally").keys()]).toEqual([
      ...ICON_SIZES.map((size) => `${ICONS}/icon-${size}.png`),
      `${ICONS}/Contents.json`,
    ]);
  });

  it("holds opaque PNGs of the sizes the catalog names", () => {
    // test_icons_are_opaque_pngs_of_the_sizes_the_catalog_names
    const files = appleFiles("Tally", "com.example.tally");
    const catalog = JSON.parse(text(fileOf(files, `${ICONS}/Contents.json`))) as { images: CatalogImage[] };
    const { images } = catalog;
    expect(images).toHaveLength(12);
    expect(new Set(images.map((image) => image.platform ?? image.idiom))).toEqual(
      new Set(["ios", "watchos", "mac"]),
    );
    for (const image of images) {
      const points = Number(image.size.split("x")[0]);
      const pixels = points * Number((image.scale ?? "1x").replace(/x$/, ""));
      const png = fileOf(files, `${ICONS}/${image.filename}`);
      expect(pngSize(png), image.filename).toEqual([pixels, pixels]);
      expect(opaqueRows(png), image.filename).toHaveLength(pixels);
    }
  });
});

describe("catalogJson", () => {
  it("writes only the info without images, with a newline at the end", () => {
    expect(catalogJson([])).toBe('{\n  "info": {\n    "author": "xcode",\n    "version": 1\n  }\n}\n');
  });

  it("writes the images before the info and keeps the order of their keys", () => {
    expect(catalogJson([{ size: "16x16", filename: "a.png" }, { idiom: "mac" }])).toBe(
      `${[
        "{",
        '  "images": [',
        "    {",
        '      "size": "16x16",',
        '      "filename": "a.png"',
        "    },",
        "    {",
        '      "idiom": "mac"',
        "    }",
        "  ],",
        '  "info": {',
        '    "author": "xcode",',
        '    "version": 1',
        "  }",
        "}",
      ].join("\n")}\n`,
    );
  });
});
