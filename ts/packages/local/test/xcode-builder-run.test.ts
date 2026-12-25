// How the builder runs programs (Python: XcodeBuilder.run, start and checked), and what the decisions at the end of
// docs/umbau/u41bc-port-note.md add: one log file for stdout and stderr (2), the whole process tree stops at the
// time limit (3), and no secrets in the environment (4). Aborting is in xcode-builder-abort.test.ts. Decisions A4
// and A7 of docs/umbau/review-phase2.md are here, too: what a program leaves behind, EACCES and long time limits.
import { chmodSync, existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { AppleConfig } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QUIET_ENV, XcodeBuilder } from "../src/index.js";
import {
  AppleFakes,
  buildError,
  logsLeft,
  newBuilder,
  newProject,
  POSIX_ONLY,
  SLOW,
} from "./support/apple-tools.js";
import { allGone, isRunning, makeRoot, nodeArgv, removeRoot, treePids } from "./support/processes.js";

const WINDOWS = process.platform === "win32";

let folder = "";
let root = "";

beforeEach(() => {
  folder = makeRoot("forge-xcode-run-");
  root = newProject(folder);
});

afterEach(() => {
  vi.unstubAllEnvs();
  removeRoot(folder);
});

/** A shell program that starts a child, writes "<own pid> <child pid>" to `pidFile` and never ends. */
function treeArgv(pidFile: string): string[] {
  const code = `/bin/sleep 120 & echo "$$ $!" > '${pidFile}'; wait`;
  return ["/bin/sh", "-c", code];
}

describe.skipIf(WINDOWS)(`output and exit codes ${POSIX_ONLY}`, SLOW, () => {
  it("keeps stdout and stderr in the order they were written", async () => {
    const code = `const { writeSync } = require("node:fs");
      for (let i = 0; i < 50; i++) { writeSync(1, "out " + i + "\\n"); writeSync(2, "err " + i + "\\n"); }`;
    const { code: exit, output } = await newBuilder(root, folder).run(nodeArgv(code));
    const expected = Array.from({ length: 50 }, (_, i) => `out ${i}\nerr ${i}\n`).join("");
    expect([exit, output]).toEqual([0, expected]);
  });

  it("keeps stderr apart when asked to", async () => {
    const code = `const { writeSync } = require("node:fs");
      writeSync(1, "a\\n"); writeSync(2, "b\\n"); writeSync(1, "c\\n"); process.exitCode = 3;`;
    const result = await newBuilder(root, folder).run(nodeArgv(code), 120, { split: true });
    expect(result).toEqual({ code: 3, output: "a\nc\n", stderr: "b\n" });
  });

  it("reads a build's messages from both streams in order", async () => {
    const fakes = new AppleFakes(folder);
    fakes.set({
      lines: [
        [2, "/a/A.swift:1:1: error: first"],
        [1, "/a/B.swift:2:1: warning: second"],
        [2, "error: third"],
        [1, "** BUILD FAILED **"],
      ],
      exit: 65,
    });
    const result = await newBuilder(root, folder).build("ios", "build");
    expect(result.issues.map((issue) => issue.message)).toEqual(["first", "second", "third"]);
    expect(result.log_tail.split("\n").at(-1)).toBe("** BUILD FAILED **");
  });

  it("runs in the project folder without input and decodes broken UTF-8", async () => {
    const code = `const fs = require("node:fs"); console.log(process.cwd());
      console.log(fs.readFileSync(0).length); fs.writeSync(1, Buffer.from([0x66, 0xff, 0x0a]));`;
    const { output } = await newBuilder(root, folder).run(nodeArgv(code));
    expect(output).toBe(`${root}\n0\nf\ufffd\n`);
  });

  it("returns the exit code, negative for a signal", async () => {
    const builder = newBuilder(root, folder);
    expect(await builder.run(["/bin/sh", "-c", "exit 7"])).toEqual({ code: 7, output: "" });
    expect(await builder.run(["/bin/sh", "-c", "kill -9 $$"])).toEqual({ code: -9, output: "" });
  });

  it("names the command and its last line when a needed step fails", async () => {
    const fakes = new AppleFakes(folder);
    const builder = newBuilder(root, folder);
    fakes.set({ answers: { "xcodebuild -list": { output: "first\n  the last line \n\n", exit: 66 } } });
    const listing = await buildError(builder.build("ios", "build"));
    expect([listing.message, listing.hint]).toEqual(["xcodebuild -list -json failed:   the last line", ""]);
    fakes.set({ answers: { xcodegen: { output: " \n", exit: 3 } } });
    const silent = await buildError(builder.build("ios", "build"));
    expect(silent.message).toBe("xcodegen generate --spec failed: exit code 3");
    // Cut after 300 characters, counted as Python does (an emoji is one).
    fakes.set({ answers: { xcodegen: { output: "\u{1f34e}".repeat(400), exit: 1 } } });
    const long = await buildError(builder.build("ios", "build"));
    expect(long.message).toBe(`xcodegen generate --spec failed: ${"\u{1f34e}".repeat(300)}`);
  });

  it("says why there is no app to photograph", async () => {
    const fakes = new AppleFakes(folder);
    const builder = newBuilder(root, folder);
    fakes.set({ output: "/a/A.swift:1:1: warning: w\n/a/A.swift:2:1: error: cannot find 'x'", exit: 65 });
    const failed = await buildError(builder.screenshot("macos"));
    expect(failed.message).toBe("the build failed: cannot find 'x'");
    expect(failed.hint).toBe("fix the build with apple_build first");
    fakes.set({ output: "Killed" });
    expect((await buildError(builder.screenshot("ios"))).message).toBe("the build failed: see apple_build");
    fakes.set({ exit: 0, no_app: true });
    const dataDir = join(folder, "fresh"); // the failed builds above left an app
    const products = join(dataDir, "DerivedData", "Build", "Products", "Debug-iphonesimulator");
    const empty = await buildError(newBuilder(root, folder, { dataDir }).screenshot("ios"));
    expect(empty.message).toBe(`the build made no app in ${products}`);
    expect(fakes.simctl().some(([verb]) => verb === "boot")).toBe(false);
  });
});

