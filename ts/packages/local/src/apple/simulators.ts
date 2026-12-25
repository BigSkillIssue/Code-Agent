// The simulators an Xcode builder starts and shuts down again (Python: XcodeBuilder.boot and close). One that ran
// before belongs to the user or to another program: it is used, but never shut down.
import { AppleBuildError, type SimDevice, STEP_TIMEOUT_S } from "@forge/core";
import { expectSuccess, lastLine, type RunOptions, type RunResult } from "./run-tool.js";

const BOOT_TIMEOUT_S = 600; // a cold simulator on a busy Mac
const DOWN_ALREADY = "current state: Shutdown"; // simctl's words when there is nothing to shut down

/** Runs a program as `XcodeBuilder.run` does. */
export type Run = (argv: readonly string[], timeoutS?: number, options?: RunOptions) => Promise<RunResult>;

/** Starts simulators and knows which of them are the builder's own. */
export class Simulators {
  private readonly own = new Set<string>(); // UDIDs, in the order they were started

  /** Nothing runs yet; `signal` is the one `run` ends its programs with. */
  constructor(
    private readonly run: Run,
    private readonly signal: AbortSignal | undefined,
  ) {}

  /**
   * Starts a simulator and waits until it is up. One at a time: the builder's others are shut down first (several
   * at once can take minutes to start).
   */
  async start(device: SimDevice): Promise<void> {
    const { udid } = device;
    await this.makeRoom(udid);
    if (!this.own.has(udid)) {
      await this.boot(device);
    }
    const argv = ["xcrun", "simctl", "bootstatus", udid, "-b"];
    expectSuccess(argv, await this.run(argv, BOOT_TIMEOUT_S));
  }

  /** Shuts down every simulator of the builder, aborted or not; an AppleBuildError names those that stay up. */
  async shutDownAll(): Promise<void> {
    const failed: string[] = [];
    for (const udid of [...this.own]) {
      // Whatever goes wrong with one, the others still have to go down.
      const why = await this.shutDown(udid, { ignoreAbort: true }).catch(messageOf);
      if (why !== null) {
        failed.push(`${udid} (${why})`);
      }
    }
    if (failed.length > 0) {
      throw new AppleBuildError(`these simulators could not be shut down: ${failed.join(", ")}`);
    }
  }

  /** Boots a simulator and notes whether it is the builder's. */
  private async boot({ udid, running }: SimDevice): Promise<void> {
    this.signal?.throwIfAborted();
    if (!running) {
      // Ours before the start: an abort or the time limit in the middle of it leaves it booting.
      this.own.add(udid);
    }
    const { code } = await this.run(["xcrun", "simctl", "boot", udid]);
    if (code === 0) {
      this.own.add(udid); // also one that ran when it was listed, but was shut down during the build
    } else {
      this.own.delete(udid); // it was running already, and stays so
    }
  }

  /** Shuts down the builder's other simulators; one that stays up does not keep the next from starting. */
  private async makeRoom(udid: string): Promise<void> {
    for (const other of [...this.own].filter((own) => own !== udid)) {
      await this.shutDown(other).catch((error: unknown) => {
        if (!(error instanceof AppleBuildError)) {
          throw error; // the reason of an abort, for example
        }
      });
    }
  }

  /** Shuts a simulator down; says why when that failed (it stays the builder's own then), else null. */
  private async shutDown(udid: string, options: RunOptions = {}): Promise<string | null> {
    const { code, output } = await this.run(["xcrun", "simctl", "shutdown", udid], STEP_TIMEOUT_S, options);
    if (code !== 0 && !output.includes(DOWN_ALREADY)) {
      return lastLine(output) || `exit code ${code}`;
    }
    this.own.delete(udid);
    return null;
  }
}

/** The message of whatever was thrown. */
function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}
