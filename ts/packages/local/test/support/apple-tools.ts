// The fake Apple tools of the xcode-builder tests (Python: the class Fakes in tests/test_xcode_builder.py): the
// programs on PATH, their log and the answers they give. POSIX only: they are scripts with a "#!" line.
import { chmodSync, existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { AppleBuildError, AppleConfig } from "@forge/core";
import { vi } from "vitest";
import { XcodeBuilder, type XcodeBuilderOptions } from "../../src/index.js";
import { treePids, waitFor } from "./processes.js";

/** The picture every fake camera takes. */
export const PNG = Buffer.from("\x89PNG\r\n\x1a\nfake", "latin1");

/** Tests with many small programs get this long: a slow CI machine takes 200 ms to start one. */
export const SLOW = { timeout: 60_000 };

/** Why the tests with fake tools do not run on Windows. */
export const POSIX_ONLY = "(skipped on Windows: the fake tools are scripts)";

const TOOLS = ["xcodebuild", "xcrun", "xcodegen", "plutil", "screencapture"] as const;
const SOURCE = fileURLToPath(new URL("./fake-apple-tool.cjs", import.meta.url));

/** A simulator as `simctl list` prints it. */
export function simulator(name: string, udid: string): Record<string, unknown> {
  return { name, udid, state: "Shutdown", isAvailable: true };
}

const DEVICES = {
  "com.apple.CoreSimulator.SimRuntime.iOS-17-5": [simulator("iPhone 15", "OLD1")],
  "com.apple.CoreSimulator.SimRuntime.iOS-18-2": [
    simulator("iPhone 16", "PHONE"),
    simulator("iPad Air 11-inch (M2)", "TABLET"),
  ],
  "com.apple.CoreSimulator.SimRuntime.watchOS-11-2": [simulator("Apple Watch Series 9 (45mm)", "WATCH")],
};

/** What the fakes answer; see fake-apple-tool.cjs. */
export interface FakeState {
  schemes?: string[];
  devices?: Record<string, unknown>;
  /** What xcodebuild prints for a build, and how it exits. */
  output?: string;
  /** The same as `[1 or 2, line]` pairs, for stdout and stderr. */
  lines?: [fd: 1 | 2, line: string][];
  exit?: number;
  /** The build makes no app. */
  no_app?: boolean;
  /** The name of the app a build makes, without its ending; default Demo. */
  app_name?: string;
  /** The mode of the Mac app's program; default 0755. */
  app_mode?: number;
  /** Once asked to quit, the Mac app takes this long, then writes `app.saved` and ends. */
  app_quit_ms?: number;
  /** The cameras end well but write no picture. */
  no_png?: boolean;
  /** What the cameras make instead: a named pipe, a folder, or a file of this size (a hole after the picture). */
  picture?: "pipe" | "folder" | { bytes: number };
  /** The Mac's camera adds the appearances of the Mac apps that run to its picture, joined by "+". */
  show_apps?: boolean;
  /** What the calls that start with a key print to stderr before they answer. */
  warnings?: Record<string, string>;
  /** Every simulator runs already, although `simctl list` does not say so yet. */
  booted?: boolean;
  /** How long a simulator boots; default 0. */
  boot_ms?: number;
  bundle_id?: string;
  executable?: string;
  app_crashes?: boolean;
  /** Output and exit code of the calls that start with a key ("xcrun simctl ui"). */
  answers?: Record<string, { output: string; exit?: number }>;
  /** Calls that start with a key never end; they write their pids to `hung.pids`. */
  hangs?: Record<string, true>;
  /** The calls that start with a key wait this long (milliseconds) before they do anything. */
  delays?: Record<string, number>;
  /** Variables whose values each call writes down. */
  watch_env?: string[];
}

/** The fake tools, alone on PATH until `vi.unstubAllEnvs()`. */
export class AppleFakes {
  readonly #folder: string;
  readonly #log: string;
  readonly #stateFile: string;
  #state: FakeState & { png: string };

  /** Installs the tools in `<folder>/bin`; `skip` leaves one out. */
  constructor(folder: string, skip?: (typeof TOOLS)[number]) {
    this.#folder = folder;
    this.#log = join(folder, "log.jsonl");
    this.#stateFile = join(folder, "state.json");
    const bin = join(folder, "bin");
    mkdirSync(bin);
    const script = `#!${process.execPath}\n${readFileSync(SOURCE, "utf8")}`;
    for (const tool of TOOLS.filter((name) => name !== skip)) {
      writeFileSync(join(bin, tool), script);
      chmodSync(join(bin, tool), 0o755);
    }
    writeFileSync(this.#log, "");
    this.#state = {
      schemes: ["Demo_iOS", "Demo_macOS", "Demo_watchOS"],
      devices: DEVICES,
      png: PNG.toString("base64"),
      bundle_id: "com.example.demo",
      executable: "Demo",
      app_name: "Demo",
    };
    this.set({});
    vi.stubEnv("PATH", bin);
    vi.stubEnv("FAKE_LOG", this.#log);
    vi.stubEnv("FAKE_STATE", this.#stateFile);
  }

  /** Changes some of the answers. */
  set(state: FakeState): void {
    this.#state = { ...this.#state, ...state };
    writeFileSync(this.#stateFile, JSON.stringify(this.#state));
  }

  /** Every call so far, the tool's name first; the Mac app is called `app`. */
  all(): string[][] {
    return jsonLines<string[]>(this.#log);
  }

  /** The arguments of a tool's calls. */
  calls(tool: (typeof TOOLS)[number] | "app"): string[][] {
    return this.all()
      .filter(([name]) => name === tool)
      .map((call) => call.slice(1));
  }

  /** The arguments of the `xcrun simctl` calls. */
  simctl(): string[][] {
    return this.calls("xcrun").map((call) => call.slice(1));
  }

  /** The simulators that were shut down, in order. */
  shutdowns(): (string | undefined)[] {
    return this.simctl()
      .filter(([verb]) => verb === "shutdown")
      .map((call) => call[1]);
  }

  /** The simulators that run now (or are booting), whoever started them. */
  running(): string[] {
    const folder = join(this.#folder, "simulators");
    return existsSync(folder) ? readdirSync(folder).filter((name) => !name.endsWith(".part")) : [];
  }

  /** Somebody else starts a simulator: `simctl list` shows it as Booted. */
  start(udid: string): void {
    const folder = join(this.#folder, "simulators");
    mkdirSync(folder, { recursive: true });
    writeFileSync(join(folder, udid), "0");
  }

  /** The watched variables a tool saw, one record per call. */
  seenEnv(tool: string): Record<string, string | null>[] {
    return jsonLines<[string, Record<string, string | null>]>(join(this.#folder, "env.jsonl"))
      .filter(([name]) => name === tool)
      .map(([, env]) => env);
  }

  /** Pids of the hanging call (`hung`) or the Mac app (`app`) and its child, once they run. */
  async pids(which: "hung" | "app"): Promise<number[]> {
    return treePids(join(this.#folder, `${which}.pids`), 30_000);
  }

  /** Waits until a call that starts with these words was made. */
  async called(...words: string[]): Promise<boolean> {
    const made = (): boolean => this.all().some((call) => words.every((word, i) => call[i] === word));
    return waitFor(made, 30_000);
  }
}

/** The values of a JSON-lines file, none when it is missing. */
function jsonLines<T>(path: string): T[] {
  if (!existsSync(path)) {
    return [];
  }
  const lines = readFileSync(path, "utf8").split("\n").slice(0, -1); // a line being written has no "\n" yet
  return lines.map((line): T => JSON.parse(line));
}

/** An XcodeGen project `Demo` in `folder`. */
export function newProject(folder: string): string {
  const root = join(folder, "Demo");
  mkdirSync(root);
  writeFileSync(join(root, "project.yml"), "name: Demo\n");
  return root;
}

/** A builder with its data in `<folder>/data` that does not wait for apps to show themselves. */
export function newBuilder(root: string, folder: string, options: XcodeBuilderOptions = {}): XcodeBuilder {
  return new XcodeBuilder(root, AppleConfig.parse({}), {
    dataDir: join(folder, "data"),
    launchWaitS: 0,
    ...options,
  });
}

/** What is left in the builder's log folder (nothing, once a program has ended). */
export function logsLeft(folder: string): string[] {
  const logs = join(folder, "data", "logs");
  return existsSync(logs) ? readdirSync(logs) : [];
}

/** The AppleBuildError a step ends with; any other end fails the test. */
export async function buildError(step: Promise<unknown>): Promise<AppleBuildError> {
  const end = await step.then(
    () => "it succeeded",
    (error: unknown) => error,
  );
  if (!(end instanceof AppleBuildError)) {
    throw new Error("expected an AppleBuildError", { cause: end });
  }
  return end;
}

/** The argument after a flag. */
export function after(call: string[] | undefined, flag: string): string | undefined {
  return call?.[call.indexOf(flag) + 1];
}