describe.skipIf(WINDOWS)(`the log file of a program ${POSIX_ONLY}`, SLOW, () => {
  /** A program that writes down what its stdout and stderr are and what is in the log folder. */
  function inspect(report: string): string[] {
    const code = `const fs = require("node:fs"); const logs = ${JSON.stringify(join(folder, "data", "logs"))};
      const [out, err] = [fs.fstatSync(1), fs.fstatSync(2)];
      const names = fs.readdirSync(logs).filter((n) => fs.statSync(logs + "/" + n).ino === out.ino);
      fs.writeFileSync(${JSON.stringify(report)}, JSON.stringify(
        { file: out.isFile(), same: out.ino === err.ino, mode: out.mode & 0o777, names }));`;
    return nodeArgv(code);
  }

  it("is private, one for both streams, with a name of its own, and gone afterwards", async () => {
    const builder = newBuilder(root, folder);
    const reports = [join(folder, "1.json"), join(folder, "2.json")];
    for (const report of reports) {
      expect(await builder.run(inspect(report))).toEqual({ code: 0, output: "" });
    }
    const seen = reports.map((report): unknown => JSON.parse(readFileSync(report, "utf8")));
    const expected = { file: true, same: true, mode: 0o600, names: [expect.any(String)] };
    expect(seen).toEqual([expected, expected]);
    expect(seen[0]).not.toEqual(seen[1]); // a random name for each call
    expect(logsLeft(folder)).toEqual([]);
  });

  it("has a private one next to it for stderr when that is kept apart", async () => {
    const report = join(folder, "split.json");
    const code = `const fs = require("node:fs"); const [out, err] = [fs.fstatSync(1), fs.fstatSync(2)];
      const names = fs.readdirSync(${JSON.stringify(join(folder, "data", "logs"))});
      fs.writeFileSync(${JSON.stringify(report)}, JSON.stringify(
        { same: out.ino === err.ino, modes: [out.mode & 0o777, err.mode & 0o777], names: names.length }));`;
    await newBuilder(root, folder).run(nodeArgv(code), 120, { split: true });
    expect(JSON.parse(readFileSync(report, "utf8"))).toEqual({
      same: false,
      modes: [0o600, 0o600],
      names: 2,
    });
    expect(logsLeft(folder)).toEqual([]);
  });

  it("is gone after a program that failed or was not found", async () => {
    const builder = newBuilder(root, folder);
    expect((await builder.run(["/bin/sh", "-c", "echo no >&2; exit 1"])).output).toBe("no\n");
    expect(logsLeft(folder)).toEqual([]);
    expect((await buildError(builder.run(["forge-no-such-program"]))).message).toBe(
      "forge-no-such-program not found",
    );
    expect(logsLeft(folder)).toEqual([]);
  });

  it("is an AppleBuildError when it is too long for a string", async () => {
    // A hole in the file: 550 MB by its size (V8's strings end at 512 Mi characters), nothing on the disk.
    const code = 'require("node:fs").ftruncateSync(1, 550 * 1024 * 1024)';
    const error = await buildError(newBuilder(root, folder).run(nodeArgv(code)));
    expect(error.message).toBe(`${process.execPath} printed more than Forge can read`);
    expect(logsLeft(folder)).toEqual([]);
  });
});

