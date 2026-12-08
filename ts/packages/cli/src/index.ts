// Probe CLI of card U04: only --version and --help, enough to prove the build and the binaries.
import { packageChain } from "@forge/local";
// Imported rather than read at run time, so the version is baked into bundles and single binaries.
import manifest from "../package.json" with { type: "json" };

/** Package name of the command line. */
export const CLI_PACKAGE = "@forge/cli";

/** Exit code for a command line the CLI does not understand, as in the Python CLI. */
export const EXIT_USAGE = 2;

/** Where the CLI writes its output; injected so tests need no real process streams. */
export interface CliOutput {
  /** Writes one line to standard output. */
  readonly out: (line: string) => void;
  /** Writes one line to standard error. */
  readonly err: (line: string) => void;
}

/** Returns the version line, e.g. `forge 0.1.0-ts`. */
export function versionLine(): string {
  return `forge ${manifest.version}`;
}

/** Returns the one-line help text. */
export function helpLine(): string {
  const layers = [CLI_PACKAGE, ...packageChain()].join(" -> ");
  return `usage: forge [--version] [--help]  (TypeScript probe build: ${layers})`;
}

/** Runs the CLI with the arguments after the program name and returns the exit code. */
export function runCli(args: readonly string[], output: CliOutput): number {
  const [first] = args;
  if (args.length === 1 && first === "--version") {
    output.out(versionLine());
    return 0;
  }
  if (args.length === 0 || (args.length === 1 && (first === "--help" || first === "-h"))) {
    output.out(helpLine());
    return 0;
  }
  output.err(helpLine());
  output.err(`forge: unknown arguments: ${args.join(" ")}`);
  return EXIT_USAGE;
}
