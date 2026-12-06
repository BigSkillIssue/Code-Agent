// Measures the probe binaries (card U04): file size, start time of `--version` (min of 5) and peak RSS.
// Usage: npm run probe:measure   (after probe:sea, probe:sea:vfs, probe:bun and `tsc -b`)
// Peak RSS comes from getrusage(RUSAGE_CHILDREN) via python3, because Node cannot read a child's rusage
// and /proc/<pid>/status is gone by the time a 30 ms process has been reaped. Linux and macOS only.
import { spawnSync } from "node:child_process";
import { existsSync, statSync } from "node:fs";
import { join } from "node:path";
import { performance } from "node:perf_hooks";
import { executableName, PROBE_DIR, WORKSPACE } from "./probe-common.mjs";

const RUNS = 5;
const RSS_SCRIPT =
  "import resource, subprocess, sys; " +
  "subprocess.run(sys.argv[1:], stdout=subprocess.DEVNULL, check=True); " +
  "print(resource.getrusage(resource.RUSAGE_CHILDREN).ru_maxrss)";

/** Returns the fastest of several `--version` runs in milliseconds. */
function minStartMs(command, args) {
  let best = Number.POSITIVE_INFINITY;
  for (let i = 0; i < RUNS; i += 1) {
    const start = performance.now();
    const result = spawnSync(command, [...args, "--version"], { stdio: "ignore" });
    const elapsed = performance.now() - start;
    if (result.status !== 0) {
      throw new Error(`${command} --version exited with ${result.status}`);
    }
    best = Math.min(best, elapsed);
  }
  return best;
}

/** Returns the peak resident set size of one `--version` run in MiB, or undefined if it cannot be measured. */
function peakRssMiB(command, args) {
  if (process.platform === "win32") {
    return undefined;
  }
  const result = spawnSync("python3", ["-c", RSS_SCRIPT, command, ...args, "--version"], {
    encoding: "utf8",
  });
  if (result.error !== undefined) {
    console.warn(`peak RSS not measured: python3 could not start (${result.error.message})`);
    return undefined;
  }
  const value = Number((result.stdout ?? "").trim());
  if (result.status !== 0 || !Number.isFinite(value) || value <= 0) {
    console.warn(`peak RSS not measured for ${command}: exit ${result.status}, ${result.stderr.trim()}`);
    return undefined;
  }
  // ru_maxrss is in KiB on Linux and in bytes on macOS.
  return process.platform === "darwin" ? value / 1024 / 1024 : value / 1024;
}

/** Measures one candidate and returns a table row. */
function measure(label, file, command, args) {
  const sizeMiB = statSync(file).size / 1024 / 1024;
  const rss = peakRssMiB(command, args);
  return {
    candidate: label,
    "size MiB": sizeMiB.toFixed(1),
    "start ms (min of 5)": minStartMs(command, args).toFixed(1),
    "peak RSS MiB": rss === undefined ? "n/a" : rss.toFixed(1),
  };
}

const cliJs = join(WORKSPACE, "packages", "cli", "dist", "src", "main.js");
const candidates = [
  ["SEA (bun bundle + code cache)", join(PROBE_DIR, "sea", executableName("forge-sea"))],
  ["SEA (VFS, no bundler)", join(PROBE_DIR, "sea-vfs", executableName("forge-sea-vfs"))],
  ["bun --compile", join(PROBE_DIR, "bun", executableName("forge-bun"))],
];
const rows = [];
for (const [label, file] of candidates) {
  if (existsSync(file)) {
    rows.push(measure(label, file, file, []));
  }
}
if (existsSync(cliJs)) {
  rows.push(
    measure(`node ${process.versions.node} + tsc output`, process.execPath, process.execPath, [cliJs]),
  );
}
console.table(rows);