describe.skipIf(WINDOWS)(`the time limit ${POSIX_ONLY}`, SLOW, () => {
  it("stops the program and its children and removes the log", async () => {
    const pidFile = join(folder, "tree.pid");
    const error = await buildError(newBuilder(root, folder).run(treeArgv(pidFile), 2));
    expect([error.message, error.hint]).toEqual(["/bin/sh took longer than 2 s", ""]);
    const pids = await treePids(pidFile);
    expect(pids).toHaveLength(2);
    expect(await allGone(pids)).toBe(true);
    expect(logsLeft(folder)).toEqual([]);
  });

  it("is the config's for builds, written without decimals as Python does", async () => {
    const fakes = new AppleFakes(folder);
    fakes.set({ hangs: { "xcodebuild -project": true } });
    const cfg = AppleConfig.parse({ timeout_s: 0.5 });
    const options = { dataDir: join(folder, "data"), launchWaitS: 0 };
    const error = await buildError(new XcodeBuilder(root, cfg, options).build("ios", "build"));
    expect(error.message).toBe("xcodebuild took longer than 0 s"); // f"{0.5:.0f}" rounds to even
    expect(fakes.calls("xcodegen")).toHaveLength(1); // the short steps have limits of their own
  });
});

describe.skipIf(WINDOWS)(`a time limit of years ${POSIX_ONLY}`, SLOW, () => {
  it("is no time limit of a moment (A7)", async () => {
    // setTimeout takes a wait of more than 2^31 - 1 ms for 1 ms.
    new AppleFakes(folder);
    const cfg = AppleConfig.parse({ timeout_s: 1e10 });
    const builder = new XcodeBuilder(root, cfg, { dataDir: join(folder, "data"), launchWaitS: 0 });
    expect((await builder.build("ios", "build")).ok).toBe(true);
    expect((await builder.run(["/bin/sleep", "0.3"], 1e10)).code).toBe(0);
  });
});

describe.skipIf(WINDOWS)(`what a program leaves behind ${POSIX_ONLY}`, SLOW, () => {
  /** A shell that starts a child in the background, writes its pid to `pidFile`, says a word and ends. */
  function leaves(pidFile: string, exit: number, child = "/bin/sleep 60"): string[] {
    return ["/bin/sh", "-c", `${child} & echo $! > '${pidFile}'; echo done; exit ${exit}`];
  }

  it.each([
    [0, false],
    [3, false],
    [0, true],
  ])("is stopped once the program ended (exit code %i, split %s) (A4)", async (exit, split) => {
    const pidFile = join(folder, "left.pid");
    const result = await newBuilder(root, folder).run(leaves(pidFile, exit), 120, { split });
    const pid = Number(readFileSync(pidFile, "utf8"));
    expect(pid).toBeGreaterThan(0);
    expect(isRunning(pid)).toBe(false); // gone before the step is over, not some time later
    expect(result).toMatchObject({ code: exit, output: "done\n" });
    expect(logsLeft(folder)).toEqual([]);
  });
});

