// A browser as the server sees it: a cookie jar that honours Path, Max-Age and deletion, the CSRF
// header the web UI sends on changing requests, and its own client IP address. The suite plays
// the reverse proxy in front of the server (as in production), so the address goes in
// X-Forwarded-For; each browser gets its own, so rate limits per address do not mix tests.

import { randomBytes, randomInt } from "node:crypto";
import { request as httpRequest } from "node:http";

export const CSRF_COOKIE = "forge_csrf";
export const CSRF_HEADER = "X-CSRF-Token";

export interface SetCookie {
  name: string;
  value: string;
  attributes: Record<string, string | true>; // lower-case attribute names
  raw: string;
}

interface StoredCookie {
  name: string;
  value: string;
  path: string;
}

/** Parse one Set-Cookie header. */
export function parseSetCookie(raw: string): SetCookie {
  const [pair = "", ...rest] = raw.split(";");
  const equals = pair.indexOf("=");
  const attributes: Record<string, string | true> = {};
  for (const part of rest) {
    const at = part.indexOf("=");
    const key = (at < 0 ? part : part.slice(0, at)).trim().toLowerCase();
    if (key) attributes[key] = at < 0 ? true : part.slice(at + 1).trim();
  }
  return {
    name: pair.slice(0, equals).trim(),
    value: unquote(pair.slice(equals + 1).trim()),
    attributes,
    raw,
  };
}

function unquote(value: string): string {
  return value.startsWith('"') && value.endsWith('"') ? value.slice(1, -1) : value;
}

/** Whether a Set-Cookie removes the cookie (Max-Age 0 or less, or Expires in the past). */
export function expired(cookie: SetCookie): boolean {
  const maxAge = cookie.attributes["max-age"];
  if (typeof maxAge === "string") return Number(maxAge) <= 0;
  const expires = cookie.attributes.expires;
  return typeof expires === "string" && Date.parse(expires) <= Date.now();
}

function pathMatches(cookiePath: string, requestPath: string): boolean {
  if (cookiePath === requestPath || cookiePath === "/") return true;
  const base = cookiePath.endsWith("/") ? cookiePath : `${cookiePath}/`;
  return requestPath.startsWith(base);
}

/** A server's answer, read completely. */
export class Answer {
  constructor(
    readonly status: number,
    readonly headers: Headers,
    readonly text: string,
    readonly cookies: SetCookie[],
  ) {}

  /** The body as JSON. */
  json<T = any>(): T {
    return JSON.parse(this.text) as T;
  }

  /** FastAPI's error text (`detail`), or "" when there is none. */
  get detail(): string {
    try {
      const detail = (JSON.parse(this.text) as { detail?: unknown }).detail;
      if (detail === undefined || detail === null) return "";
      return typeof detail === "string" ? detail : JSON.stringify(detail);
    } catch {
      return "";
    }
  }

  /** The Location header ("" when there is none). */
  get location(): string {
    return this.headers.get("location") ?? "";
  }

  /** Whether this answer removes the cookie `name` at `path` (only a removal at the cookie's own
   * path reaches it in a browser). */
  removes(name: string, path: string): boolean {
    const cookie = this.cookie(name);
    return cookie !== undefined && expired(cookie) && cookie.attributes.path === path;
  }

  /** The Set-Cookie of this name in this answer. */
  cookie(name: string): SetCookie | undefined {
    return this.cookies.find((cookie) => cookie.name === name);
  }
}

export interface BrowserOptions {
  origin?: string; // the Origin header a page of that site sends
  ip?: string; // the client address the proxy reports
  https?: boolean; // the proxy terminated TLS (X-Forwarded-Proto: https)
}

export interface RequestOptions {
  json?: unknown;
  form?: Record<string, string>;
  headers?: Record<string, string>;
  csrf?: boolean; // send the CSRF value from the cookie (default: on changing requests)
}

/** A random address in 10.0.0.0/8 for one browser. */
export function randomIp(): string {
  return `10.${randomInt(256)}.${randomInt(256)}.${randomInt(1, 255)}`;
}

/** One browser profile talking to one server. */
export class Browser {
  readonly ip: string;
  private readonly jar = new Map<string, StoredCookie>();

  constructor(
    readonly baseUrl: string,
    private readonly options: BrowserOptions = {},
  ) {
    this.ip = options.ip ?? randomIp();
  }

  /** The value of a cookie this browser holds (any path). */
  cookie(name: string): string | undefined {
    for (const cookie of this.jar.values()) if (cookie.name === name) return cookie.value;
    return undefined;
  }

  /** Put a cookie into the jar (as another site or an earlier visit might have). */
  setCookie(name: string, value: string, path = "/"): void {
    this.jar.set(`${name};${path}`, { name, value, path });
  }

  /** Forget a cookie. */
  dropCookie(name: string): void {
    for (const [key, cookie] of this.jar) if (cookie.name === name) this.jar.delete(key);
  }

