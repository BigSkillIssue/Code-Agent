// The pure part of `forge app dev` (card U40b, Python: src/forge/app_dev.py): where the product is opened,
// where the web client sends /api, each service's environment, preparation steps and start command, and the
// health URL. Running it is @forge/local's withRunningProduct/runDev (test/app-dev.test.ts there).
// Python tests these only through run_dev (tests/test_app_dev.py); the cases here follow the code, the texts
// are Python's. Expected API: ts/packages/local/test/API-U40b.md.
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import {
  type AppManifest,
  apiUrl,
  appUrl,
  DEV_JOB_TIMEOUT_S,
  DEV_POLL_MS,
  DEV_READY_TIMEOUT_MS,
  DEV_STORAGE,
  devCommand,
  healthUrl,
  parseManifest,
  type Service,
  serviceArgv,
  serviceEnv,
  serviceSteps,
} from "../../src/index.js";

/** The manifest in a TOML text (fails the test on problems). */
function manifest(toml: string): AppManifest {
  const parsed = parseManifest(toml);
  if (Array.isArray(parsed)) {
    throw new Error(`not a valid manifest: ${JSON.stringify(parsed)}`);
  }
  return parsed;
}

/** One service of a manifest by name. */
function service(of: AppManifest, name: string): Service {
  const found = of.services.find((s) => s.name === name);
  if (found === undefined) {
    throw new Error(`no service ${name}`);
  }
  return found;
}

// The services of the template's forge.app.toml (src/forge/templates/fullstack/forge.app.toml.tmpl).
const API = `
[[services]]
name = "api"
runtime = "python3.12"
root = "server"
command = ["uvicorn", "app.main:create_app", "--factory", "--host", "0.0.0.0", "--port", "8000"]
port = 8000
health = "/healthz"
route = "/api"
`;
const WEB = `
[[services]]
name = "web"
runtime = "static"
root = "web"
port = 8080
health = "/"
route = "/"
`;
const TALLY = manifest(`version = 1\nname = "tally"\n${API}${WEB}\n[database]\nengine = "postgres16"\n`);

describe("constants", () => {
  it("are Python's", () => {
    expect(DEV_POLL_MS).toBe(300);
    expect(DEV_READY_TIMEOUT_MS).toBe(120_000);
    expect(DEV_JOB_TIMEOUT_S).toBe(24 * 3600);
    expect(DEV_STORAGE).toBe(".forge/dev/storage");
  });
});

describe("apiUrl and appUrl", () => {
  it("are the services routed at /api and at /", () => {
    expect(apiUrl(TALLY)).toBe("http://localhost:8000");
    expect(appUrl(TALLY)).toBe("http://localhost:8080");
  });

  it("fall back to the first Python service, and the app to the API", () => {
    const worker = manifest(`version = 1
name = "tally"
[[services]]
name = "site"
runtime = "node22"
command = ["node", "server.js"]
port = 3000
route = "/docs"
[[services]]
name = "worker"
runtime = "python3.12"
command = ["python", "-m", "worker"]
port = 9000
[[services]]
name = "jobs"
runtime = "python3.12"
command = ["python", "-m", "jobs"]
port = 9001
`);
    expect(apiUrl(worker)).toBe("http://localhost:9000");
    expect(appUrl(worker)).toBe("http://localhost:9000");
  });

  it("prefer the route /api over the first Python service", () => {
    const routed = manifest(`version = 1
name = "tally"
[[services]]
name = "worker"
runtime = "python3.12"
command = ["python", "-m", "worker"]
port = 9000
[[services]]
name = "gateway"
runtime = "node22"
command = ["node", "gateway.js"]
port = 3000
route = "/api"
`);
    expect(apiUrl(routed)).toBe("http://localhost:3000");
  });

  it("are empty when nothing serves them", () => {
    const site = manifest(
      `version = 1\nname = "tally"\n[[services]]\nname = "site"\nruntime = "static"\nport = 8080\n`,
    );
    expect(apiUrl(site)).toBe("");
    expect(appUrl(site)).toBe("");
  });
});

