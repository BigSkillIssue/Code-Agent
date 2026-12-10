// Port of tests/test_app_checks.py::test_secret_patterns and the file-name rules of
// test_example_env_files_are_fine (src/forge/runtime/secret_scan.py): every pattern with a hit and a miss,
// the boundaries, one finding per line and pattern, and never the secret itself. The file walk is tested in
// @forge/local (packages/local/test/secret-scan.test.ts). Every case was checked against the Python module.
import { describe, expect, it } from "vitest";
import { scanText, secretFileFindings } from "../src/index.js";

const a = (n: number): string => "a".repeat(n);

/** The kinds scanText finds in one line. */
function kinds(line: string): string[] {
  return scanText("x", line).map((finding) => finding.kind);
}

describe("scanText", () => {
  it("finds the Python test's secrets and leaves the harmless lines alone", () => {
    // Python: test_secret_patterns, unchanged.
    const lines: Record<string, string> = {
      "-----BEGIN OPENSSH PRIVATE KEY-----": "a private key",
      "aws = 'AKIAIOSFODNN7EXAMPLE'": "an AWS access key",
      [`token: ghp_${a(36)}`]: "a GitHub token",
      "postgresql://app:hunter2secret@db.example.com/app": "a database URL with a password",
    };
    for (const [line, kind] of Object.entries(lines)) {
      expect(kinds(line), line).toEqual([kind]);
    }
    const harmless = [
      "postgresql://postgres:dev@localhost:5432/app",
      "postgresql://postgres:dev@db:5432/app",
      "risk-assessment and task-management",
      '"integrity": "sha512-abc"',
    ];
    for (const line of harmless) {
      expect(scanText("x", line), line).toEqual([]);
    }
  });

  const hits: [string, string, string[]][] = [
    [
      "a private key",
      "-----BEGIN RSA PRIVATE KEY-----",
      ["-----BEGIN PRIVATE KEY-----", "-----BEGIN ENCRYPTED PRIVATE KEY-----"],
    ],
    [
      "an AWS access key",
      "AKIAIOSFODNN7EXAMPLE",
      ["id=AKIAIOSFODNN7EXAMPLE;", "key_AKIAIOSFODNN7EXAMPLE_x"], // `_` is no letter or digit
    ],
    ["a Stripe live key", `sk_live_${"4eC39HqLyjWDarjt"}`, [`rk_live_${"4eC39HqLyjWDarjtT1zdp7dc"}`]],
    ["a Stripe test key", `key: sk_test_${"4eC39HqLyjWDarjt"}`, []],
    ["a Stripe webhook secret", `whsec_${"A1".repeat(10)}`, []],
    [
      "a GitHub token",
      `gho_${a(36)}`,
      [`ghu_${a(36)}`, `ghs_${a(36)}`, `ghr_${a(36)}`, `github_pat_${"a_".repeat(25)}`],
    ],
    ["a Slack token", "xoxb-1234567890", ["xoxp-12-34-56-ab"]],
    ["a Google API key", `AIza${"B".repeat(35)}`, []],
    ["an Anthropic API key", `sk-ant-${"x".repeat(20)}`, []],
    ["an OpenAI API key", `sk-${"Z".repeat(40)}`, [`OPENAI_API_KEY=sk-proj-${"Z".repeat(40)}`]],
    [
      "a database URL with a password",
      "postgres://u:secret12@host:5432/x",
      [
        "mysql://root:rootpass@mysql.internal/db",
        "mongodb+srv://u:pass123456@cluster0.example.net",
        "MONGODB://u:pass123456@cluster0.example.net", // the scheme is case-insensitive
        "postgresql://u:secret12@dbhost.example.com/app", // `db` only counts as a whole host name
        "postgresql://u:secret12@postgresql.example.com/app",
      ],
    ],
  ];
  for (const [kind, line, more] of hits) {
    it(`finds ${kind}`, () => {
      for (const sample of [line, ...more]) {
        expect(kinds(sample), sample).toEqual([kind]);
      }
    });
  }

  const misses: [string, string[]][] = [
    ["a private key", ["-----BEGIN PUBLIC KEY-----", "-----BEGIN CERTIFICATE-----"]],
    [
      "an AWS access key",
      [
        "XAKIAIOSFODNN7EXAMPLE", // a letter before it
        "AKIAIOSFODNN7EXAMPLEX", // a letter after it
        "AKIAIOSFODNN7EXAMPL", // 15 characters
        "AKIAiosfodnn7example", // lower case
      ],
    ],
    ["a Stripe live key", [`sk_live_${"4eC39HqLyjWDarj"}`, `xsk_live_${"4eC39HqLyjWDarjt"}`]],
    ["a Stripe test key", [`sk_test_${"4eC39HqLyjWDarj"}`]],
    ["a Stripe webhook secret", [`whsec_${"A".repeat(19)}`]],
    ["a GitHub token", [`ghp_${a(35)}`, `ghx_${a(36)}`, `xghp_${a(36)}`, `github_pat_${a(49)}`]],
    ["a Slack token", ["xoxb-123456789", "xoxc-1234567890"]],
    ["a Google API key", [`AIza${"B".repeat(34)}`]],
    ["an Anthropic API key", [`sk-ant-${"x".repeat(19)}`]],
    ["an OpenAI API key", [`sk-${"Z".repeat(39)}`, `x-sk-${"Z".repeat(40)}`, `ask-${"Z".repeat(40)}`]],
    [
      "a database URL with a password",
      [
        "postgresql://postgres:devsecret@localhost:5432/app",
        "postgresql://postgres:devsecret@127.0.0.1:5432/app",
        "postgresql://postgres:devsecret@db:5432/app",
        "postgresql://postgres:devsecret@db/app",
        "postgresql://postgres:devsecret@postgres:5432/app",
        "postgresql://postgres:devsecret@postgres/app",
        "postgresql://u:abcde@prod.example.com/app", // a password under 6 characters
        "postgresql://app@prod.example.com/app", // no password
        "https://user:password123@example.com/", // not a database
      ],
    ],
  ];
  for (const [kind, samples] of misses) {
    it(`does not mistake near misses for ${kind}`, () => {
      for (const sample of samples) {
        expect(scanText("x", sample), sample).toEqual([]);
      }
    });
  }

  it("counts lines from 1 across \\n, \\r\\n and \\r and names the file", () => {
    const text = "first\r\nsecond\rAKIAIOSFODNN7EXAMPLE\nfourth\n";
    expect(scanText("src/config.py", text)).toEqual([
      { path: "src/config.py", line: 3, kind: "an AWS access key" },
    ]);
    expect(scanText("x", "")).toEqual([]);
  });

  it("reports one finding per line and pattern, in pattern order", () => {
    const twice = "AKIAIOSFODNN7EXAMPLE AKIAIOSFODNN7EXAMPLF";
    expect(scanText("x", twice)).toEqual([{ path: "x", line: 1, kind: "an AWS access key" }]);
    const mixed = `ghp_${a(36)} and AKIAIOSFODNN7EXAMPLE`;
    expect(kinds(mixed)).toEqual(["an AWS access key", "a GitHub token"]);
    const lines = `AKIAIOSFODNN7EXAMPLE\nnothing\nAKIAIOSFODNN7EXAMPLE`;
    expect(scanText("x", lines).map((finding) => finding.line)).toEqual([1, 3]);
  });

  it("reports a long Anthropic key as an OpenAI key too, as Python does", () => {
    // `sk-ant-...` with 40 or more characters after `sk-` also matches the OpenAI pattern.
    expect(kinds(`sk-ant-api03-${"A".repeat(90)}`)).toEqual(["an Anthropic API key", "an OpenAI API key"]);
  });

  it("scans a 1 MB line of database URL prefixes in linear time", { timeout: 10_000 }, () => {
    // Review round 1: the database URL pattern backtracked quadratically (about a minute for 1 MB). A
    // 150 KB line first, so a quadratic pattern fails in about a second instead of blocking for a minute.
    const timed = (line: string): number => {
      const started = performance.now();
      expect(scanText("x", line)).toEqual([]);
      return performance.now() - started;
    };
    expect(timed("postgres://a:bbbbbb".repeat(8000))).toBeLessThan(150);
    expect(timed("postgres://a:bbbbbb".repeat(52_000))).toBeLessThan(1000); // 988 000 bytes, under the limit
    expect(timed(`postgres://a:${"b".repeat(999_000)}`)).toBeLessThan(1000);
    // A real one at the end of such a line is still found.
    const tail = `${"postgres://a:bbbbbb".repeat(52_000)} postgresql://app:hunter2secret@db.example.com/app`;
    expect(kinds(tail)).toEqual(["a database URL with a password"]);
  });

  it("never includes the secret in a finding", () => {
    const secrets = [
      `sk_live_${"4eC39HqLyjWDarjtT1zdp7dc"}`,
      "AKIAIOSFODNN7EXAMPLE",
      "postgresql://app:hunter2secret@db.example.com/app",
    ];
    const findings = scanText("billing.py", secrets.map((secret) => `KEY = "${secret}"`).join("\n"));
    expect(findings).toHaveLength(3);
    const dumped = JSON.stringify(findings);
    for (const secret of [...secrets, "hunter2secret"]) {
      expect(dumped).not.toContain(secret);
    }
    for (const finding of findings) {
      expect(Object.keys(finding).sort()).toEqual(["kind", "line", "path"]);
    }
  });
});