  /** The Cookie header this browser sends for a path. */
  cookieHeader(path: string): string {
    return [...this.jar.values()]
      .filter((cookie) => pathMatches(cookie.path, path))
      .map((cookie) => `${cookie.name}=${cookie.value}`)
      .join("; ");
  }

  /** Headers a browser and the proxy in front of the server add to every request. */
  baseHeaders(path: string): Record<string, string> {
    const headers: Record<string, string> = { "x-forwarded-for": this.ip };
    if (this.options.https) headers["x-forwarded-proto"] = "https";
    if (this.options.origin) headers.origin = this.options.origin;
    const cookies = this.cookieHeader(path);
    if (cookies) headers.cookie = cookies;
    return headers;
  }

  /** Send a request without following redirects; cookies of the answer go into the jar. */
  async request(method: string, path: string, options: RequestOptions = {}): Promise<Answer> {
    const pathOnly = path.split("?")[0] ?? path;
    const headers = { ...this.baseHeaders(pathOnly), ...options.headers };
    const csrf = this.cookie(CSRF_COOKIE);
    if ((options.csrf ?? method !== "GET") && csrf) headers[CSRF_HEADER] = csrf;
    let body: string | undefined;
    if (options.json !== undefined) {
      body = JSON.stringify(options.json);
      headers["content-type"] = "application/json";
    } else if (options.form !== undefined) {
      body = new URLSearchParams(options.form).toString();
      headers["content-type"] = "application/x-www-form-urlencoded";
    }
    const init: RequestInit = { method, headers, redirect: "manual" };
    if (body !== undefined) init.body = body;
    const response = await fetch(new URL(path, this.baseUrl), init);
    const cookies = response.headers.getSetCookie().map(parseSetCookie);
    for (const cookie of cookies) this.store(cookie, pathOnly);
    return new Answer(response.status, response.headers, await response.text(), cookies);
  }

  private store(cookie: SetCookie, requestPath: string): void {
    const path = typeof cookie.attributes.path === "string" ? cookie.attributes.path : defaultPath(requestPath);
    const key = `${cookie.name};${path}`;
    if (expired(cookie)) this.jar.delete(key);
    else this.jar.set(key, { name: cookie.name, value: cookie.value, path });
  }

  get(path: string, options: RequestOptions = {}): Promise<Answer> {
    return this.request("GET", path, options);
  }

  post(path: string, json: unknown = {}, options: RequestOptions = {}): Promise<Answer> {
    return this.request("POST", path, { json, ...options });
  }

  patch(path: string, json: unknown = {}, options: RequestOptions = {}): Promise<Answer> {
    return this.request("PATCH", path, { json, ...options });
  }

  delete(path: string, options: RequestOptions = {}): Promise<Answer> {
    return this.request("DELETE", path, options);
  }

  /** Follow a Location (absolute on this server, or a path) with a GET. */
  follow(answer: Answer): Promise<Answer> {
    const target = new URL(answer.location, this.baseUrl);
    return this.get(`${target.pathname}${target.search}`);
  }

  /** The status of a WebSocket handshake at `path` (101 when accepted), without keeping it open. */
  handshakeStatus(path: string, extra: Record<string, string> = {}): Promise<number> {
    const url = new URL(path, this.baseUrl);
    const headers = {
      ...this.baseHeaders(url.pathname),
      connection: "Upgrade",
      upgrade: "websocket",
      "sec-websocket-version": "13",
      "sec-websocket-key": randomBytes(16).toString("base64"),
      ...extra,
    };
    return new Promise((resolve, reject) => {
      const req = httpRequest(url, { headers });
      req.on("upgrade", (_response, socket) => {
        socket.destroy();
        resolve(101);
      });
      req.on("response", (response) => {
        response.resume();
        resolve(response.statusCode ?? 0);
      });
      req.on("error", reject);
      req.end();
    });
  }

  /** Open a WebSocket as this browser and wait for its first message. */
  async firstMessage(path: string, timeoutMs = 10_000): Promise<unknown> {
    const url = new URL(path, this.baseUrl);
    url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
    const headers = this.baseHeaders(url.pathname);
    const ws = new WebSocket(url, { headers } as unknown as string[]);
    try {
      return await new Promise((resolve, reject) => {
        const timer = setTimeout(() => reject(new Error("no WebSocket message in time")), timeoutMs);
        ws.onmessage = (event) => {
          clearTimeout(timer);
          resolve(JSON.parse(String(event.data)));
        };
        ws.onerror = () => {
          clearTimeout(timer);
          reject(new Error("the WebSocket failed"));
        };
      });
    } finally {
      ws.close();
    }
  }
}

function defaultPath(requestPath: string): string {
  const last = requestPath.lastIndexOf("/");
  return last <= 0 ? "/" : requestPath.slice(0, last);
}
