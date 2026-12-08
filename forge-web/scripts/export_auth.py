"""Test vectors for passwords, access tokens, recovery codes and the second factor (argon2id,
SHA-256 token hashes, TOTP). Made with the product's own functions; only salts are fixed.

Where the product does something a port should not copy blindly, the vector says so in
`product_bug`: it records what the product does today, it does not paper over it.
"""

import base64
from typing import Any

from argon2 import extract_parameters
from argon2.low_level import Type, hash_secret
from export_common import prose

from forge_web.apple.workers import secret_hash as apple_secret_hash
from forge_web.auth import passwords, totp
from forge_web.auth.sessions import token_id
from forge_web.hosting import hosts, join

ARGON_PASSWORDS = [
    "correct horse battery staple",
    "pässwörd-🔑-0123456789",
    " leading and trailing ",
]


def salt(number: int) -> bytes:
    """A fake 16-byte salt."""
    return bytes([number] * 16)


def low_level(password: str, number: int, kind: Type, *, time_cost: int = 2) -> str:
    """A hash with other parameters or another argon2 variant, as an older database may hold."""
    secret, spice = password.encode(), salt(number)
    return hash_secret(secret, spice, time_cost, 19456, 1, 32, kind).decode()


def policy_cases() -> list[dict[str, Any]]:
    """Password length rules: counted in code points (Python len), not bytes or UTF-16 units."""
    samples = [
        "short",
        "aaaaaaaaaaaa",
        "a-fine-password-1",
        "x" * 257,
        "日本語字日本語字日本",  # 10 code points, 30 bytes: long enough
        "日本語字日本語字日",  # 9 code points: too short
        "éèêë" * 64,  # 256 code points, 512 bytes: the longest allowed
        "éèêë" * 64 + "é",  # 257
        "🔑🗝🔒🔓" * 64,  # 256 code points, 1024 bytes, 512 UTF-16 units: allowed
        "🔑🗝🔒🔓" * 64 + "🔑",  # 257 code points
    ]
    return [
        {
            "password": p,
            "problem": passwords.password_problem(p),
            "code_points": len(p),
            "utf8_bytes": len(p.encode()),
            "utf16_units": len(p.encode("utf-16-le")) // 2,
        }
        for p in samples
    ]


def argon2_vectors() -> dict[str, Any]:
    """argon2id.json: hashes with a fixed salt, and hashes to verify."""
    generated = []
    for number, password in enumerate(ARGON_PASSWORDS, start=1):
        hashed = passwords._hasher.hash(password, salt=salt(number))
        parameters = extract_parameters(hashed)
        generated.append(
            {
                "password": password,
                "salt_hex": salt(number).hex(),
                "hash": hashed,
                "time_cost": parameters.time_cost,
                "memory_cost_kib": parameters.memory_cost,
                "parallelism": parameters.parallelism,
                "hash_len": parameters.hash_len,
            }
        )
    older = low_level("an older password", 9, Type.ID)
    as_i = low_level("an argon2i password", 10, Type.I)
    as_d = low_level("an argon2d password", 11, Type.D)
    verify: list[dict[str, Any]] = [
        {"password": g["password"], "hash": g["hash"], "matches": True} for g in generated
    ]
    verify += [
        {"password": "wrong", "hash": generated[0]["hash"], "matches": False},
        {
            "password": "an older password",
            "hash": older,
            "matches": True,
            "note": "t=2, m=19456, p=1",
        },
        {
            "password": "an argon2i password",
            "hash": as_i,
            "matches": True,
            "note": "$argon2i$ is accepted: the variant comes from the stored string",
        },
        {
            "password": "an argon2d password",
            "hash": as_d,
            "matches": True,
            "note": "$argon2d$ is accepted too",
        },
        {"password": "x", "hash": "not a hash", "matches": False},
        {
            "password": "",
            "hash": "",
            "matches": False,
            "note": "an empty stored hash means no account",
        },
        {
            "password": "forge-web-dummy-password",
            "hash": None,
            "matches": False,
            "note": "no stored hash (unknown account): no even for the dummy's own password",
        },
    ]
    return {
        "how": prose(
            "Passwords are hashed with argon2id (version 0x13) through argon2-cffi's",
            "PasswordHasher defaults (see time_cost, memory_cost_kib, parallelism, hash_len and",
            "a 16-byte salt), stored as the PHC string '$argon2id$v=19$m=..,t=..,p=..$<salt",
            "b64>$<hash b64>' (unpadded standard base64). The password is UTF-8, unnormalised.",
            "Verification reads variant and parameters from the string, so older hashes and",
            "$argon2i$/$argon2d$ strings keep working; no hash, an empty one or a malformed one",
            "means 'no match'. Unknown account: the product verifies against a fixed dummy hash",
            "instead, so the answer takes as long as for a real account, and then answers no",
            "whatever the password was. A port must do the same work for a missing account",
            "(timing), and at most four hashes run at the same time. Length rules",
            "(password_problem) count code points, not bytes or UTF-16 units: 10 to 256, and at",
            "least 4 different characters. In JavaScript use [...s].length, not s.length.",
        ),
        "generate": generated,
        "verify": verify,
        "policy": policy_cases(),
        "limits": {
            "min_length": passwords.MIN_LENGTH,
            "max_length": passwords.MAX_LENGTH,
            "concurrent_hashes": 4,
        },
    }


