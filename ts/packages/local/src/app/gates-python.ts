// The gates of the Python services (Python: app_checks.py): install, migrations on an empty database, the API
// snapshot and the service's own tests, all on one throwaway PostgreSQL unless a database is given.
import { join } from "node:path";
import {
  type AppManifest,
  failed,
  INSTALL_TIMEOUT_S,
  type Postgres,
  PostgresError,
  postgresUrl,
  pySplitlines,
  pyStrip,
  type Service,
  SNAPSHOT_CHECK,
  tail,
} from "@forge/core";
import { startPostgres, stopPostgres } from "../runtime/postgres.js";
import { type Checker, isFile, isFolder } from "./checker.js";

const ALEMBIC = ["uv", "run", "--locked", "alembic"];

/** Migrations, API snapshot and tests of every Python service, on one throwaway database. */
export async function pythonGates(
  checker: Checker,
  manifest: AppManifest,
  given: string | null,
): Promise<void> {
  const services = manifest.services.filter((s) => s.runtime === "python3.12");
  if (services.length === 0) {
    return;
  }
  let pg: Postgres | null = null;
  // "" runs the gates without a database; null skips them (PostgreSQL did not start).
  let url: string | null = given;
  if (manifest.database === null) {
    url = "";
  } else if (url === null) {
    try {
      pg = await startPostgres(checker.executor, checker.policy, checker.deps.postgres);
      url = postgresUrl(pg);
      checker.record("database", "passed", "a throwaway PostgreSQL is running");
    } catch (error) {
      if (!(error instanceof PostgresError)) {
        throw error;
      }
      checker.record("database", "failed", error.message, { fix: error.hint });
    }
  }
  try {
    for (const service of services) {
      await pythonService(checker, service, url);
    }
  } finally {
    if (pg !== null) {
      await stopPostgres(checker.executor, checker.policy, pg);
    }
  }
}

/** Install, then migrations, API snapshot and tests of one Python service. */
async function pythonService(checker: Checker, service: Service, url: string | null): Promise<void> {
  const folder = join(checker.root, service.root);
  const started = checker.clock();
  const installed = await checker.run(["uv", "sync", "--locked"], folder, INSTALL_TIMEOUT_S);
  if (failed(installed)) {
    checker.record("server-tests", "failed", "the packages could not be installed", {
      service,
      fix: `run \`uv lock\` in ${service.root} and commit uv.lock, or fix pyproject.toml`,
      output: tail(installed),
      started,
    });
    return;
  }
  if (url === null) {
    for (const gate of ["migrations", "openapi", "server-tests"]) {
      checker.record(gate, "skipped", "no database (see the database gate)", { service });
    }
    return;
  }
  await migrationsGate(checker, service, folder, url);
  await openapiGate(checker, service, folder);
  await testsGate(checker, service, folder, url);
}

/** Every migration applies to an empty database and nothing is left for autogenerate. */
async function migrationsGate(
  checker: Checker,
  service: Service,
  folder: string,
  url: string,
): Promise<void> {
  if (!(await isFile(join(folder, "alembic.ini")))) {
    checker.record("migrations", "skipped", "no alembic.ini", { service });
    return;
  }
  const started = checker.clock();
  const env: Record<string, string> = url ? { DATABASE_URL: url } : {};
  const upgrade = await checker.run([...ALEMBIC, "upgrade", "head"], folder, undefined, env);
  if (failed(upgrade)) {
    checker.record("migrations", "failed", "a migration does not apply", {
      service,
      fix: `fix the failing migration in ${service.root}/migrations/versions (error below)`,
      output: tail(upgrade),
      started,
    });
    return;
  }
  const check = await checker.run([...ALEMBIC, "check"], folder, undefined, env);
  if (failed(check)) {
    checker.record("migrations", "failed", "the models changed without a migration", {
      service,
      fix:
        `add a migration: \`uv run alembic revision --autogenerate -m "..."\` in ${service.root}, ` +
        "read it, and follow docs/migrations.md",
      output: tail(check),
      started,
    });
    return;
  }
  checker.record("migrations", "passed", "migrations apply and match the models", { service, started });
}

/** The committed openapi.json describes the server's API as it is. */
async function openapiGate(checker: Checker, service: Service, folder: string): Promise<void> {
  if (!(await isFile(join(folder, "app", "openapi_snapshot.py")))) {
    checker.record("openapi", "skipped", "no app/openapi_snapshot.py", { service });
    return;
  }
  const started = checker.clock();
  const result = await checker.run(["uv", "run", "--locked", "python", "-c", SNAPSHOT_CHECK], folder);
  if (failed(result)) {
    checker.record("openapi", "failed", "openapi.json differs from the API", {
      service,
      fix:
        `run \`uv run python -m app.openapi_snapshot\` in ${service.root}, then ` +
        "`npm run api:types` in the web client, and commit both",
      output: tail(result),
      started,
    });
    return;
  }
  checker.record("openapi", "passed", "openapi.json matches the API", { service, started });
}

/** The service's own tests pass on PostgreSQL. */
async function testsGate(checker: Checker, service: Service, folder: string, url: string): Promise<void> {
  if (!(await isFolder(join(folder, "tests")))) {
    checker.record("server-tests", "failed", "the service has no tests", {
      service,
      fix: `add tests in ${service.root}/tests`,
    });
    return;
  }
  const started = checker.clock();
  const env: Record<string, string> = url ? { TEST_DATABASE_URL: url } : {};
  const result = await checker.run(["uv", "run", "--locked", "pytest", "-q"], folder, undefined, env);
  const last = pySplitlines(pyStrip(result.stdout)).at(-1) ?? ""; // pytest's summary line
  if (failed(result)) {
    checker.record("server-tests", "failed", last || "the tests failed", {
      service,
      fix: `make the tests in ${service.root}/tests pass (output below)`,
      output: tail(result),
      started,
    });
    return;
  }
  checker.record("server-tests", "passed", last || "the tests passed", { service, started });
}
