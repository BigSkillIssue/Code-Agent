// Enforces hard rules 4 and 5 of AGENTS.md for the TypeScript packages by reading their sources.
import { readdirSync, readFileSync } from "node:fs";
import { dirname, join, relative } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const PACKAGES_DIR = join(dirname(fileURLToPath(import.meta.url)), "..", "..");

/** A module specifier a source file may not import, and the rule that forbids it. */
interface Ban {
  readonly specifier: string;
  readonly reason: string;
}

const CORE_BANS: readonly Ban[] = [
  { specifier: "node:child_process", reason: "rule 4: processes run behind ports, in @forge/local" },
  { specifier: "child_process", reason: "rule 4: processes run behind ports, in @forge/local" },
  { specifier: "node:sqlite", reason: "rule 4: storage runs behind ports, in @forge/local" },
  { specifier: "ink", reason: "rule 4: the TUI lives in @forge/local" },
  { specifier: "react", reason: "rule 4: the TUI lives in @forge/local" },
  { specifier: "@forge/local", reason: "rule 5: dependencies point inward" },
  { specifier: "@forge/cli", reason: "rule 5: dependencies point inward" },
];

const LOCAL_BANS: readonly Ban[] = [{ specifier: "@forge/cli", reason: "rule 5: dependencies point inward" }];

// A module name in quotes, or in a template literal without `${…}` (one with an expression cannot be checked).
const QUOTED = "(?:\"([^\"]+)\"|'([^']+)'|`([^`$]+)`)";

// Every way a module can be loaded: static imports and re-exports (`from "x"`), side-effect imports
// (`import "x"`), `import("x")`, `require("x")`, `process.getBuiltinModule("x")` and `createRequire(url)("x")`.
const SPECIFIER_PATTERNS: readonly RegExp[] = [
  new RegExp(String.raw`\bfrom\s*${QUOTED}`, "g"),
  new RegExp(String.raw`\bimport\s*${QUOTED}`, "g"),
  new RegExp(String.raw`\bimport\s*\(\s*${QUOTED}\s*[,)]`, "g"),
  new RegExp(String.raw`\brequire\s*\(\s*${QUOTED}\s*\)`, "g"),
  new RegExp(String.raw`\bgetBuiltinModule\s*\(\s*${QUOTED}\s*\)`, "g"),
  new RegExp(String.raw`\bcreateRequire\s*\((?:[^()]|\([^()]*\))*\)\s*\(\s*${QUOTED}\s*\)`, "g"),
];

// The function createRequire returns can have any name (`const load = createRequire(…)`), so in a file
// that uses createRequire every call with one quoted argument counts as a possible import.
const ANY_CALL_PATTERN = new RegExp(String.raw`[\w$]\s*\(\s*${QUOTED}\s*\)`, "g");

/** Returns the quoted text of every match of a pattern. */
function quotedMatches(source: string, pattern: RegExp): string[] {
  const found: string[] = [];
  for (const match of source.matchAll(pattern)) {
    const specifier = match.slice(1).find((group) => group !== undefined);
    if (specifier !== undefined) {
      found.push(specifier);
    }
  }
  return found;
}

/** Returns every module specifier a source text may load, without duplicates. */
function importedSpecifiers(source: string): string[] {
  const patterns = source.includes("createRequire")
    ? [...SPECIFIER_PATTERNS, ANY_CALL_PATTERN]
    : SPECIFIER_PATTERNS;
  return [...new Set(patterns.flatMap((pattern) => quotedMatches(source, pattern)))];
}

/** True when a specifier is the banned module or one of its subpaths (`react/jsx-runtime`). */
function isBanned(specifier: string, ban: Ban): boolean {
  return specifier === ban.specifier || specifier.startsWith(`${ban.specifier}/`);
}

/** Lists all TypeScript and JavaScript files below a directory. */
function sourceFiles(dir: string): string[] {
  const files: string[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) {
      files.push(...sourceFiles(path));
    } else if (/\.(ts|tsx|mts|cts|js|jsx|mjs|cjs)$/.test(entry.name)) {
      files.push(path);
    }
  }
  return files;
}

