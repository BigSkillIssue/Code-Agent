// Every fake Apple tool of the xcode-builder tests (Python: FAKE in tests/test_xcode_builder.py). apple-tools.ts
// copies this file, with this Node in the first line, as xcodebuild, xcrun, xcodegen, plutil and screencapture;
// the Mac app a build makes is one more copy. It logs its call to FAKE_LOG and answers from FAKE_STATE.
const { appendFileSync, chmodSync, copyFileSync, existsSync, mkdirSync, readFileSync } = require("node:fs");
const { renameSync, writeFileSync, writeSync } = require("node:fs");
const { basename, dirname, join } = require("node:path");

const self = process.argv[1];
const name = basename(self);
const args = process.argv.slice(2);
const line = [name, ...args].join(" ");
const home = dirname(process.env.FAKE_LOG);
const state = JSON.parse(readFileSync(process.env.FAKE_STATE, "utf8"));
const isApp = dirname(self).endsWith(join("Contents", "MacOS"));

/** The argument after a flag. */
const after = (flag) => args[args.indexOf(flag) + 1];

/** The state's entry whose key this call starts with. */
const forCall = (entries) => Object.entries(entries ?? {}).find(([start]) => line.startsWith(start))?.[1];

/** Writes a file in one step, so that a waiting test never reads half of it. */
function writeWhole(path, text) {
  writeFileSync(`${path}.part`, text);
  renameSync(`${path}.part`, path);
}

/** Runs until it is stopped (two minutes at most, should a test fail), with a child; both pids go to `file`. */
function runForever(file) {
  const child = require("node:child_process").spawn("/bin/sleep", ["120"], { stdio: "inherit" });
  child.on("spawn", () => writeWhole(join(home, file), `${process.pid} ${child.pid}`));
  setTimeout(() => {}, 120_000);
}

/** Waits for a file another fake writes (the app a picture is taken of has to be up). */
function waitForFile(path) {
  const cell = new Int32Array(new SharedArrayBuffer(4));
  for (let i = 0; i < 1500 && !existsSync(path); i++) {
    Atomics.wait(cell, 0, 0, 20);
  }
}

/** Makes what xcodebuild leaves behind: the archive, the app and its test bundle. */
function makeProducts() {
  if (args.includes("archive")) {
    mkdirSync(after("-archivePath"), { recursive: true });
  }
  const destination = after("-destination");
  const simulators = destination.includes("watchOS") ? "Debug-watchsimulator" : "Debug";
  const folder = destination.includes("iOS") ? "Debug-iphonesimulator" : simulators;
  const products = join(after("-derivedDataPath"), "Build", "Products", folder);
  mkdirSync(join(products, "DemoTests.xctest"), { recursive: true });
  if (state.no_app) {
    return;
  }
  const app = join(products, "Demo.app");
  mkdirSync(app, { recursive: true });
  if (folder === "Debug") {
    const programs = join(app, "Contents", "MacOS"); // a Mac app: its program is this script
    mkdirSync(programs, { recursive: true });
    copyFileSync(self, join(programs, basename(state.executable)));
    chmodSync(join(programs, basename(state.executable)), 0o755);
  }
}

/** xcodebuild build, test or archive: `lines` are [1 or 2, text] pairs for stdout and stderr. */
function xcodebuild() {
  makeProducts();
  for (const [fd, text] of state.lines ?? [[1, state.output ?? "** BUILD SUCCEEDED **"]]) {
    writeSync(fd, `${text}\n`);
  }
  process.exitCode = state.exit ?? 0;
}

/** xcrun simctl. */
function simctl() {
  if (args[1] === "list") {
    console.log(JSON.stringify({ devices: state.devices }));
  } else if (args[1] === "boot" && state.booted) {
    console.error("Unable to boot device in current state: Booted");
    process.exitCode = 149;
  } else if (args[1] === "io" && !state.no_png) {
    writeFileSync(args.at(-1), Buffer.from(state.png, "base64"));
  }
}

/** The Mac app: it runs until it is stopped, unless it has to crash. */
function macApp() {
  if (state.app_crashes) {
    console.error("starting\nFatal error: no window");
    process.exitCode = 1;
  } else {
    runForever("app.pids");
  }
}

/** What each tool does when the state has no answer of its own for the call. */
const TOOLS = {
  xcodegen: () => mkdirSync("Demo.xcodeproj", { recursive: true }),
  xcodebuild: () =>
    args.includes("-list")
      ? console.log(JSON.stringify({ project: { name: "Demo", schemes: state.schemes } }))
      : xcodebuild(),
  xcrun: simctl,
  plutil: () => console.log(args[1] === "CFBundleExecutable" ? state.executable : state.bundle_id),
  screencapture: () => {
    waitForFile(join(home, "app.pids"));
    if (!state.no_png) {
      writeFileSync(args.at(-1), Buffer.from(state.png, "base64"));
    }
  },
};

appendFileSync(process.env.FAKE_LOG, `${JSON.stringify([isApp ? "app" : name, ...args])}\n`);
if (state.watch_env) {
  const seen = Object.fromEntries(state.watch_env.map((key) => [key, process.env[key] ?? null]));
  appendFileSync(join(home, "env.jsonl"), `${JSON.stringify([isApp ? "app" : name, seen])}\n`);
}
writeSync(2, forCall(state.warnings) ?? "");
const answer = forCall(state.answers);
if (forCall(state.hangs)) {
  runForever("hung.pids");
} else if (answer) {
  writeSync(1, answer.output);
  process.exitCode = answer.exit ?? 0;
} else if (isApp) {
  macApp();
} else {
  TOOLS[name]();
}
