// What `jobOutput` answers from a log, with a small limit for one answer (D3 and D7 of
// docs/umbau/review-phase2.md; Python has neither limit nor mark and counts unfinished lines). Big logs and the
// real limit: job-log-big.test.ts. The texts and the rule callers follow with: docs/umbau/phase2-round1b-api.md.
import { mkdirSync, rmSync, symlinkSync, truncateSync, unlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { cleanOutput, splitLines } from "../src/runtime/output.js";
import { followLog, type LogOptions, type QuietJob, quietJob } from "./support/job-log.js";
import { canSymlink } from "./support/links.js";
import { makeRoot, removeRoot } from "./support/processes.js";

let root = "";
let job: QuietJob | null = null;

beforeEach(() => {
  root = makeRoot("forge-joblog-");
});

afterEach(async () => {
  await job?.executor.close();
  job = null;
  removeRoot(root);
});

/** A quiet job, closed after the test. */
async function start(options: LogOptions = {}): Promise<QuietJob> {
  job = await quietJob(root, options);
  return job;
}

/** `count` lines of 10 bytes each: "line 0000". */
function lines(count: number): string[] {
  return Array.from({ length: count }, (_, i) => `line ${String(i).padStart(4, "0")}`);
}

/** Lines as a program writes them. */
function text(all: string[]): string {
  return all.map((line) => `${line}\n`).join("");
}

describe("the limit of one answer", () => {
  it("gives whole lines and says how much is left and where it goes on", async () => {
    const { executor, id, write } = await start({ logAnswerBytes: 105 });
    const all = lines(30);
    write(text(all));
    expect(await executor.jobOutput(id)).toMatchObject({
      exit_code: null,
      stdout: all.slice(0, 10).join("\n"),
      stderr: "[left out: 20 line(s), 200 bytes; read on from line 10]",
      total_lines: 30,
    });
    expect(await executor.jobOutput(id, 19)).toMatchObject({
      stdout: all.slice(19, 29).join("\n"),
      stderr: "[left out: 1 line(s), 10 bytes; read on from line 29]",
      total_lines: 30,
    });
    expect(await executor.jobOutput(id, 20)).toMatchObject({
      stdout: all.slice(20).join("\n"),
      stderr: "",
      total_lines: 30,
    });
  });

  it("leaves out nothing at exactly the limit", async () => {
    const { executor, id, write } = await start({ logAnswerBytes: 100 });
    write(text(lines(10)));
    const answer = await executor.jobOutput(id);
    expect(answer).toMatchObject({ stdout: lines(10).join("\n"), stderr: "", total_lines: 10 });
    write("x\n");
    expect((await executor.jobOutput(id)).stderr).toBe(
      "[left out: 1 line(s), 2 bytes; read on from line 10]",
    );
  });

  it("answers any line again, also an earlier one", async () => {
    const { executor, id, write } = await start({ logAnswerBytes: 100 });
    const all = lines(30);
    write(text(all));
    for (const since of [20, 0, 25, 3, 3, 29, 10]) {
      const answer = await executor.jobOutput(id, since);
      expect(answer.stdout, `from ${since}`).toBe(all.slice(since, since + 10).join("\n"));
      expect(answer.total_lines).toBe(30);
    }
    for (const since of [30, 99]) {
      expect(await executor.jobOutput(id, since)).toMatchObject({ stdout: "", stderr: "", total_lines: 30 });
    }
  });

  it("cuts a line longer than the limit and gives it alone", async () => {
    const { executor, id, write } = await start({ logAnswerBytes: 100 });
    write(`first\n${"x".repeat(250)}\nlast\n`);
    expect(await executor.jobOutput(id)).toMatchObject({
      stdout: "first",
      stderr: "[left out: 2 line(s), 256 bytes; read on from line 1]",
      total_lines: 3,
    });
    expect(await executor.jobOutput(id, 1)).toMatchObject({
      stdout: "x".repeat(100),
      stderr: "[this line is cut: 150 bytes left out]\n[left out: 1 line(s), 5 bytes; read on from line 2]",
      total_lines: 3,
    });
    expect(await executor.jobOutput(id, 2)).toMatchObject({ stdout: "last", stderr: "", total_lines: 3 });
  });

  it("cuts such a line at a whole character", async () => {
    const { executor, id, write } = await start({ logAnswerBytes: 101 });
    write(`${"ä".repeat(100)}\n`);
    expect(await executor.jobOutput(id)).toMatchObject({
      stdout: "ä".repeat(50),
      stderr: "[this line is cut: 100 bytes left out]",
      total_lines: 1,
    });
  });
});

describe("following a log through several answers", () => {
  it("gives every line once while the log grows, then nothing new", { timeout: 15_000 }, async () => {
    const quiet = await start({ logAnswerBytes: 100 });
    const all = lines(100);
    let seen: string[] = [];
    let next = 0;
    for (let i = 0; i < all.length; i += 25) {
      quiet.write(text(all.slice(i, i + 25)));
      const part = await followLog(quiet, next);
      seen = [...seen, ...part.lines];
      next = part.next;
      expect(part.answers).toHaveLength(3); // 10, 10 and 5 lines
    }
    expect(seen).toEqual(all);
    await quiet.end();
    expect((await followLog(quiet, next)).lines).toEqual([]);
  });

  it("splits lines as the whole log would be split, whatever the limit", { timeout: 20_000 }, async () => {
    const log = [
      "plain\n\n\nafter blanks\r\n10%\r20%\r100%\r\n",
      "form\ffeed\vtab\u0085next\u2028line\u2029par\n",
      "\u001b[31mred ä€😀\u001b[0m\nfs\u001cgs\u001drs\u001eus\n\r\n\nend\n",
    ].join("");
    const expected = splitLines(cleanOutput(Buffer.from(log)));
    expect(expected).toHaveLength(21);
    for (const logAnswerBytes of [24, 33, 64, 4096]) {
      const own = await quietJob(makeSubRoot(`limit-${logAnswerBytes}`), { logAnswerBytes });
      try {
        own.write(log);
        const { lines: seen, next } = await followLog(own);
        expect(seen, `limit ${logAnswerBytes}`).toEqual(expected);
        expect(next).toBe(expected.length);
      } finally {
        await own.executor.close();
      }
    }
  });

  it("a line end that arrives in two parts ends one line", async () => {
    const quiet = await start();
    quiet.write("50%\r");
    const before = await followLog(quiet);
    quiet.write("\nnext\n");
    const after = await followLog(quiet, before.next);
    expect([...before.lines, ...after.lines]).toEqual(["50%", "next"]);
  });

  it("removes escape codes from each line by itself, so the lines given are the lines counted", async () => {
    // Python removes them first, which makes one line end of "\r", a code and "\n"; here they are two.
    for (const logAnswerBytes of [16, 4096]) {
      const own = await quietJob(makeSubRoot(`codes-${logAnswerBytes}`), { logAnswerBytes });
      try {
        own.write("10%\r\u001b[K\n\u001b[32m\u001b[0m\nafter\n");
        const { lines: seen } = await followLog(own);
        expect(seen, `limit ${logAnswerBytes}`).toEqual(["10%", "", "", "after"]);
        expect((await own.executor.jobOutput(own.id)).total_lines).toBe(4);
      } finally {
        await own.executor.close();
      }
    }
  });

  it("reads a UTF-16 log as before (Windows PowerShell 5.1 writes some)", async () => {
    const quiet = await start();
    quiet.write(Buffer.from("\ufefferste\r\nzwölfte\r\n", "utf16le"));
    expect((await followLog(quiet)).lines).toEqual(["erste", "zwölfte"]);
  });

  it("reads a log anew that got shorter", async () => {
    const quiet = await start();
    quiet.write("one\ntwo\nthree\n");
    expect((await followLog(quiet)).next).toBe(3);
    truncateSync(quiet.log, 0);
    quiet.write("new\n");
    expect(await quiet.executor.jobOutput(quiet.id)).toMatchObject({ stdout: "new", total_lines: 1 });
  });

  /** A folder of its own for one more job. */
  function makeSubRoot(name: string): string {
    const folder = join(root, name);
    mkdirSync(folder);
    return folder;
  }
});

describe("a last line without its end (D7)", () => {
  it("counts, and is given, only once it ends", async () => {
    const { executor, id, write } = await start();
    write("one\ntw");
    expect(await executor.jobOutput(id)).toMatchObject({ stdout: "one", stderr: "", total_lines: 1 });
    expect(await executor.jobOutput(id, 1)).toMatchObject({ stdout: "", stderr: "", total_lines: 1 });
    write("o\nthree\n");
    expect(await executor.jobOutput(id, 1)).toMatchObject({ stdout: "two\nthree", total_lines: 3 });
  });

  it("is given whole when a character of it arrives in two parts", async () => {
    const quiet = await start();
    quiet.write(Buffer.from([0x63, 0x61, 0x66, 0xc3]));
    const before = await followLog(quiet);
    quiet.write(Buffer.from([0xa9, 0x0a]));
    expect(before.lines).toEqual([]);
    expect((await followLog(quiet, before.next)).lines).toEqual(["café"]);
  });

  it("counts when the job has ended", async () => {
    const quiet = await start();
    quiet.write("one\ntwo\nthree");
    const before = await followLog(quiet);
    expect(before.lines).toEqual(["one", "two"]);
    await quiet.end();
    expect(await quiet.executor.jobOutput(quiet.id, before.next)).toMatchObject({
      exit_code: 0,
      stdout: "three",
      total_lines: 3,
    });
    expect(await quiet.executor.jobStop(quiet.id)).toMatchObject({
      stdout: "one\ntwo\nthree",
      total_lines: 3,
    });
  });
});

describe("a log that cannot be read is an error, never an empty log (D3)", () => {
  /** The answers of jobOutput and jobStop after `spoil` had its way with the log. */
  async function expectError(spoil: (log: string) => void, why: RegExp): Promise<void> {
    const { executor, id, log, write } = await start();
    write("first\n");
    expect((await executor.jobOutput(id)).stdout).toBe("first");
    spoil(log);
    const answer = await executor.jobOutput(id, 1);
    expect(answer).toMatchObject({ exit_code: null, stdout: "", total_lines: null });
    expect(answer.stderr.replace(/^cannot read the job log: /, "")).toMatch(why);
    expect(answer.stderr).toMatch(/^cannot read the job log: /);
    const stopped = await executor.jobStop(id);
    expect(stopped).toMatchObject({ stdout: "", total_lines: null });
    expect(stopped.exit_code).not.toBeNull();
    expect(stopped.stderr).toMatch(/^(SIGTERM|taskkill( \/F)?)\ncannot read the job log: /);
  }

  it("when the job deleted it", { timeout: 15_000 }, async () => {
    await expectError((log) => unlinkSync(log), /ENOENT/);
  });

  it("when a folder is in its place", { timeout: 15_000 }, async () => {
    await expectError((log) => {
      unlinkSync(log);
      mkdirSync(log);
    }, /./);
  });

  it.skipIf(!canSymlink())(
    "when a link is in its place, whose target is not shown (skipped: links cannot be made here)",
    { timeout: 15_000 },
    async () => {
      const secret = join(root, "secret.txt");
      writeFileSync(secret, "someone else's\n");
      await expectError((log) => {
        rmSync(log);
        symlinkSync(secret, log, "file");
      }, /is a link$/);
    },
  );
});
