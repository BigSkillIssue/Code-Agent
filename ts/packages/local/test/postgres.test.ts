// Port of the PostgreSQL tests of tests/test_app_dev.py (src/forge/runtime/postgres.py), with a
// ScriptedExecutor that runs nothing: Python replaces find_bin_dir and os.geteuid with monkeypatch, here they
// are injected (`deps`), and the scratch folder is a temp folder of the test (`tmpRoot`).
// - test_postgres_starts_with_a_socket_only_and_is_removed, test_postgres_failures_say_what_to_do,
//   test_postgres_refuses_root, test_the_newest_installed_postgres_is_found: unchanged in substance.
// Added: the Windows variant (localhost on a free port), the error text from stdout and its last 1500
// characters, no folder left after a failure, stop removing the folder even when pg_ctl fails, freePort, and
// a live run against a real PostgreSQL where one is installed.
import { existsSync, mkdirSync, readdirSync, writeFileSync } from "node:fs";
import { createServer } from "node:net";
import { dirname, join, sep } from "node:path";
import {
  Command,
  CommandResult,
  type Postgres,
  PostgresError,
  postgresUrl,
  SandboxPolicy,
} from "@forge/core";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { findBinDir, freePort, LocalExecutor, startPostgres, stopPostgres } from "../src/index.js";
import { makeRoot, removeRoot } from "./support/processes.js";
import { type Answer, ScriptedExecutor } from "./support/scripted-executor.js";

const POLICY = SandboxPolicy.parse({ mode: "full-access", network: true });
const WINDOWS = process.platform === "win32";
const exe = (name: string): string => (WINDOWS ? `${name}.exe` : name);

let tmp = "";
let binDir = "";
let scratch = "";

/** PostgreSQL's programs "installed" in a folder (the executor never runs them), as a normal user. */
function fakePostgres(found: string | null = binDir) {
  return { findBinDir: async () => found, geteuid: () => 1000, tmpRoot: scratch };
}

/** The cluster folders left in the scratch folder. */
function clusterFolders(): string[] {
  return readdirSync(scratch).filter((name) => name.startsWith("forge-pg-"));
}

/** The error a promise rejects with (fails the test when it resolves). */
async function failure(promise: Promise<unknown>): Promise<PostgresError> {
  try {
    await promise;
  } catch (error) {
    return error as PostgresError;
  }
  throw new Error("expected the call to fail");
}

beforeEach(() => {
  tmp = makeRoot("forge-pg-test-");
  binDir = join(tmp, "pgbin");
  scratch = join(tmp, "scratch");
  mkdirSync(binDir);
  mkdirSync(scratch);
});

afterEach(() => {
  removeRoot(tmp);
});

