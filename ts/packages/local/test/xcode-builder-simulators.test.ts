// Whose simulator is it, and does it go down? Decisions A6, A7 (errors in close()) and A8 (a shutdown that fails) of
// docs/umbau/review-phase2.md; the names and texts are in docs/umbau/phase2-round1-api.md.
import { AppleBuildError } from "@forge/core";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  AppleFakes,
  buildError,
  type FakeState,
  newBuilder,
  newProject,
  POSIX_ONLY,
  SLOW,
} from "./support/apple-tools.js";
import { makeRoot, removeRoot } from "./support/processes.js";

const WINDOWS = process.platform === "win32";

describe.skipIf(WINDOWS)(`simulators ${POSIX_ONLY}`, SLOW, () => {
  let folder = "";
  let root = "";
  let fakes: AppleFakes;

  beforeEach(() => {
    folder = makeRoot("forge-xcode-sims-");
    root = newProject(folder);
    fakes = new AppleFakes(folder);
  });

  afterEach(() => {
    vi.unstubAllEnvs();
    removeRoot(folder);
  });

  describe("one that ran before (A6)", () => {
    beforeEach(() => {
      fakes.start("PHONE");
    });

    it("stays up after its picture and after close()", async () => {
      const builder = newBuilder(root, folder);
      await builder.screenshot("ios");
      await builder.screenshot("ipados"); // Forge's own; the user's phone is not in its way
      await builder.close();
      expect(fakes.shutdowns()).toEqual(["TABLET"]);
      expect(fakes.running()).toEqual(["PHONE"]);
    });

    it("stays up when the step is aborted while simctl still answers", async () => {
      // "xcrun simctl boot" and "bootstatus": whichever the builder calls first for a simulator that is up.
      fakes.set({ hangs: { "xcrun simctl boot": true } });
      const reason = new Error("the job was cancelled");
      const controller = new AbortController();
      const builder = newBuilder(root, folder, { signal: controller.signal });
      const step = builder.screenshot("ios");
      step.catch(() => {});
      await fakes.pids("hung");
      controller.abort(reason);
      await expect(step).rejects.toBe(reason);
      await builder.close();
      expect(fakes.shutdowns()).toEqual([]);
      expect(fakes.running()).toEqual(["PHONE"]);
    });

    it("stays Forge's own when Forge started it for an earlier picture", async () => {
      const builder = newBuilder(root, folder);
      await builder.screenshot("ipados");
      await builder.screenshot("ipados", undefined, true); // simctl lists it as Booted now
      await builder.close();
      expect(fakes.running()).toEqual(["PHONE"]);
    });
  });

  describe("one that does not go down (A7, A8)", () => {
    const BUSY = "Unable to shutdown device in current state: Booting";
    const failing = (...udids: string[]): Required<Pick<FakeState, "answers">> => ({
      answers: Object.fromEntries(
        udids.map((udid) => [
          `xcrun simctl shutdown ${udid}`,
          { output: `An error was encountered\n${BUSY}\n`, exit: 149 },
        ]),
      ),
    });

    it("is named by close(), which tries it again the next time", async () => {
      const builder = newBuilder(root, folder);
      await builder.screenshot("ios");
      fakes.set(failing("PHONE"));
      const error = await buildError(builder.close());
      expect(error.message).toBe(`these simulators could not be shut down: PHONE (${BUSY})`);
      expect((await buildError(builder.close())).message).toBe(error.message);
      fakes.set({ answers: {} });
      await builder.close();
      expect(fakes.shutdowns()).toEqual(["PHONE", "PHONE", "PHONE"]);
      expect(fakes.running()).toEqual([]);
      await builder.close(); // now it is down
      expect(fakes.shutdowns()).toHaveLength(3);
    });

    it("stays the builder's own when it does not make room for the next device", async () => {
      const builder = newBuilder(root, folder);
      await builder.screenshot("ios");
      fakes.set(failing("PHONE"));
      expect((await builder.screenshot("ipados")).device).toBe("iPad Air 11-inch (M2)");
      fakes.set({ answers: {} });
      await builder.close();
      expect(fakes.running()).toEqual([]);
    });

    it("does not keep close() from the others, and all that failed are named", async () => {
      const builder = newBuilder(root, folder);
      fakes.set(failing("PHONE", "TABLET"));
      await builder.screenshot("ios");
      await builder.screenshot("ipados");
      await builder.screenshot("watchos");
      expect(fakes.running()).toEqual(["PHONE", "TABLET", "WATCH"]);
      const tried = fakes.shutdowns().length;
      const { message } = await buildError(builder.close());
      expect(message).toBe(`these simulators could not be shut down: PHONE (${BUSY}), TABLET (${BUSY})`);
      expect(fakes.shutdowns().slice(tried)).toEqual(["PHONE", "TABLET", "WATCH"]);
      expect(fakes.running()).toEqual(["PHONE", "TABLET"]);
      fakes.set({ answers: {} });
      await builder.close(); // only the two that are left
      expect(fakes.shutdowns().slice(tried + 3)).toEqual(["PHONE", "TABLET"]);
      expect(fakes.running()).toEqual([]);
    });

    it("is named with the exit code when simctl says nothing, and with the error when it cannot run", async () => {
      const builder = newBuilder(root, folder);
      await builder.screenshot("ios");
      fakes.set({ answers: { "xcrun simctl shutdown": { output: " \n", exit: 3 } } });
      const silent = await buildError(builder.close());
      expect(silent.message).toBe("these simulators could not be shut down: PHONE (exit code 3)");
      vi.stubEnv("PATH", folder); // no xcrun at all
      const gone = await buildError(builder.close());
      expect(gone.message).toBe("these simulators could not be shut down: PHONE (xcrun not found)");
    });

    it("is no error when it is down already", async () => {
      const builder = newBuilder(root, folder);
      await builder.screenshot("ios");
      const said = "Unable to shutdown device in current state: Shutdown\n";
      fakes.set({ answers: { "xcrun simctl shutdown PHONE": { output: said, exit: 149 } } });
      await builder.close();
      await builder.close();
      expect(fakes.shutdowns()).toEqual(["PHONE"]); // done with, not tried again
    });
  });

  it("is refused by close() when the shutdown takes too long, and is tried again", async () => {
    // The time limit of a shutdown is 120 s, too long for a test: the builder's `run` is replaced for one call.
    const builder = newBuilder(root, folder);
    await builder.screenshot("ios");
    const late = new AppleBuildError("xcrun took longer than 120 s");
    const run = vi.spyOn(builder, "run").mockRejectedValueOnce(late);
    expect((await buildError(builder.close())).message).toBe(
      "these simulators could not be shut down: PHONE (xcrun took longer than 120 s)",
    );
    run.mockRestore();
    await builder.close();
    expect(fakes.running()).toEqual([]);
  });
});
