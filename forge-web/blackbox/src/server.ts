// Starting the server under test as a separate process, by command, with a fresh data folder and
// a settings file of its own; nothing here knows how the server is built.
//
// What the suite needs from a server (see README.md): it reads `FORGE_WEB_DATA_DIR` and
// `FORGE_WEB_CONFIG` (a `forge-web.toml`), listens on `server.host`/`server.port` from that file,
// answers `GET /api/health` when ready, prints "…/setup#token=<token>" on stderr or stdout while
// it has no account, accepts that token at `POST /api/auth/setup` (checked with a weak password,
// so nothing is made: this proves the answering server is the one started), and ends on SIGTERM
// (Windows: the process tree is ended).

import { spawn, spawnSync, type ChildProcess } from "node:child_process";
import { createWriteStream, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { once } from "node:events";
import { finished } from "node:stream/promises";

export const FORGE_WEB_DIR = resolve(import.meta.dirname, "..", "..");
export const DEFAULT_COMMAND = "uv run forge-web serve";

export type TomlValue = string | number | boolean | string[] | TomlTable;
export interface TomlTable {
  [key: string]: TomlValue;
}

export interface RunningServer {
  url: string;
  dataDir: string;
  setupToken: string;
  stop(): Promise<void>;
}

/** A TOML document of nested tables, strings, numbers, booleans and string lists. */
export function toToml(table: TomlTable, prefix: string[] = []): string {
  const lines: string[] = [];
  const tables: [string, TomlTable][] = [];
  for (const [key, value] of Object.entries(table)) {
    if (typeof value === "object" && !Array.isArray(value)) tables.push([key, value]);
    else lines.push(`${tomlKey(key)} = ${tomlScalar(value)}`);
  }
  let text = "";
  if (prefix.length > 0 && (lines.length > 0 || tables.length === 0)) {
    text += `[${prefix.map(tomlKey).join(".")}]\n`;
  }
  if (lines.length > 0) text += `${lines.join("\n")}\n\n`;
  for (const [key, value] of tables) text += toToml(value, [...prefix, key]);
  return text;
}

function tomlKey(key: string): string {
  return /^[A-Za-z0-9_-]+$/.test(key) ? key : JSON.stringify(key);
}

function tomlScalar(value: string | number | boolean | string[]): string {
  if (Array.isArray(value)) return `[${value.map((item) => JSON.stringify(item)).join(", ")}]`;
  return typeof value === "string" ? JSON.stringify(value) : String(value);
}

/** A TCP port on 127.0.0.1 that is free right now. */
export async function freePort(): Promise<number> {
  const probe = createServer();
  probe.listen(0, "127.0.0.1");
  await once(probe, "listening");
  const address = probe.address();
  await new Promise<void>((done) => probe.close(() => done()));
  if (address === null || typeof address === "string") throw new Error("no port");
  return address.port;
}

/** A comma-separated proxy exception list with loopback added (none of the given entries lost). */
function withLoopback(list: string | undefined): string {
  const entries = (list ?? "").split(",").map((entry) => entry.trim()).filter(Boolean);
  for (const host of ["127.0.0.1", "localhost"]) if (!entries.includes(host)) entries.push(host);
  return entries.join(",");
}

/** The environment for the server: ours without FORGE_WEB_* settings, loopback not proxied. */
function serverEnv(dataDir: string, config: string): NodeJS.ProcessEnv {
  const env: NodeJS.ProcessEnv = {};
  for (const [name, value] of Object.entries(process.env)) {
    if (!name.toUpperCase().startsWith("FORGE_WEB_")) env[name] = value;
  }
  env.NO_PROXY = withLoopback(process.env.NO_PROXY);
  env.no_proxy = withLoopback(process.env.no_proxy ?? process.env.NO_PROXY);
  return { ...env, FORGE_WEB_DATA_DIR: dataDir, FORGE_WEB_CONFIG: config };
}

/** The last lines of a server's output, for error messages. */
function tail(output: string, lines = 40): string {
  return output.split(/\r?\n/).slice(-lines).join("\n");
}

/** Start the server with these settings (host and port are added) and wait until it answers.
 * The port is chosen free just before the start; if another process takes it in between, the
 * server cannot listen (or another one answers) and the start is tried again on a new port. */
export async function startServer(name: string, settings: TomlTable): Promise<RunningServer> {
  const attempts = 3;
  for (let attempt = 1; ; attempt++) {
    try {
      return await startOnce(name, settings);
    } catch (error) {
      if (!(error instanceof PortTaken) || attempt >= attempts) throw error;
    }
  }
}

/** The start failed in a way a new port may fix: the server ended early, or another one answered. */
class PortTaken extends Error {}

interface Launched {
  child: ChildProcess;
  output: () => string;
  exited: Promise<string>;
  closeLog: () => Promise<void>;
}

/** Spawn the command with its own data folder, logging its output there. */
function launch(dataDir: string, config: string): Launched {
  const log = createWriteStream(join(dataDir, "server.log"));
  const command = process.env.FORGE_WEB_BLACKBOX_CMD || DEFAULT_COMMAND;
  const child = spawn(command, {
    cwd: process.env.FORGE_WEB_BLACKBOX_CWD || FORGE_WEB_DIR,
    env: serverEnv(dataDir, config),
    shell: true,
    detached: process.platform !== "win32", // its own process group, ended as a whole
    stdio: ["ignore", "pipe", "pipe"],
    windowsHide: true,
  });
  let output = "";
  for (const stream of [child.stdout, child.stderr]) {
    stream?.on("data", (chunk: Buffer) => {
      output += chunk.toString("utf8");
      log.write(chunk);
    });
  }
  const exited = new Promise<string>((resolve) => {
    child.on("exit", (code, signal) => resolve(signal ? `signal ${signal}` : `exit code ${code}`));
    child.on("error", (error) => resolve(`error ${error.message}`));
  });
  // The log is closed once the process's output has ended (its pipes closed), then flushed.
  const closed = once(child, "close").then(() => undefined);
  const closeLog = async () => {
    await Promise.race([closed, new Promise((done) => setTimeout(done, 5_000).unref())]);
    log.end();
    await finished(log).catch(() => undefined);
  };
  return { child, output: () => output, exited, closeLog };
}

async function startOnce(name: string, settings: TomlTable): Promise<RunningServer> {
  const dataDir = mkdtempSync(join(tmpdir(), `forge-web-blackbox-${name}-`));
  const removeData = () => {
    if (!process.env.FORGE_WEB_BLACKBOX_KEEP) rmSync(dataDir, { recursive: true, force: true });
  };
  const port = await freePort();
  const server = (settings.server ?? {}) as TomlTable;
  const full: TomlTable = { ...settings, server: { ...server, host: "127.0.0.1", port } };
  const config = join(dataDir, "forge-web.toml");
  writeFileSync(config, toToml(full), "utf8");
  const launched = launch(dataDir, config);
  const url = `http://127.0.0.1:${port}`;
  let setupToken = "";
  try {
    await waitUntilHealthy(url, launched);
    setupToken = await waitForSetupToken(launched.output);
    if (setupToken) await confirmIdentity(url, setupToken, launched);
  } catch (error) {
    await stopProcess(launched.child);
    await launched.closeLog(); // on Windows the log must be closed before its folder goes
    removeData();
    const message = `${name}: ${error instanceof Error ? error.message : String(error)}`;
    const full = `${message}\n--- end of the server's output ---\n${tail(launched.output())}`;
    throw error instanceof PortTaken ? new PortTaken(full) : new Error(full);
  }
  const stop = async () => {
    await stopProcess(launched.child, url);
    await launched.closeLog();
    removeData();
  };
  return { url, dataDir, setupToken, stop };
}

/** Wait for `GET /api/health`; fail at once when the process ends first. */
async function waitUntilHealthy(url: string, launched: Launched): Promise<void> {
  const deadline = Date.now() + Number(process.env.FORGE_WEB_BLACKBOX_START_TIMEOUT_MS || 90_000);
  let ended: string | undefined;
  void launched.exited.then((how) => {
    ended = how;
  });
  while (Date.now() < deadline) {
    if (ended !== undefined) throw new PortTaken(`the server ended before it answered (${ended})`);
    try {
      const response = await fetch(`${url}/api/health`, { signal: AbortSignal.timeout(2_000) });
      if (response.ok) return;
    } catch {
      // not listening yet
    }
    await Promise.race([launched.exited, new Promise((done) => setTimeout(done, 100))]);
  }
  throw new Error(`no answer from ${url}/api/health in time`);
}

/** Make sure the server answering at `url` is the one this process started: the setup token it
 * printed must be accepted there. A weak password is sent with it, so the check is refused for
 * the password (422) and nothing is made; another server refuses the token (403) or is set up
 * already (409). */
async function confirmIdentity(url: string, token: string, launched: Launched): Promise<void> {
  const response = await fetch(`${url}/api/auth/setup`, {
    method: "POST",
    headers: { "content-type": "application/json", "x-forwarded-for": "192.0.2.1" },
    body: JSON.stringify({ token, email: "identity-check@example.com", password: "short" }),
  });
  await response.body?.cancel();
  if (response.status === 422) return;
  const ended = await Promise.race([launched.exited, new Promise((done) => setTimeout(done, 1_000, ""))]);
  throw new PortTaken(
    `another server answers at ${url} (it refused this server's setup token with ${response.status})` +
      (ended ? `; this one ended (${ended})` : ""),
  );
}

/** The setup token the server prints while it has no account ("" if it printed none). */
async function waitForSetupToken(output: () => string): Promise<string> {
  const deadline = Date.now() + 5_000;
  for (;;) {
    const match = /\/setup#token=([A-Za-z0-9_-]+)/.exec(output());
    if (match?.[1]) return match[1];
    if (Date.now() > deadline) return "";
    await new Promise((done) => setTimeout(done, 50));
  }
}

/** End the server and everything it started (gently first), and wait until its port is closed. */
export async function stopProcess(child: ChildProcess, url?: string): Promise<void> {
  if (child.exitCode === null && child.signalCode === null && child.pid !== undefined) {
    const exited = once(child, "exit");
    if (process.platform === "win32") {
      spawnSync("taskkill", ["/pid", String(child.pid), "/T", "/F"], { windowsHide: true });
    } else {
      signalGroup(child.pid, "SIGTERM");
    }
    let timer: NodeJS.Timeout | undefined;
    const late = new Promise((done) => {
      timer = setTimeout(done, 15_000, "late");
    });
    if ((await Promise.race([exited, late])) === "late" && process.platform !== "win32") {
      signalGroup(child.pid, "SIGKILL");
    }
    clearTimeout(timer);
  }
  if (url !== undefined) await waitUntilClosed(url);
}

/** Wait until nothing answers at `url` any more (the shell may end before the server does). */
async function waitUntilClosed(url: string): Promise<void> {
  const deadline = Date.now() + 15_000;
  while (Date.now() < deadline) {
    try {
      await fetch(`${url}/api/health`, { signal: AbortSignal.timeout(1_000) });
    } catch {
      return;
    }
    await new Promise((done) => setTimeout(done, 100));
  }
}

function signalGroup(pid: number, signal: NodeJS.Signals): void {
  try {
    process.kill(-pid, signal);
  } catch {
    // already gone
  }
}
