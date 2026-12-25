// Command output as text (Python: runtime/shell.py clean_output, decode_output, live_writer): UTF-8 with
// broken bytes replaced, terminal escape codes removed, `\n` line endings, and a limit per stream.
import { StringDecoder } from "node:string_decoder";

/** Bytes kept per stream (stdout, stderr) of one command; the rest is dropped (decision 3). */
export const OUTPUT_LIMIT_BYTES = 8 * 1024 * 1024;
/** Appended once to a stream that hit the limit. */
export const TRUNCATED_MARK = "\n[output truncated]";

// Built from the code point so that no control character stands in a regular expression literal.
const ESC = String.fromCharCode(0x1b);
const ANSI = new RegExp(`${ESC}\\[[0-9;?]*[A-Za-z]|${ESC}[=>]`, "g");

/** How command output is encoded. */
export type Encoding = "utf8" | "utf16le" | "utf16be";

/** The longest byte order mark, in bytes. */
export const BOM_BYTES = 3;
const BOMS: readonly (readonly [Buffer, Encoding])[] = [
  [Buffer.from([0xef, 0xbb, 0xbf]), "utf8"],
  [Buffer.from([0xff, 0xfe]), "utf16le"],
  [Buffer.from([0xfe, 0xff]), "utf16be"],
];

/** The encoding a byte order mark at the start names, and the mark's length; UTF-8 without one. */
export function encodingOf(raw: Buffer): { encoding: Encoding; bom: number } {
  const found = BOMS.find(([bom]) => raw.subarray(0, bom.length).equals(bom));
  return found === undefined ? { encoding: "utf8", bom: 0 } : { encoding: found[1], bom: found[0].length };
}

/** The text of bytes without their byte order mark. */
export function decodeBytes(body: Buffer, encoding: Encoding): string {
  // Node has no UTF-16 BE decoder of its own; TextDecoder does it with replacement.
  return encoding === "utf16be" ? new TextDecoder("utf-16be").decode(body) : body.toString(encoding);
}

/** Decodes command output; Windows PowerShell 5.1 redirects stderr as UTF-16 with a BOM. */
export function decodeOutput(raw: Buffer): string {
  const { encoding, bom } = encodingOf(raw);
  return decodeBytes(raw.subarray(bom), encoding);
}

/** Text without terminal escape codes. */
export function withoutCodes(text: string): string {
  return text.replace(ANSI, "");
}

/** Text without terminal escape codes and with `\n` line endings. */
export function cleanText(text: string): string {
  return withoutCodes(text).replaceAll("\r\n", "\n");
}

/** Decodes, drops terminal escape codes and uses `\n` line endings. */
export function cleanOutput(raw: Buffer): string {
  return cleanText(decodeOutput(raw));
}

// Python's str.splitlines() line ends ("\r\n" counts as one); a final line end adds no line.
const ENDS = "\\n\\r\\v\\f\\x1c-\\x1e\\x85\\u2028\\u2029";
const LINE = new RegExp(`([^${ENDS}]*)(?:\\r\\n|[${ENDS}]|$)`, "g");

/** The lines of a text without their ends, as Python's `str.splitlines()`. */
export function splitLines(text: string): string[] {
  const lines: string[] = [];
  for (const match of text.matchAll(LINE)) {
    if (match[0] === "") {
      break; // the empty match at the very end
    }
    lines.push(match[1] ?? "");
  }
  return lines;
}

/** The length of `chunk`'s first `room` bytes, shortened so no UTF-8 character is cut in half. */
export function wholeCharacters(chunk: Buffer, room: number): number {
  // Step back over continuation bytes (10xxxxxx) to the lead byte of the last character.
  let start = room;
  while (start > 0 && start > room - 3 && ((chunk[start - 1] ?? 0) & 0xc0) === 0x80) {
    start--;
  }
  if (start === 0) {
    return room; // the character began in an earlier chunk
  }
  const lead = chunk[start - 1] ?? 0;
  const size = lead >= 0xf0 ? 4 : lead >= 0xe0 ? 3 : lead >= 0xc0 ? 2 : 1;
  return start - 1 + size > room ? start - 1 : room;
}

/** Collects one output stream up to a byte limit and hands its text on as it arrives. */
export class StreamText {
  private readonly chunks: Buffer[] = [];
  private readonly decoder = new StringDecoder("utf8");
  private bytes = 0;
  private truncated = false;

  /** Keeps the first `limit` bytes; `onText` gets the text of each chunk, whole characters only. */
  constructor(
    private readonly limit: number,
    private readonly onText?: ((text: string) => void) | undefined,
  ) {}

  /** Takes the next chunk; bytes over the limit are dropped (the stream is still read to its end). */
  push(chunk: Buffer): void {
    if (this.truncated) {
      return;
    }
    let kept = chunk;
    const room = this.limit - this.bytes;
    if (chunk.length > room) {
      kept = chunk.subarray(0, wholeCharacters(chunk, room));
      this.truncated = true;
    }
    this.bytes += kept.length;
    this.chunks.push(kept);
    const text = this.decoder.write(kept);
    if (text !== "" && this.onText !== undefined) {
      this.onText(cleanText(text));
    }
  }

  /** The cleaned text of the stream, marked once when bytes were dropped. */
  text(): string {
    const rest = this.decoder.end();
    if (rest !== "" && this.onText !== undefined) {
      this.onText(cleanText(rest));
    }
    const text = cleanOutput(Buffer.concat(this.chunks));
    return this.truncated ? `${text}${TRUNCATED_MARK}` : text;
  }
}
