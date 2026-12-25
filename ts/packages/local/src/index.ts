// Entry of the local package: the implementations of the core ports that need this machine (processes,
// files, sockets), and the helpers they share.
import { CORE_PACKAGE } from "@forge/core";

export { checkApp, saveReport } from "./app/check-app.js";
export type { AppDeps } from "./app/checker.js";
export { runDev, waitHealthy } from "./app/dev-follow.js";
export { type Product, type Running, withRunningProduct } from "./app/dev-run.js";
export { findProject, isAppleProject } from "./apple/apple-project.js";
export type { RunOptions, RunResult } from "./apple/run-tool.js";
export { saveListing, saveScreen } from "./apple/store-files.js";
export { XcodeBuilder, type XcodeBuilderOptions } from "./apple/xcode-builder.js";
export { LOG_ANSWER_BYTES } from "./executor/job-log.js";
export { LAST_LINES, LocalExecutor, type LocalExecutorOptions } from "./executor/local-executor.js";
export { forgeHome } from "./runtime/forge-home.js";
export {
  LinkError,
  NotAFileError,
  openBelow,
  readBelow,
  symlinkBelow,
  unlinkBelow,
  writeBelow,
} from "./runtime/nofollow.js";
export { cleanOutput, decodeOutput, OUTPUT_LIMIT_BYTES } from "./runtime/output.js";
export { findBinDir, freePort, type PostgresDeps, startPostgres, stopPostgres } from "./runtime/postgres.js";
export { killProcessGroup, type SignalGroup } from "./runtime/process-group.js";
export { processGroupOptions, STOP_GRACE_MS, type StopOptions, stopTree } from "./runtime/process-tree.js";
export {
  BUILTIN_IGNORES,
  GIT_TIMEOUT_MS,
  type GitDeps,
  type GitResult,
  type GitRun,
  projectFiles,
  runGit,
  runProgram,
} from "./runtime/project-files.js";
export { Scratch } from "./runtime/scratch.js";
export { scanSecrets } from "./runtime/secret-scan.js";
export { findShell, oneShotArgv, QUIET_ENV, type ShellKind, shellEnv } from "./runtime/shell.js";
export { cmdExe, type Env, type Spawnable, spawnable, which } from "./runtime/which.js";

/** Package name of the local implementations of the core ports. */
export const LOCAL_PACKAGE = "@forge/local";

/** Returns this package and the packages it builds on, outermost first. */
export function packageChain(): readonly string[] {
  return [LOCAL_PACKAGE, CORE_PACKAGE];
}
