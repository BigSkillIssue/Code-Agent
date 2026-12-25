// AppleBuilder on this Mac: XcodeGen, xcodebuild and simctl (Python: local/xcode_builder.py). Builds go to a
// folder of their own outside the project (DerivedData, archives), and no signing key is used here: simulators
// need no signature, and archives are signed for the App Store later, where the signing keys are. What the tools
// print and which arguments they get is in @forge/core (factory/apple-build.ts, apple-devices.ts, apple-argv.ts).
import { createHash } from "node:crypto";
import { join, resolve } from "node:path";
import {
  type AppleAction,
  AppleBuildError,
  type AppleBuildResult,
  type AppleConfig,
  type ApplePlatform,
  type AppleReleaseBuilder,
  type AppleScreen,
  archiveArgv,
  archiveName,
  buildArgv,
  checkedBundleId,
  checkedExecutable,
  checkedScheme,
  chooseDevice,
  chooseScheme,
  GENERIC,
  imagePart,
  listArgv,
  ownCopy,
  PRODUCTS,
  parseBuild,
  parseToolJson,
  pyStrip,
  releaseArgv,
  SIMCTL_LIST_ARGV,
  type SimDevice,
  STEP_TIMEOUT_S,
  schemesOf,
  simulatorDestination,
  XCODEGEN_ARGV,
  type XcodeTarget,
} from "@forge/core";
import { exitCodeOf, launch, type Started } from "../executor/launch.js";
import { closeFd } from "../runtime/fd.js";
import { forgeHome } from "../runtime/forge-home.js";
import { stopTree } from "../runtime/process-tree.js";
import { findProject, isFile, namesWithEnding, PROJECT_SPEC } from "./apple-project.js";
import { clearApps, clearPlace, openAnew, readLog, readPicture } from "./data-files.js";
import {
  endWithin,
  expectSuccess,
  lastLine,
  pause,
  type RunOptions,
  type RunResult,
  runTool,
  toolEnv,
} from "./run-tool.js";
import { Simulators } from "./simulators.js";
import { StepQueue } from "./step-queue.js";

const INSTALL_TIMEOUT_S = 300;
const CAMERA_TIMEOUT_S = 60;
const APP_GRACE_MS = 10_000; // for the Mac app to quit by itself

/** Settings of an XcodeBuilder that have a default. */
export interface XcodeBuilderOptions {
  /** DerivedData, archives, pictures and logs; default: a folder per project in `<forgeHome()>/apple`. */
  dataDir?: string;
  /** Seconds an app gets to show itself before its picture is taken; default 4. */
  launchWaitS?: number;
  /** Ends the running step and starts nothing more, except in `close()`. */
  signal?: AbortSignal;
  /** Laid over the environment without secrets, taken as it is. */
  env?: Readonly<Record<string, string>>;
}

/**
 * Builds the project at `root` with the Xcode of this Mac. `build`, `releaseArchive`, `screenshot` and `close` run
 * one after the other, in the order of the calls.
 */
export class XcodeBuilder implements AppleReleaseBuilder {
  /** The folder of everything the builder makes. */
  readonly data: string;
  private readonly launchWaitS: number;
  private readonly signal: AbortSignal | undefined;
  private readonly env: Readonly<Record<string, string>>;
  private readonly steps = new StepQueue();
  private readonly simulators: Simulators;

  /** A builder for the project at `root`; nothing runs yet. */
  constructor(
    private readonly root: string,
    private readonly cfg: AppleConfig,
    options: XcodeBuilderOptions = {},
  ) {
    const key = createHash("sha256").update(root, "utf8").digest("hex").slice(0, 12);
    // Absolute, because the tools run in the project's folder, not in this process's.
    this.data = resolve(options.dataDir || join(forgeHome(), "apple", key));
    this.launchWaitS = options.launchWaitS ?? 4;
    this.signal = options.signal;
    this.env = options.env ?? {};
    this.simulators = new Simulators((argv, timeoutS, how) => this.run(argv, timeoutS, how), this.signal);
  }

  /** Build, test or archive for one platform. */
  async build(platform: ApplePlatform, action: AppleAction, scheme?: string): Promise<AppleBuildResult> {
    return this.steps.run(() => this.buildNow(platform, action, scheme), this.signal);
  }

  /**
   * An archive for the App Store with this build number (every target, so the Watch app's matches the iPhone
   * app's); the Mac's is signed ad hoc, the others are left unsigned.
   */
  async releaseArchive(
    platform: ApplePlatform,
    buildNumber: number,
    scheme?: string,
  ): Promise<AppleBuildResult> {
    return this.steps.run(() => this.releaseNow(platform, buildNumber, scheme), this.signal);
  }

