// Signing in with providers (Python: tests/test_oauth.py, tests/test_oauth_social.py).
// Google, Apple and Facebook are checked as far as no real provider is needed: the redirect with
// state, PKCE and nonce, the flow cookie, and refusing answers that do not belong to the attempt.
// Whole sign-ins run against the GitHub stand-in (a GitHub Enterprise address in the settings).

import { expect, test } from "vitest";
import type { Answer, Browser } from "../../src/client.ts";
import {
  PASSWORD,
  adminOn,
  blackbox,
  browserOn,
  confirmedAccount,
  describeOn,
  uniqueEmail,
  type ServerInfo,
} from "../../src/context.ts";
import { registerGithubAccount, type GithubAccount } from "../../src/github.ts";
import { totp } from "../../src/totp.ts";

const NOT_VALID = "this sign-in attempt is not valid any more; please start again";
let nextGithubId = Math.floor(Math.random() * 1e6) * 1000;

/** The error a failed sign-in shows on the page it lands on ("" if there is none). */
function errorOf(answer: Answer): string {
  return new URL(answer.location || "/", "http://x").searchParams.get("auth_error") ?? "";
}

function queryOf(answer: Answer): URLSearchParams {
  return new URL(answer.location).searchParams;
}

/** A GitHub account at the stand-in; returns the key a sign-in names it by. */
async function githubAccount(email: string, options: { verified?: boolean; login?: string } = {}): Promise<string> {
  const id = ++nextGithubId;
  const key = `gh-${id}`;
  const account: GithubAccount = {
    user: { id, login: options.login ?? `user-${id}`, name: "Ada" },
    emails: [
      { email: `other-${id}@example.net`, primary: false, verified: true },
      { email, primary: true, verified: options.verified ?? true },
    ],
  };
  await registerGithubAccount(blackbox().githubUrl, key, account);
  return key;
}

/** Click the provider's button, agree at the stand-in as `account`, come back to the server. */
async function signIn(browser: Browser, provider: string, account: string, params = ""): Promise<Answer> {
  const start = await browser.get(`/api/auth/oauth/${provider}/start${params ? `?${params}` : ""}`);
  expect(start.status, start.text).toBe(302);
  return back(browser, start, account);
}

/** The browser at the stand-in after `start`: back to the server's callback. */
async function back(browser: Browser, start: Answer, account: string): Promise<Answer> {
  const authorize = new URL(start.location);
  authorize.searchParams.set("as", account);
  const atGithub = await fetch(authorize, { redirect: "manual" });
  expect(atGithub.status).toBe(302);
  const callback = new URL(atGithub.headers.get("location")!);
  return browser.get(`${callback.pathname}${callback.search}`);
}

describeOn("any", "providers that do not exist", (server) => {
  test("an unknown provider is 404", async () => {
    const start = await browserOn(server).get("/api/auth/oauth/nonexistent/start");
    expect(start.status).toBe(404);
    expect(start.detail).toBe("no such sign-in provider");
  });

  test("a callback without an attempt in this browser goes back with an error", async () => {
    const callback = await browserOn(server).get("/api/auth/oauth/nonexistent/callback?code=x&state=y");
    expect(callback.status).toBe(302);
    expect(errorOf(callback)).toBe(NOT_VALID);
    expect(callback.location.startsWith("/?auth_error=")).toBe(true);
  });
});

