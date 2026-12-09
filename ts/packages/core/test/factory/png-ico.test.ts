// The Windows app's icon (card U39): plain one-colour PNGs in an ICO, drawn without a library
// (src/forge/windows_template.py: chunk, logo, icon). Ports the icon part of tests/test_windows_template.py
// (png_size, icon_sizes) and checks the icon against the golden manifests: the content hash always (the binding
// check, decision 7), the bytes of Python's zlib only on Linux, the reference platform.
import { crc32, inflateSync } from "node:zlib";
import { describe, expect, it } from "vitest";
import { chunk, icon, logo } from "../../src/factory/index.js";
import { icoContentHash, isPng, PNG_MAGIC, sha256 } from "./content-hash.js";
import { type GoldenManifest, readGolden } from "./golden-data.js";

const ICON_SIZES = [16, 24, 32, 48, 256];
const COLOUR = [0x25, 0x63, 0xeb];
const ON_LINUX = process.platform === "linux";

/** A view of bytes with Node's integer readers. */
function view(data: Uint8Array): Buffer {
  return Buffer.from(data.buffer, data.byteOffset, data.byteLength);
}

/** The chunks of a PNG as [kind, data, crc], checking that each CRC is right. */
function chunks(data: Uint8Array): Array<[string, Buffer]> {
  const bytes = view(data);
  const found: Array<[string, Buffer]> = [];
  let pos = 8;
  while (pos < bytes.length) {
    const length = bytes.readUInt32BE(pos);
    const kind = bytes.subarray(pos + 4, pos + 8);
    const body = bytes.subarray(pos + 8, pos + 8 + length);
    expect(bytes.readUInt32BE(pos + 8 + length), `crc of ${kind.toString("latin1")}`).toBe(
      crc32(Buffer.concat([kind, body])),
    );
    found.push([kind.toString("latin1"), body]);
    pos += 12 + length;
  }
  expect(pos).toBe(bytes.length);
  return found;
}

/** Width and height of a PNG (test_windows_template.py's png_size). */
function pngSize(data: Uint8Array): [number, number] {
  const bytes = view(data);
  expect(isPng(data)).toBe(true);
  expect(bytes.subarray(12, 16).toString("latin1")).toBe("IHDR");
  return [bytes.readUInt32BE(16), bytes.readUInt32BE(20)];
}

/** The sizes of the PNGs in an ICO, checked against its directory (test_windows_template.py's icon_sizes). */
function iconSizes(data: Uint8Array): Array<[number, number]> {
  const bytes = view(data);
  expect([bytes.readUInt16LE(0), bytes.readUInt16LE(2)]).toEqual([0, 1]);
  const count = bytes.readUInt16LE(4);
  const sizes: Array<[number, number]> = [];
  for (let index = 0; index < count; index += 1) {
    const at = 6 + 16 * index;
    const [width, height] = [bytes.readUInt8(at), bytes.readUInt8(at + 1)];
    const [planes, bits] = [bytes.readUInt16LE(at + 4), bytes.readUInt16LE(at + 6)];
    const [length, offset] = [bytes.readUInt32LE(at + 8), bytes.readUInt32LE(at + 12)];
    const found = pngSize(bytes.subarray(offset, offset + length));
    expect(found).toEqual([width || 256, height || 256]);
    expect([planes, bits]).toEqual([1, 24]);
    sizes.push(found);
  }
  return sizes;
}

describe("chunk", () => {
  it("writes length, kind, data and CRC", () => {
    expect(view(chunk("IEND", new Uint8Array())).toString("hex")).toBe("0000000049454e44ae426082");
    const data = Uint8Array.from([1, 2, 3]);
    const expected = Buffer.alloc(15);
    expected.writeUInt32BE(3, 0);
    expected.write("abcd", 4, "latin1");
    expected.set(data, 8);
    expected.writeUInt32BE(crc32(Buffer.from([0x61, 0x62, 0x63, 0x64, 1, 2, 3])), 11);
    expect(view(chunk("abcd", data))).toEqual(expected);
  });
});

describe("logo", () => {
  it.each([
    [16, 16],
    [3, 2],
    [256, 256],
  ])("draws a %ix%i PNG of one colour: IHDR, one IDAT, IEND", (width, height) => {
    const png = logo(width, height);
    expect(view(png).subarray(0, 8)).toEqual(Buffer.from(PNG_MAGIC));
    const found = chunks(png);
    expect(found.map(([kind]) => kind)).toEqual(["IHDR", "IDAT", "IEND"]);
    const header = Buffer.alloc(13);
    header.writeUInt32BE(width, 0);
    header.writeUInt32BE(height, 4);
    header.set([8, 2, 0, 0, 0], 8);
    expect(found[0]?.[1]).toEqual(header);
    const row = Buffer.from([0, ...Array.from({ length: width }, () => COLOUR).flat()]);
    expect(inflateSync(found[1]?.[1] ?? Buffer.alloc(0))).toEqual(Buffer.concat(Array(height).fill(row)));
    expect(found[2]?.[1]).toHaveLength(0);
    expect(pngSize(png)).toEqual([width, height]);
  });

  it("compresses with zlib level 9 (header 78 DA)", () => {
    const idat = chunks(logo(16, 16))[1]?.[1] ?? Buffer.alloc(0);
    expect(idat.subarray(0, 2).toString("hex")).toBe("78da");
  });

  it.skipIf(!ON_LINUX)("has the IDAT lengths of Python's zlib on Linux (22, 31, 42, 58, 512)", () => {
    const lengths = ICON_SIZES.map((size) => chunks(logo(size, size))[1]?.[1].length);
    expect(lengths).toEqual([22, 31, 42, 58, 512]);
  });
});

describe("icon", () => {
  it("holds one PNG per size, in order, right after the directory", () => {
    // test_the_app_is_downloaded_from_the_website_not_from_a_store (icon part)
    const data = icon();
    expect(iconSizes(data)).toEqual(ICON_SIZES.map((size) => [size, size]));
    const bytes = view(data);
    expect(bytes.subarray(0, 6).toString("hex")).toBe("000001000500");
    let offset = 6 + 16 * ICON_SIZES.length;
    ICON_SIZES.forEach((size, index) => {
      const at = 6 + 16 * index;
      expect(bytes.subarray(at, at + 4).toString("hex"), `entry ${size}`).toBe(
        Buffer.from([size % 256, size % 256, 0, 0]).toString("hex"),
      );
      const length = bytes.readUInt32LE(at + 8);
      expect(bytes.readUInt32LE(at + 12), `offset of ${size}`).toBe(offset);
      expect(view(bytes.subarray(offset, offset + length))).toEqual(view(logo(size, size)));
      offset += length;
    });
    expect(offset).toBe(bytes.length);
  });

  it("matches the golden icon's content hash", () => {
    const golden = readGolden<GoldenManifest>("manifests/fullstack/windows.json");
    const entry = golden.files.find((file) => file.path === "windows/App/App.ico");
    expect(entry?.content_sha256).toBe("b184aebe09f20b23f25df7fa0676cf12fdfb793a563f12e83dadc0ca465bc76b");
    expect(icoContentHash(icon())).toBe(entry?.content_sha256);
  });

  it.skipIf(!ON_LINUX)("is byte for byte Python's icon on Linux, the reference platform", () => {
    const data = icon();
    expect(data.length).toBe(1036);
    expect(sha256(data)).toBe("06dbbec3d2f6175660d7a7ffa4d6d5ebb369d3edac369dd63bf4b1936b1b69a6");
  });
});
