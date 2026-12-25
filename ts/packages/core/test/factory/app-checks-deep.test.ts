// npmLockProblems with values nested thousands of levels deep (D11 of docs/umbau/review-phase2.md): comparing them
// ran out of stack and threw through `forge app check`. Python raises RecursionError here; Forge reports a problem.
import { describe, expect, it } from "vitest";
import { npmLockProblems } from "../../src/index.js";

/** `value` inside `depth` arrays or objects, as JSON. */
function nested(depth: number, open: string, close: string): string {
  return `${open.repeat(depth)}1${close.repeat(depth)}`;
}

describe("npmLockProblems with very deep JSON", () => {
  it.each([
    ["arrays", "[", "]"],
    ["objects", '{"a":', "}"],
  ])("names %s 100 000 levels deep as a difference instead of throwing", (_label, open, close) => {
    const deep = nested(100_000, open, close);
    const pkg = `{"dependencies":{"react":${deep}}}`;
    const lock = `{"packages":{"":{"dependencies":{"react":${deep}}}}}`;
    expect(npmLockProblems("web", pkg, lock)).toEqual([
      "web/package-lock.json differs from package.json (run `npm install`)",
    ]);
  });

  it("still finds small nested values equal", () => {
    const deep = nested(20, '{"a":[', "]}");
    const pkg = `{"dependencies":{"react":${deep}}}`;
    const lock = `{"packages":{"":{"dependencies":{"react":${deep}}}}}`;
    expect(npmLockProblems("web", pkg, lock)).toEqual([]);
  });
});