describeOn("open", "provider sign-in", (server) => {
  test("the sign-in page lists the providers that have a secret", async () => {
    const providers = (await browserOn(server).get("/api/auth/config")).json().providers;
    expect(providers).toEqual([
      { name: "google", label: "Google", kind: "google" },
      { name: "github", label: "GitHub", kind: "github" },
      { name: "ghe2", label: "GitHub Enterprise", kind: "github" },
      { name: "apple", label: "Apple", kind: "apple" },
      { name: "facebook", label: "Facebook", kind: "facebook" },
    ]);
  });

  test("Google: the browser goes to Google with state, PKCE and nonce, in a signed flow cookie", async () => {
    const browser = browserOn(server);
    const start = await browser.get("/api/auth/oauth/google/start");
    expect(start.status).toBe(302);
    expect(start.location.startsWith("https://accounts.google.com/o/oauth2/v2/auth?")).toBe(true);
    const query = queryOf(start);
    expect(query.get("response_type")).toBe("code");
    expect(query.get("client_id")).toBe("google-app");
    expect(query.get("redirect_uri")).toBe(`${server.url}/api/auth/oauth/google/callback`);
    expect(query.get("scope")).toBe("openid email profile");
    expect(query.get("code_challenge_method")).toBe("S256");
    expect(query.get("code_challenge")).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(query.get("nonce")).toBeTruthy();
    expect(query.get("state")).toBeTruthy();
    expect(query.get("prompt")).toBe("select_account");
    const flow = start.cookie("forge_oauth");
    expect(flow).toBeDefined();
    expect(flow!.attributes.httponly).toBe(true);
    expect(flow!.attributes.path).toBe("/api/auth/oauth");
    expect(flow!.attributes["max-age"]).toBe("600");
    expect(String(flow!.attributes.samesite).toLowerCase()).toBe("lax");
    expect(flow!.value).not.toContain(query.get("code_challenge")!); // the verifier, not the challenge
  });

  test("Google: an answer with another state, or in another browser, is refused", async () => {
    const browser = browserOn(server);
    const start = await browser.get("/api/auth/oauth/google/start");
    const state = queryOf(start).get("state")!;
    const forged = await browser.get(`/api/auth/oauth/google/callback?code=abc&state=forged`);
    expect(errorOf(forged)).toBe(NOT_VALID);
    expect(forged.removes("forge_oauth", "/api/auth/oauth")).toBe(true); // the attempt ends
    const restarted = await browser.get("/api/auth/oauth/google/start");
    const fresh = queryOf(restarted).get("state")!;
    expect(fresh).not.toBe(state);
    const elsewhere = await browserOn(server).get(`/api/auth/oauth/google/callback?code=abc&state=${fresh}`);
    expect(errorOf(elsewhere)).toBe(NOT_VALID); // no flow cookie: someone else's callback
    const cancelled = await browser.get(`/api/auth/oauth/google/callback?error=access_denied&state=${fresh}`);
    expect(errorOf(cancelled)).toBe("the sign-in was cancelled");
    const tampered = browserOn(server);
    tampered.setCookie("forge_oauth", `${browser.cookie("forge_oauth") ?? "eyJ9"}x`, "/api/auth/oauth");
    expect(errorOf(await tampered.get(`/api/auth/oauth/google/callback?code=a&state=${fresh}`))).toBe(NOT_VALID);
    expect((await browser.get("/api/me")).status).toBe(401);
  });

  test("a state or flow cookie that is not ASCII is refused, never a server error (SEC-W7)", async () => {
    const browser = browserOn(server);
    await browser.get("/api/auth/oauth/google/start");
    const state = await browser.get(`/api/auth/oauth/google/callback?code=abc&state=${encodeURIComponent("stäte")}`);
    expect(state.status).toBe(302);
    expect(errorOf(state)).toBe(NOT_VALID);
    const start = await browser.get("/api/auth/oauth/google/start");
    const payload = start.cookie("forge_oauth")!.value.split(".")[0]!;
    browser.setCookie("forge_oauth", `${payload}.${"é".repeat(43)}`, "/api/auth/oauth");
    const signature = await browser.get(`/api/auth/oauth/google/callback?code=abc&state=${queryOf(start).get("state")}`);
    expect(signature.status).toBe(302);
    expect(errorOf(signature)).toBe(NOT_VALID);
  });

  test("Apple: asks for name and email by form post, without PKCE", async () => {
    const start = await browserOn(server).get("/api/auth/oauth/apple/start");
    expect(start.location.startsWith("https://appleid.apple.com/auth/authorize?")).toBe(true);
    const query = queryOf(start);
    expect(query.get("response_mode")).toBe("form_post");
    expect(query.get("scope")).toBe("name email");
    expect(query.get("code_challenge")).toBeNull();
    expect(query.get("nonce")).toBeTruthy();
  });

  test("Apple: its answer is taken only from Apple's origin and only in the browser that asked", async () => {
    const browser = browserOn(server);
    const evil = await browser.request("POST", "/api/auth/oauth/apple/callback", {
      form: { code: "c", state: "s" },
      headers: { origin: "https://evil.example" },
    });
    expect(evil.status).toBe(403); // the origin guard
    const start = await browser.get("/api/auth/oauth/apple/start");
    const state = queryOf(start).get("state")!;
    const apple = { origin: "https://appleid.apple.com" };
    const forged = await browser.request("POST", "/api/auth/oauth/apple/callback", {
      form: { code: "c", state: "not-the-state" },
      headers: apple,
    });
    expect(forged.status).toBe(303); // turned into the same GET, which checks the attempt
    expect(forged.location.startsWith("/api/auth/oauth/apple/callback?")).toBe(true);
    expect(errorOf(await browser.follow(forged))).toBe(NOT_VALID);
    const stranger = browserOn(server);
    const posted = await stranger.request("POST", "/api/auth/oauth/apple/callback", {
      form: { code: "c", state },
      headers: apple,
    });
    expect(errorOf(await stranger.follow(posted))).toBe(NOT_VALID);
    expect((await stranger.get("/api/me")).status).toBe(401);
  });

  test("Facebook: asks for email and profile, without PKCE", async () => {
    const start = await browserOn(server).get("/api/auth/oauth/facebook/start");
    expect(start.location.startsWith("https://www.facebook.com/v23.0/dialog/oauth?")).toBe(true);
    const query = queryOf(start);
    expect(query.get("scope")).toBe("email,public_profile");
    expect(query.get("code_challenge")).toBeNull();
  });

  test("GitHub creates an account and finds it again", async () => {
    const email = uniqueEmail("ada");
    const key = await githubAccount(email);
    const browser = browserOn(server);
    const start = await browser.get("/api/auth/oauth/github/start");
    expect(start.location.startsWith(`${blackbox().githubUrl}/login/oauth/authorize?`)).toBe(true);
    expect(queryOf(start).get("scope")).toBe("read:user user:email");
    expect(queryOf(start).get("code_challenge_method")).toBe("S256");
    const landed = await back(browser, start, key);
    expect(landed.status).toBe(302);
    expect(errorOf(landed)).toBe("");
    expect(landed.location).toBe("/");
    expect(landed.cookie("forge_session")).toBeDefined();
    expect(landed.removes("forge_oauth", "/api/auth/oauth")).toBe(true);
    const me = (await browser.get("/api/me")).json();
    expect(me).toMatchObject({ email, name: "Ada", has_password: false });
    const again = browserOn(server);
    await signIn(again, "github", key);
    expect((await again.get("/api/me")).json().id).toBe(me.id);
    const audit = (await adminOn(server).get("/api/admin/audit?limit=1000")).json<
      { action: string; user_id: string; detail: string }[]
    >();
    const logins = audit.filter((e) => e.user_id === me.id && e.action === "login");
    expect(logins.map((e) => (e.detail ? JSON.parse(e.detail) : {}).method)).toContain("github");
  });

  test("a verified email links the existing account (made by another provider)", async () => {
    const email = uniqueEmail("linked");
    const first = browserOn(server);
    await signIn(first, "ghe2", await githubAccount(email));
    const id = (await first.get("/api/me")).json().id;
    const second = browserOn(server);
    expect(errorOf(await signIn(second, "github", await githubAccount(email, { login: "ada-gh" })))).toBe("");
    expect((await second.get("/api/me")).json().id).toBe(id);
    const identities = (await second.get("/api/auth/identities")).json<{ provider: string; username: string }[]>();
    expect(identities.map((i) => i.provider)).toEqual(["ghe2", "github"]);
  });

  test("an account with a password is not joined by email", async () => {
    const account = await confirmedAccount(server, "pw");
    const browser = browserOn(server);
    const landed = await signIn(browser, "github", await githubAccount(account.email));
    expect(errorOf(landed)).toBe(
      "an account with this email exists; sign in with its password and link GitHub in your settings",
    );
    expect((await browser.get("/api/me")).status).toBe(401);
    expect((await account.browser.get("/api/auth/identities")).json()).toEqual([]);
  });

  test("an account squatting an unconfirmed email is not joined", async () => {
    const email = uniqueEmail("squat");
    expect((await browserOn(server).post("/api/auth/signup", { email, password: PASSWORD })).status).toBe(201);
    const browser = browserOn(server);
    expect(errorOf(await signIn(browser, "github", await githubAccount(email)))).toContain("sign in with its password");
    expect((await browser.get("/api/me")).status).toBe(401);
  });

  test("unverified emails at the provider are never used", async () => {
    const email = uniqueEmail("unverified");
    for (const provider of ["github", "ghe2"]) {
      const browser = browserOn(server);
      const landed = await signIn(browser, provider, await githubAccount(email, { verified: false }));
      expect(errorOf(landed)).toContain("has no verified email");
      expect((await browser.get("/api/me")).status).toBe(401);
    }
  });

  test("a code works once", async () => {
    const key = await githubAccount(uniqueEmail("once"));
    const browser = browserOn(server);
    const start = await browser.get("/api/auth/oauth/github/start");
    const flow = browser.cookie("forge_oauth")!;
    const authorize = new URL(start.location);
    authorize.searchParams.set("as", key);
    const callback = new URL((await fetch(authorize, { redirect: "manual" })).headers.get("location")!);
    const path = `${callback.pathname}${callback.search}`;
    expect(errorOf(await browser.get(path))).toBe("");
    const replay = browserOn(server);
    replay.setCookie("forge_oauth", flow, "/api/auth/oauth");
    const refused = await replay.get(path);
    expect(errorOf(refused)).toBe("GitHub did not accept the sign-in; please try again");
    expect((await replay.get("/api/me")).status).toBe(401);
  });

  test("afterwards only paths of this site", async () => {
    const key = await githubAccount(uniqueEmail("next"));
    const cases: [string, string][] = [
      ["/projects/abc", "/projects/abc"],
      ["https://evil.example", "/"],
      ["//evil.example", "/"],
      ["/\\evil.example", "/"],
    ];
    for (const [asked, landed] of cases) {
      const answer = await signIn(browserOn(server), "github", key, `next=${encodeURIComponent(asked)}`);
      expect(answer.location, asked).toBe(landed);
    }
  });

  test("disabled accounts cannot sign in with a provider", async () => {
    const key = await githubAccount(uniqueEmail("off"));
    const browser = browserOn(server);
    await signIn(browser, "github", key);
    const id = (await browser.get("/api/me")).json().id;
    expect((await adminOn(server).patch(`/api/admin/users/${id}`, { status: "disabled" })).status).toBe(200);
    expect(errorOf(await signIn(browserOn(server), "github", key))).toBe("this account is disabled");
  });

  test("a provider sign-in still asks for the second factor", async () => {
    const email = uniqueEmail("twofactor");
    const key = await githubAccount(email);
    const browser = browserOn(server);
    await signIn(browser, "github", key);
    const secret = String((await browser.post("/api/me/totp/setup")).json().secret);
    expect((await browser.post("/api/me/totp/enable", { code: totp(secret) })).status).toBe(200);
    const later = browserOn(server);
    const landed = await signIn(later, "github", key);
    expect(landed.status).toBe(302);
    expect(landed.location).toBe("/login?second_factor=1");
    expect(landed.cookie("forge_2fa")).toBeDefined();
    expect((await later.get("/api/me")).status).toBe(401); // no session before the code
    expect((await later.post("/api/auth/totp/verify", { code: totp(secret, 30) })).status).toBe(200);
    expect((await later.get("/api/me")).json().email).toBe(email);
  });

  test("linking and unlinking while signed in", async () => {
    const bob = await confirmedAccount(server, "bob"); // GitHub knows him by another email
    const key = await githubAccount(uniqueEmail("bob-at-github"), { login: "bob-gh" });
    expect((await bob.browser.get("/api/auth/oauth/github/start?intent=link")).status).toBe(302);
    const stranger = await browserOn(server).get("/api/auth/oauth/github/start?intent=link");
    expect(stranger.status).toBe(401);
    expect(stranger.detail).toBe("sign in first");
    const linked = await signIn(bob.browser, "github", key, "intent=link&next=/settings");
    expect(errorOf(linked)).toBe("");
    expect(linked.location).toBe("/settings");
    const identities = (await bob.browser.get("/api/auth/identities")).json<
      { provider: string; label: string; username: string }[]
    >();
    expect(identities.map((i) => [i.provider, i.label, i.username])).toEqual([["github", "GitHub", "bob-gh"]]);
    const carol = await confirmedAccount(server, "carol");
    const taken = await signIn(carol.browser, "github", key, "intent=link&next=/settings");
    expect(taken.location.startsWith("/settings?auth_error=")).toBe(true);
    expect(errorOf(taken)).toBe("this GitHub account is linked to another user");
    expect((await bob.browser.delete("/api/auth/identities/github")).status).toBe(204);
    expect((await bob.browser.get("/api/auth/identities")).json()).toEqual([]);

    const onlyGithub = browserOn(server);
    await signIn(onlyGithub, "github", await githubAccount(uniqueEmail("dora")));
    const onlyWay = await onlyGithub.delete("/api/auth/identities/github");
    expect(onlyWay.status).toBe(409); // no password
    expect(onlyWay.detail).toBe("this is your only way to sign in; set a password first");
  });

  test("a repository grant is stored as a git credential, not as a sign-in", async () => {
    const ada = await confirmedAccount(server, "repos");
    const start = await ada.browser.get("/api/auth/oauth/github/start?intent=repos");
    expect(queryOf(start).get("scope")!.split(" ")).toContain("repo");
    expect((await ada.browser.get("/api/auth/oauth/google/start?intent=repos")).status).toBe(404);
    const landed = await back(ada.browser, start, await githubAccount(uniqueEmail("repo-owner"), { login: "ada-gh" }));
    expect(errorOf(landed)).toBe("");
    const listed = await ada.browser.get("/api/git/credentials");
    const credentials = listed.json<{ source: string; host: string; username: string }[]>();
    expect(credentials).toHaveLength(1);
    expect(credentials[0]).toMatchObject({ source: "oauth", host: "127.0.0.1", username: "ada-gh" });
    expect(listed.text).not.toContain("gho_"); // the token never comes back
    expect((await ada.browser.get("/api/auth/identities")).json()).toEqual([]);
  });

  test("personal access tokens are kept per person and never shown", async () => {
    const ada = await confirmedAccount(server, "tokens");
    const bob = await confirmedAccount(server, "tokens-bob");
    const body = { host: "GitLab.com", username: "ada", token: "glpat-0123456789" };
    const added = await ada.browser.post("/api/git/credentials", body);
    expect(added.status, added.text).toBe(201);
    expect(added.json().hint).toBe("6789");
    expect(added.text).not.toContain("glpat");
    expect((await ada.browser.post("/api/git/credentials", { ...body, host: "http://gitlab.com/" })).status).toBe(422);
    const path = `/api/git/credentials/${added.json().id}`;
    expect((await bob.browser.delete(path)).status).toBe(404);
    expect((await bob.browser.get("/api/git/credentials")).json()).toEqual([]);
    expect((await ada.browser.delete(path)).status).toBe(204);
  });
});

describeOn("invite", "provider sign-in on an invite-only server", (server: ServerInfo) => {
  test("a provider sign-up needs an invite too; the invite's role is given", async () => {
    const email = uniqueEmail("invited");
    const key = await githubAccount(email);
    const refused = await signIn(browserOn(server), "github", key);
    expect(errorOf(refused)).toBe("signing up needs an invite from an admin");
    const invite = await adminOn(server).post("/api/admin/invites", { email, role: "admin" });
    const token = String(invite.json().link).split("#token=")[1]!;
    const browser = browserOn(server);
    const landed = await signIn(browser, "github", key, `invite=${token}`);
    expect(errorOf(landed)).toBe("");
    expect((await browser.get("/api/me")).json()).toMatchObject({ email, role: "admin" });
  });
});
