// How `waitHealthy` asks (D8 and D12 of docs/umbau/review-phase2.md): with node:http, since `fetch` refuses ports
// that the manifest allows; 2 s for one request in all. Continues app-dev-health.test.ts; the cases that are green
// today keep what fetch did and a plain node:http request does not do by itself.
import { createServer as createHttpServer, type RequestListener } from "node:http";
import { type AddressInfo, createServer, type Server, type Socket } from "node:net";
import { type AppManifest, parseManifest } from "@forge/core";
import { afterEach, describe, expect, it } from "vitest";
import { waitHealthy } from "../src/index.js";

const closers: (() => Promise<void>)[] = [];

afterEach(async () => {
  await Promise.all(closers.splice(0).map((close) => close()));
});

/** Listens on 127.0.0.1 (port 0: a free one); its port, or null when somebody else has the port. */
async function listen(server: Server, port = 0): Promise<number | null> {
  const sockets = new Set<Socket>();
  server.on("connection", (socket: Socket) => {
    sockets.add(socket);
    socket.on("error", () => undefined);
    socket.on("close", () => sockets.delete(socket));
  });
  const listening = await new Promise<boolean>((resolve) => {
    server.once("error", () => resolve(false));
    server.listen(port, "127.0.0.1", () => resolve(true));
  });
  if (!listening) {
    return null;
  }
  closers.push(
    () =>
      new Promise((resolve) => {
        for (const socket of sockets) {
          socket.destroy();
        }
        server.close(() => resolve());
      }),
  );
  return (server.address() as AddressInfo).port;
}

/** A manifest with one service on this port. */
function manifestOn(port: number | null, health = "/"): AppManifest {
  const parsed = parseManifest(
    `version = 1\nname = "tally"\n[[services]]\nname = "s"\nruntime = "node22"\ncommand = ["node", "s.js"]\n` +
      `port = ${port}\nhealth = "${health}"\n`,
  );
  if (Array.isArray(parsed)) {
    throw new Error(JSON.stringify(parsed));
  }
  return parsed;
}

const ok: RequestListener = (_req, res) => {
  res.writeHead(200).end("ok");
};

describe("ports that fetch refuses (D8)", () => {
  it.for([6000, 5060, 10080])("%i is asked like any other", async (port, { skip }) => {
    skip((await listen(createHttpServer(ok), port)) === null, "another program has the port");
    expect(await waitHealthy(manifestOn(port), { timeoutMs: 1000, pollMs: 50 })).toBe(true);
  });
});

describe("one request takes at most 2 s (D12)", () => {
  /** Asks a server whose first connection is handled by `slow`, every later one with 200; the time it took. */
  async function askedAgain(slow: (socket: Socket) => void): Promise<number> {
    let connections = 0;
    const server = createServer((socket) => {
      connections += 1;
      if (connections === 1) {
        slow(socket);
      } else {
        socket.once("data", () =>
          socket.end("HTTP/1.1 200 OK\r\ncontent-length: 0\r\nconnection: close\r\n\r\n"),
        );
      }
    });
    const port = await listen(server);
    const started = performance.now();
    expect(await waitHealthy(manifestOn(port), { timeoutMs: 10_000, pollMs: 50 })).toBe(true);
    expect(connections).toBeGreaterThan(1);
    return performance.now() - started;
  }

  it("when nothing is answered", { timeout: 15_000 }, async () => {
    const took = await askedAgain(() => undefined);
    expect(took).toBeGreaterThan(1800);
    expect(took).toBeLessThan(4500);
  });

  it("when the answer never comes to an end of its headers", { timeout: 15_000 }, async () => {
    // Never quiet for 2 s: a limit on silence would wait for ever.
    let timer: NodeJS.Timeout | undefined;
    const took = await askedAgain((socket) => {
      socket.write("HTTP/1.1 200 OK\r\n");
      timer = setInterval(() => socket.write("x-wait: 1\r\n"), 200);
      socket.on("close", () => clearInterval(timer));
    });
    clearInterval(timer);
    expect(took).toBeGreaterThan(1800);
    expect(took).toBeLessThan(4500);
  });
});

describe("what fetch did, too", () => {
  it("takes an answer that is no HTTP for not ready yet", async () => {
    let calls = 0;
    const port = await listen(
      createServer((socket) => {
        calls += 1;
        socket.end("SSH-2.0-OpenSSH_9.6\r\n");
      }),
    );
    expect(await waitHealthy(manifestOn(port), { timeoutMs: 400, pollMs: 50 })).toBe(false);
    expect(calls).toBeGreaterThan(1);
  });

  it("encodes a health path with a space or an umlaut", async () => {
    const paths: string[] = [];
    const port = await listen(
      createHttpServer((req, res) => {
        paths.push(req.url ?? "");
        ok(req, res);
      }),
    );
    expect(await waitHealthy(manifestOn(port, "/wie geht's/ä"), { timeoutMs: 1000, pollMs: 50 })).toBe(true);
    expect(paths).toEqual(["/wie%20geht's/%C3%A4"]);
  });

  it("drops the connection of an answer that never ends", async () => {
    let dropped: () => void;
    const closed = new Promise<string>((resolve) => {
      dropped = () => resolve("closed");
    });
    const port = await listen(
      createHttpServer((_req, res) => {
        res.on("close", () => dropped());
        res.writeHead(200);
        res.write("starting"); // and never ends
      }),
    );
    expect(await waitHealthy(manifestOn(port), { timeoutMs: 1000, pollMs: 50 })).toBe(true);
    const late = new Promise<string>((resolve) => setTimeout(resolve, 1500, "still open"));
    expect(await Promise.race([closed, late])).toBe("closed");
  });
});
