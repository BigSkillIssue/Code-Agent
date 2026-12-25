// The lines in the raw bytes of a job's log (runtime/output.ts::splitLines says what a line is). A block of the log
// becomes a string with one character for each byte (UTF-8) or 16-bit unit (UTF-16), so that a place in the string
// is a place in the log. A regular expression passes over such a string some ten times faster than a loop over
// the bytes when there are few line ends, and a broken character can neither hide a line end nor look like one.
import { readFd } from "../runtime/fd.js";
import { decodeBytes, type Encoding, wholeCharacters, withoutCodes } from "../runtime/output.js";

/** How much of a log is read at once; also about how far a line's place is from the next one noted. */
export const BLOCK_BYTES = 1024 * 1024;

// Written as text so that no control character stands in a regular expression literal. In UTF-8 U+0085 and
// U+2028/U+2029 are two and three bytes; their first byte begins a character wherever it stands.
const BYTE_ENDS = "\\r\\n|[\\n\\r\\v\\f\\x1c-\\x1e]|\\xc2\\x85|\\xe2\\x80[\\xa8\\xa9]";
const UNIT_ENDS = "\\r\\n|[\\n\\r\\v\\f\\x1c-\\x1e\\x85\\u2028\\u2029]";
// Every line end but "\n" itself: replacing only those leaves most texts as they are.
const OTHER_ENDS = new RegExp(UNIT_ENDS.replace("[\\n", "["), "g");
/** The longest line end, in bytes ("\r\n" in UTF-16). */
const LONGEST_END = 4;

/** A part of a log as units, and the place of its first one. */
export interface Piece {
  readonly at: number;
  readonly units: string;
}

/** The bytes of one unit: 1 in UTF-8, 2 in UTF-16. */
export function widthOf(encoding: Encoding): number {
  return encoding === "utf8" ? 1 : 2;
}

/** Bytes as a string with one character for each unit; half a unit at the end is left out. */
export function unitsOf(bytes: Buffer, encoding: Encoding): string {
  if (encoding === "utf8") {
    return bytes.toString("latin1");
  }
  if (encoding === "utf16le") {
    return bytes.toString("utf16le");
  }
  return Buffer.from(bytes.subarray(0, bytes.length - (bytes.length % 2)))
    .swap16()
    .toString("utf16le");
}

/** A new expression that finds the line ends in units, one after the other. */
export function lineEnds(encoding: Encoding): RegExp {
  return new RegExp(encoding === "utf8" ? BYTE_ENDS : UNIT_ENDS, "g");
}

/** How many units at the end may be the first part of a line end; "\r" is one only when `more` follows. */
function openEnd(units: string, encoding: Encoding, more: boolean): number {
  const last = units.slice(-2);
  if (more && last.endsWith("\r")) {
    return 1;
  }
  if (encoding !== "utf8") {
    return 0;
  }
  return last === "\xe2\x80" ? 2 : last.endsWith("\xc2") || last.endsWith("\xe2") ? 1 : 0;
}

/** The log from `from` to `to` in blocks that cut no line end; the first part of one just before `to` is left out. */
export async function* pieces(
  fd: number,
  from: number,
  to: number,
  encoding: Encoding,
): AsyncGenerator<Piece, void, undefined> {
  const width = widthOf(encoding);
  for (let at = from; at < to; ) {
    const bytes = await readFd(fd, at, Math.min(BLOCK_BYTES, to - at));
    const all = unitsOf(bytes, encoding);
    const units = all.slice(0, all.length - openEnd(all, encoding, at + bytes.length < to));
    if (units === "") {
      return; // only a first part is left, or the log was cut shorter meanwhile
    }
    yield { at, units };
    at += units.length * width;
  }
}

/** How many whole lines are in the first `limit` bytes, and how many bytes they have with their ends. */
export function wholeLines(
  bytes: Buffer,
  limit: number,
  encoding: Encoding,
): { count: number; length: number } {
  const width = widthOf(encoding);
  const units = unitsOf(bytes, encoding);
  const ends = lineEnds(encoding);
  let count = 0;
  let length = 0;
  while (ends.test(units) && ends.lastIndex * width <= limit) {
    count++;
    length = ends.lastIndex * width;
  }
  return { count, length };
}

/** Where the last `count` lines in `bytes` begin (or as many as there are) when one begins at `first`. */
export function lastLinesAt(bytes: Buffer, first: number, count: number, encoding: Encoding): number | null {
  const width = widthOf(encoding);
  const units = unitsOf(bytes, encoding);
  const ends = lineEnds(encoding);
  const starts: number[] = [];
  // A log's own beginning is no line end's, so it is asked for as the start at 0.
  for (let at = 0; at < units.length; at = ends.lastIndex) {
    if (at * width >= first) {
      starts.push(at * width);
    }
    if (starts.length > count) {
      starts.shift();
    }
    if (!ends.test(units)) {
      break;
    }
  }
  return starts[0] ?? null;
}

/** The bytes of the line end that stands just before `to`, not looked for before `from`; 0 when there is none. */
export async function endLength(fd: number, from: number, to: number, encoding: Encoding): Promise<number> {
  const start = Math.max(from, to - LONGEST_END);
  const units = unitsOf(await readFd(fd, start, to - start), encoding);
  const ends = lineEnds(encoding);
  for (let match = ends.exec(units); match !== null; match = ends.exec(units)) {
    if (ends.lastIndex === units.length) {
      return match[0].length * widthOf(encoding);
    }
  }
  return 0;
}

/** The first bytes of a line, at most `room` of them, without half a character at the end. */
export function headOf(line: Buffer, room: number, encoding: Encoding): Buffer {
  if (line.length <= room) {
    return line;
  }
  if (encoding === "utf8") {
    return line.subarray(0, wholeCharacters(line, room));
  }
  const length = room - (room % 2);
  const last = unitsOf(line.subarray(Math.max(0, length - 2), length), encoding).charCodeAt(0);
  return line.subarray(0, last >= 0xd800 && last <= 0xdbff ? length - 2 : length);
}

/** Bytes without the rest of a character that began before them. */
export function fromWholeCharacter(bytes: Buffer, encoding: Encoding): Buffer {
  const units = unitsOf(bytes.subarray(0, 4), encoding);
  const rest = encoding === "utf8" ? /^[\x80-\xbf]{0,3}/ : /^[\udc00-\udfff]?/;
  return bytes.subarray((rest.exec(units)?.[0].length ?? 0) * widthOf(encoding));
}

/** Whole lines as an answer gives them: joined with "\n", each without its end and its terminal escape codes. */
export function textOf(lines: Buffer, encoding: Encoding): string {
  // The line ends first: a code between "\r" and "\n" must not make one line end of two.
  const text = decodeBytes(lines, encoding).replace(OTHER_ENDS, "\n");
  return withoutCodes(text.endsWith("\n") ? text.slice(0, -1) : text);
}
