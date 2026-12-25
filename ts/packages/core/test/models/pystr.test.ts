// Python's strip and rstrip (core/src/models/pystr.ts), review round 1 of card U40b (orchestrator decision 3):
// the results stay Python's, and both run in linear time, so command output full of blanks (tail, prepare,
// postgres) cannot stall Forge. The time limit is generous: a backtracking regular expression takes seconds.
import { describe, expect, it } from "vitest";
import { pyRstrip, pyStrip } from "../../src/index.js";

const LIMIT_MS = 200;
// Up to a million characters in steps, so a quadratic implementation fails within a second instead of running
// for minutes (synchronous code cannot be stopped by the test timeout).
const SIZES = [10_000, 30_000, 100_000, 300_000, 1_000_000];

/** How long `fn` takes, in milliseconds. */
function timed(fn: () => void): number {
  const started = performance.now();
  fn();
  return performance.now() - started;
}

/** Checks that `strip` takes under LIMIT_MS for n blanks and for "x" + n blanks + "x", n up to a million. */
function expectLinear(strip: (text: string) => string): void {
  for (const size of SIZES) {
    const blanks = " ".repeat(size);
    const inner = `x${blanks}x`;
    let result = "";
    expect(
      timed(() => {
        result = strip(blanks);
      }),
      `${size} blanks`,
    ).toBeLessThan(LIMIT_MS);
    expect(result).toBe("");
    expect(
      timed(() => {
        result = strip(inner);
      }),
      `x, ${size} blanks, x`,
    ).toBeLessThan(LIMIT_MS);
    expect(result).toBe(inner);
  }
}

describe("pyStrip", () => {
  it("removes Python's whitespace at both ends", () => {
    expect(pyStrip(" \t\n a b \r\n")).toBe("a b");
    expect(pyStrip("\x1c\x1d\x1e\x1f\x85\xa0\u1680\u2000\u3000x\u2028\u2029\u202f\u205f\x0b\x0c")).toBe("x");
    expect(pyStrip("   ")).toBe("");
    expect(pyStrip("")).toBe("");
  });

  it("keeps what Python does not count as whitespace", () => {
    expect(pyStrip("\uFEFFx\uFEFF")).toBe("\uFEFFx\uFEFF");
    expect(pyStrip("\u200bx\u200b")).toBe("\u200bx\u200b");
  });

  it("runs in linear time (decision 3)", () => {
    expectLinear(pyStrip);
  });
});

describe("pyRstrip", () => {
  it("removes Python's whitespace at the end only", () => {
    expect(pyRstrip("  a b \n\t")).toBe("  a b");
    expect(pyRstrip("\x0bx\x0b\u3000\x85")).toBe("\x0bx");
    expect(pyRstrip("x\uFEFF")).toBe("x\uFEFF");
    expect(pyRstrip("   ")).toBe("");
    expect(pyRstrip("")).toBe("");
  });

  it("runs in linear time (decision 3)", () => {
    expectLinear(pyRstrip);
  });
});
