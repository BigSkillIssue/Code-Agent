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

// Static imports and re-exports (`from "x"`), side-effect imports (`import "x"`),
// dynamic `import("x")` and `require("x")`.
const SPECIFIER_PATTERNS: readonly RegExp[] = [
  /\bfrom\s*["']([^"']+)["']/g,
  /\bimport\s*["']([^"']+)["']/g,
  /\bimport\s*\(\s*["']([^"']+)["']\s*\)/g,
  /\brequire\s*\(\s*["']([^"']+)["']\s*\)/g,
];

/** Returns every module specifier imported by a TypeScript source text. */
function importedSpecifiers(source: string): string[] {
  const found: string[] = [];
  for (const pattern of SPECIFIER_PATTERNS) {
    for (const match of source.matchAll(pattern)) {
      const specifier = match[1];
      if (specifier !== undefined) {
        found.push(specifier);
      }
    }
  }
  return found;
}

/** True when a specifier is the banned module or one of its subpaths (`react/jsx-runtime`). */
function isBanned(specifier: string, ban: Ban): boolean {
  return specifier === ban.specifier || specifier.startsWith(`${ban.specifier}/`);
}

/** Lists all TypeScript files below a directory. */
function sourceFiles(dir: string): string[] {
  const files: string[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) {
      files.push(...sourceFiles(path));
    } else if (/\.(ts|tsx|mts|cts)$/.test(entry.name)) {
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

/** Reads the runtime dependencies a package declares. */
function declaredDependencies(packageName: string): string[] {
  const text = readFileSync(join(PACKAGES_DIR, packageName, "package.json"), "utf8");
  const manifest: { dependencies?: Record<string, string> } = JSON.parse(text);
  return Object.keys(manifest.dependencies ?? {});
}

describe("import scanner", () => {
  it("finds every import form", () => {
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

  it("matches subpaths but not lookalike names", () => {
    const react: Ban = { specifier: "react", reason: "test" };
    expect(isBanned("react/jsx-runtime", react)).toBe(true);
    expect(isBanned("react-dom-lookalike", react)).toBe(false);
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
    expect(declaredDependencies("core")).toEqual([]);
    expect(declaredDependencies("local")).not.toContain("@forge/cli");
  });

  it("scans real source files", () => {
    expect(sourceFiles(join(PACKAGES_DIR, "core", "src")).length).toBeGreaterThan(0);
  });
});
