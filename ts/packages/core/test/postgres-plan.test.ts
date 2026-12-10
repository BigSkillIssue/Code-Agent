// The pure part of src/forge/runtime/postgres.py: the URL, the argv lists of initdb, pg_ctl and createdb
// (POSIX with a socket, Windows on localhost), the version sort key and the error. The Python tests
// (tests/test_app_dev.py, test_postgres_*) run these through start_postgres; they are ported with a
// ScriptedExecutor in packages/local/test/postgres.test.ts. Expected values follow Python's _start and
// stop_postgres line by line.
import { describe, expect, it } from "vitest";
import {
  createdbArgv,
  initdbArgv,
  type Postgres,
  PostgresError,
  pgCtlStartArgv,
  pgCtlStopArgv,
  postgresUrl,
  versionKey,
} from "../src/index.js";

const SOCKET: Postgres = {
  binDir: "/usr/lib/postgresql/16/bin",
  dataDir: "/tmp/forge-scratch/forge-pg-ab12/data",
  host: "/tmp/forge-scratch/forge-pg-ab12",
  port: 5432,
};

const WINDOWS: Postgres = {
  binDir: "C:\\Program Files\\PostgreSQL\\16\\bin",
  dataDir: "C:\\Users\\me\\AppData\\Local\\Temp\\forge-pg-ab12\\data",
  host: "127.0.0.1",
  port: 54011,
};

describe("postgresUrl", () => {
  it("names the socket folder as a query parameter", () => {
    expect(postgresUrl(SOCKET)).toBe(
      "postgresql://forge@/app?host=/tmp/forge-scratch/forge-pg-ab12&port=5432",
    );
  });

  it("uses host and port for localhost", () => {
    expect(postgresUrl(WINDOWS)).toBe("postgresql://forge@127.0.0.1:54011/app");
  });
});

describe("argv lists on POSIX (a Unix socket only)", () => {
  it("initdb makes the forge user with trust and UTF-8, without sync", () => {
    expect(initdbArgv(SOCKET, "linux")).toEqual([
      "/usr/lib/postgresql/16/bin/initdb",
      "-D",
      "/tmp/forge-scratch/forge-pg-ab12/data",
      "-U",
      "forge",
      "--auth=trust",
      "-E",
      "UTF8",
      "--no-sync",
    ]);
  });

  it("pg_ctl start listens on the socket only and waits", () => {
    // pg_ctl passes -o through a shell, so the quotes around '' stay in the value.
    expect(pgCtlStartArgv(SOCKET, "darwin")).toEqual([
      "/usr/lib/postgresql/16/bin/pg_ctl",
      "-D",
      "/tmp/forge-scratch/forge-pg-ab12/data",
      "-l",
      "/tmp/forge-scratch/forge-pg-ab12/postgres.log",
      "-o",
      "-k /tmp/forge-scratch/forge-pg-ab12 -c listen_addresses='' -p 5432 -c fsync=off",
      "-w",
      "start",
    ]);
  });

  it("createdb makes the app database over the socket", () => {
    expect(createdbArgv(SOCKET, "linux")).toEqual([
      "/usr/lib/postgresql/16/bin/createdb",
      "-h",
      "/tmp/forge-scratch/forge-pg-ab12",
      "-p",
      "5432",
      "-U",
      "forge",
      "app",
    ]);
  });

  it("pg_ctl stop stops at once", () => {
    expect(pgCtlStopArgv(SOCKET, "linux")).toEqual([
      "/usr/lib/postgresql/16/bin/pg_ctl",
      "-D",
      "/tmp/forge-scratch/forge-pg-ab12/data",
      "-m",
      "immediate",
      "stop",
    ]);
  });
});

describe("argv lists on Windows (localhost on a free port)", () => {
  it("names the .exe programs with backslashes", () => {
    const bin = "C:\\Program Files\\PostgreSQL\\16\\bin";
    expect(initdbArgv(WINDOWS, "win32")[0]).toBe(`${bin}\\initdb.exe`);
    expect(createdbArgv(WINDOWS, "win32")).toEqual([
      `${bin}\\createdb.exe`,
      "-h",
      "127.0.0.1",
      "-p",
      "54011",
      "-U",
      "forge",
      "app",
    ]);
    expect(pgCtlStopArgv(WINDOWS, "win32")).toEqual([
      `${bin}\\pg_ctl.exe`,
      "-D",
      WINDOWS.dataDir,
      "-m",
      "immediate",
      "stop",
    ]);
  });

  it("pg_ctl start listens on localhost only", () => {
    expect(pgCtlStartArgv(WINDOWS, "win32")).toEqual([
      "C:\\Program Files\\PostgreSQL\\16\\bin\\pg_ctl.exe",
      "-D",
      WINDOWS.dataDir,
      "-l",
      "C:\\Users\\me\\AppData\\Local\\Temp\\forge-pg-ab12\\postgres.log",
      "-o",
      "-c listen_addresses=127.0.0.1 -p 54011 -c fsync=off",
      "-w",
      "start",
    ]);
  });
});

describe("versionKey", () => {
  it("takes the numbers of a folder name in order", () => {
    // Values from Python's _version_key.
    expect(versionKey("/usr/lib/postgresql/9.6/bin")).toEqual([9, 6]);
    expect(versionKey("/usr/lib/postgresql/16/bin")).toEqual([16]);
    expect(versionKey("/opt/homebrew/opt/postgresql@14/bin")).toEqual([14]);
    expect(versionKey("/Applications/Postgres.app/Contents/Versions/16.2/bin")).toEqual([16, 2]);
    expect(versionKey("C:/Program Files/PostgreSQL/15/bin")).toEqual([15]);
    expect(versionKey("/usr/pgsql-13/bin")).toEqual([13]);
    expect(versionKey("/usr/local/bin")).toEqual([]);
  });

  it("sorts 16 before 9.6 and 16.2 before 16 (newest first, as Python's tuples)", () => {
    const folders = [
      "/usr/lib/postgresql/9.6/bin",
      "/usr/lib/postgresql/16/bin",
      "/usr/lib/postgresql/16.2/bin",
      "/usr/lib/postgresql/14/bin",
    ];
    const newestFirst = [...folders].sort((x, y) => compareTuples(versionKey(y), versionKey(x)));
    expect(newestFirst).toEqual([
      "/usr/lib/postgresql/16.2/bin",
      "/usr/lib/postgresql/16/bin",
      "/usr/lib/postgresql/14/bin",
      "/usr/lib/postgresql/9.6/bin",
    ]);
  });
});

describe("PostgresError", () => {
  it("carries a hint", () => {
    const error = new PostgresError("initdb failed: boom", "fix what it says");
    expect(error).toBeInstanceOf(Error);
    expect(error.name).toBe("PostgresError");
    expect(error.message).toBe("initdb failed: boom");
    expect(error.hint).toBe("fix what it says");
  });
});

/** Python's tuple order: element by element, a shorter prefix first. */
function compareTuples(x: number[], y: number[]): number {
  for (let i = 0; i < Math.min(x.length, y.length); i++) {
    const a = x[i] ?? 0;
    const b = y[i] ?? 0;
    if (a !== b) {
      return a - b;
    }
  }
  return x.length - y.length;
}
