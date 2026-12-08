// CSRF values on changing requests and the same-origin rule for browsers, over HTTP and on the
// WebSocket (Python: tests/test_auth.py test_changing_requests_need_the_csrf_value,
// test_cross_site_requests_are_refused; tests/test_server.py test_sign_in_is_required, the socket).

import { expect, test } from "vitest";
import { PASSWORD, browserOn, describeOn, invitedAccount } from "../../src/context.ts";

describeOn("any", "cross-site requests", (server) => {
  test("a changing API call from another site is refused, sign-in included", async () => {
    const evil = browserOn(server, { origin: "https://evil.example" });
    const login = await evil.post("/api/auth/login", { email: "a@b.cd", password: PASSWORD });
    expect(login.status).toBe(403);
    expect(login.detail).toBe("cross-site request refused");
    expect((await evil.post("/api/auth/signup", { email: "a@b.cd", password: PASSWORD })).status).toBe(403);
    expect((await evil.post("/api/auth/forgot", { email: "a@b.cd" })).status).toBe(403);
  });

  test("an opaque origin (Origin: null, e.g. a sandboxed frame or a data: page) is another site", async () => {
    const opaque = browserOn(server, { origin: "null" });
    const login = await opaque.post("/api/auth/login", { email: "a@b.cd", password: PASSWORD });
    expect(login.status).toBe(403);
    expect(login.detail).toBe("cross-site request refused");
  });

  test("a WebSocket without a session is refused in the handshake", async () => {
    expect(await browserOn(server).handshakeStatus("/api/ws")).toBe(403);
  });
});

describeOn("invite", "CSRF and origins for a signed-in browser", (server) => {
  test("changing requests need the session's CSRF value; reading needs none", async () => {
    const { browser } = await invitedAccount(server, "csrf");
    const without = await browser.post("/api/auth/logout", {}, { csrf: false });
    expect(without.status).toBe(403);
    expect(without.detail).toBe("missing or wrong CSRF token");
    const forged = await browser.post("/api/auth/logout", {}, { csrf: false, headers: { "X-CSRF-Token": "forged" } });
    expect(forged.status).toBe(403);
    expect(forged.detail).toContain("CSRF");
    const notAscii = await browser.post("/api/auth/logout", {}, { csrf: false, headers: { "X-CSRF-Token": "é".repeat(32) } });
    expect(notAscii.status).toBe(403); // a plain no, never a server error (SEC-W7)
    expect(notAscii.detail).toBe("missing or wrong CSRF token");
    const project = await browser.post("/api/projects", { name: "x" }, { csrf: false });
    expect(project.status).toBe(403);
    expect(project.detail).toContain("CSRF");
    const profile = await browser.patch("/api/me", { name: "Changed" }, { csrf: false });
    expect(profile.status).toBe(403);
    expect((await browser.get("/api/me")).json().name).not.toBe("Changed");
    expect((await browser.get("/api/projects")).status).toBe(200); // reading needs none
    expect((await browser.get("/api/me")).status).toBe(200); // still signed in
    const renamed = await browser.patch("/api/me", { name: "Changed" });
    expect(renamed.status).toBe(200);
    expect(renamed.json().name).toBe("Changed");
  });

  test("another user's CSRF value does not count", async () => {
    const ada = await invitedAccount(server, "ada");
    const bob = await invitedAccount(server, "bob");
    const answer = await ada.browser.post("/api/auth/logout", {}, {
      csrf: false,
      headers: { "X-CSRF-Token": bob.browser.cookie("forge_csrf")! },
    });
    expect(answer.status).toBe(403);
  });

  test("the site's own origin may change things; another site may not, even with the cookies", async () => {
    const { browser, email } = await invitedAccount(server, "origin");
    const sameSite = browserOn(server, { origin: server.url });
    const login = await sameSite.post("/api/auth/login", { email, password: PASSWORD });
    expect(login.status).toBe(200);
    expect((await sameSite.post("/api/me/onboarding")).status).toBe(200);
    const evil = browserOn(server, { origin: "https://evil.example" });
    evil.setCookie("forge_session", browser.cookie("forge_session")!);
    evil.setCookie("forge_csrf", browser.cookie("forge_csrf")!);
    const refused = await evil.post("/api/me/onboarding");
    expect(refused.status).toBe(403);
    expect(refused.detail).toBe("cross-site request refused");
    const opaque = browserOn(server, { origin: "null" });
    opaque.setCookie("forge_session", browser.cookie("forge_session")!);
    opaque.setCookie("forge_csrf", browser.cookie("forge_csrf")!);
    expect((await opaque.post("/api/me/onboarding")).status).toBe(403);
  });

  test("the WebSocket accepts the site's own origin and refuses others", async () => {
    const { browser, id } = await invitedAccount(server, "socket");
    expect(await browser.handshakeStatus("/api/ws", { origin: "https://evil.example" })).toBe(403);
    expect(await browser.handshakeStatus("/api/ws", { origin: "null" })).toBe(403);
    expect(await browser.handshakeStatus("/api/ws", { origin: server.url })).toBe(101);
    const sameSite = browserOn(server, { origin: server.url });
    sameSite.setCookie("forge_session", browser.cookie("forge_session")!);
    const hello = (await sameSite.firstMessage("/api/ws")) as { type: string; user: { id: string } };
    expect(hello.type).toBe("hello");
    expect(hello.user.id).toBe(id);
  });
});
