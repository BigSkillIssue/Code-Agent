# API of the Apple part of `ts/packages/core/src/factory/` (card U41a), as the tests in this folder use it

Extends `API.md` (U39). Everything is exported from `../../src/factory/index.js`. Python is `src/forge/apple_template.py`,
`apple_client.py` and `apple_app` in `app_template.py`; every text is Python's, character for character. Names,
sizes and the split into files are from `docs/umbau/u41a-port-note.md`, sections 2 and 5.

```ts
// names.ts
export function swiftNameOf(title: string): string;
//   "Tally Notes" -> "TallyNotes", "iOS Notes" -> "IosNotes", "9 Lives" -> "App9Lives", "" -> "App"; words split at
//   spaces and dashes, Python's capitalize per word, cut at 30, "App" in front of a non-letter, cut at 30 again.
//   ASCII only: other titles are refused by titleProblem before, their result is left open.

// apple-icons.ts (pako, level 9; not node:zlib)
export type Rgb = readonly [number, number, number];
export function pyRound(value: number): number; // ties to even: 0.5 -> 0, 1.5 -> 2, 2.5 -> 2
export function rgbOf(hue: number, saturation: number, value: number): Rgb; // Python's rgb()
export function gradientPng(size: number, top: Rgb, bottom: Rgb): Uint8Array; // IHDR, one IDAT, IEND
export function iconFiles(name: string): Map<string, Uint8Array>;
//   Shared/Assets.xcassets/AppIcon.appiconset/icon-<16|32|64|128|256|512|1024>.png in this order, then Contents.json
export function catalogJson(images: ReadonlyArray<Readonly<Record<string, string>>>): string; // [] -> only `info`

// plist.ts
export type PlistValue = boolean | string | readonly string[];
export function plistXml(dict: Readonly<Record<string, PlistValue>>): string;
//   plistlib.dumps as text: tabs, keys sorted by code point, <array/>, & < > escaped (quotes not), "\n" at the end

// apple.ts (`forge apple new`)
export function appleNameProblem(name: string): string | null; // rejections.json, apple_names
export function bundleProblem(bundleId: string): string | null; // rejections.json, apple_bundle_ids
//   both refuse a trailing "\n" (Python's fullmatch does too)
export function defaultBundleId(name: string): string; // "MyApp2" -> "com.example.myapp2" (cmd_apple)
export function appleFiles(name: string, bundleId: string): Map<string, Uint8Array>; // 18 files, Python's order
export function writeAppleApp(folder: string, name: string, bundleId: string): Promise<string[]>;
//   join(folder, path) of every file, in appleFiles' order; folder missing or empty, else FolderNotEmptyError
//   `${folder} already exists and is not empty`; never makes a file executable; does not validate (as Python).

// apple-client.ts (the Apple app of a product)
export function clientFiles(
  name: string,
  bundleId: string,
  urls: readonly [staging: string, production: string],
  apiTags: readonly string[],
  digitalGoods: boolean,
): Map<string, Uint8Array>; // paths without "apple/"
//   the order is Python's dict order: replaced files keep their place; Shared/Store.swift is the first new one
export function withApiPackages(spec: string): string; // project.yml with the client's packages
export function appleApp(
  name: string,
  title: string,
  snapshot: Uint8Array,
  features: readonly string[],
  appsDomain: string,
): Map<string, Uint8Array>; // is an AppleApp; paths start with "apple/"
//   a snapshot without `paths`: TemplateError (from apiTags), with or without digital goods

// app-files.ts: AppOptions.appleApp missing or undefined means the real appleApp (no more "not ported" error)
```

- Bytes: `icon-hashes.ts` holds Python's hash per hue over all seven sizes (its head says how it was made);
  `apple-icons-bytes-1` to `-4.test.ts` check 64 hues each, so that Vitest spreads about ten seconds of pako over
  its workers. They must hold on every platform and Node version, unlike the Windows icon (node:zlib, Linux only).
- `appleApp`, `appleFiles` and `clientFiles` may not depend on the clock, the platform or the disk.
