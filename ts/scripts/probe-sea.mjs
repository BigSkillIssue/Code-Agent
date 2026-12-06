// Builds the probe CLI as a Node single executable application (SEA) and runs it (card U04).
// Usage: npm run probe:sea       bundle with bun, then `node --build-sea` (needs Node >= 25.5)
//        npm run probe:sea:vfs   no bundler: tsc output mounted as SEA VFS (needs Node >= 26.9)
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import {
  CLI_ENTRY,
  checkBinary,
  executableName,
  fail,
  freshDir,
  run,
  SOURCE_CONDITION,
  WORKSPACE,
} from "./probe-common.mjs";
import { writeVfsArchive } from "./sea-vfs.mjs";

/** True when the running Node is at least the given major.minor version. */
function nodeAtLeast(major, minor) {
  const [haveMajor = 0, haveMinor = 0] = process.versions.node.split(".").map(Number);
  return haveMajor > major || (haveMajor === major && haveMinor >= minor);
}

const args = process.argv.slice(2);
if (args.some((arg) => arg !== "--vfs")) {
  fail(`unknown arguments: ${args.join(" ")} (only --vfs is accepted)`);
}
const useVfs = args.includes("--vfs");
if (!nodeAtLeast(25, 5) || (useVfs && !nodeAtLeast(26, 9))) {
  fail(`node ${process.versions.node} cannot build this SEA (--build-sea needs 25.5, --vfs needs 26.9)`);
}

const dir = freshDir(useVfs ? "sea-vfs" : "sea");
const binary = join(dir, executableName(useVfs ? "forge-sea-vfs" : "forge-sea"));
const config = { mainFormat: "module", output: binary, disableExperimentalSEAWarning: true };

if (useVfs) {
  // VFS cannot be combined with the code cache (Node docs), so this variant starts slower.
  // A clean build, so no output of renamed or deleted sources ends up in the archive.
  const tsc = join(WORKSPACE, "node_modules", "typescript", "bin", "tsc");
  run(process.execPath, [tsc, "-b", "--clean"]);
  run(process.execPath, [tsc, "-b"]);
  const archive = join(dir, "app.zip");
  const main = await writeVfsArchive(archive);
  Object.assign(config, { main, useVfs: true, vfsArchive: archive });
} else {
  // A SEA runs exactly one script, so the three packages are bundled into one ES module first.
  // bun serves as the bundler here because it is a tool on the build machine, not an npm package.
  const bundle = join(dir, "forge.mjs");
  const bun = process.env.BUN ?? "bun";
  run(bun, [
    "build",
    "--target=node",
    "--format=esm",
    `--conditions=${SOURCE_CONDITION}`,
    CLI_ENTRY,
    "--outfile",
    bundle,
  ]);
  Object.assign(config, { main: bundle, useCodeCache: true });
}

const configPath = join(dir, "sea-config.json");
writeFileSync(configPath, `${JSON.stringify(config, null, 2)}\n`);
run(process.execPath, ["--build-sea", configPath]);
if (process.platform === "darwin") {
  // Injecting the blob breaks node's signature, and macOS refuses to start unsigned arm64 binaries;
  // the Node SEA docs prescribe an ad-hoc signature after --build-sea.
  run("codesign", ["--sign", "-", "--force", binary]);
}
checkBinary(binary);
