// Test helper (no tests here): reads PNGs chunk by chunk and checks them, for the Windows icon (png-ico.test.ts)
// and the Apple icons (apple-icons.test.ts). Python's png_size in tests/test_windows_template.py and
// tests/test_apple_template.py. The golden content hash has its own reader in content-hash.ts, which mirrors the
// export script.
import { crc32, inflateSync } from "node:zlib";
import { expect } from "vitest";
import { isPng } from "./content-hash.js";

/** A view of bytes with Node's integer readers. */
export function view(data: Uint8Array): Buffer {
  return Buffer.from(data.buffer, data.byteOffset, data.byteLength);
}

/** The chunks of a PNG as [kind, data], checking that each CRC is right and nothing follows the last chunk. */
export function chunks(data: Uint8Array): Array<[string, Buffer]> {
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

/** Width and height of a PNG from its header (test_windows_template.py's png_size). */
export function pngSize(data: Uint8Array): [number, number] {
  const bytes = view(data);
  expect(isPng(data)).toBe(true);
  expect(bytes.subarray(12, 16).toString("latin1")).toBe("IHDR");
  return [bytes.readUInt32BE(16), bytes.readUInt32BE(20)];
}

/** The rows of a whole, opaque 8-bit RGB image (IHDR, one IDAT, IEND), each with its filter byte first
 * (test_apple_template.py's png_size: App Store icons may not have alpha). */
export function opaqueRows(data: Uint8Array): Buffer[] {
  const [width, height] = pngSize(data);
  const found = chunks(data);
  expect(found.map(([kind]) => kind)).toEqual(["IHDR", "IDAT", "IEND"]);
  const header = found[0]?.[1] ?? Buffer.alloc(0);
  expect([...header.subarray(8)], "depth 8, RGB, deflate, no filter method, not interlaced").toEqual([
    8, 2, 0, 0, 0,
  ]);
  const pixels = inflateSync(found[1]?.[1] ?? Buffer.alloc(0));
  const stride = 1 + 3 * width;
  expect(pixels.length).toBe(height * stride);
  return Array.from({ length: height }, (_, y) => pixels.subarray(y * stride, (y + 1) * stride));
}
