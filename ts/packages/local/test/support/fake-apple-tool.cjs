// Every fake Apple tool of the xcode-builder tests (Python: FAKE in tests/test_xcode_builder.py). apple-tools.ts
// copies this file, with this Node in the first line, as xcodebuild, xcrun, xcodegen, plutil and screencapture;
// the Mac app a build makes is one more copy. It logs its call to FAKE_LOG and answers from FAKE_STATE.
const { appendFileSync, chmodSync, copyFileSync, existsSync, mkdirSync, readFileSync } = require("node:fs");
const { readdirSync, renameSync, rmSync, truncateSync, writeFileSync, writeSync } = require("node:fs");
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

/** Does nothing for a while. */
function sleep(ms) {
  Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms);
}

/** Waits until something is there (the app a picture is taken of has to be up). */
function waitFor(isThere) {
  for (let i = 0; i < 1500 && !isThere(); i++) {
    sleep(20);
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
  const app = join(products, `${state.app_name}.app`);
  mkdirSync(app, { recursive: true });
  if (folder === "Debug") {
    const programs = join(app, "Contents", "MacOS"); // a Mac app: its program is this script
    mkdirSync(programs, { recursive: true });
    copyFileSync(self, join(programs, basename(state.executable)));
    chmodSync(join(programs, basename(state.executable)), state.app_mode ?? 0o755);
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

/** What the camera leaves at `path`: the picture, or what `state.picture` says. */
function takePicture(path) {
  if (state.picture === "pipe") {
    require("node:child_process").execFileSync("/usr/bin/mkfifo", [path]);
  } else if (state.picture === "folder") {
    mkdirSync(path);
  } else if (!state.no_png) {
    writeFileSync(path, Buffer.concat([Buffer.from(state.png, "base64"), Buffer.from(appsOnScreen())]));
    if (state.picture) {
      truncateSync(path, state.picture.bytes); // a hole: nothing on the disk
    }
  }
}

const APPS = join(home, "apps"); // one file per Mac app that was started: its pid and appearance

/** With `state.show_apps` the appearances of the Mac apps that run now, once there is one. */
function appsOnScreen() {
  if (!state.show_apps || name !== "screencapture") {
    return "";
  }
  const isUp = (pid) => {
    try {
      return process.kill(Number(pid), 0);
    } catch {
      return false;
    }
  };
  const running = () => (existsSync(APPS) ? readdirSync(APPS).filter(isUp) : []);
  waitFor(() => running().length > 0);
  const shown = running().map((pid) => readFileSync(join(APPS, pid), "utf8"));
  return shown.sort().join("+");
}

const SIMULATORS = join(home, "simulators"); // one file per simulator that runs: when it is up

/** When a simulator is up, or null when it is shut down. */
const upAt = (udid) =>
  existsSync(join(SIMULATORS, udid)) ? Number(readFileSync(join(SIMULATORS, udid), "utf8")) : null;

/** CoreSimulator's state of a simulator. It boots in a service of its own: stopping simctl does not stop that. */
function simulatorState(udid) {
  const up = upAt(udid);
  return up === null ? "Shutdown" : up > Date.now() ? "Booting" : "Booted";
}

/** Starts a simulator and waits until it is up. */
function startSimulator(udid) {
  mkdirSync(SIMULATORS, { recursive: true });
  if (upAt(udid) === null) {
    writeWhole(join(SIMULATORS, udid), String(Date.now() + (state.boot_ms ?? 0)));
  }
  sleep(Math.max(0, (upAt(udid) ?? 0) - Date.now()));
}

/** simctl's end when a simulator is in the wrong state for the command. */
function wrongState(what, current) {
  console.error("An error was encountered processing the command (domain=com.apple.CoreSimulator.SimError):");
  console.error(`Unable to ${what} device in current state: ${current}`);
  process.exitCode = 149;
}

/** The simulators as `simctl list` shows them: `state.devices` with the states of now. */
function listSimulators() {
  const now = (device) =>
    device?.udid && simulatorState(device.udid) !== "Shutdown"
      ? { ...device, state: simulatorState(device.udid) }
      : device;
  const runtimes = Object.entries(state.devices).map(([runtime, listed]) => [runtime, listed.map(now)]);
  return JSON.stringify({ devices: Object.fromEntries(runtimes) });
}

/** xcrun simctl. `state.booted` lets every simulator run already, although `list` was not told yet. */
function simctl() {
  const [, verb] = args;
  const udid = verb === "launch" ? args[3] : args[2];
  const isUp = state.booted || simulatorState(udid) === "Booted";
  if (verb === "list") {
    console.log(listSimulators());
  } else if (verb === "boot" && (state.booted || upAt(udid) !== null)) {
    wrongState("boot", state.booted ? "Booted" : simulatorState(udid));
  } else if (verb === "boot") {
    startSimulator(udid);
  } else if (verb === "bootstatus" && !isUp) {
    startSimulator(udid); // "-b": a simulator that is shut down is started
  } else if (verb === "shutdown" && !state.booted && upAt(udid) === null) {
    wrongState("shutdown", "Shutdown");
  } else if (verb === "shutdown") {
    rmSync(join(SIMULATORS, udid), { force: true });
  } else if (!isUp) {
    wrongState("lookup", simulatorState(udid));
  } else if (verb === "io") {
    takePicture(args.at(-1));
  }
}

/** The Mac app: it runs until it is stopped, unless it has to crash. */
function macApp() {
  if (state.app_crashes) {
    console.error("starting\nFatal error: no window");
    process.exitCode = 1;
    return;
  }
  mkdirSync(APPS, { recursive: true });
  writeWhole(join(APPS, String(process.pid)), args.at(-1));
  if (state.app_quit_ms !== undefined) {
    // Asked to quit, it takes its time to save what it has.
    process.on("SIGTERM", () =>
      setTimeout(() => {
        writeWhole(join(home, "app.saved"), "saved");
        process.exit(0);
      }, state.app_quit_ms),
    );
  }
  runForever("app.pids");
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
    waitFor(() => existsSync(join(home, "app.pids")));
    takePicture(args.at(-1));
  },
};

appendFileSync(process.env.FAKE_LOG, `${JSON.stringify([isApp ? "app" : name, ...args])}\n`);
if (state.watch_env) {
  const seen = Object.fromEntries(state.watch_env.map((key) => [key, process.env[key] ?? null]));
  appendFileSync(join(home, "env.jsonl"), `${JSON.stringify([isApp ? "app" : name, seen])}\n`);
}
writeSync(2, forCall(state.warnings) ?? "");
sleep(forCall(state.delays) ?? 0);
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
