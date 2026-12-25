// What a job's log answers (docs/umbau/phase2-round1b-api.md; Python reads the whole log each time and gives all
// of it). An answer holds a limited number of bytes and says what it leaves out, so a log of any size can be
// followed; one that cannot be read is an error and never looks like an empty log.
import { readFd } from "../runtime/fd.js";
import { readFileBelow } from "../runtime/nofollow.js";
import { LogIndex } from "./log-index.js";
import {
  endLength,
  fromWholeCharacter,
  headOf,
  lastLinesAt,
  textOf,
  wholeLines,
  widthOf,
} from "./log-lines.js";

/** How many bytes of a job's log one answer holds at most. */
export const LOG_ANSWER_BYTES = 4 * 1024 * 1024;

// How long an unfinished line may be to be looked at for being nothing but escape codes.
const CODES_BYTES = 1024;

/** Lines of a log joined with "\n", what they leave out, and the lines of the whole log (null: not readable). */
export interface LogAnswer {
  readonly text: string;
  readonly note: string;
  readonly total: number | null;
}

/** The lines that count: how many, and where they end in the file. */
interface Extent {
  readonly total: number;
  readonly end: number;
}

/** The mark for lines an answer leaves out; "" for none. */
function leftOut(lines: number, bytes: number, next: number): string {
  return lines > 0 ? `[left out: ${lines} line(s), ${bytes} bytes; read on from line ${next}]` : "";
}

/** The log file of one job. */
export class JobLog {
  private readonly index = new LogIndex();
  // The end of the last question: the index is for one at a time.
  private turn: Promise<void> = Promise.resolve();

  /** The log at `path` below `root`; an answer holds at most `limit` bytes of it. */
  constructor(
    private readonly root: string,
    private readonly path: string,
    private readonly limit: number,
  ) {}

  /** The lines from `line` on (0-based) as far as they fit; `ended`: the job has, so nothing more is coming. */
  from(line: number, ended: boolean): Promise<LogAnswer> {
    return this.ask(ended, async (fd, extent) => {
      const { total, end } = extent;
      // A negative number counts from the end, as Python's slices do.
      const first = line < 0 ? Math.max(0, total + line) : line;
      if (first >= total) {
        return { text: "", note: "", total };
      }
      const start = await this.index.startOf(fd, first);
      if (end - start <= this.limit) {
        return { text: await this.text(fd, start, end), note: "", total };
      }
      const { encoding } = this.index;
      const bytes = await readFd(fd, start, this.limit + widthOf(encoding));
      const { count, length } = wholeLines(bytes, this.limit, encoding);
      if (count === 0) {
        return this.longLine(fd, first, start, extent);
      }
      const next = first + count;
      const note = leftOut(total - next, end - start - length, next);
      return { text: textOf(bytes.subarray(0, length), encoding), note, total };
    });
  }

  /** The last `count` lines as far as they fit (of a last line that does not fit, its end). */
  last(count: number, ended: boolean): Promise<LogAnswer> {
    return this.ask(ended, async (fd, { total, end }) => {
      const { bom, encoding } = this.index;
      const width = widthOf(encoding);
      const room = this.limit - (this.limit % width);
      const from = Math.max(bom, end - room);
      // A little more, to see whether a line begins exactly at `from`.
      const before = Math.max(bom, from - 2 * width - 2);
      const bytes = await readFd(fd, before, end - before);
      const start = lastLinesAt(bytes, from - before, count, encoding);
      const lines =
        start === null ? fromWholeCharacter(bytes.subarray(from - before), encoding) : bytes.subarray(start);
      return { text: textOf(lines, encoding), note: "", total };
    });
  }

  /** Answers one question after the other from the open log; what goes wrong is told in the note. */
  private ask(ended: boolean, use: (fd: number, extent: Extent) => Promise<LogAnswer>): Promise<LogAnswer> {
    const answer = this.turn
      .then(() =>
        readFileBelow(this.root, this.path, async (fd, size) => {
          await this.index.update(fd, size);
          return use(fd, await this.extent(fd, size, ended));
        }),
      )
      .catch((error: unknown) => {
        const why = error instanceof Error ? error.message : String(error);
        return { text: "", note: `cannot read the job log: ${why}`, total: null };
      });
    this.turn = answer.then(() => undefined); // not the answer itself, which may be megabytes
    return answer;
  }

  /** The lines that count: those with their end, and once the job has ended also a last one without. */
  private async extent(fd: number, size: number, ended: boolean): Promise<Extent> {
    const { lines, end, encoding } = this.index;
    const rest = size - end;
    const whole = size - (rest % widthOf(encoding)); // without half a UTF-16 unit
    if (!ended || whole === end) {
      return { total: lines, end };
    }
    // Many programs end with a code that resets the colour or shows the cursor: that is no line.
    const onlyCodes = rest <= CODES_BYTES && (await this.text(fd, end, whole)) === "";
    return onlyCodes ? { total: lines, end } : { total: lines + 1, end: whole };
  }

  /** The text of the lines from one place to another. */
  private async text(fd: number, from: number, to: number): Promise<string> {
    return textOf(await readFd(fd, from, to - from), this.index.encoding);
  }

  /** A line longer than the limit, alone and cut: only its beginning is ever given. */
  private async longLine(fd: number, line: number, start: number, extent: Extent): Promise<LogAnswer> {
    const { encoding, lines } = this.index;
    const next = line + 1;
    const nextStart = line < lines ? await this.index.startOf(fd, next) : extent.end;
    const length = nextStart - start - (await endLength(fd, start, nextStart, encoding));
    // One byte more than there is room for shows headOf that the line goes on.
    const head = headOf(await readFd(fd, start, Math.min(length, this.limit + 1)), this.limit, encoding);
    const cut = length - head.length;
    const notes = [
      cut > 0 ? `[this line is cut: ${cut} bytes left out]` : "",
      leftOut(extent.total - next, extent.end - nextStart, next),
    ];
    return {
      text: textOf(head, encoding),
      note: notes.filter((note) => note !== "").join("\n"),
      total: extent.total,
    };
  }
}