/** Returns one line per banned import found in a package's `src` directory. */
function violations(packageName: string, bans: readonly Ban[]): string[] {
  const srcDir = join(PACKAGES_DIR, packageName, "src");
  const found: string[] = [];
  for (const file of sourceFiles(srcDir)) {
    for (const specifier of importedSpecifiers(readFileSync(file, "utf8"))) {
      for (const ban of bans) {
        if (isBanned(specifier, ban)) {
          found.push(`${relative(PACKAGES_DIR, file)} imports ${specifier} (${ban.reason})`);
        }
      }
    }
  }
  return found;
}

/** The package.json fields that declare dependencies; an outward edge is wrong in any of them. */
const DEPENDENCY_FIELDS = [
  "dependencies",
  "devDependencies",
  "peerDependencies",
  "optionalDependencies",
] as const;

/** The dependency fields of a package.json. */
type Manifest = Partial<Record<(typeof DEPENDENCY_FIELDS)[number], Record<string, string>>>;

/** Returns the names of all packages a manifest declares in any dependency field. */
function declaredDependencies(manifest: Manifest): string[] {
  return DEPENDENCY_FIELDS.flatMap((field) => Object.keys(manifest[field] ?? {}));
}

/** Returns one line per banned package a workspace package declares as a dependency. */
function dependencyViolations(packageName: string, bans: readonly Ban[]): string[] {
  const manifest: Manifest = JSON.parse(
    readFileSync(join(PACKAGES_DIR, packageName, "package.json"), "utf8"),
  );
  return declaredDependencies(manifest)
    .filter((name) => bans.some((ban) => isBanned(name, ban)))
    .map((name) => `${packageName}/package.json declares ${name}`);
}

describe("import scanner", () => {
  it("finds every static import form", () => {
    const source = [
      'import { a } from "node:child_process";',
      "import type { B } from '@forge/local';",
      'export * from "ink";',
      'import "react/jsx-runtime";',
      'const lazy = await import("node:sqlite");',
      'const old = require("child_process");',
    ].join("\n");
    expect(importedSpecifiers(source).sort()).toEqual(
      [
        "node:child_process",
        "@forge/local",
        "ink",
        "react/jsx-runtime",
        "node:sqlite",
        "child_process",
      ].sort(),
    );
  });

  it("finds runtime loads: template import, getBuiltinModule and createRequire", () => {
    const source = [
      "const a = await import(`node:sqlite`);",
      'const b = process.getBuiltinModule("node:child_process");',
      'const c = createRequire(new URL(import.meta.url))("ink");',
      "const load = createRequire(import.meta.url);",
      "const d = load('react');",
      // biome-ignore lint/suspicious/noTemplateCurlyInString: source text with a template placeholder, on purpose
      "const e = await import(`./${name}.js`);",
    ].join("\n");
    expect(importedSpecifiers(source).sort()).toEqual(
      ["node:sqlite", "node:child_process", "ink", "react"].sort(),
    );
  });

  it("matches subpaths but not lookalike names", () => {
    const react: Ban = { specifier: "react", reason: "test" };
    expect(isBanned("react/jsx-runtime", react)).toBe(true);
    expect(isBanned("react-dom-lookalike", react)).toBe(false);
  });

  it("reads every dependency field", () => {
    const manifest: Manifest = {
      dependencies: { zod: "1" },
      devDependencies: { "@forge/cli": "1" },
      peerDependencies: { react: "1" },
      optionalDependencies: { "@forge/local": "1" },
    };
    expect(declaredDependencies(manifest)).toEqual(["zod", "@forge/cli", "react", "@forge/local"]);
  });
});

describe("architecture", () => {
  it("core imports no process, sqlite, UI or outer package", () => {
    expect(violations("core", CORE_BANS)).toEqual([]);
  });

  it("local never imports the cli", () => {
    expect(violations("local", LOCAL_BANS)).toEqual([]);
  });

  it("package dependencies point inward", () => {
    expect(dependencyViolations("core", CORE_BANS)).toEqual([]);
    expect(dependencyViolations("local", LOCAL_BANS)).toEqual([]);
  });

  it("scans real source files", () => {
    expect(sourceFiles(join(PACKAGES_DIR, "core", "src")).length).toBeGreaterThan(0);
  });
});
