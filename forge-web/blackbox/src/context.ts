// What the test files get from the global setup, and helpers to make browsers and accounts on a
// server through its public API only.

import { randomBytes } from "node:crypto";
import { describe, expect, inject } from "vitest";
import { Browser, type BrowserOptions } from "./client.ts";
import { tokenIn, waitForMail } from "./mail.ts";
import { PASSWORD, type Profile } from "./profiles.ts";

export interface AdminInfo {
  id: string;
  email: string;
  password: string;
  cookies: Record<string, string>;
}

export interface ServerInfo {
  name: string;
  url: string; // where the suite reaches it
  https: boolean; // behind a TLS-terminating proxy (public_url is https)
  publicUrl?: string;
  setupToken: string;
  admin?: AdminInfo;
}

export interface Blackbox {
  external: boolean;
  servers: Partial<Record<Profile | "any", ServerInfo>>;
  mailUrl: string;
  githubUrl: string;
}

declare module "vitest" {
  export interface ProvidedContext {
    blackbox: Blackbox;
  }
}

export { PASSWORD };

/** The run's servers and stand-ins. */
export function blackbox(): Blackbox {
  return inject("blackbox");
}

/** The server of a profile ("any": a server with default settings); throws if it is not running. */
export function serverOf(profile: Profile | "any"): ServerInfo {
  const info = blackbox().servers[profile];
  if (info === undefined) throw new Error(`no ${profile} server in this run`);
  return info;
}

/** `describe` for tests that need a profile's server; skipped when the run has none (URL mode). */
export function describeOn(profile: Profile | "any", name: string, body: (server: ServerInfo) => void): void {
  const info = blackbox().servers[profile];
  if (info === undefined) {
    describe.skip(`${name} (needs the ${profile} server)`, () => undefined);
    return;
  }
  describe(name, () => body(info));
}

/** A new browser for this server. */
export function browserOn(server: ServerInfo, options: BrowserOptions = {}): Browser {
  return new Browser(server.url, { https: server.https, ...options });
}

/** A browser signed in as the server's first admin. */
export function adminOn(server: ServerInfo): Browser {
  if (server.admin === undefined) throw new Error(`${server.name} has no admin`);
  const browser = browserOn(server);
  for (const [name, value] of Object.entries(server.admin.cookies)) browser.setCookie(name, value);
  return browser;
}

/** An address nobody else in this run uses. */
export function uniqueEmail(label: string, domain = "example.com"): string {
  return `${label}-${randomBytes(5).toString("hex")}@${domain}`;
}

export interface Account {
  id: string;
  email: string;
  password: string;
  browser: Browser; // signed in
}

/** Sign up on the open server, confirm the address from the mail, and sign in. */
export async function confirmedAccount(server: ServerInfo, label: string, password = PASSWORD): Promise<Account> {
  const browser = browserOn(server);
  const email = uniqueEmail(label);
  const signup = await browser.post("/api/auth/signup", { email, password, name: label });
  expect(signup.status, signup.text).toBe(201);
  expect(signup.json().status).toBe("unverified");
  const [mail] = await waitForMail(blackbox().mailUrl, email, "Confirm your email");
  const verified = await browser.post("/api/auth/verify", { token: tokenIn(mail!, "verify") });
  expect(verified.status, verified.text).toBe(200);
  const login = await browser.post("/api/auth/login", { email, password });
  expect(login.status, login.text).toBe(200);
  return { id: login.json().id, email, password, browser };
}

/** An invite from the admin, and the account made with it (signed in). */
export async function invitedAccount(server: ServerInfo, label: string, role = "member"): Promise<Account> {
  const email = uniqueEmail(label);
  const invite = await adminOn(server).post("/api/admin/invites", { email, role });
  expect(invite.status, invite.text).toBe(201);
  const token = String(invite.json().link).split("#token=")[1];
  const browser = browserOn(server);
  const joined = await browser.post("/api/auth/signup", { email, password: PASSWORD, invite: token });
  expect(joined.status, joined.text).toBe(201);
  return { id: joined.json().id, email, password: PASSWORD, browser };
}

/** The actions in the admin's audit log by or about a user (by id, or by email as target). */
export async function auditActions(server: ServerInfo, userId: string, email = ""): Promise<string[]> {
  const entries = (await adminOn(server).get("/api/admin/audit?limit=1000")).json<
    { action: string; user_id: string | null; target: string }[]
  >();
  return entries
    .filter((e) => e.user_id === userId || e.target === userId || (email !== "" && e.target === email))
    .map((e) => e.action);
}
