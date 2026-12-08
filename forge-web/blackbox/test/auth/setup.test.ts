// The first admin, made with the setup token the server prints at its first start
// (Python: tests/test_auth.py test_first_admin_with_the_setup_token,
// test_weak_passwords_and_bad_emails_are_refused). Runs on a server nobody has set up; the tests
// in this file run in order and the last one sets it up.

import { expect, test } from "vitest";
import { PASSWORD, browserOn, describeOn } from "../../src/context.ts";

describeOn("fresh", "setting up a new server", (server) => {
  test("the server printed a setup token and says it needs setting up", async () => {
    expect(server.setupToken).toMatch(/^[A-Za-z0-9_-]{20,}$/);
    const config = await browserOn(server).get("/api/auth/config");
    expect(config.status).toBe(200);
    expect(config.json()).toEqual({
      setup_needed: true,
      passwords: true,
      signup: "invite",
      providers: [],
      mail: false,
      dev: false,
    });
  });

  test("weak passwords and bad emails are refused, and nothing is made", async () => {
    const browser = browserOn(server);
    const weak = await browser.post("/api/auth/setup", {
      token: server.setupToken,
      email: "a@example.com",
      password: "short",
    });
    expect(weak.status).toBe(422);
    expect(weak.detail).toBe("password: use at least 10 characters");
    const repetitive = await browser.post("/api/auth/setup", {
      token: server.setupToken,
      email: "a@example.com",
      password: "aaaaaaaaaaaa",
    });
    expect(repetitive.status).toBe(422);
    expect(repetitive.detail).toBe("password: use a less repetitive password");
    const bad = await browser.post("/api/auth/setup", {
      token: server.setupToken,
      email: "not-an-email",
      password: PASSWORD,
    });
    expect(bad.status).toBe(422);
    expect(bad.detail).toBe("that does not look like an email address");
    expect((await browser.get("/api/auth/config")).json().setup_needed).toBe(true);
    expect(weak.cookie("forge_session")).toBeUndefined();
  });

  test("a wrong setup token is refused", async () => {
    const browser = browserOn(server);
    const wrong = await browser.post("/api/auth/setup", { token: "nope", email: "a@example.com", password: PASSWORD });
    expect(wrong.status).toBe(403);
    expect(wrong.detail).toBe("the setup token is not right");
    const notAscii = await browser.post("/api/auth/setup", { token: "é".repeat(32), email: "a@example.com", password: PASSWORD });
    expect(notAscii.status).toBe(403); // a plain no, never a server error (SEC-W7)
    expect((await browser.get("/api/auth/config")).json().setup_needed).toBe(true);
  });

  test("the setup token makes the first admin, signed in, once", async () => {
    const browser = browserOn(server);
    const made = await browser.post("/api/auth/setup", {
      token: server.setupToken,
      email: "Admin@Example.com",
      name: "Ada",
      password: PASSWORD,
    });
    expect(made.status, made.text).toBe(200);
    const admin = made.json();
    expect(admin.role).toBe("admin");
    expect(admin.email).toBe("admin@example.com"); // lower-cased
    expect(admin.name).toBe("Ada");
    expect(admin.has_password).toBe(true);
    expect(admin.totp_enabled).toBe(false);
    const me = await browser.get("/api/me");
    expect(me.status).toBe(200);
    expect(me.json().id).toBe(admin.id);

    const again = await browser.post("/api/auth/setup", { token: "x", email: "b@example.com", password: PASSWORD });
    expect(again.status).toBe(409);
    expect(again.detail).toBe("this server is already set up");
    const sameToken = await browserOn(server).post("/api/auth/setup", {
      token: server.setupToken,
      email: "c@example.com",
      password: PASSWORD,
    });
    expect(sameToken.status).toBe(409); // the token is used up with the first account
    expect((await browser.get("/api/auth/config")).json().setup_needed).toBe(false);

    const login = await browserOn(server).post("/api/auth/login", { email: "admin@example.com", password: PASSWORD });
    expect(login.status).toBe(200);
    const actions = (await browser.get("/api/admin/audit")).json<{ action: string }[]>().map((e) => e.action);
    expect(actions).toContain("setup");
  });
});
