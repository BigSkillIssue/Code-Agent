// Following a background job of a LocalExecutor to its end.
import type { CommandResult } from "@forge/core";
import type { LocalExecutor } from "../../src/index.js";

/** Polls a job until it has ended (or 5 s passed); the last answer of jobOutput. */
export async function finishedJob(executor: LocalExecutor, jobId: string): Promise<CommandResult> {
  let output = await executor.jobOutput(jobId);
  for (let i = 0; i < 200 && output.exit_code === null; i++) {
    await new Promise((resolve) => setTimeout(resolve, 25));
    output = await executor.jobOutput(jobId);
  }
  return output;
}
