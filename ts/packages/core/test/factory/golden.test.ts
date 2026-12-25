// The golden template output (cards U39 and U41a): appFiles must write what Python's write_app wrote for every
// feature combination in contracts/golden/templates (scripts/export_golden_templates.py, README.md there), and
// appleFiles what `forge apple new` wrote. Per file: the set of paths, size and sha256 of the bytes, crlf, binary and
// executable (the engine's rule: the bytes start with "#!", as the export script uses on Windows). Images by their
// content hash (decision 7 of U39); the bytes of the Apple icons on every platform (pako, decision 1 of U41a), those
// of the Windows images, compressed with node:zlib, only on Linux.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { beforeAll, describe, expect, it } from "vitest";
import { appFiles, appleFiles } from "../../src/factory/index.js";
import { contentHash, hasCrlf, isBinary, sha256, startsWithShebang } from "./content-hash.js";
import {
  GOLDEN_DIR,
  type GoldenAppleManifest,
  type GoldenManifest,
  type GoldenTree,
  goldenIndex,
  readGolden,
} from "./golden-data.js";

const ON_LINUX = process.platform === "linux";
const INDEX = goldenIndex();
const FULLSTACK = INDEX.filter((file) => /^manifests\/fullstack(-variants)?\//.test(file));
const APPLE = INDEX.filter((file) => file.startsWith("manifests/apple/"));
const APPLE_ICON = /(^|\/)AppIcon\.appiconset\/icon-\d+\.png$/;

/** A golden manifest with its file name and how to make its files. */
interface Case {
  readonly file: string;
  readonly golden: GoldenTree;
  readonly make: () => Promise<Map<string, Uint8Array>>;
}

/** The product of a golden manifest's inputs. */
function product(file: string): Case {
  const golden = readGolden<GoldenManifest>(file);
  const { name, title, features, apps_domain } = golden.inputs;
  return { file, golden, make: () => appFiles({ name, title, features, appsDomain: apps_domain }) };
}

/** The standalone Apple app of a golden manifest's inputs. */
function standalone(file: string): Case {
  const golden = readGolden<GoldenAppleManifest>(file);
  const { name, bundle_id } = golden.inputs;
  return { file, golden, make: async () => appleFiles(name, bundle_id) };
}

const CASES: Case[] = [...FULLSTACK.map(product), ...APPLE.map(standalone)];

describe("the golden index", () => {
  it("has 36 full-stack manifests, 19 of them with apple, and two standalone Apple apps", () => {
    expect(FULLSTACK).toHaveLength(36);
    const features = FULLSTACK.map((file) => readGolden<GoldenManifest>(file).inputs.features);
    expect(features.filter((some) => some.includes("apple"))).toHaveLength(19);
    expect(APPLE).toHaveLength(2);
    expect(CASES).toHaveLength(38);
  });
});

describe.each(CASES)("$file", ({ golden, make }) => {
  let files = new Map<string, Uint8Array>();

  beforeAll(async () => {
    files = await make();
  });

  it("writes exactly the golden paths", () => {
    const sorted = (paths: Iterable<string>): string[] => [...paths].sort();
    expect(sorted(files.keys())).toEqual(sorted(golden.files.map((file) => file.path)));
    expect(files.size).toBe(golden.totals.files);
  });

  it("writes every ordinary file byte for byte", () => {
    for (const entry of golden.files.filter((file) => file.sha256 !== undefined)) {
      const data = files.get(entry.path);
      expect(data, entry.path).toBeDefined();
      if (data === undefined) {
        continue;
      }
      expect(contentHash(entry.path, data), `${entry.path} is no image`).toBeNull();
      expect({ path: entry.path, size: data.length, sha256: sha256(data) }).toEqual({
        path: entry.path,
        size: entry.size,
        sha256: entry.sha256,
      });
    }
  });

  it("has the golden line ends, binary flags and executable bits", () => {
    for (const entry of golden.files) {
      const data = files.get(entry.path) ?? new Uint8Array();
      expect({
        path: entry.path,
        crlf: hasCrlf(data),
        binary: isBinary(data),
        executable: startsWithShebang(data),
      }).toEqual({ path: entry.path, crlf: entry.crlf, binary: entry.binary, executable: entry.executable });
    }
  });

  it("draws the golden images (content hash; bytes of the Apple icons, of the others only on Linux)", () => {
    for (const entry of golden.files.filter((file) => file.content_sha256 !== undefined)) {
      const data = files.get(entry.path) ?? new Uint8Array();
      expect(contentHash(entry.path, data), entry.path).toBe(entry.content_sha256);
      if (ON_LINUX || APPLE_ICON.test(entry.path)) {
        expect({ size: data.length, sha256: sha256(data) }, entry.path).toEqual({
          size: entry.bytes_size,
          sha256: entry.bytes_sha256,
        });
      }
    }
  });

  it("has the golden totals", () => {
    const images = golden.files.filter((file) => file.content_sha256 !== undefined).map((file) => file.path);
    let total = 0;
    for (const [path, data] of files) {
      total += images.includes(path) ? 0 : data.length;
    }
    expect({ files: files.size, bytes_without_images: total }).toEqual(golden.totals);
  });
});

describe.each([
  { folder: "sample/fullstack/", made: product("manifests/fullstack/none.json"), count: 57 },
  {
    folder: "sample/fullstack-all/",
    made: product("manifests/fullstack/payments+apple+android+windows+digital_goods.json"),
    count: 118,
  },
  { folder: "sample/apple/", made: standalone("manifests/apple/standalone.json"), count: 11 },
])("$folder", ({ folder, made, count }) => {
  const samples = INDEX.filter((file) => file.startsWith(folder));
  let files = new Map<string, Uint8Array>();

  beforeAll(async () => {
    files = await made.make();
  });

  it("holds every text file of the manifest's app", () => {
    // sample_files: binaries and files with a CR are only in the manifest
    const texts = [...files.entries()]
      .filter(([, data]) => !data.includes(0) && !data.includes(0x0d) && !isBinary(data))
      .map(([path]) => `${folder}${path}.golden`);
    expect([...texts].sort()).toEqual([...samples].sort());
    expect(samples).toHaveLength(count);
  });

  it.each(samples)("%s", (sample) => {
    const path = sample.slice(folder.length, -".golden".length);
    const expected = readFileSync(join(GOLDEN_DIR, ...sample.split("/")));
    const data = files.get(path);
    expect(data, path).toBeDefined();
    expect(Buffer.from(data ?? new Uint8Array()).toString("utf8")).toBe(expected.toString("utf8"));
    expect(Buffer.compare(Buffer.from(data ?? new Uint8Array()), expected), path).toBe(0);
  });
});
