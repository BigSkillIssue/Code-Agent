// Vitest runs every package's tests against the TypeScript sources, so no build is needed first.
import { defineConfig } from "vitest/config";

export default defineConfig({
  ssr: {
    resolve: {
      // Workspace packages export their sources under "@forge/source" (see each package.json). Setting
      // this list replaces the defaults instead of extending them, so Vite's default server conditions
      // follow in full (vitest/config does not export them).
      conditions: ["@forge/source", "module", "node", "development|production"],
    },
  },
  test: {
    include: ["packages/*/test/**/*.test.ts"],
  },
});
