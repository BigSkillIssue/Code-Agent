// Review round 1 of U40a: the project's file list runs git by its absolute path (from `which`, so no
// `git` planted in the project folder or on a relative PATH entry is started) and with a 60 s timeout, as
// Python's run_git (runtime/gitops.py, run_argv's default timeout). Both are observed through `GitDeps`.
import { execFileSync } from "node:child_process";
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { GIT_TIMEOUT_MS, projectFiles } from "../src/index.js";
import { makeRoot, removeRoot } from "./support/processes.js";

interface GitCall {
  argv: string[];
  cwd: string;
  timeoutMs: number;
}

const FAKE_GIT = process.platform === "win32" ? "C:\\fake\\Git\\cmd\\git.exe" : "/opt/fake/bin/git";

const HAS_GIT = ((): boolean => {
  try {
    execFileSync("git", ["--version"], { stdio: "ignore" });
    return true;
  } catch {
    return false;
  }
})();

let base = "";

beforeEach(() => {
  base = makeRoot("forge-files-");
  writeFileSync(join(base, "a.txt"), "a");
  mkdirSync(join(base, "sub"));
  writeFileSync(join(base, "sub", "b.txt"), "b");
  writeFileSync(join(base, "c.txt"), "not listed by git");
});

afterEach(() => {
  removeRoot(base);
});

describe("projectFiles with git", () => {
  it("runs git by the path which found, with a 60 s timeout", async () => {
    expect(GIT_TIMEOUT_MS).toBe(60_000);
    const asked: string[] = [];
    const calls: GitCall[] = [];
    const git = {
      which: async (name: string): Promise<string | null> => {
        asked.push(name);
        return FAKE_GIT;
      },
      run: async (argv: readonly string[], options: { cwd: string; timeoutMs: number }) => {
        calls.push({ argv: [...argv], cwd: options.cwd, timeoutMs: options.timeoutMs });
        if (argv.includes("ls-files")) {
          return { code: 0, stdout: "a.txt\u0000sub/b.txt\u0000gone.txt\u0000", stderr: "" };
        }
        return { code: 1, stdout: "", stderr: "" }; // `git config --get-regexp` finds no driver
      },
    };
    const files = await projectFiles(base, { hidden: true, git });
    expect(files).toEqual([join(base, "a.txt"), join(base, "sub", "b.txt")]); // gone.txt is no file
    expect(asked).toContain("git");
    expect(calls.length).toBeGreaterThan(0);
    for (const call of calls) {
      expect(call.argv[0]).toBe(FAKE_GIT);
      expect(call.timeoutMs).toBe(GIT_TIMEOUT_MS);
      expect(call.cwd).toBe(base);
    }
    const listing = calls.find((call) => call.argv.includes("ls-files"));
    expect(listing?.argv).toEqual(
      expect.arrayContaining([
        "-c",
        "core.fsmonitor=false",
        "--cached",
        "--others",
        "--exclude-standard",
        "-z",
      ]),
    );
  });

  it.skipIf(!HAS_GIT)(
    "walks the folder when git is not found, running nothing (skipped: no git here)",
    async () => {
      // A real repository that ignores c.txt: only the walk lists it, so the injected `which` must be used.
      execFileSync("git", ["init", "-q"], { cwd: base });
      writeFileSync(join(base, ".gitignore"), "c.txt\n");
      const calls: string[][] = [];
      const git = {
        which: async (): Promise<string | null> => null,
        run: async (argv: readonly string[]) => {
          calls.push([...argv]);
          return { code: 0, stdout: "", stderr: "" };
        },
      };
      const files = await projectFiles(base, { hidden: true, git });
      expect(files).toEqual([
        join(base, ".gitignore"),
        join(base, "a.txt"),
        join(base, "c.txt"),
        join(base, "sub", "b.txt"),
      ]);
      expect(calls).toEqual([]);
    },
  );
});
