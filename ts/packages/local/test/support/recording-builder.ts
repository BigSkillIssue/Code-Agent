// An XcodeBuilder whose `run` writes down the program and its time limit instead of starting it, as
// scripts/export_golden_apple.py does with the Python builder. Nothing runs, so it works on every system.
import type { AppleConfig } from "@forge/core";
import { type RunOptions, type RunResult, XcodeBuilder, type XcodeBuilderOptions } from "../../src/index.js";

/** A program the builder wanted to run, with its time limit in seconds. */
export interface RecordedCall {
  readonly argv: string[];
  readonly timeout: number;
}

/** Records every call and answers with `answer` (`undefined`: exit code 0 without output). */
export class RecordingBuilder extends XcodeBuilder {
  readonly calls: RecordedCall[] = [];
  readonly #answer: (argv: readonly string[]) => RunResult | undefined;

  constructor(
    root: string,
    cfg: AppleConfig,
    options: XcodeBuilderOptions,
    answer: (argv: readonly string[]) => RunResult | undefined,
  ) {
    super(root, cfg, options);
    this.#answer = answer;
  }

  override async run(argv: readonly string[], timeoutS = 120, options: RunOptions = {}): Promise<RunResult> {
    this.calls.push({ argv: [...argv], timeout: timeoutS });
    const result = this.#answer(argv) ?? { code: 0, output: "" };
    return options.split ? { stderr: "", ...result } : result;
  }
}
