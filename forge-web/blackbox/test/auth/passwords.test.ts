// Forgotten passwords (mail with a reset link), reset links from admins, and changing one's own
// password (Python: tests/test_auth.py test_password_reset_link_signs_out_everywhere,
// test_a_new_password_ends_old_reset_links, test_password_rules; tests/test_admin.py
// test_profile_default_model_and_password; tests/test_access.py test_admins_manage_accounts).

import { expect, test } from "vitest";
import {
  PASSWORD,
  adminOn,
  blackbox,
  browserOn,
  confirmedAccount,
  describeOn,
  invitedAccount,
  uniqueEmail,
} from "../../src/context.ts";
import { mailsTo, tokenIn, waitForMail } from "../../src/mail.ts";

const NEW_PASSWORD = "a brand new passphrase";

describeOn("any", "reset links that are not valid", (server) => {
  test("a made-up reset link is refused", async () => {
    const reset = await browserOn(server).post("/api/auth/reset", { token: "made-up", password: NEW_PASSWORD });
    expect(reset.status).toBe(400);
    expect(reset.detail).toBe("this reset link is not valid (any more)");
  });

  test("a weak new password is refused before the link is looked at", async () => {
    const reset = await browserOn(server).post("/api/auth/reset", { token: "made-up", password: "short" });
    expect(reset.status).toBe(422);
    expect(reset.detail).toBe("password: use at least 10 characters");
  });
});

describeOn("open", "forgotten passwords", (server) => {
  test("the mailed link sets a new password, signs in, works once and ends the other sessions", async () => {
    const account = await confirmedAccount(server, "forgetful");
    const browser = browserOn(server);
    const forgot = await browser.post("/api/auth/forgot", { email: account.email.toUpperCase() });
    expect(forgot.status).toBe(202);
    expect(forgot.json()).toEqual({ ok: true });
    const [mail] = await waitForMail(blackbox().mailUrl, account.email, "Reset your Forge password");
    expect(mail!.text).toContain("within 2 hours");
    const token = tokenIn(mail!, "reset");
    const reset = await browser.post("/api/auth/reset", { token, password: NEW_PASSWORD });
    expect(reset.status, reset.text).toBe(200);
    expect(reset.json().email).toBe(account.email);
    expect((await browser.get("/api/me")).status).toBe(200);
    expect((await browser.post("/api/auth/reset", { token, password: NEW_PASSWORD })).status).toBe(400);
    expect((await account.browser.get("/api/me")).status).toBe(401); // the old session ended
    const old = await browserOn(server).post("/api/auth/login", { email: account.email, password: PASSWORD });
    expect(old.status).toBe(401);
    const renewed = await browserOn(server).post("/api/auth/login", { email: account.email, password: NEW_PASSWORD });
    expect(renewed.status).toBe(200);
  });

  test("an unknown address gets the same answer and no mail", async () => {
    const email = uniqueEmail("ghost");
    const forgot = await browserOn(server).post("/api/auth/forgot", { email });
    expect(forgot.status).toBe(202);
    expect(forgot.json()).toEqual({ ok: true });
    await new Promise((resolve) => setTimeout(resolve, 500));
    expect(await mailsTo(blackbox().mailUrl, email)).toEqual([]);
  });

  test("a newer reset mail leaves the older links working; using one ends the others", async () => {
    const account = await confirmedAccount(server, "links");
    for (let n = 0; n < 3; n++) await browserOn(server).post("/api/auth/forgot", { email: account.email });
    const mails = await waitForMail(blackbox().mailUrl, account.email, "Reset your Forge password", { count: 3 });
    const [first, second, third] = mails.map((mail) => tokenIn(mail, "reset"));
    expect(new Set([first, second, third]).size).toBe(3);
    const used = await browserOn(server).post("/api/auth/reset", { token: first, password: NEW_PASSWORD });
    expect(used.status, used.text).toBe(200); // still valid although two more mails went out
    for (const token of [second, third]) {
      const ended = await browserOn(server).post("/api/auth/reset", { token, password: "the thief's password" });
      expect(ended.status).toBe(400);
      expect(ended.detail).toBe("this reset link is not valid (any more)");
    }
    const login = await browserOn(server).post("/api/auth/login", { email: account.email, password: NEW_PASSWORD });
    expect(login.status).toBe(200);
  });

  test("changing the password ends the open reset links", async () => {
    const account = await confirmedAccount(server, "changer");
    await browserOn(server).post("/api/auth/forgot", { email: account.email });
    const [mail] = await waitForMail(blackbox().mailUrl, account.email, "Reset your Forge password");
    const oldLink = tokenIn(mail!, "reset");
    const changed = await account.browser.post("/api/me/password", { current: PASSWORD, new: "another long password" });
    expect(changed.status, changed.text).toBe(200);
    const stale = await browserOn(server).post("/api/auth/reset", { token: oldLink, password: "the thief's password" });
    expect(stale.status).toBe(400);
    const login = await browserOn(server).post("/api/auth/login", { email: account.email, password: "another long password" });
    expect(login.status).toBe(200); // the stale link changed nothing
  });
});

