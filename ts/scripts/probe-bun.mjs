// Builds the probe CLI as a single binary with `bun build --compile` and runs it (card U04).
// Usage: npm run probe:bun   (bun is taken from $BUN or PATH)
import { join } from "node:path";
import { CLI_ENTRY, checkBinary, executableName, freshDir, run, SOURCE_CONDITION } from "./probe-common.mjs";

const bun = process.env.BUN ?? "bun";
const dir = freshDir("bun");
const binary = join(dir, executableName("forge-bun"));

// bun bundles the TypeScript sources itself, so no tsc output and no bundler package are involved.
run(bun, [
  "build",
  "--compile",
  "--minify",
  `--conditions=${SOURCE_CONDITION}`,
  CLI_ENTRY,
  "--outfile",
  binary,
]);
checkBinary(binary);
