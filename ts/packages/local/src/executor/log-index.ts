// Where the lines of a growing log begin. Every byte is read once to count the lines; the place of about one line
// in each block is kept, so any line is found again by reading a block or two, and a log of gigabytes needs only
// a few thousand places in memory.
import { readFd } from "../runtime/fd.js";
import { BOM_BYTES, type Encoding, encodingOf } from "../runtime/output.js";
import { BLOCK_BYTES, lineEnds, pieces, widthOf } from "./log-lines.js";

/** The number of a line (0-based) and the place where it begins. */
interface Mark {
  readonly line: number;
  readonly at: number;
}

/** The lines of one log as far as it was read. Not for two callers at once. */
export class LogIndex {
  /** The log's encoding, from its byte order mark. */
  encoding: Encoding = "utf8";
  /** The length of the byte order mark. */
  bom = 0;
  /** The lines that have their end. */
  lines = 0;
  /** Where the line after those begins. */
  end = 0;
  private readTo = 0;
  // Such a "\r" has ended its line; a "\n" that comes later still belongs to it.
  private endsWithCr = false;
  private marks: Mark[] = [];

  /** Reads what is new in the log, which has `size` bytes; one that got shorter is read anew. */
  async update(fd: number, size: number): Promise<void> {
    // The first bytes may have been a part of the byte order mark.
    if (size < this.readTo || this.readTo < BOM_BYTES) {
      await this.begin(fd);
    }
    for await (const { at, units } of pieces(fd, this.readTo, size, this.encoding)) {
      this.take(at, units);
    }
  }

  /** Where the line with this number begins; `end` for the one after the last. */
  async startOf(fd: number, line: number): Promise<number> {
    if (line >= this.lines) {
      return this.end;
    }
    const mark = this.marks.findLast((entry) => entry.line <= line) ?? { line: 0, at: this.bom };
    let missing = line - mark.line;
    if (missing === 0) {
      return mark.at;
    }
    const width = widthOf(this.encoding);
    for await (const { at, units } of pieces(fd, mark.at, this.end, this.encoding)) {
      const ends = lineEnds(this.encoding);
      while (ends.test(units)) {
        missing--;
        if (missing === 0) {
          return at + ends.lastIndex * width;
        }
      }
    }
    return this.end; // cut shorter since it was counted
  }

  /** Forgets everything and looks at the byte order mark. */
  private async begin(fd: number): Promise<void> {
    const { encoding, bom } = encodingOf(await readFd(fd, 0, BOM_BYTES));
    this.encoding = encoding;
    this.bom = bom;
    this.lines = 0;
    this.end = bom;
    this.readTo = bom;
    this.endsWithCr = false;
    this.marks = [{ line: 0, at: bom }];
  }

  /** Counts the line ends in the next piece. */
  private take(at: number, units: string): void {
    const width = widthOf(this.encoding);
    const ends = lineEnds(this.encoding);
    if (this.endsWithCr && units.startsWith("\n")) {
      ends.lastIndex = 1;
      this.moveEnd(at + width);
    }
    const before = this.lines;
    let last = 0;
    while (ends.test(units)) {
      last = ends.lastIndex;
      this.lines++;
      if (this.lines === before + 1) {
        this.mark(at + last * width);
      }
    }
    if (last > 0) {
      this.end = at + last * width;
    }
    this.endsWithCr = units.endsWith("\r");
    this.readTo = at + units.length * width;
  }

  /** The "\n" after a "\r" that ended the last line: the next line begins behind it. */
  private moveEnd(at: number): void {
    if (this.marks.at(-1)?.at === this.end) {
      this.marks[this.marks.length - 1] = { line: this.lines, at };
    }
    this.end = at;
  }

  /**
   * Keeps the place of the line that begins now, unless it is close to the last one kept. So the line after one
   * longer than a block is always kept: the end of a long line is found without reading it again.
   */
  private mark(at: number): void {
    if (at - (this.marks.at(-1)?.at ?? 0) >= BLOCK_BYTES) {
      this.marks.push({ line: this.lines, at });
    }
  }
}
