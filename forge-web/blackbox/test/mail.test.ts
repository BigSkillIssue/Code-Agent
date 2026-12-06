// The suite's mail parser, before the auth tests read links from it: a single text part as
// Python's email package sends it, and multipart/alternative with quoted-printable text and
// base64 HTML as nodemailer sends it.

import { describe, expect, test } from "vitest";
import { parseMail, tokenIn } from "../src/mail.ts";

const LINK = "http://127.0.0.1:41234/verify#token=Abc_def-123456789012345678901234567890123";

describe("the suite's mail parser", () => {
  test("reads a single 7bit text part", () => {
    const raw = [
      "Subject: Confirm your email",
      "Content-Type: text/plain; charset=\"utf-8\"",
      "Content-Transfer-Encoding: 7bit",
      "",
      "Open this link to confirm your address:",
      "",
      LINK,
      "",
    ].join("\r\n");
    const mail = parseMail("forge@x", ["ada@example.com"], raw);
    expect(mail.subject).toBe("Confirm your email");
    expect(tokenIn(mail, "verify")).toBe("Abc_def-123456789012345678901234567890123");
  });

  test("reads multipart/alternative with quoted-printable text, base64 HTML and an encoded subject", () => {
    const qp = `Open this link: http://127.0.0.1:41234/verify#token=3DAbc_def-12345678901234=\r\n567890123456789012345678901234 =E2=80=94 thanks`;
    const html = Buffer.from(`<p><a href="${LINK}">confirm</a></p>`).toString("base64");
    const raw = [
      "Subject: =?UTF-8?Q?Confirm_your_email_=E2=80=94_Forge?=",
      'Content-Type: multipart/alternative; boundary="--_NmP-1234"',
      "MIME-Version: 1.0",
      "",
      "----_NmP-1234",
      "Content-Type: text/plain; charset=utf-8",
      "Content-Transfer-Encoding: quoted-printable",
      "",
      qp,
      "----_NmP-1234",
      "Content-Type: text/html; charset=utf-8",
      "Content-Transfer-Encoding: base64",
      "",
      html,
      "----_NmP-1234--",
      "",
    ].join("\r\n");
    const mail = parseMail("forge@x", ["ada@example.com"], raw);
    expect(mail.subject).toBe("Confirm your email — Forge");
    expect(mail.text).toContain("— thanks");
    expect(tokenIn(mail, "verify")).toBe("Abc_def-12345678901234567890123456789012345678901234");
  });

  test("falls back to the HTML part when there is no text part", () => {
    const raw = [
      "Subject: =?utf-8?B?UmVzZXQgeW91ciBGb3JnZSBwYXNzd29yZA==?=",
      'Content-Type: multipart/alternative; boundary="b1"',
      "",
      "--b1",
      "Content-Type: text/html; charset=utf-8",
      "Content-Transfer-Encoding: base64",
      "",
      Buffer.from(`<a href="${LINK.replace("verify", "reset")}">reset</a>`).toString("base64"),
      "--b1--",
    ].join("\r\n");
    const mail = parseMail("forge@x", ["ada@example.com"], raw);
    expect(mail.subject).toBe("Reset your Forge password");
    expect(tokenIn(mail, "reset")).toBe("Abc_def-123456789012345678901234567890123");
  });
});
