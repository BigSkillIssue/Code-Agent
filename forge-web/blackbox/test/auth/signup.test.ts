// Signing up in each sign-up mode, confirming the address from the mail, invites and approvals
// (Python: tests/test_auth.py test_invite_only_sign_up, test_approval_mode_waits_for_an_admin,
// test_open_mode_with_allowed_domains, test_an_email_link_confirms_but_does_not_sign_in;
// tests/test_access.py test_admins_manage_accounts (approve), test_admins_invite_and_withdraw).

import { expect, test } from "vitest";
import {
  PASSWORD,
  adminOn,
  blackbox,
  browserOn,
  describeOn,
  uniqueEmail,
} from "../../src/context.ts";
import { mailsTo, tokenIn, waitForMail } from "../../src/mail.ts";

describeOn("any", "one-time links that are not valid", (server) => {
  test("a made-up confirmation link and invite are refused", async () => {
    const browser = browserOn(server);
    const verify = await browser.post("/api/auth/verify", { token: "made-up" });
    expect(verify.status).toBe(400);
    expect(verify.detail).toBe("this link is not valid (any more)");
    const invite = await browser.get("/api/auth/invite/made-up");
    expect(invite.status).toBe(404);
    expect(invite.detail).toBe("this invite is not valid (any more)");
  });
});

describeOn("open", "open sign-up with mail", (server) => {
  test("a new account waits for its address; the mail's link confirms it but signs nobody in", async () => {
    const browser = browserOn(server);
    const email = uniqueEmail("ada");
    const signup = await browser.post("/api/auth/signup", { email: email.toUpperCase(), password: PASSWORD, name: "Ada" });
    expect(signup.status, signup.text).toBe(201);
    expect(signup.json()).toMatchObject({ email, name: "Ada", status: "unverified", role: "member" });
    expect(signup.cookie("forge_session")).toBeUndefined(); // no session before the address is confirmed
    expect((await browser.get("/api/me")).status).toBe(401);
    const early = await browser.post("/api/auth/login", { email, password: PASSWORD });
    expect(early.status).toBe(403);
    expect(early.detail).toBe("please confirm your email address first (see the mail we sent)");

    const [mail] = await waitForMail(blackbox().mailUrl, email, "Confirm your email");
    expect(mail!.from).toBe("forge@blackbox.test");
    expect(mail!.text).toContain(`${server.url}/verify#token=`);
    const token = tokenIn(mail!, "verify");
    const clicker = browserOn(server); // whoever clicks the link proves the mailbox, not the password
    const confirmed = await clicker.post("/api/auth/verify", { token });
    expect(confirmed.status, confirmed.text).toBe(200);
    expect(confirmed.json()).toMatchObject({ email, status: "active" });
    expect(confirmed.cookie("forge_session")).toBeUndefined();
    expect((await clicker.get("/api/me")).status).toBe(401);
    const again = await clicker.post("/api/auth/verify", { token });
    expect(again.status).toBe(400); // once only

    const login = await browser.post("/api/auth/login", { email, password: PASSWORD });
    expect(login.status, login.text).toBe(200);
    expect((await browser.get("/api/me")).json().email).toBe(email);
  });

  test("other domains may not sign up, and an address signs up once", async () => {
    const browser = browserOn(server);
    const outside = await browser.post("/api/auth/signup", { email: uniqueEmail("dan", "other.org"), password: PASSWORD });
    expect(outside.status).toBe(403);
    expect(outside.detail).toBe("this email domain may not sign up here");
    const email = uniqueEmail("dan");
    expect((await browser.post("/api/auth/signup", { email, password: PASSWORD })).status).toBe(201);
    const twice = await browser.post("/api/auth/signup", { email, password: PASSWORD });
    expect(twice.status).toBe(409);
    expect(twice.detail).toBe("an account with this email exists already");
  });

  test("weak passwords and bad addresses are refused", async () => {
    const browser = browserOn(server);
    const weak = await browser.post("/api/auth/signup", { email: uniqueEmail("weak"), password: "short" });
    expect(weak.status).toBe(422);
    expect(weak.detail).toBe("password: use at least 10 characters");
    const bad = await browser.post("/api/auth/signup", { email: "not-an-email", password: PASSWORD });
    expect(bad.status).toBe(422);
    expect(bad.detail).toBe("that does not look like an email address");
    const long = await browser.post("/api/auth/signup", { email: uniqueEmail("long"), password: "x1".repeat(129) });
    expect(long.status).toBe(422); // over 256 characters
  });
});

describeOn("https", "open sign-up without mail", (server) => {
  test("nobody can confirm the address, so an admin decides", async () => {
    const browser = browserOn(server);
    const email = uniqueEmail("dan");
    const signup = await browser.post("/api/auth/signup", { email, password: PASSWORD });
    expect(signup.status).toBe(201);
    expect(signup.json().status).toBe("pending");
    const login = await browser.post("/api/auth/login", { email, password: PASSWORD });
    expect(login.status).toBe(403);
    expect(login.detail).toBe("your account is waiting for an admin to approve it");
  });
});

