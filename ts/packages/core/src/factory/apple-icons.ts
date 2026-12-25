// The placeholder icon of an Apple app (Python: apple_template.py): a gradient in a colour of its own per name, in
// every size the asset catalog names, drawn here so that no binary file sits in the sources.
import { createHash } from "node:crypto";
import { deflate } from "pako";
import { encodePng } from "./png-ico.js";

/** A colour: red, green and blue, 0 to 255. */
export type Rgb = readonly [number, number, number];

/** The folder of the app's icon set, below the app. */
export const APPLE_ICON_SET = "Shared/Assets.xcassets/AppIcon.appiconset";
const STORE_SIZE = 1024; // the one image iOS and watchOS take; Xcode scales it
// Points and scale of every image of a Mac icon.
const MAC_ICONS = [
  [16, 1],
  [16, 2],
  [32, 1],
  [32, 2],
  [128, 1],
  [128, 2],
  [256, 1],
  [256, 2],
  [512, 1],
  [512, 2],
] as const;

/** The nearest whole number, a tie to the even one, as Python's `round()` (Math.round takes ties up). */
export function pyRound(value: number): number {
  const below = Math.floor(value);
  const rest = value - below;
  if (rest === 0.5) {
    return below % 2 === 0 ? below : below + 1;
  }
  return rest < 0.5 ? below : below + 1;
}

/** The colour of a hue, saturation and value from 0 to 1. */
export function rgbOf(hue: number, saturation: number, value: number): Rgb {
  const [red, green, blue] = hsvToRgb(hue, saturation, value);
  return [pyRound(red * 255), pyRound(green * 255), pyRound(blue * 255)];
}

/** Python's colorsys.hsv_to_rgb, its operations in the same order so that every float is the same. */
function hsvToRgb(h: number, s: number, v: number): Rgb {
  const sector = Math.trunc(h * 6);
  const f = h * 6 - sector;
  const p = v * (1 - s);
  const q = v * (1 - s * f);
  const t = v * (1 - s * (1 - f));
  switch (sector % 6) {
    case 0:
      return [v, t, p];
    case 1:
      return [q, v, p];
    case 2:
      return [p, v, t];
    case 3:
      return [p, q, v];
    case 4:
      return [t, p, v];
    default:
      return [v, p, q];
  }
}

/** A square, opaque RGB PNG fading from `top` to `bottom` (App Store icons have no alpha). */
export function gradientPng(size: number, top: Rgb, bottom: Rgb): Uint8Array {
  const stride = 1 + 3 * size; // filter type 0, then the row's pixels
  const rows = new Uint8Array(size * stride);
  for (let y = 0; y < size; y += 1) {
    const share = y / Math.max(size - 1, 1);
    const mix = (a: number, b: number): number => pyRound(a + (b - a) * share);
    const pixel = [mix(top[0], bottom[0]), mix(top[1], bottom[1]), mix(top[2], bottom[2])];
    for (let x = 0; x < size; x += 1) {
      rows.set(pixel, y * stride + 1 + 3 * x);
    }
  }
  // pako, not node:zlib: Node's zlib finds other matches than Python's from 128 pixels on, and which ones depends on
  // the processor; pako is a plain port of zlib and gives Python's bytes everywhere.
  return encodePng(size, size, rows, (data) => deflate(data, { level: 9 }));
}

/** The icon of an app in every size needed and its asset catalog, by path below the app. */
export function iconFiles(name: string): Map<string, Uint8Array> {
  const hue = (createHash("sha256").update(name, "utf8").digest()[0] ?? 0) / 255;
  const top = rgbOf(hue, 0.45, 0.95);
  const bottom = rgbOf(hue, 0.8, 0.55);
  const sizes = new Set([STORE_SIZE, ...MAC_ICONS.map(([points, scale]) => points * scale)]);
  const files = new Map<string, Uint8Array>();
  for (const size of [...sizes].sort((a, b) => a - b)) {
    files.set(`${APPLE_ICON_SET}/icon-${size}.png`, gradientPng(size, top, bottom));
  }
  files.set(`${APPLE_ICON_SET}/Contents.json`, new TextEncoder().encode(catalogJson(iconImages())));
  return files;
}

/** The images of the icon's asset catalog: one for iOS, one for watchOS, ten for the Mac. */
function iconImages(): Array<Record<string, string>> {
  const store = ["ios", "watchos"].map((platform) => ({
    filename: `icon-${STORE_SIZE}.png`,
    idiom: "universal",
    platform,
    size: `${STORE_SIZE}x${STORE_SIZE}`,
  }));
  const mac = MAC_ICONS.map(([points, scale]) => ({
    filename: `icon-${points * scale}.png`,
    idiom: "mac",
    scale: `${scale}x`,
    size: `${points}x${points}`,
  }));
  return [...store, ...mac];
}

/** An asset catalog's Contents.json (with `images` for an image set). */
export function catalogJson(images: ReadonlyArray<Readonly<Record<string, string>>>): string {
  const info = { author: "xcode", version: 1 };
  return `${JSON.stringify(images.length > 0 ? { images, info } : { info }, null, 2)}\n`;
}
