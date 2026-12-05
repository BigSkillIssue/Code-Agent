# ruff: noqa: E501
# (the `how` texts are prose that ships inside the vectors, one sentence per line reads best)
"""Test vectors for the server's key handling: Fernet, MultiFernet, purpose keys, `sign()`, run
tokens, signed cookies, argon2id, token hashes and TOTP.

Everything is produced with the product's own functions; only the randomness and the clock are
fixed (`export_random.scripted`). Keys are obviously fake: bytes 0x00..0x1f and so on.
"""

import base64
import hashlib
import hmac
from dataclasses import asdict
from types import SimpleNamespace
from typing import Any, cast

from argon2 import extract_parameters
from argon2.low_level import Type, hash_secret
from export_common import FIXED_TIME, MASTER, OLD_MASTER, OLDER_MASTER, hexed
from export_random import scripted

from forge_web.auth import oauth, passwords, second_factor, totp
from forge_web.auth.sessions import token_id
from forge_web.gateway.tokens import PREFIX, run_token
from forge_web.hosting import domains, hosts, mesh
from forge_web.preview_auth import Grant, PreviewAccess
from forge_web.services import Services
from forge_web.vault import KEY_FILE, Vault, sign

STRANGER = bytes(range(96, 128))
PURPOSES = [
    "gateway-token",
    "second-factor",
    "oauth-flow",
    "preview",
    "domain-verify",
    mesh.KEY_PURPOSE,
    "fernet",
]
FAR_FUTURE = 4_000_000_000  # an expiry no test run reaches (2096)
PLAINTEXTS = ["hello", "", "Grüße 日本語 🔐", "x" * 100, '{"KEY": "value with \\"quotes\\""}']


def fernet_token(master: bytes, plain: str, iv: bytes, at: int = FIXED_TIME) -> str:
    """What `Vault(master).encrypt(plain)` returns with this IV and this clock."""
    with scripted([iv], at):
        return Vault(master).encrypt(plain)


def fernet_vectors() -> dict[str, Any]:
    """fernet.json: the master key's own Fernet and what it makes of some plaintexts."""
    key = base64.urlsafe_b64encode(hmac.new(MASTER, b"fernet", hashlib.sha256).digest())
    generate = []
    for number, plain in enumerate(PLAINTEXTS):
        iv = bytes([number + 1] * 16)
        generate.append(
            {
                "plaintext": plain,
                "iv_hex": hexed(iv),
                "time": FIXED_TIME,
                "token": fernet_token(MASTER, plain, iv),
            }
        )
    open_only = [
        {
            "master_hex": hexed(OLD_MASTER),
            "plaintext": plain,
            "token": fernet_token(OLD_MASTER, plain, bytes([0xA0 + n] * 16), FIXED_TIME + 7 * n),
        }
        for n, plain in enumerate(["only decrypt me", "ключ 🗝", ""])
    ]
    broken = open_only[0]["token"]
    reject = [
        {
            "why": "one character changed",
            "master_hex": hexed(OLD_MASTER),
            "token": broken[:-6] + ("A" if broken[-6] != "A" else "B") + broken[-5:],
        },
        {"why": "another master key", "master_hex": hexed(MASTER), "token": broken},
        {"why": "not base64", "master_hex": hexed(MASTER), "token": "!!!"},
        {"why": "empty", "master_hex": hexed(MASTER), "token": ""},
    ]
    return {
        "how": "Vault.encrypt: Fernet (cryptography's spec). The Fernet key is "
        "urlsafe_base64(HMAC-SHA256(key=master, msg=b'fernet')); its first 16 bytes sign, its last "
        "16 encrypt. Token = urlsafe_base64(0x80 | time u64 big endian | iv 16 | AES-128-CBC with "
        "PKCS7 padding of the UTF-8 plaintext | HMAC-SHA256 of everything before, 32 bytes), with "
        "'=' padding. The stored value is that ASCII token; there is no TTL check.",
        "master_hex": hexed(MASTER),
        "fernet_key_b64": key.decode(),
        "signing_key_hex": hexed(base64.urlsafe_b64decode(key)[:16]),
        "encryption_key_hex": hexed(base64.urlsafe_b64decode(key)[16:]),
        "generate": generate,
        "open_only": open_only,
        "reject": reject,
    }


