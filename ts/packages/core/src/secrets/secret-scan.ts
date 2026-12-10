// Secrets written into a product's files (Python: runtime/secret_scan.py): keys, tokens and private key
// files that belong in Forge Web's vault, not in the repository. Pure text rules; reading the files is
// @forge/local's `scanSecrets`. Findings name the file, the line and the kind, never the secret itself.

/** One secret: where it is and what kind it is. */
export interface SecretFinding {
  /** Relative to the project, with `/`. */
  readonly path: string;
  /** 0 for a whole file. */
  readonly line: number;
  readonly kind: string;
}

/** Files bigger than this are checked by name only. */
export const SECRET_MAX_BYTES = 1_000_000;

/** Lockfiles are full of hashes that look like keys, so only their names are checked. */
export const SECRET_LOCKFILES: ReadonlySet<string> = new Set([
  "uv.lock",
  "package-lock.json",
  "poetry.lock",
  "yarn.lock",
]);

const SECRET_FILES: readonly (readonly [RegExp, string])[] = [
  [/^\.env(\..+)?$/, "an environment file"],
  [/\.(pem|p8|p12|pfx|key)$/, "a key or certificate file"],
  [/^id_(rsa|ecdsa|ed25519)$/, "an SSH private key"],
];

const SAFE_FILES = /^\.env\.(example|sample|template)$/;

// A URL with a real password; local development databases (localhost, compose's db) are fine. Python's
// inline `(?i)` is the `i` flag here. Python's form `scheme://user:password{6,}@` backtracks quadratically on a
// long line without `@` (about a minute for 1 MB). The same matches, anchored at the `@` with the rest as a
// lookbehind, cost linear time: the password cannot hold `@` or a space, so each `@` is checked once.
const DATABASE_URL =
  /(?<=(?:postgres(?:ql)?|mysql|mongodb(?:\+srv)?):\/\/[^:/\s]+:[^@\s]{6,})@(?!localhost|127\.0\.0\.1|db[:/]|postgres[:/])/i;

const PATTERNS: readonly (readonly [RegExp, string])[] = [
  [/-----BEGIN (?:[A-Z]+ )?PRIVATE KEY-----/, "a private key"],
  [/(?<![A-Za-z0-9])AKIA[0-9A-Z]{16}(?![A-Za-z0-9])/, "an AWS access key"],
  [/(?<![A-Za-z0-9])[sr]k_live_[0-9A-Za-z]{16,}/, "a Stripe live key"],
  [/(?<![A-Za-z0-9])sk_test_[0-9A-Za-z]{16,}/, "a Stripe test key"],
  [/(?<![A-Za-z0-9])whsec_[0-9A-Za-z]{20,}/, "a Stripe webhook secret"],
  [/(?<![A-Za-z0-9])gh[pousr]_[A-Za-z0-9]{36,}/, "a GitHub token"],
  [/(?<![A-Za-z0-9])github_pat_[A-Za-z0-9_]{50,}/, "a GitHub token"],
  [/(?<![A-Za-z0-9])xox[abprs]-[A-Za-z0-9-]{10,}/, "a Slack token"],
  [/(?<![A-Za-z0-9])AIza[0-9A-Za-z_-]{35}/, "a Google API key"],
  [/(?<![A-Za-z0-9])sk-ant-[A-Za-z0-9_-]{20,}/, "an Anthropic API key"],
  [/(?<![A-Za-z0-9-])sk-(?:proj-)?[A-Za-z0-9_-]{40,}/, "an OpenAI API key"],
  [DATABASE_URL, "a database URL with a password"],
];

// Python's str.splitlines() line ends ("\r\n" counts as one); a final line end adds no line.
const ENDS = "\\n\\r\\v\\f\\x1c-\\x1e\\x85\\u2028\\u2029";
const LINE = new RegExp(`([^${ENDS}]*)(?:\\r\\n|[${ENDS}]|$)`, "g");

/** The lines of a text without their ends, as Python's `str.splitlines()`. */
function splitLines(text: string): string[] {
  const lines: string[] = [];
  for (const match of text.matchAll(LINE)) {
    if (match[0] === "") {
      break; // the empty match at the very end
    }
    lines.push(match[1] ?? "");
  }
  return lines;
}

/** Findings for a file that is a secret by its name (`.env`, `*.pem`, `id_rsa`); `.env.example` is safe. */
export function secretFileFindings(rel: string, name: string): SecretFinding[] {
  if (SAFE_FILES.test(name)) {
    return [];
  }
  return SECRET_FILES.filter(([pattern]) => pattern.test(name)).map(([, kind]) => ({
    path: rel,
    line: 0,
    kind,
  }));
}

/** Secrets in one file's text: one finding per line and pattern, lines counted from 1, in pattern order. */
export function scanText(rel: string, text: string): SecretFinding[] {
  const findings: SecretFinding[] = [];
  splitLines(text).forEach((line, index) => {
    for (const [pattern, kind] of PATTERNS) {
      if (pattern.test(line)) {
        findings.push({ path: rel, line: index + 1, kind });
      }
    }
  });
  return findings;
}