  /** Build the app, start it and take a picture of the device's screen (or the Mac's). */
  async screenshot(platform: ApplePlatform, device?: string, dark = false): Promise<AppleScreen> {
    const take =
      platform === "macos" ? () => this.macScreen(dark) : () => this.simulatorScreen(platform, device, dark);
    return this.steps.run(take, this.signal);
  }

  /** Shut down the simulators this builder started, also after an abort. */
  async close(): Promise<void> {
    // Without the signal: an abort must not keep the simulators from going down.
    return this.steps.run(() => this.simulators.shutDownAll());
  }

  /** Exit code and output (stdout and stderr together) of one command in the project. */
  async run(
    argv: readonly string[],
    timeoutS: number = STEP_TIMEOUT_S,
    options: RunOptions = {},
  ): Promise<RunResult> {
    return runTool(argv, {
      cwd: this.root,
      env: toolEnv(this.env),
      data: this.data,
      timeoutS,
      signal: options.ignoreAbort ? undefined : this.signal,
      split: options.split ?? false,
    });
  }

  // the steps --------------------------------------------------------------------------------------------------

  /** `build`, once it is its turn. */
  private async buildNow(
    platform: ApplePlatform,
    action: AppleAction,
    scheme: string | undefined,
  ): Promise<AppleBuildResult> {
    const target = await this.target(platform, scheme);
    if (action === "archive") {
      const archive = this.archivePath(archiveName(target.scheme, platform));
      return this.archive(platform, target, archiveArgv(target, platform, archive), archive);
    }
    const destination =
      action === "test" && platform !== "macos"
        ? simulatorDestination(platform, (await this.device(platform)).udid)
        : GENERIC[platform];
    const { code, output } = await this.run(buildArgv(target, destination, action), this.cfg.timeout_s);
    return parseBuild(output, code === 0, platform, action, target.scheme, "");
  }

  /** `releaseArchive`, once it is its turn. */
  private async releaseNow(
    platform: ApplePlatform,
    buildNumber: number,
    scheme: string | undefined,
  ): Promise<AppleBuildResult> {
    const target = await this.target(platform, scheme);
    const archive = this.archivePath(archiveName(target.scheme, platform, buildNumber));
    return this.archive(platform, target, releaseArgv(target, platform, archive, buildNumber), archive);
  }

  // project, scheme, device ------------------------------------------------------------------------------------

  /** What to build: the project (made by XcodeGen when it has a project.yml), the scheme, and where. */
  private async target(platform: ApplePlatform, given?: string): Promise<XcodeTarget> {
    this.signal?.throwIfAborted();
    if (await isFile(join(this.root, PROJECT_SPEC))) {
      await this.checked(XCODEGEN_ARGV);
    }
    const project = await findProject(this.root);
    const scheme = given ? checkedScheme(given) : await this.scheme(project, platform);
    return { project, scheme, derived: join(this.data, "DerivedData") };
  }

  /** The scheme for the platform: by its name, or the only one there is. */
  private async scheme(project: readonly string[], platform: ApplePlatform): Promise<string> {
    const { output, stderr } = await this.checked(listArgv(project), STEP_TIMEOUT_S, { split: true });
    return chooseScheme(schemesOf(parseToolJson("xcodebuild -list", output, stderr)), platform);
  }

  /** The simulator: the wanted one, else the configured one or the newest of its family. */
  private async device(platform: ApplePlatform, wanted?: string): Promise<SimDevice> {
    const { output, stderr } = await this.checked(SIMCTL_LIST_ARGV, STEP_TIMEOUT_S, { split: true });
    const listing = parseToolJson("xcrun simctl list", output, stderr);
    return chooseDevice(listing, platform, wanted, this.cfg.devices);
  }

  /** The path of an archive. */
  private archivePath(name: string): string {
    return join(this.data, "archives", name);
  }

  /** Runs xcodebuild for an archive; the result names it only when it was made. */
  private async archive(
    platform: ApplePlatform,
    target: XcodeTarget,
    argv: readonly string[],
    archive: string,
  ): Promise<AppleBuildResult> {
    const { code, output } = await this.run(argv, this.cfg.timeout_s);
    const artifact = code === 0 ? archive : "";
    return parseBuild(output, code === 0, platform, "archive", target.scheme, artifact);
  }

  // screenshots ------------------------------------------------------------------------------------------------