def multifernet_vectors() -> dict[str, Any]:
    """multifernet.json: key rotation, as Vault(master, previous) does it."""
    keys = [MASTER, OLD_MASTER, OLDER_MASTER]
    cases = []
    for number, (master, plain) in enumerate(
        zip(keys, ["by the newest key", "by the old key", "by the oldest key"], strict=True)
    ):
        iv = bytes([0x10 + number] * 16)
        cases.append(
            {
                "made_with_index": number,
                "plaintext": plain,
                "iv_hex": hexed(iv),
                "time": FIXED_TIME,
                "token": fernet_token(master, plain, iv),
            }
        )
    return {
        "how": "Vault(master, previous) = MultiFernet([Fernet(k) for k in [master, *previous]]), each "
        "Fernet key derived as in fernet.json. encrypt always uses the first key (the master). "
        "decrypt tries the keys in order and takes the first whose HMAC verifies; if none does, "
        "the stored secret cannot be decrypted (VaultError). The server today passes no previous keys.",
        "keys_hex": [hexed(k) for k in keys],
        "master_hex": hexed(MASTER),
        "previous_hex": [hexed(k) for k in keys[1:]],
        "decrypt": cases,
        "reject": [
            {
                "why": "made with a key the vault does not know",
                "token": fernet_token(STRANGER, "stranger", bytes([0x20] * 16)),
            }
        ],
        "encrypt_uses_first_key": {
            "plaintext": "rotated",
            "iv_hex": hexed(bytes([0x30] * 16)),
            "time": FIXED_TIME,
            "token": fernet_token(MASTER, "rotated", bytes([0x30] * 16)),
        },
    }


def purpose_key_vectors() -> dict[str, Any]:
    """purpose_keys.json: derive(purpose), the master key file and the WireGuard key pair."""
    vault = Vault(MASTER)
    private, public = mesh.forge_web_keys(vault)
    return {
        "how": "Vault.derive(purpose) = HMAC-SHA256(key=master, msg=UTF-8 purpose), 32 raw bytes. "
        "The master key is 32 random bytes kept as lower-case hex plus a line feed in "
        "<data dir>/secret.key (mode 0600); the file is created with O_EXCL on first use. "
        "'fernet' is the one purpose that equals the Fernet key's raw bytes (see fernet.json): "
        "never use that name for anything else. WireGuard: the private key is derive('wireguard mesh') "
        "with RFC 7748 clamping (byte0 &= 248; byte31 = (byte31 & 127) | 64), base64; the public "
        "key is X25519(private, basepoint), base64.",
        "master_hex": hexed(MASTER),
        "master_key_file": {"name": KEY_FILE, "content": hexed(MASTER) + "\n"},
        "purposes": {name: hexed(vault.derive(name)) for name in PURPOSES},
        "wireguard": {"private_b64": private, "public_b64": public},
    }


def sign_vectors() -> dict[str, Any]:
    """sign.json: `sign()` and the cookie formats built on it."""
    keys = [b"test-secret-key-0001-xxxxxxxxxxx"[:32], Vault(MASTER).derive("gateway-token")]
    cases = [
        {"key_hex": hexed(k), "message": m, "signature": sign(k, m)}
        for k in keys
        for m in ["", "chat-1.3", "ünï.cödé/☃", "a" * 300]
    ]
    vault = Vault(MASTER)
    services = cast(Services, SimpleNamespace(vault=vault))
    flow = oauth.Flow(
        "github",
        "state-0123",
        "verifier-0123",
        "nonce-0123",
        "login",
        "/projects",
        "user-0001",
        "",
        FAR_FUTURE,
    )
    grant = Grant("user-0001", "session-0001", "project-0001", 5173, float(FIXED_TIME + 3600))
    pending = f"user-0001.{FAR_FUTURE}"
    return {
        "how": "sign(key, message) = urlsafe_base64(HMAC-SHA256(key, UTF-8 message)) without '=' "
        "padding, cut to 43 characters (which is the whole 32-byte digest). Verification recomputes "
        "it and compares in constant time. Cookies are '<payload>.<sign(key, payload)>'; the "
        "payload formats are in `cookies`. Keys are the purpose keys of purpose_keys.json.",
        "cases": cases,
        "cookies": {
            "oauth_flow": {
                "purpose": "oauth-flow",
                "flow": asdict(flow),
                "format": "payload = urlsafe_base64(json.dumps(flow fields in this order, "
                "Python default separators ', ' and ': ')) without '=' padding",
                "value": oauth.seal(oauth.flow_key(services), flow),
            },
            "preview": {
                "purpose": "preview",
                "grant": asdict(grant),
                "format": "payload = user_id.session_id.project_id.port.expires (expires "
                "as an integer); the ids contain no '.'",
                "value": PreviewAccess(vault.derive("preview")).cookie_value(grant),
            },
            "pending_second_factor": {
                "purpose": "second-factor",
                "user_id": "user-0001",
                "expires": FAR_FUTURE,
                "format": "payload = user_id.expires",
                "value": f"{pending}.{sign(second_factor.pending_key(services), pending)}",
            },
        },
        "domain_verify": {
            "purpose": "domain-verify",
            "project_id": "project-0001",
            "domain": "shop.example.com",
            "how": "hmac-sha256(derive('domain-verify'), '<project_id>:<domain>') as "
            "lower-case hex, first 32 characters (the app's TXT value)",
            "token": domains.domain_token(services, "project-0001", "shop.example.com"),
        },
    }


