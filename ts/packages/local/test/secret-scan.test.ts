// Port of the file part of the secret scan (src/forge/runtime/secret_scan.py::scan_secrets with
// runtime/ignore.py::project_files): tests/test_app_checks.py::test_example_env_files_are_fine (unchanged)
// and the scan of test_a_committed_secret_fails (the gate's report text belongs to app_checks, U40b). Added:
// git and plain folders, ignored files, the built-in skipped folders, lockfiles, the size limit, binary
// files, the order, and that a repository's fsmonitor never runs.
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import type { SecretFinding } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { scanSecrets } from "../src/index.js";
import { makeRoot, removeRoot } from "./support/processes.js";

const STRIPE = `sk_live_${"4eC39HqLyjWDarjtT1zdp7dc"}`;
const AWS = "AKIAIOSFODNN7EXAMPLE";
const HAS_GIT = ((): boolean => {
  try {
    execFileSync("git", ["--version"], { stdio: "ignore" });
    return true;
  } catch {
    return false;
  }
})();

/** Writes a file below `root`, making its folders. */
function put(root: string, rel: string, content: string | Uint8Array): void {
  const path = join(root, ...rel.split("/"));
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path, content);
}

/** Runs git in `root` (Python: tests/support.py::git). */
function git(root: string, ...args: string[]): string {
  return execFileSync("git", args, { cwd: root, encoding: "utf8" });
}

/** Makes `root` a git repository with a fixed, unsigned identity (Python: tests/support.py::init_repo). */
function initRepo(root: string): void {
  git(root, "init", "-q", "-b", "main");
  git(root, "config", "user.email", "test@example.com");
  git(root, "config", "user.name", "Forge Test");
  git(root, "config", "commit.gpgsign", "false");
}

/** Findings as (path, line, kind) triples, for short assertions. */
function triples(findings: SecretFinding[]): [string, number, string][] {
  return findings.map((finding) => [finding.path, finding.line, finding.kind]);
}

let root = "";

beforeEach(() => {
  root = makeRoot("forge-secrets-");
});

afterEach(() => {
  removeRoot(root);
});

describe("scanSecrets in a folder without git", () => {
  it("example env files are fine", async () => {
    // Python: test_example_env_files_are_fine.
    put(root, ".env.example", "API_KEY=\n");
    put(root, "deploy.pem", "x\n");
    expect((await scanSecrets(root)).map((finding) => [finding.path, finding.kind])).toEqual([
      ["deploy.pem", "a key or certificate file"],
    ]);
  });

  it("finds a key in the code and the env file, never showing the key", async () => {
    // Python: test_a_committed_secret_fails, the scan part.
    put(root, "server/app/billing.py", `KEY = "${STRIPE}"\n`);
    put(root, ".env", "SECRET=1\n");
    const findings = await scanSecrets(root);
    expect(triples(findings)).toEqual([
      [".env", 0, "an environment file"],
      ["server/app/billing.py", 1, "a Stripe live key"],
    ]);
    expect(JSON.stringify(findings)).not.toContain(STRIPE);
  });

  it("skips the built-in folders and keeps hidden files", async () => {
    for (const folder of [
      "node_modules",
      ".venv",
      "venv",
      "__pycache__",
      "dist",
      "build",
      ".forge",
      ".mypy_cache",
      ".pytest_cache",
    ]) {
      put(root, `${folder}/leak.txt`, `${AWS}\n`);
      put(root, `web/${folder}/leak.txt`, `${AWS}\n`);
    }
    put(root, ".config/settings.txt", `key=${AWS}\n`);
    expect(triples(await scanSecrets(root))).toEqual([[".config/settings.txt", 1, "an AWS access key"]]);
  });

  it("lists the name finding before the text findings, files in Python's path order", async () => {
    // Python sorts Path objects part by part, so `a/b.txt` comes before `a-b.txt` (`/` sorts after `-`).
    put(root, "a-b.txt", `${AWS}\n`);
    put(root, "a/b.txt", `one\n${AWS}\n`);
    put(root, ".env", `${AWS}\n`);
    put(root, "0.txt", `${AWS}\n`);
    expect(triples(await scanSecrets(root))).toEqual([
      [".env", 0, "an environment file"],
      [".env", 1, "an AWS access key"],
      ["0.txt", 1, "an AWS access key"],
      ["a/b.txt", 2, "an AWS access key"],
      ["a-b.txt", 1, "an AWS access key"],
    ]);
  });

  it("checks lockfiles by name only", async () => {
    for (const lockfile of ["uv.lock", "package-lock.json", "poetry.lock", "yarn.lock"]) {
      put(root, `web/${lockfile}`, `"resolved": "${AWS}"\n`);
    }
    put(root, "web/package.json", `{"key": "${AWS}"}\n`);
    expect(triples(await scanSecrets(root))).toEqual([["web/package.json", 1, "an AWS access key"]]);
  });

  it("reads files up to 1 000 000 bytes and checks bigger ones by name only", async () => {
    const line = `${AWS}\n`;
    put(root, "exact.txt", line + "x".repeat(1_000_000 - line.length));
    put(root, "bigger.txt", line + "x".repeat(1_000_001 - line.length));
    put(root, "big.pem", `${line}${"x".repeat(1_000_001)}`);
    expect(triples(await scanSecrets(root))).toEqual([
      ["big.pem", 0, "a key or certificate file"],
      ["exact.txt", 1, "an AWS access key"],
    ]);
  });

  it("checks a file that is not UTF-8 by name only", async () => {
    const binary = Buffer.concat([Buffer.from([0x61, 0xff, 0x62]), Buffer.from(`\n${AWS}\n`)]);
    put(root, "blob.bin", binary);
    put(root, "id_rsa", binary);
    expect(triples(await scanSecrets(root))).toEqual([["id_rsa", 0, "an SSH private key"]]);
  });

  it("finds nothing in an empty folder", async () => {
    expect(await scanSecrets(root)).toEqual([]);
  });
});

