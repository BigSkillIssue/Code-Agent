// What a build's result or error keeps in memory (decision A2 of docs/umbau/review-phase2.md). V8 makes a part of a
// long text as a view of it, so one short message can hold a log of half a gigabyte for as long as it lives; Forge
// Web keeps results for hours. Nothing runs here: the recording builder answers with the logs.
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { setFlagsFromString } from "node:v8";
import { runInNewContext } from "node:vm";
import { AppleBuildError, type AppleBuildResult, AppleConfig } from "@forge/core";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import type { RunResult } from "../src/index.js";
import { makeRoot, removeRoot } from "./support/processes.js";
import { RecordingBuilder } from "./support/recording-builder.js";

const MB = 1_000_000;
const LOG_BYTES = 20 * MB;
const LOGS = 4; // 80 MB when each result keeps its log, next to nothing when none does
const LIMIT = 30 * MB;

const LINE =
  "    CompileSwift normal arm64 /p/Demo/Sources/App.swift (in target 'Demo' from project 'Demo')\n";
const MESSAGE = "cannot find 'somethingWithALongName' in scope";
const FILE = "/p/Demo/Sources/AFolderWithALongName/ContentView.swift";

/** `start`, 20 MB of `filler` and `end`, decoded from bytes as the builder decodes a program's log. */
function bigLog(start: string, end: string, filler = LINE): string {
  const middle = Buffer.alloc(LOG_BYTES, filler);
  return Buffer.concat([Buffer.from(start), middle, Buffer.from(`\n${end}`)]).toString("utf8");
}

/** The bytes in use after a real garbage collection. */
function used(): number {
  setFlagsFromString("--expose-gc");
  const collect = runInNewContext("gc") as () => void;
  collect();
  collect();
  const { heapUsed, external } = process.memoryUsage(); // Node keeps some long texts outside V8's heap
  return heapUsed + external;
}

describe("memory after a build with a large log", { timeout: 60_000 }, () => {
  let folder = "";
  let root = "";

  beforeAll(() => {
    folder = makeRoot("forge-xcode-memory-");
    root = join(folder, "Demo");
    mkdirSync(join(root, "Demo.xcodeproj"), { recursive: true });
    writeFileSync(join(root, "Package.swift"), "");
  });

  afterAll(() => {
    removeRoot(folder);
  });

  /** A builder whose tools answer with `answer`; it forgets its calls, which hold no logs anyway. */
  const builderWith = (answer: (line: string) => RunResult | undefined): RecordingBuilder =>
    new RecordingBuilder(root, AppleConfig.parse({}), { dataDir: join(folder, "data") }, (argv) =>
      answer(argv.join(" ")),
    );

  /** Runs `step` once per log and checks that what it returns keeps none of them. */
  async function keepsNoLog<T>(step: () => Promise<T>): Promise<T[]> {
    const warm = await step(); // what the first call loads or compiles is not counted
    const before = used();
    const kept: T[] = [];
    for (let i = 0; i < LOGS; i += 1) {
      kept.push(await step());
    }
    const growth = used() - before;
    expect(kept).toEqual(kept.map(() => warm)); // alive until here, and each with its content
    expect(growth).toBeLessThan(LIMIT);
    return kept;
  }

  const build = (log: () => string, code: number): Promise<AppleBuildResult> =>
    builderWith(() => ({ code, output: log() })).build("ios", "build", "Demo");

  /** The error of a build in which the call that starts with `start` answers with a large log. */
  async function failing(start: string, code: number, log: () => string): Promise<AppleBuildError> {
    const builder = builderWith((line) => (line.startsWith(start) ? { code, output: log() } : undefined));
    const step = start === "xcodebuild -project" ? builder.screenshot("ios") : builder.build("ios", "build");
    const error: unknown = await step.catch((caught: unknown) => caught);
    expect(error).toBeInstanceOf(AppleBuildError);
    return error as AppleBuildError;
  }

  it("keeps the messages, not the log they were in", async () => {
    const start = `error: ${MESSAGE}\nwarning: ${MESSAGE} twice  \n`;
    const [result] = await keepsNoLog(() => build(() => bigLog(start, "** BUILD FAILED **"), 65));
    expect(result?.issues.map(({ message }) => message)).toEqual([MESSAGE, `${MESSAGE} twice`]);
  });

  it("keeps the files of the messages, not the log they were in", async () => {
    // A message too short for V8 to make it a view: only the file's name could hold the log.
    const [result] = await keepsNoLog(() => build(() => bigLog(`${FILE}:12:5: error: no\n`, "end"), 65));
    expect(result?.issues).toEqual([{ severity: "error", message: "no", file: FILE, line: 12 }]);
  });

  it("keeps the log's end, not the log, also when that is a single line", async () => {
    const last = "the only line with a text in this log, longer than V8 would copy";
    const [result] = await keepsNoLog(() => build(() => bigLog("", last, "\n"), 0));
    expect(result?.log_tail).toBe(last);
  });

  it("keeps the last line of a failed step in its error, not the output", async () => {
    const last = "xcodebuild: error: the project cannot be opened";
    const [error] = await keepsNoLog(() => failing("xcodebuild -list", 66, () => bigLog("", last)));
    expect(error?.message).toBe(`xcodebuild -list -json failed: ${last}`);
  });

  it("keeps the first line of what is no JSON in its error, not the output", async () => {
    const first = "xcode-select: note: no developer tools were found";
    const [error] = await keepsNoLog(() => failing("xcodebuild -list", 0, () => bigLog(`${first}\n`, "end")));
    expect(error?.message).toBe(`xcodebuild -list did not print JSON: ${first}`);
  });
});
