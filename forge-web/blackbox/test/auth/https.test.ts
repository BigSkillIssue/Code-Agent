// A server reached over HTTPS through a proxy (`public_url` is https): Secure `__Host-` cookies,
// and admins who must use two-factor sign-in (Python: tests/test_sessions_cookie.py,
// tests/test_totp.py test_admins_must_use_two_factor_when_the_server_says_so).
// The tests in this file run in order: the first signs the admin in with the password alone,
// the last turns two-factor on for the admin.

import { expect, test } from "vitest";
import { PASSWORD, adminOn, browserOn, describeOn, uniqueEmail } from "../../src/context.ts";
import { totp } from "../../src/totp.ts";

const DAYS_30 = String(30 * 86400);

describeOn("https", "over HTTPS", (server) => {
  test("the session cookie is a Secure __Host- cookie, the CSRF cookie Secure too", async () => {
    const browser = browserOn(server);
    const login = await browser.post("/api/auth/login", { email: server.admin!.email, password: PASSWORD });
    expect(login.status, login.text).toBe(200);
    expect(login.cookie("forge_session")).toBeUndefined();
    const session = login.cookie("__Host-forge_session");
    expect(session).toBeDefined();
    expect(session!.attributes.secure).toBe(true);
    expect(session!.attributes.httponly).toBe(true);
    expect(String(session!.attributes.samesite).toLowerCase()).toBe("lax");
    expect(session!.attributes.path).toBe("/");
    expect(session!.attributes.domain).toBeUndefined();
    expect(session!.attributes["max-age"]).toBe(DAYS_30);
    const csrf = login.cookie("forge_csrf");
    expect(csrf!.attributes.secure).toBe(true);
    expect(csrf!.attributes.httponly).toBeUndefined();
    expect(String(csrf!.attributes.samesite).toLowerCase()).toBe("strict");
    expect((await browser.get("/api/me")).json().id).toBe(server.admin!.id);
  });

  test("only the __Host- cookie counts: a plain one may have been planted by another host", async () => {
    const browser = browserOn(server);
    await browser.post("/api/auth/login", { email: server.admin!.email, password: PASSWORD });
    const token = browser.cookie("__Host-forge_session")!;
    const planted = browserOn(server);
    planted.setCookie("forge_session", token); // even a valid token, under the plain name
    expect((await planted.get("/api/me")).status).toBe(401);
    const both = browserOn(server);
    both.setCookie("forge_session", "the attacker's session");
    both.setCookie("__Host-forge_session", token);
    expect((await both.get("/api/me")).json().id).toBe(server.admin!.id);
  });

  test("admins must turn two-factor on and keep it; they can turn it off for a member", async () => {
    const admin = adminOn(server);
    const refused = await admin.get("/api/admin/users");
    expect(refused.status).toBe(403);
    expect(refused.detail).toBe("this server requires two-factor sign-in for admins: turn it on in your settings");
    const me = (await admin.get("/api/me")).json();
    expect(me.two_factor_required).toBe(true);
    expect(me.totp_enabled).toBe(false);
    const secret = String((await admin.post("/api/me/totp/setup")).json().secret);
    expect((await admin.post("/api/me/totp/enable", { code: totp(secret) })).status).toBe(200);
    expect((await admin.get("/api/me")).json().two_factor_required).toBe(false);
    expect((await admin.get("/api/admin/users")).status).toBe(200);
    const keep = await admin.post("/api/me/totp/disable", { code: totp(secret, 30) });
    expect(keep.status).toBe(409); // admins keep it while the server requires it
    expect(keep.detail).toBe("this server requires two-factor sign-in for admins");

    // A member who lost their phone: an admin turns it off for them.
    const member = browserOn(server);
    const email = uniqueEmail("worker");
    const signup = await member.post("/api/auth/signup", { email, password: PASSWORD });
    const memberId = String(signup.json().id);
    expect((await admin.post(`/api/admin/users/${memberId}/approve`)).status).toBe(200);
    expect((await member.post("/api/auth/login", { email, password: PASSWORD })).status).toBe(200);
    expect((await member.get("/api/me")).json().two_factor_required).toBe(false); // members need not
    const memberSecret = String((await member.post("/api/me/totp/setup")).json().secret);
    expect((await member.post("/api/me/totp/enable", { code: totp(memberSecret) })).status).toBe(200);
    const listed = (await admin.get("/api/admin/users")).json<{ id: string; totp_enabled: boolean }[]>();
    expect(listed.find((u) => u.id === memberId)?.totp_enabled).toBe(true);
    expect(listed.find((u) => u.id === server.admin!.id)?.totp_enabled).toBe(true);
    const reset = await admin.post(`/api/admin/users/${memberId}/totp/reset`);
    expect(reset.status).toBe(200);
    expect((await member.get("/api/me")).status).toBe(401); // signed out everywhere
    const again = await browserOn(server).post("/api/auth/login", { email, password: PASSWORD });
    expect(again.status).toBe(200);
    expect(again.json().totp_enabled).toBe(false); // no code asked any more
    const actions = (await admin.get("/api/admin/audit")).json<{ action: string }[]>().map((e) => e.action);
    expect(actions).toEqual(expect.arrayContaining(["totp_enabled", "totp_reset"]));
  });
});
