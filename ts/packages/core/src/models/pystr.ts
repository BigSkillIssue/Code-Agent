// Python's string rules where JavaScript's differ, so that texts compare and trim as in the Python Forge.

// Python's str.isspace() set: wider than JS's \s in \x1c-\x1f and \x85, narrower in leaving out U+FEFF.
const PY_SPACE =
  "[\\t\\n\\v\\f\\r\\x1c-\\x1f \\x85\\xa0\\u1680\\u2000-\\u200a\\u2028\\u2029\\u202f\\u205f\\u3000]";
const ONE_SPACE = new RegExp(PY_SPACE);

/** Where the text ends without its trailing whitespace, not before `from`. */
function endOfText(text: string, from: number): number {
  // Walked by hand: a regular expression like `\s+$` starts over at every blank, which is quadratic.
  let end = text.length;
  while (end > from && ONE_SPACE.test(text.charAt(end - 1))) {
    end -= 1;
  }
  return end;
}

/** The text without leading and trailing whitespace, as Python's `str.strip()`. */
export function pyStrip(text: string): string {
  let start = 0;
  while (start < text.length && ONE_SPACE.test(text.charAt(start))) {
    start += 1;
  }
  return text.slice(start, endOfText(text, start));
}

/** Orders two strings by code point, as Python's `sorted()` (JS's default sort compares UTF-16 units). */
export function compareCodePoints(a: string, b: string): number {
  const left = a[Symbol.iterator]();
  const right = b[Symbol.iterator]();
  for (;;) {
    const x = left.next();
    const y = right.next();
    if (x.done || y.done) {
      return x.done && y.done ? 0 : x.done ? -1 : 1;
    }
    const diff = (x.value.codePointAt(0) ?? 0) - (y.value.codePointAt(0) ?? 0);
    if (diff !== 0) {
      return diff;
    }
  }
}

const PY_SPLIT = new RegExp(`${PY_SPACE}+`);
// Python's str.splitlines() boundaries: \r\n as one, then each of these on its own (\v, \f, \x1c-\x1e, \x85,
// U+2028, U+2029 included).
const PY_LINE_ENDS = "\\n\\r\\v\\f\\x1c-\\x1e\\x85\\u2028\\u2029";
const PY_LINE_BREAK = new RegExp(`\\r\\n|[${PY_LINE_ENDS}]`);

/** The text without trailing whitespace, as Python's `str.rstrip()`. */
export function pyRstrip(text: string): string {
  return text.slice(0, endOfText(text, 0));
}

/** The words between runs of whitespace, as Python's `str.split()` without arguments. */
export function pySplit(text: string): string[] {
  const stripped = pyStrip(text);
  return stripped === "" ? [] : stripped.split(PY_SPLIT);
}

/** The lines of a text without their line ends, as Python's `str.splitlines()`. */
export function pySplitlines(text: string): string[] {
  const lines = text.split(PY_LINE_BREAK);
  // A final line end does not start another line in Python.
  if (lines.at(-1) === "") {
    lines.pop();
  }
  return lines;
}

/** The last `count` characters of a text, counted in code points as Python's `text[-count:]`. */
export function pyLast(text: string, count: number): string {
  // A text of at most `count` UTF-16 units has at most `count` code points: nothing to cut.
  if (text.length <= count) {
    return text;
  }
  let start = text.length;
  for (let taken = 0; taken < count && start > 0; taken += 1) {
    const low = text.charCodeAt(start - 1);
    const high = start >= 2 ? text.charCodeAt(start - 2) : 0;
    const pair = low >= 0xdc00 && low <= 0xdfff && high >= 0xd800 && high <= 0xdbff;
    start -= pair ? 2 : 1;
  }
  return text.slice(start);
}

/**
 * The lines `pySplitlines` gives, one at a time: a build log can be half a gigabyte, and an array of all its
 * lines would not fit in memory (or, with enough empty lines, in any array).
 */
export function* pyLines(text: string): Generator<string, void, undefined> {
  const lineBreak = new RegExp(PY_LINE_BREAK, "g");
  let start = 0;
  for (let end = lineBreak.exec(text); end !== null; end = lineBreak.exec(text)) {
    yield text.slice(start, end.index);
    start = lineBreak.lastIndex;
  }
  if (start < text.length) {
    yield text.slice(start);
  }
}

/** The last `count` lines of a text, as Python's `text.splitlines()[-count:]`. */
export function pyLastLines(text: string, count: number): string[] {
  const last: string[] = [];
  for (const line of pyLines(text)) {
    last.push(line);
    if (last.length > count) {
      last.shift();
    }
  }
  return last;
}

/**
 * A copy of a text that shares no memory with it. V8 makes a part of a text a view of the whole: one short message
 * would keep a build log of half a gigabyte alive for as long as it lives.
 */
export function ownCopy(text: string): string {
  return Buffer.from(text, "utf16le").toString("utf16le"); // UTF-16 keeps every text, also half a surrogate pair
}

/** The first `count` characters of a text, counted in code points as Python's `text[:count]`. */
export function pyHead(text: string, count: number): string {
  let end = 0;
  for (let taken = 0; taken < count && end < text.length; taken += 1) {
    end += (text.codePointAt(end) ?? 0) > 0xffff ? 2 : 1;
  }
  return text.slice(0, end);
}
