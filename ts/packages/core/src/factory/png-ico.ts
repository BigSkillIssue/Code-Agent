// The Windows app's icon (Python: windows_template.py): plain PNGs of one colour in an ICO, drawn here without a
// library, so that no binary file sits in the templates. Its PNG encoder also writes the Apple icons, which bring
// their own compression.
import { crc32, deflateSync } from "node:zlib";

/** The icon's blue, until the maker draws their own. */
export const COLOUR = [0x25, 0x63, 0xeb] as const;
/** What Explorer, the taskbar and the installer show. */
export const ICON_SIZES = [16, 24, 32, 48, 256] as const;
const PNG_MAGIC = Uint8Array.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);

/** One PNG chunk: its length, kind (four ASCII letters), data and checksum. */
export function chunk(kind: string, data: Uint8Array): Uint8Array {
  const out = Buffer.alloc(12 + data.length);
  out.writeUInt32BE(data.length, 0);
  out.write(kind, 4, 4, "latin1");
  out.set(data, 8);
  out.writeUInt32BE(crc32(out.subarray(4, 8 + data.length)), 8 + data.length);
  return out;
}

/** An RGB PNG, 8 bits per channel; `rows` hold a filter byte and the pixels each, `compress` makes zlib data. */
export function encodePng(
  width: number,
  height: number,
  rows: Uint8Array,
  compress: (data: Uint8Array) => Uint8Array,
): Uint8Array {
  const header = Buffer.alloc(13);
  header.writeUInt32BE(width, 0);
  header.writeUInt32BE(height, 4);
  header.set([8, 2, 0, 0, 0], 8); // bit depth, colour type RGB, compression, filter, interlace
  return Buffer.concat([
    PNG_MAGIC,
    chunk("IHDR", header),
    chunk("IDAT", compress(rows)),
    chunk("IEND", new Uint8Array()),
  ]);
}

/** A PNG of one colour (RGB, 8 bits per channel). */
export function logo(width: number, height: number): Uint8Array {
  const row = Buffer.alloc(1 + 3 * width); // filter type 0, then the row's pixels
  for (let x = 0; x < width; x += 1) {
    row.set(COLOUR, 1 + 3 * x);
  }
  const rows = Buffer.concat(Array.from({ length: height }, () => row));
  // Level 9 as Python's zlib.compress(data, 9), so the bytes match Python's on the same zlib.
  return encodePng(width, height, rows, (data) => deflateSync(data, { level: 9 }));
}

/** The app's icon: an ICO with one PNG per size (Windows reads PNGs in icons). */
export function icon(): Uint8Array {
  const images = ICON_SIZES.map((size) => logo(size, size));
  const head = Buffer.alloc(6 + 16 * images.length);
  head.writeUInt16LE(0, 0);
  head.writeUInt16LE(1, 2); // type 1: an icon
  head.writeUInt16LE(images.length, 4);
  let offset = head.length;
  images.forEach((image, index) => {
    const size = ICON_SIZES[index] ?? 0;
    const at = 6 + 16 * index;
    // width and height 0 mean 256; no palette; one plane, 24 bits per pixel; where the image is
    head.set([size % 256, size % 256, 0, 0], at);
    head.writeUInt16LE(1, at + 4);
    head.writeUInt16LE(24, at + 6);
    head.writeUInt32LE(image.length, at + 8);
    head.writeUInt32LE(offset, at + 12);
    offset += image.length;
  });
  return Buffer.concat([head, ...images]);
}
