// Two-factor sign-in with an authenticator app's codes and recovery codes
// (Python: tests/test_totp.py — the server tests; the code helpers are ported in test/totp.test.ts).

import { expect, test } from "vitest";
import type { Browser } from "../../src/client.ts";
import {
  PASSWORD,
  blackbox,
  browserOn,
  confirmedAccount,
  describeOn,
  type Account,
} from "../../src/context.ts";
import { tokenIn, waitForMail } from "../../src/mail.ts";
import { totp, wrongCode } from "../../src/totp.ts";

/** Start the setup and turn two-factor on with the current code; returns the secret and codes. */
async function turnOn(browser: Browser): Promise<{ secret: string; firstCode: string; recovery: string[] }> {
  const setup = await browser.post("/api/me/totp/setup");
  expect(setup.status, setup.text).toBe(200);
  const secret = String(setup.json().secret);
  const firstCode = totp(secret);
  const enabled = await browser.post("/api/me/totp/enable", { code: firstCode });
  expect(enabled.status, enabled.text).toBe(200);
  return { secret, firstCode, recovery: enabled.json().recovery_codes };
}

describeOn("any", "a second factor without a password first", (server) => {
  test("a code alone signs nobody in", async () => {
    const answer = await browserOn(server).post("/api/auth/totp/verify", { code: "123456" });
    expect(answer.status).toBe(400);
    expect(answer.detail).toBe("sign in with your password or provider first");
  });

  test("a made-up pending sign-in cookie is not one", async () => {
    const browser = browserOn(server);
    browser.setCookie("forge_2fa", `someone.${Math.floor(Date.now() / 1000) + 300}.c2lnbmF0dXJl`, "/api/auth");
    expect((await browser.post("/api/auth/totp/verify", { code: "123456" })).status).toBe(400);
  });
});