describeOn("invite", "changing one's password and admins' reset links", (server) => {
  test("the current password is needed; other sessions end, this one stays", async () => {
    const account = await invitedAccount(server, "ada");
    const elsewhere = browserOn(server);
    expect((await elsewhere.post("/api/auth/login", { email: account.email, password: PASSWORD })).status).toBe(200);
    const wrong = await account.browser.post("/api/me/password", { current: "not it at all", new: NEW_PASSWORD });
    expect(wrong.status).toBe(403);
    expect(wrong.detail).toBe("the current password is not right");
    const weak = await account.browser.post("/api/me/password", { current: PASSWORD, new: "short" });
    expect(weak.status).toBe(422);
    expect(weak.detail).toBe("password: use at least 10 characters");
    const changed = await account.browser.post("/api/me/password", { current: PASSWORD, new: NEW_PASSWORD });
    expect(changed.status).toBe(200);
    expect(changed.json()).toEqual({ ok: true });
    expect((await account.browser.get("/api/me")).status).toBe(200);
    expect((await elsewhere.get("/api/me")).status).toBe(401);
    const fresh = browserOn(server);
    expect((await fresh.post("/api/auth/login", { email: account.email, password: PASSWORD })).status).toBe(401);
    expect((await fresh.post("/api/auth/login", { email: account.email, password: NEW_PASSWORD })).status).toBe(200);
    expect((await fresh.get("/api/me")).json().has_password).toBe(true);
  });

  test("an admin's reset link sets a new password and signs in", async () => {
    const account = await invitedAccount(server, "owner");
    const admin = adminOn(server);
    const made = await admin.post(`/api/admin/users/${account.id}/reset-link`);
    expect(made.status).toBe(200);
    const link = String(made.json().link);
    expect(link).toContain("/reset#token=");
    expect((await admin.post("/api/admin/users/no-such-user/reset-link")).status).toBe(404);
    const fresh = browserOn(server);
    const reset = await fresh.post("/api/auth/reset", { token: link.split("#token=")[1], password: "a fresh passphrase here" });
    expect(reset.status).toBe(200);
    expect((await fresh.get("/api/me")).json().id).toBe(account.id);
    expect((await account.browser.get("/api/me")).status).toBe(401);
    const entries = (await admin.get("/api/admin/audit?limit=1000")).json<
      { action: string; user_id: string | null; target: string }[]
    >();
    // The admin made the link for this account, and this account's password was reset with it.
    expect(entries.some((e) => e.action === "reset_link" && e.user_id === server.admin!.id && e.target === account.id)).toBe(true);
    expect(entries.some((e) => e.action === "password_reset" && e.user_id === account.id)).toBe(true);
  });

  test("forgetting a password does nothing visible when the server has no mail", async () => {
    const account = await invitedAccount(server, "nomail");
    const forgot = await browserOn(server).post("/api/auth/forgot", { email: account.email });
    expect(forgot.status).toBe(202);
    expect(forgot.json()).toEqual({ ok: true });
  });
});
