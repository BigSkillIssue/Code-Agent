// Smoke test of the probe CLI: --version, --help and a usage error.
import { describe, expect, it } from "vitest";
import manifest from "../package.json" with { type: "json" };
import { EXIT_USAGE, runCli } from "../src/index.js";

/** Runs the CLI and collects what it wrote. */
function run(args: readonly string[]): { code: number; out: string[]; err: string[] } {
  const out: string[] = [];
  const err: string[] = [];
  const code = runCli(args, { out: (line) => out.push(line), err: (line) => err.push(line) });
  return { code, out, err };
}

describe("forge probe CLI", () => {
  it("prints the version from package.json", () => {
    expect(manifest.version).toBe("0.1.0-ts");
    expect(run(["--version"])).toEqual({ code: 0, out: ["forge 0.1.0-ts"], err: [] });
  });

  it("prints one help line naming all three packages", () => {
    const result = run(["--help"]);
    expect(result.code).toBe(0);
    expect(result.out).toHaveLength(1);
    expect(result.out[0]).toContain("@forge/cli -> @forge/local -> @forge/core");
  });

  it("rejects unknown arguments with exit code 2", () => {
    const result = run(["--bogus"]);
    expect(result.code).toBe(EXIT_USAGE);
    expect(result.out).toEqual([]);
    expect(result.err.at(-1)).toContain("--bogus");
  });
});