describe("startPostgres and stopPostgres", () => {
  it.skipIf(WINDOWS)(
    "starts with a socket only and is removed (skipped on Windows: localhost, not a socket)",
    async () => {
      // Python: test_postgres_starts_with_a_socket_only_and_is_removed.
      const executor = new ScriptedExecutor();
      const pg = await startPostgres(executor, POLICY, fakePostgres());
      const [initdb, start, createdb] = executor.commands.map((cmd) => cmd.argv ?? []);
      expect(executor.commands).toHaveLength(3);
      expect(initdb?.[0]).toBe(join(binDir, exe("initdb")));
      expect(initdb?.slice(3, 5)).toEqual(["-U", "forge"]);
      expect(initdb).toContain("--auth=trust");
      const options = start?.[(start?.indexOf("-o") ?? 0) + 1] ?? "";
      expect(options).toContain(`-k ${pg.host}`);
      expect(options).toContain("listen_addresses=''");
      expect(start?.slice(-2)).toEqual(["-w", "start"]);
      expect(createdb?.at(-1)).toBe("app");
      expect(postgresUrl(pg)).toBe(`postgresql://forge@/app?host=${pg.host}&port=5432`);
      expect(pg.port).toBe(5432);
      expect(pg.binDir).toBe(binDir);
      const folder = dirname(pg.dataDir);
      expect(pg.dataDir).toBe(join(folder, "data"));
      expect(pg.host).toBe(folder);
      expect(dirname(folder)).toBe(scratch);
      expect(folder.split(sep).at(-1)).toMatch(/^forge-pg-/);
      expect(existsSync(folder)).toBe(true);
      for (const cmd of executor.commands) {
        expect(cmd.cwd).toBe(folder);
        expect(cmd.timeout_s).toBe(60);
      }
      await stopPostgres(executor, POLICY, pg);
      const stop = executor.commands.at(-1)?.argv ?? [];
      expect(stop.at(-1)).toBe("stop");
      expect(stop).toEqual([join(binDir, exe("pg_ctl")), "-D", pg.dataDir, "-m", "immediate", "stop"]);
      expect(existsSync(folder)).toBe(false);
    },
  );

  it.skipIf(!WINDOWS)("listens on localhost on a free port (skipped: Windows only)", async () => {
    const executor = new ScriptedExecutor();
    const pg = await startPostgres(executor, POLICY, fakePostgres());
    expect(pg.host).toBe("127.0.0.1");
    expect(pg.port).toBeGreaterThan(0);
    expect(postgresUrl(pg)).toBe(`postgresql://forge@127.0.0.1:${pg.port}/app`);
    const start = executor.commands[1]?.argv ?? [];
    expect(start[0]).toBe(join(binDir, "pg_ctl.exe"));
    expect(start[start.indexOf("-o") + 1]).toBe(`-c listen_addresses=127.0.0.1 -p ${pg.port} -c fsync=off`);
    await stopPostgres(executor, POLICY, pg);
    expect(clusterFolders()).toEqual([]);
  });

  it("failures say what to do", async () => {
    // Python: test_postgres_failures_say_what_to_do.
    const broken: Answer = () =>
      CommandResult.parse({ exit_code: 1, stdout: "", stderr: "could not bind socket" });
    const failed = await failure(startPostgres(new ScriptedExecutor(broken), POLICY, fakePostgres()));
    expect(failed).toBeInstanceOf(PostgresError);
    expect(failed.message).toMatch(/initdb failed: could not bind socket/);
    expect(failed.hint).toContain("--database-url");
    expect(clusterFolders()).toEqual([]); // the half-made cluster is removed
    const missing = await failure(startPostgres(new ScriptedExecutor(), POLICY, fakePostgres(null)));
    expect(missing).toBeInstanceOf(PostgresError);
    expect(missing.message).toBe("PostgreSQL is not installed (no initdb found)");
    expect(missing.hint).toContain("install PostgreSQL 16");
    expect(missing.hint).toContain("--database-url");
  });

  it("a failed step names itself and shows the end of its output", async () => {
    const long = `${"a".repeat(2000)}tail of the error`;
    const pgCtlFails: Answer = (cmd: Command) =>
      ScriptedExecutor.words(cmd)[0] === "pg_ctl"
        ? CommandResult.parse({ exit_code: 2, stdout: `  ${long}\n`, stderr: "" })
        : undefined;
    const executor = new ScriptedExecutor(pgCtlFails);
    const failed = await failure(startPostgres(executor, POLICY, fakePostgres()));
    expect(failed.message).toBe(`pg_ctl start failed: ${long.slice(-1500)}`);
    expect(failed.hint).toBe("fix what it says, or pass --database-url with a throwaway database");
    expect(executor.ran("createdb")).toEqual([]);
    expect(clusterFolders()).toEqual([]);
    const createdbFails: Answer = (cmd: Command) =>
      ScriptedExecutor.words(cmd)[0] === "createdb"
        ? CommandResult.parse({ exit_code: 1, stdout: "ignored", stderr: "database exists" })
        : undefined;
    const late = await failure(startPostgres(new ScriptedExecutor(createdbFails), POLICY, fakePostgres()));
    expect(late.message).toBe("createdb failed: database exists");
  });

  it("stops the started server before removing the folder when createdb fails", async () => {
    // Review round 1: Python removed the folder under a running server.
    let folder = "";
    let dataDir = "";
    let folderAtStop: boolean | null = null;
    const answer: Answer = (cmd: Command) => {
      const [program] = ScriptedExecutor.words(cmd);
      if (program === "initdb") {
        folder = cmd.cwd;
        dataDir = cmd.argv?.[2] ?? "";
      }
      if (program === "createdb") {
        return CommandResult.parse({ exit_code: 1, stdout: "", stderr: "database exists" });
      }
      if (program === "pg_ctl" && cmd.argv?.at(-1) === "stop") {
        folderAtStop = existsSync(cmd.cwd);
      }
      return undefined;
    };
    const executor = new ScriptedExecutor(answer);
    const failed = await failure(startPostgres(executor, POLICY, fakePostgres()));
    expect(failed.message).toBe("createdb failed: database exists");
    expect(executor.commands.map((cmd) => ScriptedExecutor.words(cmd)[0])).toEqual([
      "initdb",
      "pg_ctl",
      "createdb",
      "pg_ctl",
    ]);
    expect(executor.commands.at(-1)?.argv).toEqual([
      join(binDir, exe("pg_ctl")),
      "-D",
      dataDir,
      "-m",
      "immediate",
      "stop",
    ]);
    expect(folderAtStop).toBe(true);
    expect(existsSync(folder)).toBe(false);
    expect(clusterFolders()).toEqual([]);
  });

  it("stops the server before removing the folder when pg_ctl start times out", async () => {
    let folderAtStop: boolean | null = null;
    const answer: Answer = (cmd: Command) => {
      const words = ScriptedExecutor.words(cmd);
      if (words[0] === "pg_ctl" && cmd.argv?.at(-1) === "start") {
        return CommandResult.parse({ exit_code: null, stdout: "", stderr: "", timed_out: true });
      }
      if (words[0] === "pg_ctl" && cmd.argv?.at(-1) === "stop") {
        folderAtStop = existsSync(cmd.cwd);
      }
      return undefined;
    };
    const executor = new ScriptedExecutor(answer);
    const failed = await failure(startPostgres(executor, POLICY, fakePostgres()));
    expect(failed).toBeInstanceOf(PostgresError);
    expect(failed.message).toMatch(/^pg_ctl start failed/);
    expect(executor.ran("createdb")).toEqual([]);
    const stops = executor.ran("pg_ctl").filter((cmd) => cmd.argv?.at(-1) === "stop");
    expect(stops).toHaveLength(1);
    expect(stops[0]?.argv?.slice(-3)).toEqual(["-m", "immediate", "stop"]);
    expect(folderAtStop).toBe(true);
    expect(clusterFolders()).toEqual([]);
  });

  it.skipIf(WINDOWS)("refuses root (skipped on Windows: POSIX only)", async () => {
    // Python: test_postgres_refuses_root.
    const executor = new ScriptedExecutor();
    const deps = { ...fakePostgres(), geteuid: () => 0 };
    const failed = await failure(startPostgres(executor, POLICY, deps));
    expect(failed).toBeInstanceOf(PostgresError);
    expect(failed.message).toMatch(/root/);
    expect(failed.hint).toContain("normal user");
    expect(executor.commands).toEqual([]);
    expect(clusterFolders()).toEqual([]);
  });

  it("stop removes the folder even when pg_ctl fails", async () => {
    const executor = new ScriptedExecutor();
    const pg = await startPostgres(executor, POLICY, fakePostgres());
    const folder = dirname(pg.dataDir);
    const stopFails = new ScriptedExecutor(() =>
      CommandResult.parse({ exit_code: 1, stdout: "", stderr: "no" }),
    );
    await stopPostgres(stopFails, POLICY, pg);
    expect(stopFails.ran("pg_ctl")).toHaveLength(1);
    expect(existsSync(folder)).toBe(false);
  });
});