describeOn("approval", "sign-up with approval", (server) => {
  test("a new account waits for an admin, who approves it once", async () => {
    const browser = browserOn(server);
    const email = uniqueEmail("carl");
    const signed = await browser.post("/api/auth/signup", { email, password: PASSWORD });
    expect(signed.status).toBe(201);
    expect(signed.json().status).toBe("pending");
    expect(signed.cookie("forge_session")).toBeUndefined();
    const early = await browser.post("/api/auth/login", { email, password: PASSWORD });
    expect(early.status).toBe(403);
    expect(early.detail).toContain("approve");
    const admin = adminOn(server);
    const approved = await admin.post(`/api/admin/users/${signed.json().id}/approve`);
    expect(approved.status, approved.text).toBe(200);
    expect(approved.json().status).toBe("active");
    expect((await admin.post(`/api/admin/users/${signed.json().id}/approve`)).status).toBe(404);
    const login = await browser.post("/api/auth/login", { email, password: PASSWORD });
    expect(login.status).toBe(200);
  });

  test("the server keeps at least one active admin", async () => {
    const admin = adminOn(server);
    const demote = await admin.patch(`/api/admin/users/${server.admin!.id}`, { role: "member" });
    expect(demote.status).toBe(409);
    expect(demote.detail).toBe("the server needs at least one active admin");
    const disable = await admin.patch(`/api/admin/users/${server.admin!.id}`, { status: "disabled" });
    expect(disable.status).toBe(409);
    expect((await admin.get("/api/me")).json().role).toBe("admin");
  });
});

describeOn("invite", "invite-only sign-up", (server) => {
  test("strangers need an invite; an invite names one address and works once", async () => {
    const stranger = browserOn(server);
    const email = uniqueEmail("bob");
    const alone = await stranger.post("/api/auth/signup", { email, password: PASSWORD });
    expect(alone.status).toBe(403);
    expect(alone.detail).toBe("signing up needs an invite from an admin");
    const created = await adminOn(server).post("/api/admin/invites", { email: email.toUpperCase() });
    expect(created.status).toBe(201);
    expect(created.json().link).toContain("/signup#token=");
    const token = String(created.json().link).split("#token=")[1]!;
    const info = await stranger.get(`/api/auth/invite/${token}`);
    expect(info.status).toBe(200);
    expect(info.json()).toEqual({ email, role: "member" });
    const other = await stranger.post("/api/auth/signup", { email: uniqueEmail("eve"), password: PASSWORD, invite: token });
    expect(other.status).toBe(403); // the invite names someone else
    expect(other.detail).toBe("this invite is not valid for this email");
    const joined = await stranger.post("/api/auth/signup", { email, password: PASSWORD, invite: token });
    expect(joined.status, joined.text).toBe(201); // the wrong address did not use it up
    expect(joined.json().status).toBe("active");
    expect((await stranger.get("/api/me")).json().email).toBe(email);
    const reuse = await browserOn(server).post("/api/auth/signup", { email: uniqueEmail("x"), password: PASSWORD, invite: token });
    expect(reuse.status).toBe(403); // used up
    expect((await stranger.get(`/api/auth/invite/${token}`)).status).toBe(404);
    expect(await mailsTo(blackbox().mailUrl, email)).toEqual([]); // this server has no mail
  });

  test("an invite gives its role; a withdrawn invite is gone", async () => {
    const admin = adminOn(server);
    const email = uniqueEmail("boss");
    const created = await admin.post("/api/admin/invites", { email, role: "admin" });
    const token = String(created.json().link).split("#token=")[1]!;
    const listed = (await admin.get("/api/admin/invites")).json<{ id: string; email: string }[]>();
    const mine = listed.find((invite) => invite.email === email);
    expect(mine).toBeDefined();
    expect(JSON.stringify(listed)).not.toContain(token); // only a short id of the hash
    const joined = await browserOn(server).post("/api/auth/signup", { email, password: PASSWORD, invite: token });
    expect(joined.json().role).toBe("admin");

    const withdrawnEmail = uniqueEmail("guest");
    const second = await admin.post("/api/admin/invites", { email: withdrawnEmail });
    const secondToken = String(second.json().link).split("#token=")[1]!;
    const entry = (await admin.get("/api/admin/invites")).json<{ id: string; email: string }[]>()
      .find((invite) => invite.email === withdrawnEmail)!;
    expect((await admin.delete("/api/admin/invites/abc")).status).toBe(404);
    expect((await admin.delete(`/api/admin/invites/${entry.id}`)).status).toBe(204);
    expect((await browserOn(server).get(`/api/auth/invite/${secondToken}`)).status).toBe(404);
  });
});
