// Vitest runs every package's tests against the TypeScript sources, so no build is needed first.
import { defineConfig } from "vitest/config";

export default defineConfig({
  ssr: {
    resolve: {
      // Workspace packages export their sources under "@forge/source" (see each package.json);
      // the other two are Vitest's defaults for Node, which this list replaces rather than extends.
      conditions: ["@forge/source", "node", "development|production"],
    },
  },
  test: {
    include: ["packages/*/test/**/*.test.ts"],
  },
});