describe("findBinDir", () => {
  it("finds the newest installed PostgreSQL", async () => {
    // Python: test_the_newest_installed_postgres_is_found.
    for (const version of ["9.6", "16", "14"]) {
      const folder = join(tmp, "postgresql", version, "bin");
      mkdirSync(folder, { recursive: true });
      writeFileSync(join(folder, exe("initdb")), "");
    }
    mkdirSync(join(tmp, "postgresql", "17", "bin"), { recursive: true }); // no initdb: not an install
    const search = [join(tmp, "postgresql", "*", "bin")];
    const nothingOnPath = async (): Promise<string | null> => null;
    expect(await findBinDir({ search, which: nothingOnPath })).toBe(join(tmp, "postgresql", "16", "bin"));
    expect(
      await findBinDir({ search: [join(tmp, "elsewhere", "*", "bin")], which: nothingOnPath }),
    ).toBeNull();
  });

  it("prefers initdb on PATH", async () => {
    const onPath = join(tmp, "path-bin", exe("initdb"));
    const asked: string[] = [];
    const which = async (name: string): Promise<string | null> => {
      asked.push(name);
      return onPath;
    };
    expect(await findBinDir({ search: [join(tmp, "postgresql", "*", "bin")], which })).toBe(dirname(onPath));
    expect(asked).toEqual(["initdb"]);
  });
});

describe("freePort", () => {
  it("gives a port nobody listens on", async () => {
    const port = await freePort();
    expect(Number.isInteger(port)).toBe(true);
    expect(port).toBeGreaterThan(0);
    expect(port).toBeLessThan(65536);
    const server = createServer();
    await new Promise<void>((resolve, reject) => {
      server.once("error", reject);
      server.listen(port, "127.0.0.1", resolve);
    });
    await new Promise((resolve) => server.close(resolve));
  });
});

// The live run needs PostgreSQL's programs, and PostgreSQL refuses to run as root.
const LIVE_BIN = typeof findBinDir === "function" ? await findBinDir() : null;
const AS_ROOT = !WINDOWS && process.getuid?.() === 0;

describe("a real PostgreSQL", () => {
  it.skipIf(LIVE_BIN === null || AS_ROOT)(
    "starts, answers psql and is removed (skipped: no initdb installed, or running as root)",
    { timeout: 120_000 },
    async () => {
      // The default scratch folder: a socket path must stay under ~100 characters (macOS temp folders are long).
      const root = makeRoot("forge-pg-live-");
      const executor = new LocalExecutor(root);
      let pg: Postgres | null = null;
      let folder = "";
      try {
        pg = await startPostgres(executor, POLICY);
        folder = dirname(pg.dataDir);
        const psql = join(pg.binDir, exe("psql"));
        const query = Command.parse({
          argv: [psql, postgresUrl(pg), "-tAc", "select 41 + 1"],
          cwd: root,
          timeout_s: 30,
        });
        const answer = await executor.run(query, POLICY);
        expect(answer.exit_code).toBe(0);
        expect(answer.stdout.trim()).toBe("42");
      } finally {
        if (pg !== null) {
          await stopPostgres(executor, POLICY, pg);
        }
        await executor.close();
        removeRoot(root);
      }
      expect(folder).not.toBe("");
      expect(existsSync(folder)).toBe(false);
    },
  );
});
