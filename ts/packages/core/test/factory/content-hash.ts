// Test helper (no tests here): the image hashes of scripts/export_golden_templates.py (png_content_hash,
// ico_content_hash, content_hash), so that a port's PNGs and ICOs match the golden manifests whatever zlib
// build compressed them. CRCs are not hashed; the IDAT data is hashed decompressed.
import { createHash } from "node:crypto";
import { inflateSync } from "node:zlib";

/** The eight bytes every PNG starts with. */
export const PNG_MAGIC = Uint8Array.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);

/** True when the bytes start with the PNG signature. */
export function isPng(data: Uint8Array): boolean {
  return data.length >= 8 && PNG_MAGIC.every((byte, index) => data[index] === byte);
}

/** sha256 over a PNG's chunks (kind + data), the concatenated IDAT data decompressed in place of the IDATs. */
export function pngContentHash(data: Uint8Array): string {
  const bytes = Buffer.from(data.buffer, data.byteOffset, data.byteLength);
  const digest = createHash("sha256");
  let idat: Buffer[] = [];
  let pos = 8;
  while (pos < bytes.length) {
    const length = bytes.readUInt32BE(pos);
    const kind = bytes.subarray(pos + 4, pos + 8);
    const body = bytes.subarray(pos + 8, pos + 8 + length);
    pos += 12 + length;
    if (kind.toString("latin1") === "IDAT") {
      idat.push(body);
      continue;
    }
    if (idat.length > 0) {
      digest.update(Buffer.from("IDAT", "latin1"));
      digest.update(inflateSync(Buffer.concat(idat)));
      idat = [];
    }
    digest.update(kind);
    digest.update(body);
  }
  return digest.digest("hex");
}

/** sha256 over an ICO's header, each entry's first 8 bytes and the content hash of its PNG (or raw image). */
export function icoContentHash(data: Uint8Array): string {
  const bytes = Buffer.from(data.buffer, data.byteOffset, data.byteLength);
  const digest = createHash("sha256");
  digest.update(bytes.subarray(0, 6));
  const count = bytes.readUInt16LE(4);
  for (let n = 0; n < count; n += 1) {
    const row = bytes.subarray(6 + 16 * n, 22 + 16 * n);
    const size = row.readUInt32LE(8);
    const offset = row.readUInt32LE(12);
    const image = bytes.subarray(offset, offset + size);
    digest.update(row.subarray(0, 8));
    digest.update(isPng(image) ? Buffer.from(pngContentHash(image), "latin1") : image);
  }
  return digest.digest("hex");
}

/** The hash an image must match, or null for files the golden manifests compare by their bytes. */
export function contentHash(path: string, data: Uint8Array): string | null {
  if (isPng(data)) {
    return pngContentHash(data);
  }
  if (path.endsWith(".ico")) {
    return icoContentHash(data);
  }
  return null;
}

/** sha256 of bytes, as lowercase hex. */
export function sha256(data: Uint8Array): string {
  return createHash("sha256").update(data).digest("hex");
}

/** The golden manifests' `binary`: not UTF-8, or a NUL byte in it. */
export function isBinary(data: Uint8Array): boolean {
  try {
    new TextDecoder("utf-8", { fatal: true }).decode(data);
  } catch {
    return true;
  }
  return data.includes(0);
}

/** The golden manifests' `crlf`: a CR LF pair anywhere in the bytes. */
export function hasCrlf(data: Uint8Array): boolean {
  return Buffer.from(data.buffer, data.byteOffset, data.byteLength).includes("\r\n");
}

/** The engine's executable rule: the bytes start with `#!`. */
export function startsWithShebang(data: Uint8Array): boolean {
  return data[0] === 0x23 && data[1] === 0x21;
}
