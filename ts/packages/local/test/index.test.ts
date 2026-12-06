// Smoke test: the local package resolves @forge/core through the workspace.
import { describe, expect, it } from "vitest";
import { LOCAL_PACKAGE, packageChain } from "../src/index.js";

describe("@forge/local", () => {
  it("builds on the core", () => {
    expect(packageChain()).toEqual([LOCAL_PACKAGE, "@forge/core"]);
  });
});