RECOVERY_INPUTS = [
    "k7mq-x2pd-9fhw-c3ta-rv8e",  # the form made today (SEC-W7): 20 characters
    "K7MQ X2PD 9FHW C3TA RV8E",
    "k7mqx2pd9fhwc3tarv8e",
    "k7mq-x2pd",  # the form made before SEC-W7: 8 characters, still accepted
    "K7MQ X2PD",
    "k7mqx2pd",
    "K7MQ-X2PD\n",
    "k7mq–x2pd",  # an en dash separates like '-' (any dash, Unicode category Pd)
    "k7mq\u2212x2pd",  # the minus sign is no dash (category Sm): refused
    "ké7mq-x2pd",  # a non-ASCII letter: refused (it used to be dropped silently)
    "\u212a7mq-x2pd",  # the Kelvin sign, which lower() would turn into 'k': refused
    "İ",  # Turkish dotted capital I: refused before lower() can make 'i' of it
    "k0mq-x2pd",  # 0 is not in the alphabet
    "k7mq_x2pd",
    "i",
    "",
    " - ",
]


def recovery_vectors() -> list[dict[str, Any]]:
    """What is stored for recovery codes: their normalised form hashed, or null (refused)."""
    return [{"input": text, "hash": totp.code_hash(text)} for text in RECOVERY_INPUTS]


def token_hash_vectors() -> dict[str, Any]:
    """token_hash.json: how access tokens and recovery codes are stored."""
    secrets_ = ["0123456789abcdef0123456789abcdef-test_secret", "short"]
    tokens = [
        "fjn_0123456789abcdef_abc_def-ghi",
        "fjn_0123456789abcdef_",
        "fjn__secret",
        "fhw_0123456789abcdef_secret",
        "fjn_onlyone",
        "",
    ]
    return {
        "how": prose(
            "Worker, host and join tokens look like '<prefix>_<id>_<secret>' (prefixes fhw host,",
            "fmw Mac, fww Windows, fjn one-time join code; id: 16 hex characters; secret:",
            "token_urlsafe(32), which may itself contain '_' and '-'). Reading an Authorization",
            "header: it must start with 'bearer ' (any case), strip, then split at the first TWO",
            "'_' only (the secret keeps its own underscores), expect exactly 3 parts and the",
            "right prefix. The database keeps only hex(SHA-256(UTF-8 secret)) of the third part",
            "and compares in constant time; a missing id compares against a hash of the empty",
            "secret. Browser session tokens (token_urlsafe(32)) are stored as",
            "hex(SHA-256(token)) the same way. Recovery codes ('k7mq-x2pd-9fhw-c3ta-rv8e': 5",
            "groups of 4 from the alphabet abcdefghjkmnpqrstuvwxyz23456789, about 99 bits; codes",
            "made before SEC-W7 have 2 groups and stay valid): remove all whitespace and every",
            "dash (Unicode category Pd: '-', U+2011, U+2013 ...); the rest must be non-empty",
            "and ASCII, else the code is refused (hash null,",
            "never a match); lower-case it; every character must be in the alphabet, else",
            "refused; the stored value is hex(SHA-256) of that ASCII text. The ASCII check comes",
            "before lower-casing, so no other character can turn into one of the alphabet.",
        ),
        "cases": [{"secret": s, "sha256_hex": hosts.secret_hash(s)} for s in secrets_],
        "same_as": [
            "forge_web.hosting.hosts.secret_hash",
            "forge_web.apple.workers.secret_hash",
            "forge_web.auth.sessions.token_id",
        ],
        "session_token_id": [{"token": s, "id": token_id(s)} for s in secrets_],
        "join_code_parse": [{"code": t, "parsed": join.parse_code(t)} for t in tokens],
        "recovery_codes": recovery_vectors(),
        "alphabet": totp.RECOVERY_ALPHABET,
        "recovery_groups": totp.RECOVERY_GROUPS,
        "recovery_count": 10,
    }


