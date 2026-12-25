// The seams where a server or the local machine plugs in (Python: the Protocols of ports.py). Types, and
// one guard that tells them apart: @forge/local implements them, the core receives them through Ctx and never
// imports an implementation.
import type { Event } from "./events.js";
import type { ToolCall } from "./messages.js";
import type { Question } from "./plan.js";
import type {
  Answer,
  AppleAction,
  AppleBuildResult,
  ApplePlatform,
  AppleScreen,
  Approval,
  Command,
  CommandResult,
  PageView,
  SandboxPolicy,
  Session,
} from "./ports.js";

/** Persists sessions and searches earlier ones. */
export interface Store {
  createSession(projectRoot: string): Promise<Session>;
  saveSession(session: Session): Promise<void>;
  /** Rejects with SessionNotFoundError when there is no such session. */
  loadSession(sessionId: string): Promise<Session>;
  /** Newest first; Python's default limit is 20. */
  listSessions(projectRoot: string, limit?: number): Promise<Session[]>;
  /** (session_id, excerpt) pairs for `recall`; Python's default limit is 5. */
  search(projectRoot: string, query: string, limit?: number): Promise<[string, string][]>;
}

/** Task owners for teams: one owner per step, claimed atomically. */
export interface BoardStore {
  /** Sets the owner if the step has none; resolves to the owner after the call. */
  claim(sessionId: string, stepId: string, owner: string): Promise<string>;
  /** Clears the step's owner. */
  release(sessionId: string, stepId: string): Promise<void>;
  /** Step id -> owner for every owned step. */
  owners(sessionId: string): Promise<Record<string, string>>;
}

/** Carries every event the core reports to whoever renders it. */
export interface EventBus {
  publish(event: Event): Promise<void>;
  /** The session's events as they come; `return()` on the iterator ends the subscription. */
  subscribe(sessionId: string): AsyncIterableIterator<Event>;
}

/** Runs commands inside the sandbox and manages background jobs. */
export interface Executor {
  /** `onOutput` receives the output so far while the command runs. */
  run(
    cmd: Command,
    policy: SandboxPolicy,
    background?: boolean,
    onOutput?: ((text: string) => void) | undefined,
  ): Promise<CommandResult>;
  jobOutput(jobId: string, sinceLine?: number): Promise<CommandResult>;
  jobStop(jobId: string): Promise<CommandResult>;
}

/** Shows events, asks questions and asks for approvals. */
export interface Renderer {
  show(event: Event): Promise<void>;
  ask(questions: Question[]): Promise<Answer[]>;
  approve(call: ToolCall, reason: string): Promise<Approval>;
}

/** One browser page an agent drives. Targets are visible text, `css=<selector>` or `x,y`. */
export interface Browser {
  open(url: string): Promise<PageView>;
  click(target: string): Promise<PageView>;
  type(target: string, text: string, submit: boolean): Promise<PageView>;
  scroll(pixels: number): Promise<PageView>;
  back(): Promise<PageView>;
  view(): Promise<PageView>;
  read(): Promise<string>;
  close(): Promise<void>;
}

/** Starts a fresh browser (no profile, no downloads) for one agent. */
export interface BrowserFactory {
  newBrowser(viewport?: readonly [number, number] | undefined): Promise<Browser>;
  close(): Promise<void>;
}

/** Builds, tests, archives and shows the session's Apple project (Xcode on some Mac). */
export interface AppleBuilder {
  build(platform: ApplePlatform, action: AppleAction, scheme?: string | undefined): Promise<AppleBuildResult>;
  screenshot(platform: ApplePlatform, device?: string | undefined, dark?: boolean): Promise<AppleScreen>;
  close(): Promise<void>;
}

/** An AppleBuilder that also makes the archives for the App Store. */
export interface AppleReleaseBuilder extends AppleBuilder {
  /** An archive whose targets all have this build number; the export signs it later. */
  releaseArchive(
    platform: ApplePlatform,
    buildNumber: number,
    scheme?: string | undefined,
  ): Promise<AppleBuildResult>;
}

/** True for a builder that can make App Store archives. */
export function isAppleReleaseBuilder(builder: AppleBuilder): builder is AppleReleaseBuilder {
  return "releaseArchive" in builder && typeof builder.releaseArchive === "function";
}
