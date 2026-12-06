// The suite's own TOTP helper, checked against the vectors exported from the Python server
// (contracts/vectors/totp.json) and RFC 6238 appendix B, before the auth tests rely on it.

import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, test } from "vitest";
import { base32Decode, totpFromKey, type Algorithm } from "../src/totp.ts";

interface Vectors {
  secret_base32: string;
  digits: number;
  step_seconds: number;
  codes: { time: number; code: string }[];
}

const vectors = JSON.parse(
  readFileSync(resolve(import.meta.dirname, "..", "..", "contracts", "vectors", "totp.json"), "utf8"),
) as Vectors;

const RFC_KEYS: Record<Algorithm, Buffer> = {
  sha1: Buffer.from("12345678901234567890"),
  sha256: Buffer.from("12345678901234567890123456789012"),
  sha512: Buffer.from("1234567890123456789012345678901234567890123456789012345678901234"),
};
const RFC_VECTORS: [number, string, string, string][] = [
  [59, "94287082", "46119246", "90693936"],
  [1111111109, "07081804", "68084774", "25091201"],
  [1111111111, "14050471", "67062674", "99943326"],
  [1234567890, "89005924", "91819424", "93441116"],
  [2000000000, "69279037", "90698825", "38618901"],
  [20000000000, "65353130", "77737706", "47863826"],
];

describe("the suite's TOTP helper", () => {
  test("matches the contract vectors", () => {
    const key = base32Decode(vectors.secret_base32);
    for (const { time, code } of vectors.codes) {
      expect(totpFromKey(key, time, { digits: vectors.digits, step: vectors.step_seconds })).toBe(code);
    }
  });

  test("matches RFC 6238 appendix B", () => {
    for (const [at, ...codes] of RFC_VECTORS) {
      (["sha1", "sha256", "sha512"] as const).forEach((algorithm, index) => {
        expect(totpFromKey(RFC_KEYS[algorithm], at, { digits: 8, algorithm })).toBe(codes[index]);
      });
    }
  });

  test("reads base32 with spaces, lower case and padding", () => {
    expect(base32Decode("gezd gnbv gy3t qojq====").toString()).toBe("1234567890");
  });
});
