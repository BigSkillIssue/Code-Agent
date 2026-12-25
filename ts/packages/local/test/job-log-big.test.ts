// Job logs of hundreds of megabytes (D3 of docs/umbau/review-phase2.md): one of 600 MB read as empty with exit
// code 0, and one of 100 MB stopped the event loop for half a second at each question. The rules with small logs:
// job-log-answers.test.ts. The big line is a hole in the file, so no 600 MB are written.
import { closeSync, openSync, statSync, truncateSync, writeSync } from "node:fs";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import * as local from "../src/index.js";
import { cleanOutput, splitLines } from "../src/runtime/output.js";
import { followLog, type QuietJob, quietJob } from "./support/job-log.js";
import { makeRoot, removeRoot } from "./support/processes.js";

const MIB = 1024 * 1024;
const LIMIT = 4 * MIB;

let root = "";
let job: QuietJob;

beforeEach(async () => {
  root = makeRoot("forge-biglog-");
  job = await quietJob(root);
});

afterEach(async () => {
  await job.executor.close();
  removeRoot(root);
});

/** Appends `block` to the job's log `times` times. */
function writeBlocks(block: Buffer, times: number): void {
  const fd = openSync(job.log, "a");
  try {
    for (let i = 0; i < times; i++) {
      writeSync(fd, block);
    }
  } finally {
    closeSync(fd);
  }
}

/** 1 MiB of lines of 64 bytes each. */
const LINES = Buffer.from(`${"x".repeat(63)}\n`.repeat(MIB / 64));

it("LOG_ANSWER_BYTES is 4 MiB", () => {
  expect((local as { LOG_ANSWER_BYTES?: number }).LOG_ANSWER_BYTES).toBe(LIMIT);
});

describe("a log of 600 MB", () => {
  const HOLE = 600 * MIB;

  it("is read piece by piece, with its exit code", { timeout: 40_000 }, async () => {
    job.write("first\n");
    truncateSync(job.log, "first\n".length + HOLE);
    job.write("\nlast\n");
    await job.end();
    const first = await job.executor.jobOutput(job.id);
    expect(first).toMatchObject({
      exit_code: 0,
      stdout: "first",
      stderr: `[left out: 2 line(s), ${HOLE + 6} bytes; read on from line 1]`,
      total_lines: 3,
    });
    const second = await job.executor.jobOutput(job.id, 1);
    expect(second.stdout === "\0".repeat(LIMIT)).toBe(true);
    expect(second.stderr).toBe(
      `[this line is cut: ${HOLE - LIMIT} bytes left out]\n[left out: 1 line(s), 5 bytes; read on from line 2]`,
    );
    expect(second.total_lines).toBe(3);
    expect(await job.executor.jobOutput(job.id, 2)).toMatchObject({
      stdout: "last",
      stderr: "",
      total_lines: 3,
    });
  });

  it("jobStop shows its end", { timeout: 40_000 }, async () => {
    job.write("first\n");
    truncateSync(job.log, "first\n".length + HOLE);
    job.write("\nbefore\nlast\n");
    const stopped = await job.executor.jobStop(job.id);
    expect(stopped.stdout.length).toBeLessThanOrEqual(LIMIT);
    expect(stopped.stdout.endsWith("before\nlast")).toBe(true);
    expect(stopped.total_lines).toBe(4);
  });
});

describe("a log of 128 MB", () => {
  const TOTAL = (128 * MIB) / 64;

  it("does not stop the event loop, and what was read is not read again", { timeout: 40_000 }, async () => {
    writeBlocks(LINES, 128);
    let longest = 0;
    let before = performance.now();
    const beat = setInterval(() => {
      longest = Math.max(longest, performance.now() - before);
      before = performance.now();
    }, 5);
    try {
      const first = await job.executor.jobOutput(job.id);
      expect(first.total_lines).toBe(TOTAL);
      expect(first.stdout.length).toBe(LIMIT - 1);
      expect(first.stderr).toBe(
        `[left out: ${TOTAL - LIMIT / 64} line(s), ${124 * MIB} bytes; read on from line ${LIMIT / 64}]`,
      );
      await new Promise((resolve) => setTimeout(resolve, 20)); // the gap that ends now counts, too
      expect(longest).toBeLessThan(300);

      const started = performance.now();
      for (let i = 0; i < 20; i++) {
        job.write(`tail ${i}\n`);
        const answer = await job.executor.jobOutput(job.id, TOTAL + i);
        expect(answer).toMatchObject({ stdout: `tail ${i}`, stderr: "", total_lines: TOTAL + i + 1 });
      }
      expect(performance.now() - started).toBeLessThan(1500); // reading 128 MB 20 times takes far longer
    } finally {
      clearInterval(beat);
    }
  });
});

it("gives every line of 10 MB of mixed lines once, whatever a block cuts", { timeout: 40_000 }, async () => {
  const ends = ["\n", "\r\n", "\n", "\r", "\u2028"];
  const parts: string[] = [];
  for (let i = 0; i < 100_000; i++) {
    // Lengths and ends that fall on every place of a block, with characters of one to four bytes.
    parts.push(`${i} ${"aä€😀".repeat((i * 7) % 19)}${"z".repeat(i % 13)}${ends[i % ends.length]}`);
  }
  job.write(`${parts.join("")}`);
  expect(statSync(job.log).size).toBeGreaterThan(2 * LIMIT);
  const expected = splitLines(cleanOutput(Buffer.from(parts.join(""))));
  const { lines, answers } = await followLog(job);
  expect(lines.length).toBe(expected.length);
  expect(lines.findIndex((line, i) => line !== expected[i])).toBe(-1);
  expect(answers.length).toBeGreaterThanOrEqual(3);
});
