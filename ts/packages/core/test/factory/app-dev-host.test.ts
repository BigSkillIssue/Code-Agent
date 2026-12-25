// `forge app dev` keeps a product on this machine (D5 of docs/umbau/review-phase2.md, a security fix in both
// languages): the template's `--host 0.0.0.0` and `--forwarded-allow-ips *` are for hosting, where a proxy stands in
// front. The same cases for Python: tests/test_app_dev_host.py. Running it: local/test/app-dev.test.ts.
import { describe, expect, it } from "vitest";
import { Service, serviceArgv } from "../../src/index.js";

/** A service with this command. */
function service(runtime: "python3.12" | "node22", command: string[]): Service {
  return Service.parse({ name: "api", runtime, command, port: 8000 });
}

/** The command in the manifest, and the one that runs during development. */
const CASES: [label: string, command: string[], dev: string[]][] = [
  ["--host 0.0.0.0", ["uvicorn", "a:b", "--host", "0.0.0.0"], ["uvicorn", "a:b", "--host", "127.0.0.1"]],
  ["--host ::", ["uvicorn", "a:b", "--host", "::"], ["uvicorn", "a:b", "--host", "127.0.0.1"]],
  ["--host=0.0.0.0", ["uvicorn", "--host=0.0.0.0", "a:b"], ["uvicorn", "--host=127.0.0.1", "a:b"]],
  ["--host=::", ["uvicorn", "--host=::", "a:b"], ["uvicorn", "--host=127.0.0.1", "a:b"]],
  [
    "--forwarded-allow-ips *",
    ["uvicorn", "a:b", "--proxy-headers", "--forwarded-allow-ips", "*"],
    ["uvicorn", "a:b", "--proxy-headers", "--forwarded-allow-ips", "127.0.0.1"],
  ],
  [
    "--forwarded-allow-ips=*",
    ["uvicorn", "a:b", "--forwarded-allow-ips=*"],
    ["uvicorn", "a:b", "--forwarded-allow-ips=127.0.0.1"],
  ],
  [
    "every occurrence, as the last one counts",
    ["uvicorn", "--host", "127.0.0.1", "--host", "0.0.0.0", "--host=::"],
    ["uvicorn", "--host", "127.0.0.1", "--host", "127.0.0.1", "--host=127.0.0.1"],
  ],
];

/** Commands that stay as they are. */
const KEPT: [label: string, command: string[]][] = [
  ["another address", ["uvicorn", "a:b", "--host", "192.168.1.5", "--forwarded-allow-ips", "10.0.0.1"]],
  ["localhost", ["uvicorn", "a:b", "--host=localhost", "--port", "8000"]],
  ["the same words behind other options", ["serve", "0.0.0.0", "--glob", "*", "--listen", "::", "--name=::"]],
  ["an option without its value", ["uvicorn", "a:b", "--host"]],
  ["an option that only begins the same", ["serve", "--hostname", "0.0.0.0", "--hosts=0.0.0.0"]],
];

describe.each(["python3.12", "node22"] as const)("serviceArgv of a %s service", (runtime) => {
  const prefix = runtime === "python3.12" ? ["uv", "run", "--locked"] : [];

  it.each(CASES)("%s becomes 127.0.0.1", (_label, command, dev) => {
    expect(serviceArgv(service(runtime, command))).toEqual([...prefix, ...dev]);
  });

  it.each(KEPT)("%s stays", (_label, command) => {
    expect(serviceArgv(service(runtime, command))).toEqual([...prefix, ...command]);
  });

  it("leaves the manifest's own command as it is", () => {
    const command = ["uvicorn", "a:b", "--host", "0.0.0.0", "--forwarded-allow-ips", "*"];
    const of = service(runtime, command);
    serviceArgv(of);
    expect(of.command).toEqual(command);
  });
});
