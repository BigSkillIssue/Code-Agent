// Smoke test: the core package builds and loads.
import { describe, expect, it } from "vitest";
import { CORE_PACKAGE } from "../src/index.js";

describe("@forge/core", () => {
  it("names itself", () => {
    expect(CORE_PACKAGE).toBe("@forge/core");
  });
});
