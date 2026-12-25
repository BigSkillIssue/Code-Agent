// The steps of one Xcode builder, one after the other: two at once would share simulators and pictures, and a
// close() in the middle of another step would miss the simulator that is just starting.

/** Runs steps one at a time, in the order they were asked for. */
export class StepQueue {
  private busy = false;
  // Only the calls that wait: a chain of promises would hold on to steps that were given up long ago.
  private readonly waiting: (() => void)[] = [];

  /**
   * The outcome of `step`, run when every earlier step has ended, well or not. Rejects with the signal's reason, and
   * without starting the step, as soon as `signal` is aborted while it waits.
   */
  async run<T>(step: () => Promise<T>, signal?: AbortSignal): Promise<T> {
    signal?.throwIfAborted();
    await this.turn(signal);
    try {
      signal?.throwIfAborted(); // aborted at the very moment its turn came
      return await step();
    } finally {
      this.passOn();
    }
  }

  /** Waits until no other step runs; the caller has the turn then and must pass it on. */
  private turn(signal: AbortSignal | undefined): Promise<void> {
    if (!this.busy) {
      this.busy = true;
      return Promise.resolve();
    }
    return new Promise((resolve, reject) => {
      const start = (): void => {
        signal?.removeEventListener("abort", leave);
        resolve();
      };
      const leave = (): void => {
        this.waiting.splice(this.waiting.indexOf(start), 1);
        reject(signal?.reason);
      };
      this.waiting.push(start);
      signal?.addEventListener("abort", leave, { once: true });
    });
  }

  /** Gives the turn to the next call that waits, if any. */
  private passOn(): void {
    const next = this.waiting.shift();
    if (next === undefined) {
      this.busy = false;
    } else {
      next();
    }
  }
}
