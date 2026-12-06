// Signing in and out with a password, the session cookies, /api/me
// (Python: tests/test_auth.py test_sign_in_sign_out_and_rate_limit; tests/test_server.py
// test_sign_in_is_required; tests/test_sessions_cookie.py over plain HTTP).

import { expect, test } from "vitest";
import {
  PASSWORD,
  adminOn,
  auditActions,
  browserOn,
  describeOn,
  invitedAccount,
  uniqueEmail,
} from "../../src/context.ts";

const DAYS_30 = String(30 * 86400);

describeOn("any", "without a session", (server) => {
  test("/api/me and other API calls need a session", async () => {
    const browser = browserOn(server);
    const me = await browser.get("/api/me");
    expect(me.status).toBe(401);
    expect(me.detail).toBe("sign in first");
    expect((await browser.get("/api/projects")).status).toBe(401);
    expect((await browser.get("/api/auth/sessions")).status).toBe(401);
  });

  test("the health check and the sign-in page's settings need none", async () => {
    const browser = browserOn(server);
    const health = await browser.get("/api/health");
    expect(health.status).toBe(200);
    expect(health.json().ok).toBe(true);
    const config = await browser.get("/api/auth/config");
    expect(config.status).toBe(200);
    expect(Object.keys(config.json()).sort()).toEqual(["dev", "mail", "passwords", "providers", "setup_needed", "signup"]);
  });

  test("an unknown account and a wrong password get the same answer", async () => {
    const browser = browserOn(server);
    const unknown = await browser.post("/api/auth/login", { email: uniqueEmail("nobody"), password: PASSWORD });
    expect(unknown.status).toBe(401);
    expect(unknown.detail).toBe("wrong email or password");
    expect(unknown.cookies).toEqual([]);
  });

  test("the development login does not exist outside development mode", async () => {
    const answer = await browserOn(server).get("/api/auth/dev-login?token=wrong");
    expect(answer.status).toBe(403);
    expect(answer.detail).toBe("this login link is not valid");
  });
});

describeOn("invite", "signing in with a password", (server) => {
  test("sign in, see yourself, sign out", async () => {
    const { email, id } = await invitedAccount(server, "ada");
    const browser = browserOn(server);
    const bad = await browser.post("/api/auth/login", { email, password: "wrong password!" });
    expect(bad.status).toBe(401);
    expect(bad.detail).toBe("wrong email or password");
    const good = await browser.post("/api/auth/login", { email: email.toUpperCase(), password: PASSWORD });
    expect(good.status, good.text).toBe(200);
    expect(good.json()).toMatchObject({ id, email, role: "member", has_password: true, totp_enabled: false });
    const me = await browser.get("/api/me");
    expect(me.status).toBe(200);
    expect(me.json()).toMatchObject({ id, email });
    const out = await browser.post("/api/auth/logout");
    expect(out.status).toBe(204);
    expect((await browser.get("/api/me")).status).toBe(401);
    const actions = await auditActions(server, id, email);
    expect(actions).toEqual(expect.arrayContaining(["login", "login_failed", "logout"]));
  });

  test("the session cookie is HttpOnly and SameSite=Lax; the CSRF cookie readable by scripts", async () => {
    const { email } = await invitedAccount(server, "cookies");
    const browser = browserOn(server);
    const login = await browser.post("/api/auth/login", { email, password: PASSWORD });
    const session = login.cookie("forge_session");
    expect(session).toBeDefined();
    expect(session!.value.length).toBeGreaterThanOrEqual(40);
    expect(session!.attributes.httponly).toBe(true);
    expect(String(session!.attributes.samesite).toLowerCase()).toBe("lax");
    expect(session!.attributes.path).toBe("/");
    expect(session!.attributes["max-age"]).toBe(DAYS_30);
    expect(session!.attributes.secure).toBeUndefined(); // the server is reached over plain HTTP
    const csrf = login.cookie("forge_csrf");
    expect(csrf).toBeDefined();
    expect(csrf!.attributes.httponly).toBeUndefined();
    expect(String(csrf!.attributes.samesite).toLowerCase()).toBe("strict");
    expect(csrf!.attributes.path).toBe("/");
    expect(csrf!.attributes["max-age"]).toBe(DAYS_30);
    expect(login.cookie("__Host-forge_session")).toBeUndefined();
  });

  test("signing out removes the cookies and ends the session on the server", async () => {
    const { email } = await invitedAccount(server, "leaver");
    const browser = browserOn(server);
    await browser.post("/api/auth/login", { email, password: PASSWORD });
    const token = browser.cookie("forge_session")!;
    const out = await browser.post("/api/auth/logout");
    expect(out.status).toBe(204);
    for (const name of ["forge_session", "__Host-forge_session", "forge_csrf"]) {
      expect(out.removes(name, "/"), name).toBe(true);
    }
    const replay = browserOn(server);
    replay.setCookie("forge_session", token); // the old token kept by someone
    expect((await replay.get("/api/me")).status).toBe(401);
  });

  test("signing in never adopts a session value the browser brought (session fixation)", async () => {
    const { email } = await invitedAccount(server, "fixed");
    const victim = browserOn(server);
    victim.setCookie("forge_session", "planted-by-the-attacker-0123456789abcdef");
    victim.setCookie("forge_csrf", "planted-csrf");
    const login = await victim.post("/api/auth/login", { email, password: PASSWORD }, { csrf: false });
    expect(login.status).toBe(200);
    const issued = login.cookie("forge_session");
    expect(issued).toBeDefined();
    expect(issued!.value).not.toBe("planted-by-the-attacker-0123456789abcdef");
    expect(login.cookie("forge_csrf")!.value).not.toBe("planted-csrf");
    expect((await victim.get("/api/me")).json().email).toBe(email);
    const attacker = browserOn(server);
    attacker.setCookie("forge_session", "planted-by-the-attacker-0123456789abcdef");
    expect((await attacker.get("/api/me")).status).toBe(401);

    // Not even a real session of the attacker's own account carries over to the victim's sign-in.
    const mallory = await invitedAccount(server, "mallory");
    const second = browserOn(server);
    second.setCookie("forge_session", mallory.browser.cookie("forge_session")!);
    const again = await second.post("/api/auth/login", { email, password: PASSWORD }, { csrf: false });
    expect(again.cookie("forge_session")!.value).not.toBe(mallory.browser.cookie("forge_session"));
    expect((await second.get("/api/me")).json().email).toBe(email);
    expect((await mallory.browser.get("/api/me")).json().email).toBe(mallory.email);
  });

  test("a made-up session cookie is not a session", async () => {
    const browser = browserOn(server);
    browser.setCookie("forge_session", "made-up-token");
    expect((await browser.get("/api/me")).status).toBe(401);
  });

  test("disabled accounts cannot sign in and lose their sessions", async () => {
    const account = await invitedAccount(server, "disabled");
    const off = await adminOn(server).patch(`/api/admin/users/${account.id}`, { status: "disabled" });
    expect(off.status, off.text).toBe(200);
    expect((await account.browser.get("/api/me")).status).toBe(401);
    const login = await browserOn(server).post("/api/auth/login", { email: account.email, password: PASSWORD });
    expect(login.status).toBe(403);
    expect(login.detail).toBe("this account is disabled");
  });
});