def check_hashes_agree() -> None:
    """The three hash helpers are one function; the exporter would be wrong if they were not."""
    for text in ("a", "ü"):
        assert hosts.secret_hash(text) == apple_secret_hash(text) == token_id(text)


def verify_entry(secret: str, code: str, now: int, last: int, why: str) -> dict[str, Any]:
    """One TOTP check as the product answers it (a step, None, or the exception it raises)."""
    entry: dict[str, Any] = {
        "why": why,
        "secret": secret,
        "now": now,
        "code": code,
        "last_step": last,
    }
    try:
        entry["step"] = totp.verify(secret, code, now, last)
    except Exception as err:
        entry["step"] = None
        entry["raises"] = type(err).__name__
    return entry


def totp_vectors() -> dict[str, Any]:
    """totp.json: the second factor's codes (RFC 6238, SHA-1, 6 digits, 30 s)."""
    raw = b"12345678901234567890"  # the RFC's own test key
    secret = base64.b32encode(raw).decode()
    codes: list[dict[str, Any]] = [
        {"time": t, "code": totp.totp(raw, t)}
        for t in [59, 1_111_111_109, 1_234_567_890, 2_000_000_000]
    ]
    first = codes[0]["code"]
    spaced = f"{first[:3]} {first[3:]}"
    lowered = " ".join(secret[i : i + 4] for i in range(0, len(secret), 4)).lower()
    checks = [
        verify_entry(secret, first, 59, 0, "right code, current step"),
        verify_entry(secret, first, 89, 0, "one step late is accepted"),
        verify_entry(secret, first, 59, 1, "same step again (replay)"),
        verify_entry(secret, first, 200, 0, "too late"),
        verify_entry(secret, spaced, 59, 0, "spaces inside the code are ignored"),
        verify_entry(lowered, first, 59, 0, "secret in lower case with spaces"),
        verify_entry(secret, first[:5], 59, 0, "five digits"),
        verify_entry(secret, first + "0", 59, 0, "seven digits"),
        verify_entry(secret, "abcdef", 59, 0, "letters"),
        verify_entry(secret, "٢٨٧٠٨٢", 59, 0, "Arabic-Indic digits (not ASCII)"),
        verify_entry(
            secret,
            "".join(chr(ord(d) + 0xFEE0) for d in first),
            59,
            0,
            "the right code in fullwidth digits (not ASCII)",
        ),
    ]
    return {
        "how": prose(
            "HOTP over the 30-second step counter (u64 big endian), HMAC-SHA1 of the raw key,",
            "dynamic truncation, 6 digits. The secret is stored base32 (spaces and case",
            "ignored). verify(secret, code, now, last_step): remove all whitespace from the",
            "code, it must be 6 ASCII digits; accept the steps now//30 - 1 .. now//30 + 1 that",
            "are greater than last_step; compare in constant time; return the matching step, or",
            "null.",
        ),
        "secret_base32": secret,
        "step_seconds": totp.STEP,
        "digits": totp.DIGITS,
        "window_steps": totp.WINDOW,
        "codes": codes,
        "verify": checks,
    }


def documents() -> dict[str, Any]:
    """The password, token and second-factor files of `contracts/vectors/`."""
    check_hashes_agree()
    return {
        "vectors/argon2id.json": argon2_vectors(),
        "vectors/token_hash.json": token_hash_vectors(),
        "vectors/totp.json": totp_vectors(),
    }