  /** Runs the app in a simulator and takes a picture of its screen. */
  private async simulatorScreen(
    platform: ApplePlatform,
    device: string | undefined,
    dark: boolean,
  ): Promise<AppleScreen> {
    const simulator = await this.device(platform, device);
    const { udid, name } = simulator;
    // Built for any simulator: Xcode then need not know the device, and the device boots only once the app is
    // ready.
    const app = await this.builtApp(platform);
    const bundle = checkedBundleId(await this.plistValue(join(app, "Info.plist"), "CFBundleIdentifier"));
    await this.simulators.start(simulator);
    if (platform !== "watchos") {
      // The Watch has no light appearance.
      await this.checked(["xcrun", "simctl", "ui", udid, "appearance", dark ? "dark" : "light"]);
    }
    await this.checked(["xcrun", "simctl", "install", udid, app], INSTALL_TIMEOUT_S);
    await this.checked(["xcrun", "simctl", "launch", "--terminate-running-process", udid, bundle]);
    await pause(this.launchWaitS, this.signal);
    const shot = this.shotPath(`${platform}-${udid}.png`);
    await clearPlace(this.data, shot); // an older picture must never pass for the new one
    await this.checked(["xcrun", "simctl", "io", udid, "screenshot", "--type=png", shot]);
    return this.screen(platform, name, dark || platform === "watchos", shot);
  }

  /** Builds for any device of the platform and finds the app it made. */
  private async builtApp(platform: ApplePlatform): Promise<string> {
    const target = await this.target(platform);
    const products = join(target.derived, "Build", "Products", PRODUCTS[platform]);
    // An app from before a renaming would stay there, and could be taken for the new one.
    await clearApps(this.data, products);
    const argv = buildArgv(target, GENERIC[platform], "build");
    const { code, output } = await this.run(argv, this.cfg.timeout_s);
    if (code !== 0) {
      const { issues } = parseBuild(output, false, platform, "build", target.scheme, "");
      const first = issues.find((issue) => issue.severity === "error")?.message;
      throw new AppleBuildError(
        `the build failed: ${first || "see apple_build"}`,
        "fix the build with apple_build first",
      );
    }
    const [app] = await namesWithEnding(products, ".app");
    if (app === undefined) {
      throw new AppleBuildError(`the build made no app in ${products}`);
    }
    return join(products, app);
  }

  /** A value of an Info.plist. */
  private async plistValue(plist: string, key: string): Promise<string> {
    const { output } = await this.checked(["plutil", "-extract", key, "raw", "-o", "-", plist]);
    return ownCopy(pyStrip(output));
  }

  /** Starts the Mac app in the wanted appearance and takes a picture of the screen. */
  private async macScreen(dark: boolean): Promise<AppleScreen> {
    const app = join(await this.builtApp("macos"), "Contents");
    const program = checkedExecutable(await this.plistValue(join(app, "Info.plist"), "CFBundleExecutable"));
    const shot = this.shotPath("macos.png");
    const log = await openAnew(this.data, this.shotPath("macos.log"));
    try {
      const started = await this.startApp(join(app, "MacOS", program), dark, log);
      try {
        await this.expectRunning(started, log);
        await clearPlace(this.data, shot);
        await this.checked(["screencapture", "-x", shot], CAMERA_TIMEOUT_S);
      } finally {
        await stopTree(started.child, { graceMs: APP_GRACE_MS });
      }
    } finally {
      await closeFd(log);
    }
    return this.screen("macos", "Mac", dark, shot);
  }

  /**
   * Starts the Mac app. Started directly (not with `open`), the app is ours to stop, and a defaults argument sets
   * the appearance for this app alone instead of for the whole Mac.
   */
  private async startApp(program: string, dark: boolean, log: number): Promise<Started> {
    this.signal?.throwIfAborted();
    const argv = [program, "-AppleInterfaceStyle", dark ? "Dark" : "Light"];
    const env = toolEnv(this.env);
    const started = await launch(argv, { cwd: this.root, env, stdio: ["ignore", log, log] });
    if ("error" in started) {
      throw new AppleBuildError(`the app could not be started: ${started.error}`);
    }
    return started;
  }

  /** Waits for the app to show itself; an app that quits by then is an error. */
  private async expectRunning(started: Started, log: number): Promise<void> {
    const ending = await endWithin(started, this.launchWaitS, this.signal);
    if (ending === null) {
      return;
    }
    const last = lastLine(await readLog(log, "the app"));
    throw new AppleBuildError(
      `the app quit right after it started (exit code ${exitCodeOf(ending)})${last === "" ? "" : `: ${last}`}`,
      "run its tests with apple_build, or read its log",
    );
  }

  /** The path of a picture or of the Mac app's log. */
  private shotPath(name: string): string {
    return join(this.data, "shots", name);
  }

  /** The picture a camera wrote to `shot`. */
  private async screen(
    platform: ApplePlatform,
    device: string,
    dark: boolean,
    shot: string,
  ): Promise<AppleScreen> {
    const png = await readPicture(this.data, shot);
    return { platform, device, dark, image: imagePart("image/png", png.toString("base64")) };
  }

  /** Runs a command that has to work. */
  private async checked(
    argv: readonly string[],
    timeoutS: number = STEP_TIMEOUT_S,
    options: RunOptions = {},
  ): Promise<RunResult> {
    return expectSuccess(argv, await this.run(argv, timeoutS, options));
  }
}
