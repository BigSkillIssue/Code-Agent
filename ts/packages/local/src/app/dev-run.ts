// The product running locally as hosting would run it (Python: app_dev.py::running_product): a throwaway
// PostgreSQL unless a database is given, each service prepared and started as a background job through the
// Executor port, and everything stopped together afterwards.
import { join } from "node:path";
import {
  type AppManifest,
  Command,
  DEV_JOB_TIMEOUT_S,
  type Executor,
  INSTALL_TIMEOUT_S,
  JobNotFoundError,
  loadManifest,
  type Postgres,
  PostgresError,
  postgresUrl,
  pyLast,
  pyStrip,
  type SandboxPolicy,
  type Service,
  type Show,
  serviceArgv,
  serviceEnv,
  serviceSteps,
} from "@forge/core";
import { startPostgres, stopPostgres } from "../runtime/postgres.js";
import { type AppDeps, finder, isFile, isFolder, withProgram } from "./checker.js";

/** A started service and how much of its output was shown. */
export interface Running {
  name: string;
  jobId: string;
  line: number;
}

/** A product running in the background. */
export interface Product {
  manifest: AppManifest;
  services: Running[];
}

/** What a run needs besides the product, and what it started (so that everything can be stopped). */
interface Run {
  readonly root: string;
  readonly executor: Executor;
  readonly policy: SandboxPolicy;
  readonly show: Show;
  readonly find: (name: string) => Promise<string | null>;
  readonly signal: AbortSignal | undefined;
  pg: Postgres | null;
  readonly services: Running[];
}

/**
 * Starts the product in the background, calls `fn` with it (null when it could not start or `signal` aborted
 * the start) and stops everything afterwards: the services in start order, then the database, also when `fn`
 * throws.
 */
export async function withRunningProduct<T>(
  root: string,
  executor: Executor,
  policy: SandboxPolicy,
  show: Show,
  fn: (product: Product | null) => Promise<T> | T,
  options: { databaseUrl?: string | null; deps?: AppDeps; signal?: AbortSignal } = {},
): Promise<T> {
  const manifest = await loadManifest(root);
  if (Array.isArray(manifest)) {
    for (const problem of manifest) {
      show(`forge.app.toml: ${problem.field || "file"}: ${problem.message}`);
    }
    return fn(null);
  }
  const deps = options.deps ?? {};
  const { signal } = options;
  const run: Run = { root, executor, policy, show, find: finder(deps), signal, pg: null, services: [] };
  let value: T;
  try {
    value = await fn(await startOrShow(run, manifest, options.databaseUrl ?? null, deps));
  } catch (error) {
    // The first error is the cause; one of the clean-up would only hide it.
    await stopAll(run).catch(() => undefined);
    throw error;
  }
  await stopAll(run);
  return value;
}

/** Starts the product; when PostgreSQL does not start, shows why and returns null. */
async function startOrShow(
  run: Run,
  manifest: AppManifest,
  given: string | null,
  deps: AppDeps,
): Promise<Product | null> {
  try {
    return await startProduct(run, manifest, given, deps);
  } catch (error) {
    if (!(error instanceof PostgresError)) {
      throw error;
    }
    run.show(`error: ${error.message}\nhint: ${error.hint}`);
    return null;
  }
}

/** Whether the caller aborted; asked anew before each command, as the signal may change during any await. */
function aborted(run: Run): boolean {
  return run.signal?.aborted ?? false;
}

/** The database and every service in manifest order; null when a service could not start or on an abort. */
async function startProduct(
  run: Run,
  manifest: AppManifest,
  given: string | null,
  deps: AppDeps,
): Promise<Product | null> {
  if (aborted(run)) {
    return null;
  }
  let databaseUrl = given;
  if (manifest.database !== null && databaseUrl === null) {
    run.pg = await startPostgres(run.executor, run.policy, deps.postgres);
    databaseUrl = postgresUrl(run.pg);
    run.show(`database: a throwaway PostgreSQL (${databaseUrl})`);
  }
  for (const service of manifest.services) {
    if (!(await startService(run, manifest, service, databaseUrl))) {
      return null;
    }
  }
  return aborted(run) ? null : { manifest, services: run.services };
}

/** Prepares and starts one service in the background and notes it in `run`; false on failure or an abort. */
async function startService(
  run: Run,
  manifest: AppManifest,
  service: Service,
  databaseUrl: string | null,
): Promise<boolean> {
  const folder = join(run.root, service.root);
  const env = serviceEnv(run.root, manifest, service, databaseUrl);
  const steps = serviceSteps(service, databaseUrl, {
    alembicIni: await isFile(join(folder, "alembic.ini")),
    nodeModules: await isFolder(join(folder, "node_modules")),
  });
  for (const step of steps) {
    if (aborted(run) || !(await prepare(run, folder, step, env, service.name))) {
      return false;
    }
  }
  if (aborted(run)) {
    return false;
  }
  const argv = serviceArgv(service);
  const cmd = Command.parse({
    argv: await withProgram(argv, run.find),
    cwd: folder,
    env,
    timeout_s: DEV_JOB_TIMEOUT_S,
  });
  const result = await run.executor.run(cmd, run.policy, true);
  if (result.job_id === null) {
    run.show(`[${service.name}] could not start: ${pyStrip(result.stderr || result.stdout)}`);
    return false;
  }
  // Before anything is shown: `show` may throw, and stopAll stops only what is noted.
  run.services.push({ name: service.name, jobId: result.job_id, line: 0 });
  run.show(`[${service.name}] ${argv.join(" ")} (port ${service.port})`);
  return true;
}

/** Runs one preparation step (install, migrate); shows its output when it fails. */
async function prepare(
  run: Run,
  folder: string,
  argv: string[],
  env: Record<string, string>,
  name: string,
): Promise<boolean> {
  run.show(`[${name}] ${argv.join(" ")}`);
  const cmd = Command.parse({
    argv: await withProgram(argv, run.find),
    cwd: folder,
    env,
    timeout_s: INSTALL_TIMEOUT_S,
  });
  const result = await run.executor.run(cmd, run.policy);
  if (result.exit_code === 0 && !result.timed_out) {
    return true;
  }
  const output = [pyStrip(result.stdout), pyStrip(result.stderr)].filter((part) => part !== "").join("\n");
  run.show(`[${name}] failed:\n${pyLast(output, 3000)}`);
  return false;
}

/** Runs `stop` and adds what it throws to `errors`; a job that is already gone is fine. */
async function collect(errors: unknown[], stop: () => Promise<unknown>): Promise<void> {
  try {
    await stop();
  } catch (error) {
    if (!(error instanceof JobNotFoundError)) {
      errors.push(error);
    }
  }
}

/** Stops every started service, then the database, whatever fails on the way; then throws the first error. */
async function stopAll(run: Run): Promise<void> {
  const errors: unknown[] = [];
  for (const service of run.services) {
    await collect(errors, () => run.executor.jobStop(service.jobId));
  }
  const { pg } = run;
  if (pg !== null) {
    await collect(errors, () => stopPostgres(run.executor, run.policy, pg));
  }
  if (errors.length > 0) {
    throw errors[0];
  }
}
