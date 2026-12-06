import { defineConfig } from "vitest/config";

// One set of servers for the whole run (started in parallel by the global setup); test files run
// in parallel against them, each with its own users, e-mail addresses and client IP addresses.
export default defineConfig({
  test: {
    include: ["test/**/*.test.ts"],
    globalSetup: ["./src/global-setup.ts"],
    testTimeout: 30_000,
    hookTimeout: 120_000,
    pool: "forks",
  },
});
