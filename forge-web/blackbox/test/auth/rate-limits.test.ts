// Rate limits on sign-in, sign-up, reset mails and second-factor codes
// (Python: tests/test_auth.py test_sign_in_sign_out_and_rate_limit; the limits of
// forge_web/auth/ratelimit.py AuthLimits as they show from outside: login 10 per address and
// 30 per client address in 15 minutes, sign-up 10 per client address an hour, reset mails 3 per
// address an hour, two-factor codes 10 per account in 15 minutes). Every browser has its own
// client address, so the limits of one test do not reach another.

import { expect, test } from "vitest";
import { Browser, randomIp } from "../../src/client.ts";
import {
  PASSWORD,
  blackbox,
  browserOn,
  confirmedAccount,
  describeOn,
  invitedAccount,
  uniqueEmail,
} from "../../src/context.ts";
import { mailsTo, waitForMail } from "../../src/mail.ts";
import { totp, wrongCode } from "../../src/totp.ts";

const TOO_MANY = "too many attempts; try again later";

async function statuses(count: number, attempt: (n: number) => Promise<{ status: number }>): Promise<number[]> {
  const codes: number[] = [];
  for (let n = 0; n < count; n++) codes.push((await attempt(n)).status);
  return codes;
}

describeOn("invite", "sign-in limits", (server) => {
  test("ten tries per address, then 429 even with the right password and from elsewhere", async () => {
    const { email } = await invitedAccount(server, "target");
    const browser = browserOn(server);
    const bad = { email, password: "wrong password!" };
    const codes = await statuses(10, () => browser.post("/api/auth/login", bad));
    expect(codes).toEqual(Array(10).fill(401));
    const limited = await browser.post("/api/auth/login", bad);
    expect(limited.status).toBe(429);
    expect(limited.detail).toBe(TOO_MANY);
    expect((await browser.post("/api/auth/login", { email, password: PASSWORD })).status).toBe(429);
    const elsewhere = browserOn(server); // another client address: the address's limit still holds
    expect((await elsewhere.post("/api/auth/login", { email: email.toUpperCase(), password: PASSWORD })).status).toBe(429);
  });

  test("thirty tries per client address, whichever accounts they name", async () => {
    const ip = randomIp();
    const browser = browserOn(server, { ip });
    const codes = await statuses(30, () =>
      browser.post("/api/auth/login", { email: uniqueEmail("guess"), password: "wrong password!" }),
    );
    expect(codes).toEqual(Array(30).fill(401));
    const limited = await browser.post("/api/auth/login", { email: uniqueEmail("guess"), password: PASSWORD });
    expect(limited.status).toBe(429);
    expect(limited.detail).toBe(TOO_MANY);
    const sameAddress = new Browser(server.url, { ip }); // a new browser behind the same address
    const { email } = await invitedAccount(server, "innocent");
    expect((await sameAddress.post("/api/auth/login", { email, password: PASSWORD })).status).toBe(429);
    expect((await browserOn(server).post("/api/auth/login", { email, password: PASSWORD })).status).toBe(200);
  });
});

describeOn("open", "sign-up, mail and code limits", (server) => {
  test("ten sign-ups per client address an hour", async () => {
    const browser = browserOn(server);
    const codes = await statuses(10, () =>
      browser.post("/api/auth/signup", { email: uniqueEmail("many"), password: PASSWORD }),
    );
    expect(codes).toEqual(Array(10).fill(201));
    const limited = await browser.post("/api/auth/signup", { email: uniqueEmail("many"), password: PASSWORD });
    expect(limited.status).toBe(429);
    expect(limited.detail).toBe(TOO_MANY);
    const other = await browserOn(server).post("/api/auth/signup", { email: uniqueEmail("other"), password: PASSWORD });
    expect(other.status).toBe(201);
  });

  test("three reset mails per address an hour", async () => {
    const { email } = await confirmedAccount(server, "mailed");
    const codes = await statuses(3, () => browserOn(server).post("/api/auth/forgot", { email }));
    expect(codes).toEqual([202, 202, 202]);
    const limited = await browserOn(server).post("/api/auth/forgot", { email });
    expect(limited.status).toBe(429);
    expect(limited.detail).toBe(TOO_MANY);
    await waitForMail(blackbox().mailUrl, email, "Reset your Forge password", { count: 3 });
    await new Promise((resolve) => setTimeout(resolve, 300));
    const resets = (await mailsTo(blackbox().mailUrl, email)).filter((m) => m.subject.includes("Reset"));
    expect(resets).toHaveLength(3);
  });

  test("ten second-factor codes per account, then 429 even for the right code", async () => {
    const account = await confirmedAccount(server, "coded");
    const secret = String((await account.browser.post("/api/me/totp/setup")).json().secret);
    expect((await account.browser.post("/api/me/totp/enable", { code: totp(secret) })).status).toBe(200);
    const browser = browserOn(server);
    await browser.post("/api/auth/login", { email: account.email, password: PASSWORD });
    // Enabling used one of the ten; nine wrong codes use the rest.
    const codes = await statuses(9, () => browser.post("/api/auth/totp/verify", { code: wrongCode(secret) }));
    expect(codes).toEqual(Array(9).fill(401));
    const limited = await browser.post("/api/auth/totp/verify", { code: totp(secret, 30) });
    expect(limited.status).toBe(429);
    expect(limited.detail).toBe(TOO_MANY);
  });
});
