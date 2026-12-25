// The folder for user-level Forge files (Python: forge.config.forge_home; its only test there is
// tests/test_xcode_builder.py::test_the_default_data_folder_is_per_project, ported in xcode-builder.test.ts).
import { homedir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";
import { forgeHome } from "../src/index.js";

const NAME = "FORGE_HOME";

describe("forgeHome", () => {
  afterEach(() => {
    vi.unstubAllEnvs();
  });

  it("is $FORGE_HOME when it is set", () => {
    const folder = join(homedir(), "elsewhere", "forge");
    vi.stubEnv(NAME, folder);
    expect(forgeHome()).toBe(folder);
  });

  it("is ~/.forge without it, also when it is empty", () => {
    vi.stubEnv(NAME, undefined);
    expect(forgeHome()).toBe(join(homedir(), ".forge"));
    vi.stubEnv(NAME, "");
    expect(forgeHome()).toBe(join(homedir(), ".forge"));
  });
});
