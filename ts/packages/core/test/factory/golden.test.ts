// The golden template output (card U39): appFiles must write what Python's write_app wrote for every feature
// combination in contracts/golden/templates (scripts/export_golden_templates.py, README.md there). Per file:
// the set of paths, size and sha256 of the bytes, crlf, binary and executable (the engine's rule: the bytes start
// with "#!", as the export script uses on Windows). Images by their content hash (decision 7); their bytes only on
// Linux. Combinations with `apple`, sample/fullstack-all and the standalone Apple app wait for U41a (decisions 1
// and 6): they are it.todo here.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { beforeAll, describe, expect, it } from "vitest";
import { appFiles } from "../../src/factory/index.js";
import { contentHash, hasCrlf, isBinary, sha256, startsWithShebang } from "./content-hash.js";
import { GOLDEN_DIR, type GoldenManifest, goldenIndex, readGolden } from "./golden-data.js";

const ON_LINUX = process.platform === "linux";
const INDEX = goldenIndex();
const FULLSTACK = INDEX.filter((file) => /^manifests\/fullstack(-variants)?\//.test(file));
const APPLE = INDEX.filter((file) => file.startsWith("manifests/apple/"));
const SAMPLE = "sample/fullstack/";

/** A golden manifest with its file name. */
interface Case {
  readonly file: string;
  readonly golden: GoldenManifest;
}

const CASES: Case[] = FULLSTACK.map((file) => ({ file, golden: readGolden<GoldenManifest>(file) }));
const PORTED = CASES.filter(({ golden }) => !golden.inputs.features.includes("apple"));
const WAITING = CASES.filter(({ golden }) => golden.inputs.features.includes("apple"));

/** The product of a golden manifest's inputs. */
function productOf(golden: GoldenManifest): Promise<Map<string, Uint8Array>> {
  const { name, title, features, apps_domain } = golden.inputs;
  return appFiles({ name, title, features, appsDomain: apps_domain });
}

describe("the golden index", () => {
  it("has 36 full-stack manifests: 17 for U39 and 19 with apple for U41a", () => {
    expect(FULLSTACK).toHaveLength(36);
    expect(PORTED).toHaveLength(17);
    expect(WAITING).toHaveLength(19);
    expect(APPLE).toHaveLength(2);
  });
});

describe.each(PORTED)("$file", ({ golden }) => {
  let files = new Map<string, Uint8Array>();

  beforeAll(async () => {
    files = await productOf(golden);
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

  it("draws the golden images (content hash; bytes only on Linux)", () => {
    for (const entry of golden.files.filter((file) => file.content_sha256 !== undefined)) {
      const data = files.get(entry.path) ?? new Uint8Array();
      expect(contentHash(entry.path, data), entry.path).toBe(entry.content_sha256);
      if (ON_LINUX) {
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

describe.each(WAITING)("$file", () => {
  it.todo("writes the golden product with its Apple app (U41a)");
});

describe.each(APPLE)("%s", () => {
  it.todo("writes the standalone Apple app of `forge apple new` (U41a)");
});

describe("sample/fullstack", () => {
  const samples = INDEX.filter((file) => file.startsWith(SAMPLE));
  let files = new Map<string, Uint8Array>();

  beforeAll(async () => {
    files = await productOf(readGolden<GoldenManifest>("manifests/fullstack/none.json"));
  });

  it("holds every text file of the product without features", () => {
    // sample_files: binaries and files with a CR are only in the manifest
    const texts = [...files.entries()]
      .filter(([, data]) => !data.includes(0) && !data.includes(0x0d) && !isBinary(data))
      .map(([path]) => `${SAMPLE}${path}.golden`);
    expect([...texts].sort()).toEqual([...samples].sort());
  });

  it.each(samples)("%s", (sample) => {
    const path = sample.slice(SAMPLE.length, -".golden".length);
    const expected = readFileSync(join(GOLDEN_DIR, ...sample.split("/")));
    const data = files.get(path);
    expect(data, path).toBeDefined();
    expect(Buffer.from(data ?? new Uint8Array()).toString("utf8")).toBe(expected.toString("utf8"));
    expect(Buffer.compare(Buffer.from(data ?? new Uint8Array()), expected), path).toBe(0);
  });
});

describe("sample/fullstack-all and sample/apple", () => {
  it.todo("sample/fullstack-all: every text file of the product with all features (U41a)");
  it.todo("sample/apple: every text file of the standalone Apple app (U41a)");
});