describe.skipIf(!HAS_GIT)("scanSecrets in a git repository (skipped: git is not installed)", () => {
  beforeEach(() => {
    initRepo(root);
  });

  it("scans tracked and untracked files, not ignored ones", async () => {
    put(root, ".gitignore", "*.log\nsecrets/\n");
    put(root, "tracked.py", `KEY = "${STRIPE}"\n`);
    git(root, "add", ".");
    git(root, "commit", "-q", "-m", "first");
    put(root, "untracked.txt", `${AWS}\n`);
    put(root, "debug.log", `${AWS}\n`);
    put(root, "secrets/.env", "SECRET=1\n");
    put(root, ".env.example", "API_KEY=\n");
    expect(triples(await scanSecrets(root))).toEqual([
      ["tracked.py", 1, "a Stripe live key"],
      ["untracked.txt", 1, "an AWS access key"],
    ]);
  });

  it("does not skip the built-in folders git does not ignore, and never lists .git", async () => {
    put(root, "dist/config.js", `const key = "${AWS}";\n`);
    put(root, ".env", "A=1\n");
    expect(triples(await scanSecrets(root))).toEqual([
      [".env", 0, "an environment file"],
      ["dist/config.js", 1, "an AWS access key"],
    ]);
  });

  it("deleted tracked files are not read", async () => {
    put(root, "gone.txt", `${AWS}\n`);
    git(root, "add", ".");
    git(root, "commit", "-q", "-m", "first");
    rmSync(join(root, "gone.txt"));
    expect(await scanSecrets(root)).toEqual([]);
  });

  it.skipIf(process.platform === "win32")(
    "never runs the repository's fsmonitor (skipped on Windows: the hook is a POSIX shell command)",
    async () => {
      // Sandboxed commands can write .git/config; Python's run_git passes -c core.fsmonitor=false.
      put(root, "a.txt", "nothing\n");
      git(root, "add", ".");
      git(root, "commit", "-q", "-m", "first");
      const marker = join(root, ".git", "pwned");
      git(root, "config", "core.fsmonitor", `touch '${marker}'; true`);
      await scanSecrets(root);
      expect(existsSync(marker)).toBe(false);
    },
  );
});
