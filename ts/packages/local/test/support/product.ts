// Helpers for the app tests of U40b (Python: the `product` and `fake_postgres` fixtures of
// tests/test_app_checks.py and tests/test_app_dev.py): a product from the template, PostgreSQL "installed" in an
// empty folder as a normal user, and scripted answers.
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { type AppCheckReport, type Command, CommandResult, SandboxPolicy, writeApp } from "@forge/core";
import type { PostgresDeps } from "../../src/index.js";
import { type Answer, ScriptedExecutor } from "./scripted-executor.js";

/** The policy of every app test: full access with network, as Python's POLICY. */
export const POLICY = SandboxPolicy.parse({ mode: "full-access", network: true });

/** A product from the template in `<home>/tally` (Python: write_app(root, "tally")). */
export async function newProduct(home: string, features: string[] = []): Promise<string> {
  const root = join(home, "tally");
  await writeApp(root, { name: "tally", features });
  return root;
}

/** The folder PostgreSQL's programs are "installed" in, and the scratch folder for the cluster. */
export interface FakePostgres {
  readonly binDir: string;
  readonly scratch: string;
  readonly deps: PostgresDeps;
}

/**
 * PostgreSQL's programs "installed" in an empty folder, run by a normal user (the executor never runs them);
 * `found: false` is a machine without PostgreSQL. Python: the fake_postgres fixture.
 */
export function fakePostgres(home: string, found = true): FakePostgres {
  const binDir = join(home, "pgbin");
  const scratch = join(home, "scratch");
  mkdirSync(binDir, { recursive: true });
  mkdirSync(scratch, { recursive: true });
  const deps: PostgresDeps = {
    findBinDir: async () => (found ? binDir : null),
    geteuid: () => 1000,
    tmpRoot: scratch,
  };
  return { binDir, scratch, deps };
}

/** An answer that fails the commands starting with these words (Python: fail_when). */
export function failWhen(words: string[], output = "boom"): Answer {
  return (cmd: Command) => {
    const head = ScriptedExecutor.words(cmd).slice(0, words.length);
    if (head.length === words.length && head.every((word, i) => word === words[i])) {
      return CommandResult.parse({ exit_code: 1, stdout: output, stderr: "" });
    }
    return undefined;
  };
}

/** The first of several answers that has one. */
export function answers(...each: Answer[]): Answer {
  return (cmd: Command) => {
    for (const answer of each) {
      const result = answer(cmd);
      if (result !== undefined) {
        return result;
      }
    }
    return undefined;
  };
}

/** Each gate's status, named `gate` or `gate (service)` (Python: statuses). */
export function statuses(report: AppCheckReport): Record<string, string> {
  return Object.fromEntries(
    report.gates.map((g) => [g.service ? `${g.gate} (${g.service})` : g.gate, g.status]),
  );
}

/** The gate named `gate` or `gate (service)`; fails the test when there is none. */
export function gateOf(report: AppCheckReport, name: string): AppCheckReport["gates"][number] {
  const found = report.gates.find((g) => (g.service ? `${g.gate} (${g.service})` : g.gate) === name);
  if (found === undefined) {
    throw new Error(`no gate ${name} in ${JSON.stringify(statuses(report))}`);
  }
  return found;
}

/** The first command in a list; fails the test when the list is empty. */
export function first(commands: Command[]): Command {
  const [cmd] = commands;
  if (cmd === undefined) {
    throw new Error("no such command ran");
  }
  return cmd;
}

/** The last command in a list; fails the test when the list is empty. */
export function last(commands: Command[]): Command {
  const cmd = commands.at(-1);
  if (cmd === undefined) {
    throw new Error("no such command ran");
  }
  return cmd;
}

/** The value of one variable a command was given (the env is a record, so read it by name). */
export function envOf(cmd: Command | undefined, name: string): string | undefined {
  return cmd?.env[name];
}

/** Runs `fn` with these variables in Forge's own environment, then puts the old values back. */
export async function withEnv<T>(vars: Record<string, string>, fn: () => Promise<T>): Promise<T> {
  const saved = Object.keys(vars).map((name) => [name, process.env[name]] as const);
  Object.assign(process.env, vars);
  try {
    return await fn();
  } finally {
    for (const [name, value] of saved) {
      if (value === undefined) {
        delete process.env[name];
      } else {
        process.env[name] = value;
      }
    }
  }
}

/** The parts of a package.json the tests change. */
export interface PackageJson {
  scripts?: Record<string, string>;
  dependencies?: Record<string, string>;
  devDependencies?: Record<string, string>;
}

/** Rewrites the web client's package.json of a product. */
export function editPackage(product: string, edit: (pkg: PackageJson) => void): void {
  const path = join(product, "web", "package.json");
  const data: PackageJson = JSON.parse(readFileSync(path, "utf8"));
  edit(data);
  writeFileSync(path, JSON.stringify(data, null, 2), "utf8");
}

/** An answer that prints `stdout` for the commands starting with these words and exits with `code`. */
export function printWhen(words: string[], stdout: string, code = 0): Answer {
  return (cmd: Command) =>
    ScriptedExecutor.words(cmd).slice(0, words.length).join(" ") === words.join(" ")
      ? CommandResult.parse({ exit_code: code, stdout, stderr: "" })
      : undefined;
}

/** The npm commands that ran, as their words joined by spaces. */
export function npmCommands(executor: ScriptedExecutor): string[] {
  return executor.ran("npm").map((cmd) => ScriptedExecutor.words(cmd).join(" "));
}
