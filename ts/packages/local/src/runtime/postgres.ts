// A throwaway PostgreSQL for running and checking a product (Python: runtime/postgres.py): a fresh cluster
// in a temp folder, reachable only through a Unix socket (on Windows: localhost on a free port), removed when
// it stops. The programs run through the Executor port, like every other command Forge runs; the argv lists
// are the core's (runtime/postgres-plan.ts).
import { mkdtemp, readdir, rm, stat } from "node:fs/promises";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { dirname, isAbsolute, join, parse } from "node:path";
import {
  Command,
  createdbArgv,
  type Executor,
  initdbArgv,
  newestFirst,
  POSTGRES_INSTALL_HINT,
  POSTGRES_ROOT_HINT,
  POSTGRES_SEARCH,
  POSTGRES_STEP_HINT,
  POSTGRES_TIMEOUT_S,
  type Postgres,
  PostgresError,
  pgCtlStartArgv,
  pgCtlStopArgv,
  pyStrip,
  type SandboxPolicy,
  versionKey,
} from "@forge/core";
import { which } from "./which.js";

/** What startPostgres looks up on the machine; tests replace it. */
export interface PostgresDeps {
  /** Default: findBinDir(). */
  findBinDir?: () => Promise<string | null>;
  /** Default: process.geteuid (POSIX only). */
  geteuid?: () => number;
  /** Where "forge-pg-*" is made; default: the OS temp folder. */
  tmpRoot?: string;
}

const WINDOWS = process.platform === "win32";

/** True when `path` exists (following links). */
function exists(path: string): Promise<boolean> {
  return stat(path).then(
    () => true,
    () => false,
  );
}

/** Removes a cluster folder; what cannot be removed stays (Python: rmtree with ignore_errors). */
async function removeFolder(folder: string): Promise<void> {
  await rm(folder, { recursive: true, force: true, maxRetries: 3 }).catch(() => undefined);
}

/** The paths matching a pattern whose `*` stands within one path part (as in `pgsql-*`). */
async function globFolders(pattern: string): Promise<string[]> {
  if (!isAbsolute(pattern)) {
    return []; // a pattern of the other OS (C:/... on POSIX) would be searched below the current folder
  }
  const root = parse(pattern).root;
  let current = [root];
  for (const part of pattern.slice(root.length).split(/[\\/]/).filter(Boolean)) {
    if (!part.includes("*")) {
      current = current.map((folder) => join(folder, part));
      continue;
    }
    const escaped = part.replace(/[.+?^${}()|[\]\\]/g, "\\$&").replaceAll("*", ".*");
    const matches = new RegExp(`^${escaped}$`);
    const next: string[] = [];
    for (const folder of current) {
      const names = await readdir(folder).catch((): string[] => []);
      // As Python's glob, `*` does not match a leading dot.
      next.push(
        ...names.filter((name) => !name.startsWith(".") && matches.test(name)).map((n) => join(folder, n)),
      );
    }
    current = next;
  }
  return current;
}

/** The folder holding initdb and pg_ctl, preferring PATH, then the newest install in `search`. */
export async function findBinDir(
  options: { search?: readonly string[]; which?: (name: string) => Promise<string | null> } = {},
): Promise<string | null> {
  const found = await (options.which ?? ((name: string) => which(name)))("initdb");
  if (found) {
    return dirname(found);
  }
  const initdb = WINDOWS ? "initdb.exe" : "initdb";
  for (const pattern of options.search ?? POSTGRES_SEARCH) {
    const folders = (await globFolders(pattern)).sort((x, y) => newestFirst(versionKey(x), versionKey(y)));
    for (const folder of folders) {
      if (await exists(join(folder, initdb))) {
        return folder;
      }
    }
  }
  return null;
}

/** A TCP port nobody listens on right now (someone may take it before it is used, as in Python). */
export function freePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const probe = createServer();
    probe.once("error", reject);
    probe.listen(0, "127.0.0.1", () => {
      const address = probe.address();
      const port = typeof address === "object" && address !== null ? address.port : 0;
      probe.close(() => resolve(port));
    });
  });
}

/** Runs one PostgreSQL program; a failure raises with the end of its output. */
async function runStep(executor: Executor, policy: SandboxPolicy, argv: string[], step: string, cwd: string) {
  const cmd = Command.parse({ argv, cwd, timeout_s: POSTGRES_TIMEOUT_S });
  const result = await executor.run(cmd, policy);
  if (result.exit_code !== 0) {
    const output = [...pyStrip(result.stderr || result.stdout)].slice(-1500).join("");
    throw new PostgresError(`${step} failed: ${output}`, POSTGRES_STEP_HINT);
  }
  return result;
}

/**
 * initdb, pg_ctl start and createdb; each failure says which step and why. Once pg_ctl start was tried, a
 * failure stops the server (it may run, or come up late after a timeout) before the folder goes.
 */
async function startCluster(executor: Executor, policy: SandboxPolicy, pg: Postgres, cwd: string) {
  const platform = process.platform;
  await runStep(executor, policy, initdbArgv(pg, platform), "initdb", cwd);
  try {
    await runStep(executor, policy, pgCtlStartArgv(pg, platform), "pg_ctl start", cwd);
    await runStep(executor, policy, createdbArgv(pg, platform), "createdb", cwd);
  } catch (error) {
    await pgCtlStop(executor, policy, pg).catch(() => undefined);
    throw error;
  }
}

/** Runs `pg_ctl stop` at once; its own result does not matter. */
async function pgCtlStop(executor: Executor, policy: SandboxPolicy, pg: Postgres): Promise<void> {
  const cwd = dirname(pg.dataDir);
  const cmd = Command.parse({
    argv: pgCtlStopArgv(pg, process.platform),
    cwd,
    timeout_s: POSTGRES_TIMEOUT_S,
  });
  await executor.run(cmd, policy);
}

/** Makes and starts a fresh cluster with an empty `app` database. */
export async function startPostgres(
  executor: Executor,
  policy: SandboxPolicy,
  deps: PostgresDeps = {},
): Promise<Postgres> {
  const binDir = await (deps.findBinDir ?? (() => findBinDir()))();
  if (binDir === null) {
    throw new PostgresError("PostgreSQL is not installed (no initdb found)", POSTGRES_INSTALL_HINT);
  }
  const euid = deps.geteuid !== undefined ? deps.geteuid() : process.geteuid?.();
  if (!WINDOWS && euid === 0) {
    throw new PostgresError("PostgreSQL refuses to run as root", POSTGRES_ROOT_HINT);
  }
  // A fresh private folder (mkdtemp: mode 0700) that only this cluster uses; stopPostgres removes it.
  const folder = await mkdtemp(join(deps.tmpRoot ?? tmpdir(), "forge-pg-"));
  try {
    const host = WINDOWS ? "127.0.0.1" : folder;
    const port = WINDOWS ? await freePort() : 5432;
    const pg: Postgres = { binDir, dataDir: join(folder, "data"), host, port };
    await startCluster(executor, policy, pg, folder);
    return pg;
  } catch (error) {
    await removeFolder(folder);
    throw error;
  }
}

/** Stops the cluster and removes its folder; nothing is kept, and pg_ctl's own result does not matter. */
export async function stopPostgres(executor: Executor, policy: SandboxPolicy, pg: Postgres): Promise<void> {
  try {
    await pgCtlStop(executor, policy, pg);
  } finally {
    await removeFolder(dirname(pg.dataDir));
  }
}
