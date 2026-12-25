// Test helper (no tests of its own): checks the bytes of the Apple icons of a quarter of the 256 hues against
// icon-hashes.ts. Compressing all 1792 images takes about ten seconds of processor time with pako, so four test files
// (apple-icons-bytes-1 to -4.test.ts) take 64 hues each and Vitest runs them side by side.
import { createHash } from "node:crypto";
import { describe, expect, it } from "vitest";
import { gradientPng } from "../../src/factory/index.js";
import { readGolden } from "./golden-data.js";
import { ICON_HASHES, ICON_SIZES } from "./icon-hashes.js";

/** A row of icon-colours.json: red, green, blue of the top row, then of the bottom row. */
export type ColourRow = [number, number, number, number, number, number];

const PER_FILE = 64;
const PER_TEST = 8;

/** Python's hash of one hue: sha256 over the PNGs of every size. */
function iconHash([r1, g1, b1, r2, g2, b2]: ColourRow): string {
  const digest = createHash("sha256");
  for (const size of ICON_SIZES) {
    digest.update(gradientPng(size, [r1, g1, b1], [r2, g2, b2]));
  }
  return digest.digest("hex");
}

/** Declares the tests of one quarter (1 to 4) of the hues. */
export function describeIconBytes(quarter: 1 | 2 | 3 | 4): void {
  const colours = readGolden<ColourRow[]>("icon-colours.json");
  const first = (quarter - 1) * PER_FILE;
  const starts = Array.from({ length: PER_FILE / PER_TEST }, (_, n) => first + n * PER_TEST);

  describe(`the icons' bytes are Python's (hues ${first} to ${first + PER_FILE - 1}, all seven sizes)`, () => {
    it.each(starts)("hues from %i on", { timeout: 60_000 }, (start) => {
      const rows = colours.slice(start, start + PER_TEST);
      expect(rows).toHaveLength(PER_TEST);
      expect(rows.map(iconHash)).toEqual(ICON_HASHES.slice(start, start + PER_TEST));
    });
  });
}