def run_token_vectors() -> dict[str, Any]:
    """run_token.json: the chat's gateway token."""
    key = Vault(MASTER).derive("gateway-token")
    cases = [
        {"chat_id": chat, "generation": generation, "token": run_token(key, chat, generation)}
        for chat, generation in [("chat-0001", 1), ("abc", 0), ("a1b2c3d4e5f6", 4096)]
    ]
    good = cases[0]["token"]
    parts = good.split(".")
    reject = [
        {"why": "signature of another key", "token": run_token(bytes(32), "chat-0001", 1)},
        {"why": "generation changed", "token": f"{parts[0]}.{parts[1]}.2.{parts[3]}"},
        {"why": "wrong prefix", "token": f"fwx.{'.'.join(parts[1:])}"},
        {"why": "too few parts", "token": f"{PREFIX}.chat-0001.{parts[3]}"},
        {"why": "generation not a number", "token": f"{PREFIX}.chat-0001.x.{parts[3]}"},
    ]
    return {
        "how": "The key is derive('gateway-token'). Token = 'fwg.' + chat_id + '.' + generation + '.' "
        "+ sign(key, chat_id + '.' + generation) (decimal generation, no padding; chat ids match "
        "^[a-z0-9][a-z0-9-]{0,63}$ and so hold no '.'). It is valid while the chat's stored "
        "generation is the same and the chat is working on a turn; nothing else is stored.",
        "master_hex": hexed(MASTER),
        "key_hex": hexed(key),
        "cases": cases,
        "reject": reject,
    }


ARGON_PASSWORDS = [
    "correct horse battery staple",
    "pässwörd-🔑-0123456789",
    " leading and trailing ",
]


def argon2_vectors() -> dict[str, Any]:
    """argon2id.json: hashes with a fixed salt, and hashes to verify."""
    salts = [bytes([n] * 16) for n in range(1, len(ARGON_PASSWORDS) + 1)]
    generated = []
    for password, salt in zip(ARGON_PASSWORDS, salts, strict=True):
        hashed = passwords._hasher.hash(password, salt=salt)
        parameters = extract_parameters(hashed)
        generated.append(
            {
                "password": password,
                "salt_hex": hexed(salt),
                "hash": hashed,
                "time_cost": parameters.time_cost,
                "memory_cost_kib": parameters.memory_cost,
                "parallelism": parameters.parallelism,
                "hash_len": parameters.hash_len,
            }
        )
    # An older hash made with other parameters: verification must read them from the string.
    old = hash_secret(
        b"an older password",
        bytes([9] * 16),
        time_cost=2,
        memory_cost=19456,
        parallelism=1,
        hash_len=32,
        type=Type.ID,
    ).decode()
    verify = [{"password": g["password"], "hash": g["hash"], "matches": True} for g in generated]
    verify += [
        {"password": "wrong", "hash": generated[0]["hash"], "matches": False},
        {
            "password": "an older password",
            "hash": old,
            "matches": True,
            "note": "t=2, m=19456, p=1",
        },
        {"password": "x", "hash": "not a hash", "matches": False},
    ]
    return {
        "how": "Passwords are hashed with argon2id (version 0x13) through argon2-cffi's "
        "PasswordHasher defaults (see time_cost, memory_cost_kib, parallelism, hash_len and a "
        "16-byte salt), stored as the PHC string '$argon2id$v=19$m=..,t=..,p=..$<salt b64>$<hash "
        "b64>' (unpadded standard base64). The password is UTF-8, unnormalised. Verification reads "
        "the parameters from the string, so older hashes keep working; no hash, or a malformed "
        "one, means 'no match'.",
        "generate": generated,
        "verify": verify,
        "policy": [
            {"password": p, "problem": passwords.password_problem(p)}
            for p in ["short", "aaaaaaaaaaaa", "a-fine-password-1", "x" * 257]
        ],
    }


