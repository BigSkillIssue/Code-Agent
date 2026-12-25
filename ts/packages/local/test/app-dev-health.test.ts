// waitHealthy of `forge app dev` (card U40b, Python: src/forge/app_dev.py::wait_healthy) against local node:http
// servers on 127.0.0.1 (decision 12: 200 and 404 are healthy, 500 is not, one deadline, AbortSignal, the body is
// dropped). Review round 1: a redirect is never followed (a 302 counts as healthy, its target is never asked) and
// an injected fetch (AppDeps.fetch, handed on as `fetch`) is the one used. Expected API: test/API-U40b.md.
import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import type { AddressInfo } from "node:net";
import { type AppManifest, parseManifest } from "@forge/core";
import { afterEach, describe, expect, it } from "vitest";
import { waitHealthy } from "../src/index.js";

describe("waitHealthy", () => {
  type Handler = (req: IncomingMessage, res: ServerResponse) => void;
  const servers: { close: () => Promise<void> }[] = [];

  /** A server on 127.0.0.1 with a free port; records each request's path. */
  async function serve(handler: Handler): Promise<{ port: number; requests: string[] }> {
    const requests: string[] = [];
    const server = createServer((req, res) => {
      requests.push(req.url ?? "");
      handler(req, res);
    });
    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
    servers.push({
      close: () =>
        new Promise<void>((resolve) => {
          server.closeAllConnections();
          server.close(() => resolve());
        }),
    });
    return { port: (server.address() as AddressInfo).port, requests };
  }

  /** A port nothing listens on. */
  async function closedPort(): Promise<number> {
    const server = createServer();
    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
    const { port } = server.address() as AddressInfo;
    await new Promise<void>((resolve) => server.close(() => resolve()));
    return port;
  }

  /** A manifest whose services listen on these ports with these health paths. */
  function manifestOn(...services: [port: number, health: string][]): AppManifest {
    const blocks = services.map(
      ([port, health], i) =>
        `[[services]]\nname = "s${i}"\nruntime = "node22"\ncommand = ["node", "s.js"]\nport = ${port}\nhealth = "${health}"\n`,
    );
    const parsed = parseManifest(`version = 1\nname = "tally"\n${blocks.join("\n")}`);
    if (Array.isArray(parsed)) {
      throw new Error(JSON.stringify(parsed));
    }
    return parsed;
  }

  /** A handler that answers with this status. */
  const status =
    (code: number): Handler =>
    (_req, res) => {
      res.writeHead(code).end("x");
    };

  afterEach(async () => {
    await Promise.all(servers.splice(0).map((server) => server.close()));
  });

  it("counts 200 and 404 as healthy, on the health path", async () => {
    for (const code of [200, 404]) {
      const { port, requests } = await serve(status(code));
      expect(await waitHealthy(manifestOn([port, "/healthz"]), { timeoutMs: 2000, pollMs: 50 })).toBe(true);
      expect(requests).toEqual(["/healthz"]);
    }
  });

  it("waits while a service answers 500", async () => {
    let calls = 0;
    const { port, requests } = await serve((_req, res) => {
      calls += 1;
      res.writeHead(calls <= 2 ? 500 : 200).end();
    });
    expect(await waitHealthy(manifestOn([port, "/"]), { timeoutMs: 5000, pollMs: 50 })).toBe(true);
    expect(requests).toHaveLength(3);
  });

  it("gives up after one deadline for all services", async () => {
    const { port, requests } = await serve(status(500));
    const started = performance.now();
    expect(await waitHealthy(manifestOn([port, "/"]), { timeoutMs: 600, pollMs: 50 })).toBe(false);
    const took = performance.now() - started;
    expect(took).toBeGreaterThanOrEqual(550);
    expect(took).toBeLessThan(4000);
    expect(requests.length).toBeGreaterThanOrEqual(2);
  });

  it("asks at least once, even when the deadline has passed", async () => {
    const healthy = await serve(status(200));
    expect(await waitHealthy(manifestOn([healthy.port, "/"]), { timeoutMs: 0, pollMs: 50 })).toBe(true);
    const sick = await serve(status(500));
    expect(await waitHealthy(manifestOn([sick.port, "/"]), { timeoutMs: 0, pollMs: 50 })).toBe(false);
    expect(sick.requests).toHaveLength(1);
  });

  it("asks the services one after the other", async () => {
    const order: string[] = [];
    const a = await serve((req, res) => {
      order.push(`a${req.url}`);
      res.writeHead(200).end();
    });
    const b = await serve((req, res) => {
      order.push(`b${req.url}`);
      res.writeHead(200).end();
    });
    expect(await waitHealthy(manifestOn([a.port, "/healthz"], [b.port, "/"]), { timeoutMs: 2000 })).toBe(
      true,
    );
    expect(order).toEqual(["a/healthz", "b/"]);
  });

  it("treats a refused connection as not ready yet", async () => {
    const port = await closedPort();
    expect(await waitHealthy(manifestOn([port, "/"]), { timeoutMs: 400, pollMs: 50 })).toBe(false);
  });

  it("stops waiting when the signal aborts", async () => {
    const { port } = await serve(status(500));
    const stop = new AbortController();
    const started = performance.now();
    setTimeout(() => stop.abort(), 200);
    const healthy = await waitHealthy(manifestOn([port, "/"]), {
      timeoutMs: 60_000,
      pollMs: 50,
      signal: stop.signal,
    });
    expect(healthy).toBe(false);
    expect(performance.now() - started).toBeLessThan(3000);
    expect(
      await waitHealthy(manifestOn([port, "/"]), { timeoutMs: 60_000, signal: AbortSignal.abort() }),
    ).toBe(false);
  });

  it("does not wait for the body of the answer", async () => {
    const { port } = await serve((_req, res) => {
      res.writeHead(200, { "content-type": "text/plain" });
      res.write("starting"); // and never ends
    });
    const started = performance.now();
    expect(await waitHealthy(manifestOn([port, "/"]), { timeoutMs: 10_000, pollMs: 50 })).toBe(true);
    expect(performance.now() - started).toBeLessThan(1500);
  });

  it("never follows a redirect: a 302 is healthy and its target is never asked (review round 1)", async () => {
    const target = await serve(status(200));
    const { port, requests } = await serve((_req, res) => {
      res.writeHead(302, { location: `http://127.0.0.1:${target.port}/elsewhere` }).end();
    });
    expect(await waitHealthy(manifestOn([port, "/healthz"]), { timeoutMs: 2000, pollMs: 50 })).toBe(true);
    expect(requests).toEqual(["/healthz"]);
    expect(target.requests).toEqual([]);
  });

  it("asks through the fetch it is given (AppDeps.fetch, review round 1)", async () => {
    const asked: string[] = [];
    const fake: typeof fetch = async (input) => {
      asked.push(input instanceof Request ? input.url : String(input));
      return new Response(null, { status: 204 });
    };
    const port = await closedPort();
    expect(
      await waitHealthy(manifestOn([port, "/healthz"]), { timeoutMs: 400, pollMs: 50, fetch: fake }),
    ).toBe(true);
    expect(asked).toEqual([`http://127.0.0.1:${port}/healthz`]);
  });
});