describe("devCommand and serviceArgv", () => {
  it("runs a web client's dev server on its own port and nowhere else", () => {
    expect(devCommand(service(TALLY, "web"))).toEqual([
      "npm",
      "run",
      "dev",
      "--",
      "--port",
      "8080",
      "--strictPort",
    ]);
    expect(serviceArgv(service(TALLY, "web"))).toEqual([
      "npm",
      "run",
      "dev",
      "--",
      "--port",
      "8080",
      "--strictPort",
    ]);
  });

  it("runs a Node service with its manifest command, as a copy", () => {
    const node = manifest(
      `version = 1\nname = "tally"\n[[services]]\nname = "site"\nruntime = "node22"\ncommand = ["node", "server.js"]\nport = 3000\n`,
    );
    const site = service(node, "site");
    expect(devCommand(site)).toEqual(["node", "server.js"]);
    expect(devCommand(site)).not.toBe(site.command);
    expect(serviceArgv(site)).toEqual(["node", "server.js"]);
  });

  it("runs a Python service's command from its lockfile, on this machine only (app-dev-host.test.ts)", () => {
    expect(serviceArgv(service(TALLY, "api"))).toEqual([
      "uv",
      "run",
      "--locked",
      "uvicorn",
      "app.main:create_app",
      "--factory",
      "--host",
      "127.0.0.1",
      "--port",
      "8000",
    ]);
  });
});

describe("serviceEnv (only what Forge sets; the executor adds its own environment, decision 10)", () => {
  const root = join("home", "tally");

  it("gives a Python service its port, the app URL, its storage and the database", () => {
    expect(
      serviceEnv(root, TALLY, service(TALLY, "api"), "postgresql://forge@/app?host=/tmp/x&port=5432"),
    ).toEqual({
      PORT: "8000",
      APP_URL: "http://localhost:8080",
      STORAGE_DIR: join(root, ".forge", "dev", "storage", "api"),
      DATABASE_URL: "postgresql://forge@/app?host=/tmp/x&port=5432",
    });
  });

  it("leaves DATABASE_URL out when there is no database", () => {
    const expected = {
      PORT: "8000",
      APP_URL: "http://localhost:8080",
      STORAGE_DIR: join(root, ".forge", "dev", "storage", "api"),
    };
    expect(serviceEnv(root, TALLY, service(TALLY, "api"), null)).toEqual(expected);
    expect(serviceEnv(root, TALLY, service(TALLY, "api"), "")).toEqual(expected);
  });

  it("gives a web client the API's URL and never the database", () => {
    expect(serviceEnv(root, TALLY, service(TALLY, "web"), "postgresql://x@db/test")).toEqual({
      PORT: "8080",
      APP_URL: "http://localhost:8080",
      API_URL: "http://localhost:8000",
    });
  });
});

describe("serviceSteps", () => {
  const api = service(TALLY, "api");
  const web = service(TALLY, "web");
  const sync = ["uv", "sync", "--locked"];
  const upgrade = ["uv", "run", "--locked", "alembic", "upgrade", "head"];

  it("installs a Python service and migrates it when it has a database and alembic.ini", () => {
    expect(serviceSteps(api, "postgresql://x@db/test", { alembicIni: true, nodeModules: false })).toEqual([
      sync,
      upgrade,
    ]);
    expect(serviceSteps(api, null, { alembicIni: true, nodeModules: false })).toEqual([sync]);
    expect(serviceSteps(api, "", { alembicIni: true, nodeModules: false })).toEqual([sync]);
    expect(serviceSteps(api, "postgresql://x@db/test", { alembicIni: false, nodeModules: true })).toEqual([
      sync,
    ]);
  });

  it("installs a web client only when node_modules is missing", () => {
    expect(serviceSteps(web, null, { alembicIni: false, nodeModules: false })).toEqual([
      ["npm", "ci", "--no-audit"],
    ]);
    expect(serviceSteps(web, "postgresql://x@db/test", { alembicIni: true, nodeModules: true })).toEqual([]);
  });
});

describe("healthUrl", () => {
  it("asks 127.0.0.1, never localhost (Node may resolve it to ::1)", () => {
    expect(healthUrl(service(TALLY, "api"))).toBe("http://127.0.0.1:8000/healthz");
    expect(healthUrl(service(TALLY, "web"))).toBe("http://127.0.0.1:8080/");
  });
});