def token_hash_vectors() -> dict[str, Any]:
    """token_hash.json: how access tokens are stored (their secret part, hashed)."""
    secrets_ = ["0123456789abcdef0123456789abcdef-test_secret", "short"]
    return {
        "how": "Worker, host and join tokens look like '<prefix>_<id>_<secret>' (prefixes fhw host, "
        "fmw Mac, fww Windows, fjn one-time join code; id: 16 hex characters; secret: "
        "token_urlsafe(32)). The database keeps only hex(SHA-256(UTF-8 secret)) of the third part and "
        "compares in constant time. Browser session tokens (token_urlsafe(32)) are stored as "
        "hex(SHA-256(token)) the same way.",
        "cases": [{"secret": s, "sha256_hex": hosts.secret_hash(s)} for s in secrets_],
        "same_as": [
            "forge_web.hosting.hosts.secret_hash",
            "forge_web.apple.workers.secret_hash",
            "forge_web.auth.sessions.token_id",
        ],
        "session_token_id": [{"token": s, "id": token_id(s)} for s in secrets_],
    }


def totp_vectors() -> dict[str, Any]:
    """totp.json: the second factor's codes (RFC 6238, SHA-1, 6 digits, 30 s)."""
    raw = b"12345678901234567890"  # the RFC's own test key
    secret = base64.b32encode(raw).decode()
    times = [59, 1_111_111_109, 1_234_567_890, 2_000_000_000]
    codes = [{"time": t, "code": totp.totp(raw, t)} for t in times]
    checks = [
        {
            "now": 59,
            "code": codes[0]["code"],
            "last_step": 0,
            "step": totp.verify(secret, codes[0]["code"], 59, 0),
        },
        {
            "now": 59,
            "code": codes[0]["code"],
            "last_step": 1,
            "step": totp.verify(secret, codes[0]["code"], 59, 1),
        },
        {
            "now": 89,
            "code": codes[0]["code"],
            "last_step": 0,
            "step": totp.verify(secret, codes[0]["code"], 89, 0),
        },
        {
            "now": 200,
            "code": codes[0]["code"],
            "last_step": 0,
            "step": totp.verify(secret, codes[0]["code"], 200, 0),
        },
    ]
    return {
        "how": "HOTP over the 30-second step counter (u64 big endian), HMAC-SHA1 of the raw key, dynamic "
        "truncation, 6 digits. The secret is stored base32 (spaces and case ignored). verify() "
        "accepts a code of the current step or one before or after it, but only a step greater than "
        "the last one used, and returns that step (null: no).",
        "secret_base32": secret,
        "step_seconds": totp.STEP,
        "digits": totp.DIGITS,
        "window_steps": totp.WINDOW,
        "codes": codes,
        "verify": checks,
    }


def documents() -> dict[str, Any]:
    """The crypto files of `contracts/vectors/`."""
    return {
        "vectors/fernet.json": fernet_vectors(),
        "vectors/multifernet.json": multifernet_vectors(),
        "vectors/purpose_keys.json": purpose_key_vectors(),
        "vectors/sign.json": sign_vectors(),
        "vectors/run_token.json": run_token_vectors(),
        "vectors/argon2id.json": argon2_vectors(),
        "vectors/token_hash.json": token_hash_vectors(),
        "vectors/totp.json": totp_vectors(),
    }
