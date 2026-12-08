// The data that crosses the ports: sessions, commands and their results, answers, approvals, browser pages
// and Apple builds (Python: the models of ports.py). Keys are in Python's field order; list, dict and
// object defaults are factories so that no two parses share them, as pydantic copies its defaults.
import { z } from "zod";
import { ImagePart, Message } from "./messages.js";
import { Plan, TaskSpec } from "./plan.js";

/** The most a conversation's notes may hold, in characters (callers enforce it, the schema does not). */
export const NOTES_CHARS = 8_000;

/** One finished task of a conversation: what the user asked and how it ended. */
export const Turn = z.object({
  prompt: z.string(),
  result: z.string(),
  files: z.array(z.string()).default(() => []),
  ok: z.boolean().default(true),
  ts: z.number().default(0),
});
/** One finished task of a conversation: what the user asked and how it ended. */
export type Turn = z.infer<typeof Turn>;

/** What a session's earlier tasks leave for the next one. */
export const Conversation = z.object({
  notes: z.string().default(""),
  turns: z.array(Turn).default(() => []),
});
/** What a session's earlier tasks leave for the next one. */
export type Conversation = z.infer<typeof Conversation>;

/** One conversation of tasks, each from prompt to report; saved after every step so it can resume. */
export const Session = z.object({
  id: z.string(),
  project_root: z.string(),
  created_at: z.number(),
  status: z.enum(["active", "waiting", "done", "failed", "cancelled"]),
  spec: TaskSpec.nullable().default(null),
  plan: Plan.nullable().default(null),
  messages: z.array(Message).default(() => []),
  summary: z.string().default(""),
  conversation: Conversation.default(() => ({ notes: "", turns: [] })),
});
/** One conversation of tasks, each from prompt to report; saved after every step so it can resume. */
export type Session = z.infer<typeof Session>;

/** A command to run: an argv list, or a script for a persistent shell. */
export const Command = z.object({
  argv: z.array(z.string()).nullable().default(null),
  script: z.string().nullable().default(null),
  shell: z.enum(["bash", "powershell", "none"]).default("none"),
  cwd: z.string(),
  timeout_s: z.number().default(120),
  env: z.record(z.string(), z.string()).default(() => ({})),
});
/** A command to run: an argv list, or a script for a persistent shell. */
export type Command = z.infer<typeof Command>;

/** What a command produced; `exit_code` null means still running (background). */
export const CommandResult = z.object({
  // Required but nullable, as in Python: a reader must say "still running" explicitly.
  exit_code: z.int().nullable(),
  stdout: z.string(),
  stderr: z.string(),
  timed_out: z.boolean().default(false),
  sandbox_denied: z.boolean().default(false),
  job_id: z.string().nullable().default(null),
  cwd: z.string().nullable().default(null),
  pid: z.int().nullable().default(null),
  elapsed_s: z.number().nullable().default(null),
  total_lines: z.int().nullable().default(null),
});
/** What a command produced; `exit_code` null means still running (background). */
export type CommandResult = z.infer<typeof CommandResult>;

/** What a command may touch. */
export const SandboxPolicy = z.object({
  mode: z.enum(["read-only", "workspace-write", "full-access"]).default("workspace-write"),
  writable_roots: z.array(z.string()).default(() => []),
  network: z.boolean().default(false),
});
/** What a command may touch. */
export type SandboxPolicy = z.infer<typeof SandboxPolicy>;

/** The user's answer to one question: chosen options or typed text. */
export const Answer = z.object({
  question_index: z.int(),
  values: z.array(z.string()),
});
/** The user's answer to one question: chosen options or typed text. */
export type Answer = z.infer<typeof Answer>;

/** The user's decision on a tool call that needs approval. */
export const Approval = z.object({
  allow: z.boolean(),
  remember: z.boolean().default(false),
  feedback: z.string().default(""),
});
/** The user's decision on a tool call that needs approval. */
export type Approval = z.infer<typeof Approval>;

/** What the page shows after a browser action, with a screenshot of its visible part. */
export const PageView = z.object({
  url: z.string(),
  title: z.string(),
  image: ImagePart.nullable().default(null),
});
/** What the page shows after a browser action, with a screenshot of its visible part. */
export type PageView = z.infer<typeof PageView>;

/** The Apple platforms a build can target. */
export const ApplePlatform = z.enum(["ios", "ipados", "macos", "watchos"]);
/** The Apple platforms a build can target. */
export type ApplePlatform = z.infer<typeof ApplePlatform>;

/** What an Apple build run does. */
export const AppleAction = z.enum(["build", "test", "archive"]);
/** What an Apple build run does. */
export type AppleAction = z.infer<typeof AppleAction>;

/** A compiler, linker or build-system message. */
export const AppleIssue = z.object({
  severity: z.enum(["error", "warning"]),
  message: z.string(),
  file: z.string().default(""),
  line: z.int().default(0),
});
/** A compiler, linker or build-system message. */
export type AppleIssue = z.infer<typeof AppleIssue>;

/** What a build, a test run or an archive of an Apple project ended with. */
export const AppleBuildResult = z.object({
  ok: z.boolean(),
  platform: ApplePlatform,
  action: AppleAction,
  scheme: z.string(),
  issues: z.array(AppleIssue).default(() => []),
  tests_run: z.int().default(0),
  tests_failed: z.int().default(0),
  log_tail: z.string().default(""),
  artifact: z.string().default(""),
});
/** What a build, a test run or an archive of an Apple project ended with. */
export type AppleBuildResult = z.infer<typeof AppleBuildResult>;

/** A screenshot of the app on a simulated device (or on the Mac). */
export const AppleScreen = z.object({
  platform: ApplePlatform,
  device: z.string(),
  dark: z.boolean(),
  image: ImagePart,
});
/** A screenshot of the app on a simulated device (or on the Mac). */
export type AppleScreen = z.infer<typeof AppleScreen>;
