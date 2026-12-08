// The exceptions of ports.py. They mark faults a port cannot recover from on its own; tools turn them into
// ToolResult values, so callers can tell them apart with `instanceof`.

/** No session with that id exists in the store. */
export class SessionNotFoundError extends Error {
  /** Names the missing session. */
  constructor(message: string) {
    super(message);
    this.name = "SessionNotFoundError";
  }
}

/** No background job with that id exists; `known` lists the ids that do. */
export class JobNotFoundError extends Error {
  readonly known: string[];

  /** The message is the job id, as Python's `str(e)`. */
  constructor(jobId: string, known: string[]) {
    super(jobId);
    this.name = "JobNotFoundError";
    this.known = known;
  }
}

/** An expected browser failure (no browser installed, element not found, page timeout). */
export class BrowserError extends Error {
  readonly hint: string;

  /** A failure with an optional hint on how to fix it. */
  constructor(message: string, hint = "") {
    super(message);
    this.name = "BrowserError";
    this.hint = hint;
  }
}

/** An Apple build could not run at all (no Xcode, no such scheme or device, a timeout). */
export class AppleBuildError extends Error {
  readonly hint: string;

  /** A failure with an optional hint on how to fix it. */
  constructor(message: string, hint = "") {
    super(message);
    this.name = "AppleBuildError";
    this.hint = hint;
  }
}
