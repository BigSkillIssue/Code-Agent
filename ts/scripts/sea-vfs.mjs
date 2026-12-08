// Packs the tsc output of the three packages into a ZIP for a bundler-free SEA (`useVfs`, Node >= 26.9).
import { createWriteStream, readdirSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { pipeline } from "node:stream/promises";
import { zipFiles } from "node:zlib";
import { WORKSPACE } from "./probe-common.mjs";

/** Lists the compiled `.js` files below `dist/src` of a package, relative to the package. */
function compiledFiles(packageDir) {
  const srcDir = join(packageDir, "dist", "src");
  return readdirSync(srcDir, { recursive: true, encoding: "utf8" })
    .filter((name) => name.endsWith(".js"))
    .map((name) => join("dist", "src", name));
}

/** Archive entries `[file on disk, name in archive]` for one package mounted under `prefix`. */
function packageEntries(name, prefix) {
  const packageDir = join(WORKSPACE, "packages", name);
  const files = ["package.json", ...compiledFiles(packageDir)];
  // tsc copies the imported package.json into dist; the CLI reads its version from there.
  if (name === "cli") {
    files.push(join("dist", "package.json"));
  }
  // ZIP entry names always use "/", whatever the build machine's separator is.
  return files.map((file) => [join(packageDir, file), `${prefix}/${file.split(/[\\/]/).join("/")}`]);
}

/** Writes the archive and the SEA main script next to it; returns the main script's path. */
export async function writeVfsArchive(archivePath) {
  const entries = [
    ...packageEntries("cli", "cli"),
    ...packageEntries("local", "node_modules/@forge/local"),
    ...packageEntries("core", "node_modules/@forge/core"),
  ];
  await pipeline(zipFiles(entries), createWriteStream(archivePath));
  // The main script sits at the root of the mount, so it reaches the CLI by a relative import.
  const main = join(dirname(archivePath), "main.mjs");
  writeFileSync(main, 'import "./cli/dist/src/main.js";\n');
  return main;
}
