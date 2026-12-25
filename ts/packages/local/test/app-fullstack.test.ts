// Live gate (card U40b): `forge app check` passes for real on a fresh product from the template (U39's
// writeApp), with uv, npm and a throwaway PostgreSQL. Port of
// tests/fullstack/test_server_live.py::test_forge_app_check_passes_on_a_throwaway_database; the other tests of
// that file check the template, the wheel and the Android app, which are not this card's.
// Skipped when uv, npm or PostgreSQL's initdb are missing or when it runs as root (PostgreSQL refuses root);
// with FULLSTACK_REQUIRE_ALL=1 (CI's fullstack job, decision 6) it must run and fails instead of skipping, as
// Python's `unavailable`. It needs network access to PyPI and npm and takes minutes.
import { execFileSync } from "node:child_process";
import { reportText, SandboxPolicy } from "@forge/core";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { checkApp, findBinDir, LocalExecutor, which } from "../src/index.js";
import { makeRoot, removeRoot } from "./support/processes.js";
import { newProduct } from "./support/product.js";

const REQUIRE_KEY = "FULLSTACK_REQUIRE_ALL";
const REQUIRE_ALL = Boolean(process.env[REQUIRE_KEY]);

/** Why the live check cannot run here, or null when it can. */
async function unavailable(): Promise<string | null> {
  if ((await which("uv")) === null) {
    return "uv is not installed";
  }
  if ((await findBinDir()) === null || (await which("npm")) === null) {
    return "needs PostgreSQL's programs and npm";
  }
  if (process.getuid?.() === 0) {
    return "PostgreSQL refuses to run as root";
  }
  return null;
}

const REASON = await unavailable();

describe("forge app check, live", () => {
  let home = "";
  let product = "";

  beforeAll(async () => {
    home = makeRoot("forge-fullstack-");
  });

  afterAll(() => {
    if (home) {
      removeRoot(home);
    }
  });

  it.skipIf(REASON !== null && !REQUIRE_ALL)(
    `passes on a throwaway database${REASON ? ` (${REASON})` : ""}`,
    { timeout: 40 * 60 * 1000 },
    async () => {
      if (REASON !== null) {
        throw new Error(`FULLSTACK_REQUIRE_ALL is set: ${REASON}`);
      }
      product = await newProduct(home);
      for (const args of [
        ["init", "-q"],
        ["add", "-A"],
        ["commit", "-qm", "new product"],
      ]) {
        execFileSync(
          "git",
          ["-c", "user.email=ci@example.com", "-c", "user.name=CI", "-c", "commit.gpgsign=false", ...args],
          {
            cwd: product,
            stdio: "pipe",
          },
        );
      }
      const executor = new LocalExecutor(product);
      try {
        const policy = SandboxPolicy.parse({ mode: "full-access", network: true });
        const report = await checkApp(product, executor, policy);
        expect(report.ok, reportText(report)).toBe(true);
        expect(report.dirty).toBe(false);
        expect(report.commit).toHaveLength(40);
      } finally {
        await executor.close();
      }
    },
  );
});
