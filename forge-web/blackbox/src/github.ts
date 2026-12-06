// A GitHub stand-in for sign-in tests: the few endpoints of GitHub (Enterprise) that the server
// calls, plus a control endpoint where a test registers the GitHub account it will sign in as.
// The server reaches it because a GitHub provider's `url` (GitHub Enterprise) points here.

import { createHash, randomBytes } from "node:crypto";
import { once } from "node:events";
import { createServer, type IncomingMessage, type ServerResponse } from "node:http";

export interface GithubAccount {
  user: { id: number; login: string; name?: string };
  emails: { email: string; primary: boolean; verified: boolean }[];
}

export interface GithubStandIn {
  url: string;
  close(): Promise<void>;
}

/** The client ids and secrets the stand-in accepts (as configured in the server's settings). */
export const GITHUB_CLIENTS: Record<string, string> = {
  "github-app": "gh-secret",
  "ghe2-app": "ghe2-secret",
};

interface Asked {
  account: string;
  challenge: string;
  scope: string;
  clientId: string;
  redirectUri: string;
}

/** Start the stand-in on a free loopback port. */
export async function startGithub(): Promise<GithubStandIn> {
  const accounts = new Map<string, GithubAccount>();
  const codes = new Map<string, Asked>();
  const tokens = new Map<string, string>();
  const server = createServer((request, response) => {
    void handle(request, response, { accounts, codes, tokens }).catch((error: unknown) => {
      json(response, 500, { error: String(error) });
    });
  });
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  const address = server.address();
  if (address === null || typeof address === "string") throw new Error("no port");
  return {
    url: `http://127.0.0.1:${address.port}`,
    close: async () => {
      server.closeAllConnections();
      await new Promise<void>((resolve) => server.close(() => resolve()));
    },
  };
}

interface State {
  accounts: Map<string, GithubAccount>;
  codes: Map<string, Asked>;
  tokens: Map<string, string>;
}

async function handle(request: IncomingMessage, response: ServerResponse, state: State): Promise<void> {
  const url = new URL(request.url ?? "/", "http://github");
  const body = await readBody(request);
  if (request.method === "POST" && url.pathname === "/_control/accounts") {
    const { key, account } = JSON.parse(body) as { key: string; account: GithubAccount };
    state.accounts.set(key, account);
    return json(response, 201, { ok: true });
  }
  if (request.method === "GET" && url.pathname === "/login/oauth/authorize") {
    return authorize(url, response, state);
  }
  if (request.method === "POST" && url.pathname === "/login/oauth/access_token") {
    return accessToken(new URLSearchParams(body), response, state);
  }
  const token = /^Bearer (.+)$/.exec(request.headers.authorization ?? "")?.[1] ?? "";
  const account = state.accounts.get(state.tokens.get(token) ?? "");
  if (request.method === "GET" && account !== undefined) {
    if (url.pathname === "/api/v3/user") return json(response, 200, account.user);
    if (url.pathname === "/api/v3/user/emails") return json(response, 200, account.emails);
  }
  json(response, 404, { message: "Not Found" });
}

/** The user agrees at GitHub: back to the server with a fresh code (`as` names the account). */
function authorize(url: URL, response: ServerResponse, state: State): void {
  const query = url.searchParams;
  const account = query.get("as") ?? "";
  if (!state.accounts.has(account)) return json(response, 400, { error: "unknown account" });
  const code = randomBytes(8).toString("hex");
  state.codes.set(code, {
    account,
    challenge: query.get("code_challenge") ?? "",
    scope: query.get("scope") ?? "",
    clientId: query.get("client_id") ?? "",
    redirectUri: query.get("redirect_uri") ?? "",
  });
  const back = new URL(query.get("redirect_uri") ?? "");
  back.searchParams.set("code", code);
  back.searchParams.set("state", query.get("state") ?? "");
  response.writeHead(302, { location: back.toString() });
  response.end();
}

/** Trade a code (once, with the right PKCE verifier and client secret) for an access token. */
function accessToken(form: URLSearchParams, response: ServerResponse, state: State): void {
  const code = form.get("code") ?? "";
  const asked = state.codes.get(code);
  state.codes.delete(code);
  const verifier = form.get("code_verifier") ?? "";
  const challenge = createHash("sha256").update(verifier).digest("base64url");
  const clientId = form.get("client_id") ?? "";
  if (
    asked === undefined ||
    asked.challenge !== challenge ||
    asked.clientId !== clientId ||
    GITHUB_CLIENTS[clientId] !== form.get("client_secret") ||
    asked.redirectUri !== form.get("redirect_uri")
  ) {
    return json(response, 200, { error: "bad_verification_code" });
  }
  const token = `gho_${randomBytes(12).toString("hex")}`;
  state.tokens.set(token, asked.account);
  json(response, 200, { access_token: token, scope: asked.scope, token_type: "bearer" });
}

async function readBody(request: IncomingMessage): Promise<string> {
  const chunks: Buffer[] = [];
  for await (const chunk of request) chunks.push(chunk as Buffer);
  return Buffer.concat(chunks).toString("utf8");
}

function json(response: ServerResponse, status: number, value: unknown): void {
  response.writeHead(status, { "content-type": "application/json" });
  response.end(JSON.stringify(value));
}

/** Register the GitHub account a test signs in as (`key` goes into the authorize URL as `as`). */
export async function registerGithubAccount(
  standInUrl: string,
  key: string,
  account: GithubAccount,
): Promise<void> {
  const response = await fetch(`${standInUrl}/_control/accounts`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ key, account }),
  });
  if (response.status !== 201) throw new Error(`the GitHub stand-in refused the account: ${response.status}`);
}
