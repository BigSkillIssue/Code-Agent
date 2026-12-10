// The pure part of a throwaway PostgreSQL (Python: runtime/postgres.py): the cluster's description, its
// URL and the argv lists of initdb, pg_ctl and createdb. Running them is @forge/local's `startPostgres`.
import { posix, win32 } from "node:path";

/** The role every throwaway cluster is made with. */
export const POSTGRES_USER = "forge";
/** The database every throwaway cluster gets. */
export const POSTGRES_DATABASE = "app";
/** Seconds each PostgreSQL program may run. */
export const POSTGRES_TIMEOUT_S = 60;
/** Where PostgreSQL's programs live when they are not on PATH (Debian/Ubuntu, Homebrew, Windows). */
export const POSTGRES_SEARCH: readonly string[] = [
  "/usr/lib/postgresql/*/bin",
  "/usr/pgsql-*/bin",
  "/opt/homebrew/opt/postgresql@*/bin",
  "/usr/local/opt/postgresql@*/bin",
  "/Applications/Postgres.app/Contents/Versions/*/bin",
  "C:/Program Files/PostgreSQL/*/bin",
];
/** What to do when no initdb is found. */
export const POSTGRES_INSTALL_HINT =
  "install PostgreSQL 16 (apt install postgresql, brew install postgresql@16), " +
  "or pass --database-url with a throwaway database";
/** What to do when Forge runs as root. */
export const POSTGRES_ROOT_HINT =
  "run Forge as a normal user, or pass --database-url with a throwaway database";
/** What to do when a step failed. */
export const POSTGRES_STEP_HINT = "fix what it says, or pass --database-url with a throwaway database";

/** PostgreSQL could not be started or used; `hint` says what to do. */
export class PostgresError extends Error {
  readonly hint: string;

  /** A failure and what to do about it. */
  constructor(message: string, hint: string) {
    super(message);
    this.name = "PostgresError";
    this.hint = hint;
  }
}

/** A running throwaway cluster. */
export interface Postgres {
  readonly binDir: string;
  /** `<folder>/data`. */
  readonly dataDir: string;
  /** The socket folder (starts with "/"), or "127.0.0.1". */
  readonly host: string;
  readonly port: number;
}

/** The URL of the cluster's `app` database. */
export function postgresUrl(pg: Pick<Postgres, "host" | "port">): string {
  if (pg.host.startsWith("/")) {
    return `postgresql://${POSTGRES_USER}@/${POSTGRES_DATABASE}?host=${pg.host}&port=${pg.port}`;
  }
  return `postgresql://${POSTGRES_USER}@${pg.host}:${pg.port}/${POSTGRES_DATABASE}`;
}

/** The path rules of a platform, so the argv lists can be built for another OS too. */
function pathsOf(platform: NodeJS.Platform): typeof posix {
  return platform === "win32" ? win32 : posix;
}

/** A PostgreSQL program in the bin folder, with ".exe" on Windows. */
function program(pg: Postgres, name: string, platform: NodeJS.Platform): string {
  return pathsOf(platform).join(pg.binDir, platform === "win32" ? `${name}.exe` : name);
}

/** initdb: the forge user with trust and UTF-8, without sync. */
export function initdbArgv(pg: Postgres, platform: NodeJS.Platform): string[] {
  const initdb = program(pg, "initdb", platform);
  return [initdb, "-D", pg.dataDir, "-U", POSTGRES_USER, "--auth=trust", "-E", "UTF8", "--no-sync"];
}

/** pg_ctl start: a socket only (or localhost on Windows), waiting until the server is up. */
export function pgCtlStartArgv(pg: Postgres, platform: NodeJS.Platform): string[] {
  const paths = pathsOf(platform);
  // pg_ctl passes -o through a shell, so '' stays an empty value.
  const options = pg.host.startsWith("/")
    ? `-k ${pg.host} -c listen_addresses='' -p ${pg.port} -c fsync=off`
    : `-c listen_addresses=${pg.host} -p ${pg.port} -c fsync=off`;
  const log = paths.join(paths.dirname(pg.dataDir), "postgres.log");
  return [program(pg, "pg_ctl", platform), "-D", pg.dataDir, "-l", log, "-o", options, "-w", "start"];
}

/** createdb: the app database, over the socket or localhost. */
export function createdbArgv(pg: Postgres, platform: NodeJS.Platform): string[] {
  const createdb = program(pg, "createdb", platform);
  return [createdb, "-h", pg.host, "-p", String(pg.port), "-U", POSTGRES_USER, POSTGRES_DATABASE];
}

/** pg_ctl stop: at once, nothing is kept anyway. */
export function pgCtlStopArgv(pg: Postgres, platform: NodeJS.Platform): string[] {
  return [program(pg, "pg_ctl", platform), "-D", pg.dataDir, "-m", "immediate", "stop"];
}

/** The numbers in a folder name, in order: "/usr/lib/postgresql/9.6/bin" -> [9, 6]. */
export function versionKey(folder: string): number[] {
  return (folder.match(/[0-9]+/g) ?? []).map(Number);
}

/** Orders version keys newest first, as Python's reverse tuple sort. */
export function newestFirst(x: readonly number[], y: readonly number[]): number {
  for (let i = 0; i < Math.min(x.length, y.length); i++) {
    const diff = (y[i] ?? 0) - (x[i] ?? 0);
    if (diff !== 0) {
      return diff;
    }
  }
  return y.length - x.length;
}