describe("secretFileFindings", () => {
  const named: [string, string[]][] = [
    [".env", ["an environment file"]],
    [".env.local", ["an environment file"]],
    [".env.production", ["an environment file"]],
    ["deploy.pem", ["a key or certificate file"]],
    ["server.key", ["a key or certificate file"]],
    ["AuthKey.p8", ["a key or certificate file"]],
    ["cert.p12", ["a key or certificate file"]],
    ["cert.pfx", ["a key or certificate file"]],
    ["id_rsa", ["an SSH private key"]],
    ["id_ecdsa", ["an SSH private key"]],
    ["id_ed25519", ["an SSH private key"]],
    [".env.key", ["an environment file", "a key or certificate file"]], // both rules, in rule order
  ];
  for (const [name, expected] of named) {
    it(`flags ${name}`, () => {
      expect(secretFileFindings(`config/${name}`, name)).toEqual(
        expected.map((kind) => ({ path: `config/${name}`, line: 0, kind })),
      );
    });
  }

  it("treats example env files and look-alikes as safe", () => {
    // Python: test_example_env_files_are_fine (.env.example), plus the other safe names and near misses.
    const safe = [
      ".env.example",
      ".env.sample",
      ".env.template",
      ".envrc",
      "env",
      "x.env",
      ".env.",
      "a.pem.bak",
      "monkey",
      "a.keystore",
      "id_rsa.pub",
      "id_dsa",
      "README.md",
    ];
    for (const name of safe) {
      expect(secretFileFindings(name, name), name).toEqual([]);
    }
  });

  it("matches the name, not the folder", () => {
    expect(secretFileFindings(".env/readme.txt", "readme.txt")).toEqual([]);
    expect(secretFileFindings("keys.pem/notes.txt", "notes.txt")).toEqual([]);
  });
});