describeOn("open", "two-factor sign-in", (server) => {
  test("setting it up, signing in with a code, and with each recovery code once", async () => {
    const account = await confirmedAccount(server, "ada");
    const browser = account.browser;
    const setup = await browser.post("/api/me/totp/setup");
    expect(setup.status).toBe(200);
    const secret = String(setup.json().secret);
    expect(secret).toMatch(/^[A-Z2-7]{32}$/);
    const uri = String(setup.json().uri);
    expect(uri.startsWith(`otpauth://totp/Forge:${encodeURIComponent(account.email)}?`)).toBe(true);
    expect(uri).toContain(`secret=${secret}`);
    expect(uri).toContain("issuer=Forge");
    const wrongEnable = await browser.post("/api/me/totp/enable", { code: wrongCode(secret) });
    expect(wrongEnable.status).toBe(400);
    expect(wrongEnable.detail).toBe("that code is not right; is the time on your phone right?");
    const firstCode = totp(secret);
    const enabled = await browser.post("/api/me/totp/enable", { code: firstCode });
    expect(enabled.status, enabled.text).toBe(200);
    const recovery: string[] = enabled.json().recovery_codes;
    expect(recovery).toHaveLength(10);
    expect(new Set(recovery).size).toBe(10);
    for (const code of recovery) expect(code).toMatch(/^[a-hjkmnp-z2-9]{4}(-[a-hjkmnp-z2-9]{4}){4}$/); // ~99 bits
    expect((await browser.get("/api/me")).json().totp_enabled).toBe(true);
    expect((await browser.post("/api/me/totp/setup")).status).toBe(409); // on already
    await browser.post("/api/auth/logout");

    const login = { email: account.email, password: PASSWORD };
    const first = await browser.post("/api/auth/login", login);
    expect(first.status).toBe(200);
    expect(first.json()).toEqual({ totp_required: true });
    expect(first.cookie("forge_session")).toBeUndefined();
    const pending = first.cookie("forge_2fa");
    expect(pending).toBeDefined();
    expect(pending!.attributes.httponly).toBe(true);
    expect(pending!.attributes.path).toBe("/api/auth");
    expect(pending!.attributes["max-age"]).toBe("300");
    expect(String(pending!.attributes.samesite).toLowerCase()).toBe("lax");
    expect((await browser.get("/api/me")).status).toBe(401); // no session yet
    const wrong = await browser.post("/api/auth/totp/verify", { code: wrongCode(secret) });
    expect(wrong.status).toBe(401);
    expect(wrong.detail).toBe("that code is not right");
    const replayed = await browser.post("/api/auth/totp/verify", { code: firstCode });
    expect(replayed.status).toBe(401); // that code was used to turn it on
    const stale = await browser.post("/api/auth/totp/verify", { code: totp(secret, -90) });
    expect(stale.status).toBe(401); // three steps old
    const signedIn = await browser.post("/api/auth/totp/verify", { code: totp(secret, 30) });
    expect(signedIn.status, signedIn.text).toBe(200);
    expect(signedIn.json().email).toBe(account.email);
    expect(signedIn.removes("forge_2fa", "/api/auth")).toBe(true); // the pending cookie goes
    expect((await browser.get("/api/me")).json().email).toBe(account.email);
    await browser.post("/api/auth/logout");

    await browser.post("/api/auth/login", login);
    const withRecovery = await browser.post("/api/auth/totp/verify", { code: recovery[0]!.toUpperCase().replace("-", " ") });
    expect(withRecovery.status).toBe(200); // case, spaces and dashes do not matter
    await browser.post("/api/auth/logout");
    await browser.post("/api/auth/login", login);
    const again = await browser.post("/api/auth/totp/verify", { code: recovery[0]! });
    expect(again.status).toBe(401); // each recovery code works once
    expect((await browser.post("/api/auth/totp/verify", { code: recovery[1]! })).status).toBe(200);
  });

  test("codes and cookies that are not ASCII are a plain no, never a server error (SEC-W7)", async () => {
    const account = await confirmedAccount(server, "unicode");
    const { recovery } = await turnOn(account.browser);
    const browser = browserOn(server);
    browser.setCookie("forge_2fa", `someone.${Math.floor(Date.now() / 1000) + 300}.${"é".repeat(43)}`, "/api/auth");
    const madeUp = await browser.post("/api/auth/totp/verify", { code: "123456" });
    expect(madeUp.status).toBe(400);
    expect(madeUp.detail).toBe("sign in with your password or provider first");
    browser.dropCookie("forge_2fa");
    expect((await browser.post("/api/auth/login", { email: account.email, password: PASSWORD })).status).toBe(200);
    const arabic = await browser.post("/api/auth/totp/verify", { code: "٢٨٧٠٨٢" });
    expect(arabic.status).toBe(401); // six digits, but not ASCII ones
    expect(arabic.detail).toBe("that code is not right");
    const spiked = `${recovery[0]!.slice(0, 1)}é${recovery[0]!.slice(1)}`;
    expect((await browser.post("/api/auth/totp/verify", { code: spiked })).status).toBe(401);
    const right = await browser.post("/api/auth/totp/verify", { code: recovery[0]! });
    expect(right.status).toBe(200); // the spiked code was refused, not taken for this one
  });

  test("turning it on signs out the other browsers", async () => {
    const account = await confirmedAccount(server, "careful");
    const other = browserOn(server);
    expect((await other.post("/api/auth/login", { email: account.email, password: PASSWORD })).status).toBe(200);
    await turnOn(account.browser);
    expect((await other.get("/api/me")).status).toBe(401); // maybe a stolen password
    expect((await account.browser.get("/api/me")).status).toBe(200);
  });

  test("it cannot be skipped, and turning it off needs a code", async () => {
    const account: Account = await confirmedAccount(server, "skipper");
    const { secret } = await turnOn(account.browser);
    const other = browserOn(server);
    expect((await other.post("/api/auth/totp/verify", { code: totp(secret, 30) })).status).toBe(400);
    const wrongPassword = await other.post("/api/auth/login", { email: account.email, password: "wrong one!" });
    expect(wrongPassword.status).toBe(401);
    expect(wrongPassword.cookie("forge_2fa")).toBeUndefined();
    expect((await other.post("/api/auth/totp/verify", { code: totp(secret, 30) })).status).toBe(400);
    const wrongOff = await account.browser.post("/api/me/totp/disable", { code: wrongCode(secret) });
    expect(wrongOff.status).toBe(400);
    expect(wrongOff.detail).toBe("that code is not right");
    const off = await account.browser.post("/api/me/totp/disable", { code: totp(secret, 30) });
    expect(off.status).toBe(200);
    expect(off.json()).toEqual({ totp_enabled: false });
    expect((await account.browser.get("/api/me")).json().totp_enabled).toBe(false);
    expect((await account.browser.post("/api/me/totp/disable", { code: "000000" })).status).toBe(409);
    const plain = await browserOn(server).post("/api/auth/login", { email: account.email, password: PASSWORD });
    expect(plain.status).toBe(200);
    expect(plain.json().email).toBe(account.email); // no code asked any more
  });

  test("turning it on needs the setup first", async () => {
    const account = await confirmedAccount(server, "hasty");
    const enable = await account.browser.post("/api/me/totp/enable", { code: "123456" });
    expect(enable.status).toBe(409);
    expect(enable.detail).toBe("start the setup first");
  });

  test("a password reset still asks for the second factor", async () => {
    const account = await confirmedAccount(server, "resetter");
    const { secret } = await turnOn(account.browser);
    const browser = browserOn(server);
    await browser.post("/api/auth/forgot", { email: account.email });
    const [mail] = await waitForMail(blackbox().mailUrl, account.email, "Reset your Forge password");
    const reset = await browser.post("/api/auth/reset", { token: tokenIn(mail!, "reset"), password: "a brand new passphrase" });
    expect(reset.status).toBe(200);
    expect(reset.json()).toEqual({ totp_required: true });
    expect((await browser.get("/api/me")).status).toBe(401);
    expect((await browser.post("/api/auth/totp/verify", { code: totp(secret, 30) })).status).toBe(200);
    expect((await browser.get("/api/me")).json().email).toBe(account.email);
  });
});
