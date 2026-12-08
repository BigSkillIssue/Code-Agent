// The exception classes of ports.py as Error subclasses. Their use by store, executor, browser and Xcode
// builder is tested with those implementations (test_ports.py MemoryStore, test_executor_conformance, ...).
import { describe, expect, it } from "vitest";
import {
  AppleBuildError,
  BrowserError,
  JobNotFoundError,
  SessionNotFoundError,
} from "../../src/models/index.js";

describe("port errors", () => {
  it("SessionNotFoundError names the missing session", () => {
    const error = new SessionNotFoundError("nope");
    expect(error).toBeInstanceOf(Error);
    expect(error).toBeInstanceOf(SessionNotFoundError);
    expect(error.name).toBe("SessionNotFoundError");
    expect(error.message).toBe("nope");
  });

  it("JobNotFoundError is the job id and lists the known jobs", () => {
    // Python: str(e) == job_id, e.known == known.
    const error = new JobNotFoundError("job-9", ["job-1", "job-2"]);
    expect(error).toBeInstanceOf(Error);
    expect(error.name).toBe("JobNotFoundError");
    expect(error.message).toBe("job-9");
    expect(error.known).toEqual(["job-1", "job-2"]);
  });

  it("BrowserError carries a hint, empty by default", () => {
    const error = new BrowserError("no browser installed", "run `forge browser install`");
    expect(error).toBeInstanceOf(Error);
    expect(error.name).toBe("BrowserError");
    expect(error.message).toBe("no browser installed");
    expect(error.hint).toBe("run `forge browser install`");
    expect(new BrowserError("timeout").hint).toBe("");
  });

  it("AppleBuildError carries a hint, empty by default", () => {
    const error = new AppleBuildError("no Xcode", "install Xcode on the Mac");
    expect(error).toBeInstanceOf(Error);
    expect(error.name).toBe("AppleBuildError");
    expect(error.message).toBe("no Xcode");
    expect(error.hint).toBe("install Xcode on the Mac");
    expect(new AppleBuildError("timeout").hint).toBe("");
  });

  it("keeps the classes apart", () => {
    expect(new BrowserError("x")).not.toBeInstanceOf(AppleBuildError);
    expect(new JobNotFoundError("j", [])).not.toBeInstanceOf(SessionNotFoundError);
  });
});