describe.skipIf(WINDOWS)(`a program that may not be run ${POSIX_ONLY}`, SLOW, () => {
  it("is reported with the reason, not as missing (A7)", async () => {
    const bin = join(folder, "no-bin");
    mkdirSync(bin);
    writeFileSync(join(bin, "xcodegen"), "#!/bin/sh\n");
    chmodSync(join(bin, "xcodegen"), 0o644);
    vi.stubEnv("PATH", bin);
    const error = await buildError(newBuilder(root, folder).build("ios", "build"));
    expect([error.message, error.hint]).toEqual(["xcodegen could not be started: EACCES", ""]);
    expect(logsLeft(folder)).toEqual([]);
  });
});

describe.skipIf(WINDOWS)(`the environment ${POSIX_ONLY}`, SLOW, () => {
  const SECRETS = {
    MAC_WORKER_TOKEN: "s1",
    OPENAI_API_KEY: "s2",
    github_token: "s3",
    APP_SECRET: "s4",
    DbPassword: "s5",
    HTTP_AUTHORIZATION: "s6",
    SESSION_COOKIE: "s7",
  };
  const NONE = Object.fromEntries(Object.keys(SECRETS).map((name) => [name, null]));

  beforeEach(() => {
    for (const [name, value] of Object.entries({ ...SECRETS, FORGE_TEST_PLAIN: "kept" })) {
      vi.stubEnv(name, value);
    }
  });

  it("has no secrets for any tool, nor for the Mac app", async () => {
    const fakes = new AppleFakes(folder);
    fakes.set({ watch_env: [...Object.keys(SECRETS), "FORGE_TEST_PLAIN"] });
    await newBuilder(root, folder, { launchWaitS: 0.1 }).screenshot("macos");
    for (const tool of ["xcodegen", "xcodebuild", "plutil", "app", "screencapture"]) {
      const seen = fakes.seenEnv(tool);
      expect(seen.length, tool).toBeGreaterThan(0);
      expect(new Set(seen.map((env) => JSON.stringify(env))), tool).toEqual(
        new Set([JSON.stringify({ ...NONE, FORGE_TEST_PLAIN: "kept" })]),
      );
    }
  });

  it("takes the variables of options.env as they are, over the others", async () => {
    const fakes = new AppleFakes(folder);
    fakes.set({ watch_env: [...Object.keys(SECRETS), "FORGE_TEST_PLAIN"] });
    const env = { FORGE_TEST_PLAIN: "changed", APP_SECRET: "given" };
    await newBuilder(root, folder, { launchWaitS: 0.1, env }).screenshot("macos");
    const expected = { ...NONE, ...env };
    expect(fakes.seenEnv("xcodebuild").at(-1)).toEqual(expected);
    expect(fakes.seenEnv("app")).toEqual([expected]);
  });

  it("does not add the variables that keep the executor's commands quiet", async () => {
    const names = Object.keys(QUIET_ENV);
    expect(names).toContain("CI");
    for (const name of names) {
      vi.stubEnv(name, undefined);
    }
    const code = `console.log(JSON.stringify(${JSON.stringify(names)}.filter((n) => n in process.env)))`;
    const { output } = await newBuilder(root, folder).run(nodeArgv(code));
    expect(output).toBe("[]\n");
  });
});

describe.skipIf(WINDOWS)(`the data folder ${POSIX_ONLY}`, SLOW, () => {
  it("is made when it is missing, and nothing is written into the project", async () => {
    rmSync(join(root, "project.yml"));
    mkdirSync(join(root, "Demo.xcodeproj"));
    new AppleFakes(folder);
    const dataDir = join(folder, "deep", "data");
    await newBuilder(root, folder, { dataDir }).screenshot("ios");
    expect(existsSync(join(dataDir, "shots", "ios-PHONE.png"))).toBe(true);
    const { output } = await newBuilder(root, folder, { dataDir }).run(["/bin/ls", "-A"]);
    expect(output).toBe("Demo.xcodeproj\n");
  });
});
