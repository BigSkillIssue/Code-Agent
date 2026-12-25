// What `forge app dev` runs (Python: app_dev.py), as data: where the product is opened, where the web client
// sends /api, each service's environment, preparation steps and start command, and where its health is asked.
// Starting and following the services is @forge/local's `withRunningProduct` and `runDev`.
import { join } from "node:path";
import type { AppManifest, Service } from "./manifest.js";

/** How often the services' output and health are polled. */
export const DEV_POLL_MS = 300;
/** How long the services may take to answer their health path (installs are done; they only have to start). */
export const DEV_READY_TIMEOUT_MS = 120_000;
/** How long a service may run in the background: a day. */
export const DEV_JOB_TIMEOUT_S = 24 * 3600;
/** Where Python services keep their users' files during development, relative to the product. */
export const DEV_STORAGE = ".forge/dev/storage";

/** Shows one line of the running product to the person. */
export type Show = (line: string) => void;

const PYTHON = "python3.12";

const THIS_MACHINE = "127.0.0.1";
// Options of a start command, each with the values that open a service to the network.
const OPEN_VALUES: ReadonlyMap<string, readonly string[]> = new Map([
  ["--host", ["0.0.0.0", "::"]],
  ["--forwarded-allow-ips", ["*"]],
]);

/** Where the web client's dev server sends /api: the service routed there, else the first Python service. */
export function apiUrl(manifest: AppManifest): string {
  const api =
    manifest.services.find((s) => s.route === "/api") ?? manifest.services.find((s) => s.runtime === PYTHON);
  return api ? `http://localhost:${api.port}` : "";
}

/** Where people open the product: the service routed at /, else the API. */
export function appUrl(manifest: AppManifest): string {
  const web = manifest.services.find((s) => s.route === "/");
  return web ? `http://localhost:${web.port}` : apiUrl(manifest);
}

/** How a web or Node service runs during development. */
export function devCommand(service: Service): string[] {
  if (service.runtime === "static") {
    return ["npm", "run", "dev", "--", "--port", String(service.port), "--strictPort"];
  }
  return [...service.command];
}

/** The value of one of these options during development: this machine instead of every address. */
function devValue(option: string, value: string): string {
  return OPEN_VALUES.get(option)?.includes(value) ? THIS_MACHINE : value;
}

/**
 * A command that listens on this machine only. The manifest's command is for hosting, where a proxy stands in
 * front; run as it is, it would open the product and its database to the local network.
 */
function onThisMachine(command: readonly string[]): string[] {
  return command.map((word, i) => {
    const equals = word.indexOf("=");
    return equals === -1
      ? devValue(command[i - 1] ?? "", word)
      : `${word.slice(0, equals)}=${devValue(word.slice(0, equals), word.slice(equals + 1))}`;
  });
}

/**
 * How a service is started: a Python service's command from its lockfile, else its dev command; on this machine
 * only, whatever the manifest says.
 */
export function serviceArgv(service: Service): string[] {
  const command = onThisMachine(devCommand(service));
  return service.runtime === PYTHON ? ["uv", "run", "--locked", ...command] : command;
}

/** The variables Forge sets for a service; the executor adds its own environment to them. */
export function serviceEnv(
  root: string,
  manifest: AppManifest,
  service: Service,
  databaseUrl: string | null,
): Record<string, string> {
  const common = { PORT: String(service.port), APP_URL: appUrl(manifest) };
  if (service.runtime !== PYTHON) {
    return { ...common, API_URL: apiUrl(manifest) };
  }
  const storage = { STORAGE_DIR: join(root, ...DEV_STORAGE.split("/"), service.name) };
  return databaseUrl ? { ...common, ...storage, DATABASE_URL: databaseUrl } : { ...common, ...storage };
}

/** The commands that prepare a service before it starts: install, and migrate a Python service's database. */
export function serviceSteps(
  service: Service,
  databaseUrl: string | null,
  has: { alembicIni: boolean; nodeModules: boolean },
): string[][] {
  if (service.runtime === PYTHON) {
    const steps = [["uv", "sync", "--locked"]];
    if (databaseUrl && has.alembicIni) {
      steps.push(["uv", "run", "--locked", "alembic", "upgrade", "head"]);
    }
    return steps;
  }
  return has.nodeModules ? [] : [["npm", "ci", "--no-audit"]];
}

/** Where a service's health is asked: 127.0.0.1, since Node may resolve localhost to ::1. */
export function healthUrl(service: Service): string {
  return `http://127.0.0.1:${service.port}${service.health}`;
}
