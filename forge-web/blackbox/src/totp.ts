// Time-based one-time passwords (RFC 6238) as an authenticator app makes them, so the suite can
// sign in with a second factor. Self-tested against contracts/vectors/totp.json and RFC 6238.

import { createHmac } from "node:crypto";

const BASE32 = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";

export type Algorithm = "sha1" | "sha256" | "sha512";

export interface TotpOptions {
  digits?: number;
  step?: number;
  algorithm?: Algorithm;
}

/** The raw key of a base32 secret (spaces, case and padding do not matter). */
export function base32Decode(secret: string): Buffer {
  const text = secret.replace(/[\s=]/g, "").toUpperCase();
  const bytes: number[] = [];
  let bits = 0;
  let value = 0;
  for (const char of text) {
    const index = BASE32.indexOf(char);
    if (index < 0) throw new Error(`not base32: ${char}`);
    value = (value << 5) | index;
    bits += 5;
    if (bits >= 8) {
      bits -= 8;
      bytes.push((value >>> bits) & 0xff);
    }
  }
  return Buffer.from(bytes);
}

/** The HOTP code of `counter` (RFC 4226 dynamic truncation). */
export function hotp(key: Buffer, counter: bigint, digits = 6, algorithm: Algorithm = "sha1"): string {
  const message = Buffer.alloc(8);
  message.writeBigUInt64BE(counter);
  const digest = createHmac(algorithm, key).update(message).digest();
  const offset = (digest[digest.length - 1] ?? 0) & 0x0f;
  const number = digest.readUInt32BE(offset) & 0x7fffffff;
  return String(number % 10 ** digits).padStart(digits, "0");
}

/** The code of a raw key for time `at` (seconds since 1970). */
export function totpFromKey(key: Buffer, at: number, options: TotpOptions = {}): string {
  const step = options.step ?? 30;
  return hotp(key, BigInt(Math.floor(at / step)), options.digits ?? 6, options.algorithm ?? "sha1");
}

/** The six-digit code of a base32 secret, now or `offsetSeconds` later. */
export function totp(secret: string, offsetSeconds = 0): string {
  return totpFromKey(base32Decode(secret), Date.now() / 1000 + offsetSeconds);
}

/** A six-digit code that is surely wrong for this secret now (not one of the accepted steps). */
export function wrongCode(secret: string): string {
  const near = new Set([-60, -30, 0, 30, 60].map((offset) => totp(secret, offset)));
  for (let n = 0; ; n++) {
    const code = String(n).padStart(6, "0");
    if (!near.has(code)) return code;
  }
}
