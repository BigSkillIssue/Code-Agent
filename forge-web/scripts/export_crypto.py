"""Test vectors for the server's key handling: Fernet, MultiFernet, purpose keys, `sign()`, run
tokens and signed cookies.

Everything is produced with the product's own functions; only the randomness and the clock are
fixed (`export_random.scripted`). Keys are obviously fake: bytes 0x00..0x1f and so on. Where the
product does something a port should not copy blindly, the vector says so in `product_bug`.
"""

import base64
import hmac
import struct
from dataclasses import asdict
from hashlib import sha256
from pathlib import Path
from tempfile import TemporaryDirectory
from types import SimpleNamespace
from typing import Any, cast

from cryptography.hazmat.primitives import padding
from cryptography.hazmat.primitives.ciphers import Cipher, algorithms, modes
from export_common import (
    FAR_FUTURE,
    FIXED_TIME,
    MASTER,
    OLD_MASTER,
    OLDER_MASTER,
    STRANGER,
    hexed,
    prose,
)
from export_random import scripted

from forge_web.auth import oauth, second_factor
from forge_web.gateway.tokens import PREFIX, run_token
from forge_web.hosting import domains, mesh
from forge_web.preview_auth import Grant, PreviewAccess
from forge_web.services import Services
from forge_web.vault import KEY_FILE, Vault, load_master_key, sign

PURPOSES = [
    "gateway-token",
    "second-factor",
    "oauth-flow",
    "preview",
    "domain-verify",
    mesh.KEY_PURPOSE,
    "fernet",
]
PLAINTEXTS = ["hello", "", "Grüße 日本語 🔐", "x" * 100, '{"KEY": "value with \\"quotes\\""}']
ASCII_BUG = "compare_digest raises TypeError for a non-ASCII signature instead of answering no"


def fernet_token(master: bytes, plain: str, iv: bytes, at: int = FIXED_TIME) -> str:
    """What `Vault(master).encrypt(plain)` returns with this IV and this clock."""
    with scripted([iv], at):
        return Vault(master).encrypt(plain)


def crafted_token(master: bytes, raw_without_mac: bytes) -> str:
    """A token whose HMAC is right for `raw_without_mac`: it fails for another reason only."""
    signing = base64.urlsafe_b64decode(Vault._fernet_key(master))[:16]
    mac = hmac.new(signing, raw_without_mac, sha256).digest()
    return base64.urlsafe_b64encode(raw_without_mac + mac).decode()


def head(version: int, at: int, iv: bytes) -> bytes:
    """The first 25 bytes of a Fernet token: version, time and IV."""
    return bytes([version]) + struct.pack(">Q", at) + iv


def aes_block(master: bytes, iv: bytes, plain: bytes) -> bytes:
    """`plain` PKCS7-padded and encrypted with the master's Fernet encryption key."""
    key = base64.urlsafe_b64decode(Vault._fernet_key(master))[16:]
    padder = padding.PKCS7(128).padder()
    encryptor = Cipher(algorithms.AES(key), modes.CBC(iv)).encryptor()
    return encryptor.update(padder.update(plain) + padder.finalize()) + encryptor.finalize()


def fernet_rejects(good: str, iv: bytes) -> list[dict[str, Any]]:
    """Tokens a reader must refuse, each wrong in one way (the MAC is right wherever it can be)."""
    raw = base64.urlsafe_b64decode(good)
    key = hexed(OLD_MASTER)
    flipped = raw[:30] + bytes([raw[30] ^ 1]) + raw[31:]
    made = [
        ("one bit of the ciphertext changed", base64.urlsafe_b64encode(flipped).decode(), None),
        (
            "version byte 0x81, everything else (MAC included) right",
            crafted_token(OLD_MASTER, head(0x81, FIXED_TIME, iv) + raw[25:-32]),
            None,
        ),
        (
            "ciphertext of 15 bytes (not a multiple of 16), MAC right",
            crafted_token(OLD_MASTER, head(0x80, FIXED_TIME, iv) + bytes(15)),
            None,
        ),
        (
            "no ciphertext at all (57 bytes in all; the least is 73), MAC right",
            crafted_token(OLD_MASTER, head(0x80, FIXED_TIME, iv)),
            None,
        ),
        (
            "block that decrypts to invalid PKCS7 padding, MAC right",
            crafted_token(OLD_MASTER, head(0x80, FIXED_TIME, iv) + bytes([0xAB] * 16)),
            None,
        ),
        ("valid token with its '=' padding removed", good.rstrip("="), None),
    ]
    rejects: list[dict[str, Any]] = [
        {"why": why, "master_hex": key, "token": token, "error": "VaultError"}
        for why, token, _ in made
    ]
    assert good.endswith("="), "the sample token must carry padding"
    rejects += [
        {
            "why": "another master key",
            "master_hex": hexed(MASTER),
            "token": good,
            "error": "VaultError",
        },
        {"why": "not base64", "master_hex": hexed(MASTER), "token": "!!!", "error": "VaultError"},
        {"why": "empty", "master_hex": hexed(MASTER), "token": "", "error": "VaultError"},
    ]
    odd = fernet_token_bytes(OLD_MASTER, b"\xff\xfe", iv)
    rejects.append(
        {
            "why": "authentic token whose plaintext is not UTF-8",
            "master_hex": key,
            "token": odd,
            "error": "UnicodeDecodeError",
            "product_bug": "Vault.decrypt lets UnicodeDecodeError out instead of VaultError; "
            "a port should refuse it as a failed decryption",
        }
    )
    for entry in rejects:
        if entry["token"] in (good, odd) or entry["why"].startswith("valid token"):
            entry.update(iv_hex=hexed(iv), time=FIXED_TIME)
    return rejects


def fernet_token_bytes(master: bytes, plain: bytes, iv: bytes, at: int = FIXED_TIME) -> str:
    """A token of raw bytes (Vault only encrypts text): the same layout, made by hand."""
    return crafted_token(master, head(0x80, at, iv) + aes_block(master, iv, plain))


def fernet_vectors() -> dict[str, Any]:
    """fernet.json: the master key's own Fernet and what it makes of some plaintexts."""
    key = Vault._fernet_key(MASTER)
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
    open_only: list[dict[str, Any]] = []
    for n, (plain, at) in enumerate(
        [("only decrypt me", FIXED_TIME), ("ключ 🗝", FIXED_TIME + 7), ("", 2**40)]
    ):
        iv = bytes([0xA0 + n] * 16)
        open_only.append(
            {
                "master_hex": hexed(OLD_MASTER),
                "plaintext": plain,
                "iv_hex": hexed(iv),
                "time": at,
                "token": fernet_token(OLD_MASTER, plain, iv, at),
            }
        )
    open_only[2]["note"] = "a time in the far future is fine: there is no TTL check"
    good = open_only[0]
    return {
        "how": prose(
            "Vault.encrypt is Fernet (cryptography's spec). Fernet key =",
            "urlsafe_base64(HMAC-SHA256(key=master, msg=b'fernet')); its first 16 bytes sign,",
            "its last 16 encrypt. Token = urlsafe_base64 with '=' padding of: 0x80 | time u64",
            "big endian | iv 16 | AES-128-CBC (PKCS7) of the UTF-8 plaintext | HMAC-SHA256 over",
            "everything before, 32 bytes. Reading, in this order: base64-decode (padding",
            "required); the token must be at least 73 bytes and start with 0x80; compare the",
            "HMAC in constant time BEFORE decrypting anything; the ciphertext must be a multiple",
            "of 16 bytes; decrypt, check the PKCS7 padding, decode UTF-8. Check every length",
            "before a library call, or Go and Rust panic on short input. There is no TTL check:",
            "the time field is ignored on reading.",
        ),
        "master_hex": hexed(MASTER),
        "fernet_key_b64": key.decode(),
        "signing_key_hex": hexed(base64.urlsafe_b64decode(key)[:16]),
        "encryption_key_hex": hexed(base64.urlsafe_b64decode(key)[16:]),
        "generate": generate,
        "open_only": open_only,
        "reject": fernet_rejects(good["token"], bytes.fromhex(good["iv_hex"])),
    }


def multifernet_vectors() -> dict[str, Any]:
    """multifernet.json: key rotation, as Vault(master, previous) does it."""
    keys = [MASTER, OLD_MASTER, OLDER_MASTER]
    cases = []
    names = ["by the newest key", "by the old key", "by the oldest key"]
    for number, (master, plain) in enumerate(zip(keys, names, strict=True)):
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
    stranger_iv = bytes([0x20] * 16)
    new_iv = bytes([0x30] * 16)
    return {
        "how": prose(
            "Vault(master, previous) = MultiFernet([Fernet(k) for k in [master, *previous]]),",
            "each Fernet key derived as in fernet.json. encrypt always uses the first key (the",
            "master). decrypt tries the keys in order and takes the first whose HMAC verifies;",
            "if none does, the stored secret cannot be decrypted (VaultError). The server today",
            "builds its Vault without previous keys, so rotation is not wired up.",
        ),
        "keys_hex": [hexed(k) for k in keys],
        "master_hex": hexed(MASTER),
        "previous_hex": [hexed(k) for k in keys[1:]],
        "decrypt": cases,
        "reject": [
            {
                "why": "made with a key the vault does not know",
                "iv_hex": hexed(stranger_iv),
                "time": FIXED_TIME,
                "error": "VaultError",
                "token": fernet_token(STRANGER, "stranger", stranger_iv),
            }
        ],
        "encrypt_uses_first_key": {
            "plaintext": "rotated",
            "iv_hex": hexed(new_iv),
            "time": FIXED_TIME,
            "token": fernet_token(MASTER, "rotated", new_iv),
        },
    }


def key_file_rejects() -> list[dict[str, Any]]:
    """What load_master_key does with files that are not a 32-byte hex key."""
    cases = [
        ("not hex", "zz\n", None),
        ("empty file", "", None),
        ("a short key", "00ff\n", None),
        ("two lines", hexed(MASTER) + "\nextra\n", None),
    ]
    found: list[dict[str, Any]] = []
    for why, content, _ in cases:
        with TemporaryDirectory() as folder:
            (Path(folder) / KEY_FILE).write_text(content, encoding="ascii")
            try:
                loaded = load_master_key(Path(folder))
                found.append({"why": why, "content": content, "loads": hexed(loaded)})
            except Exception as err:
                found.append({"why": why, "content": content, "raises": type(err).__name__})
    found[2]["product_bug"] = "any length of hex is accepted; a port should insist on 32 bytes"
    return found


def purpose_key_vectors() -> dict[str, Any]:
    """purpose_keys.json: derive(purpose), the master key file and the WireGuard key pair."""
    vault = Vault(MASTER)
    private, public = mesh.forge_web_keys(vault)
    return {
        "how": prose(
            "Vault.derive(purpose) = HMAC-SHA256(key=master, msg=UTF-8 purpose), 32 raw bytes.",
            "The master key is 32 random bytes kept as lower-case hex plus a line feed in <data",
            "dir>/secret.key (mode 0600), created with O_EXCL on first use; reading takes the",
            "first whitespace-separated word and decodes it as hex. 'fernet' is the one purpose",
            "that equals the Fernet key's raw bytes (see fernet.json): never use that name for",
            "anything else. WireGuard: the private key is derive('wireguard mesh') with RFC 7748",
            "clamping (byte0 &= 248; byte31 = (byte31 & 127) | 64), base64; the public key is",
            "X25519(private, basepoint), base64.",
        ),
        "master_hex": hexed(MASTER),
        "master_key_file": {"name": KEY_FILE, "content": hexed(MASTER) + "\n"},
        "purposes": {name: hexed(vault.derive(name)) for name in PURPOSES},
        "wireguard": {"private_b64": private, "public_b64": public},
        "reject": key_file_rejects(),
    }


def tampered(value: str) -> str:
    """The cookie with its first payload character changed (the signature stays)."""
    return ("B" if value[0] == "A" else "A") + value[1:]


def cookie_rejects(vault: Vault, services: Services, flow: oauth.Flow, grant: Grant) -> list[Any]:
    """Cookies the product refuses: expired, changed, signed for another purpose, for another
    preview, with a signature that is not ASCII."""
    other = vault.derive("second-factor")
    now = float(grant.expires)
    preview = PreviewAccess(vault.derive("preview"))
    good = preview.cookie_value(grant)
    stranger = PreviewAccess(vault.derive("oauth-flow")).cookie_value(grant)
    target = {"project_id": grant.project_id, "port": grant.port}
    expired = oauth.Flow(**{**asdict(flow), "expires": 1_000})
    pending = f"user-0001.{FAR_FUTURE}"
    old = "user-0001.1000"
    rejects: list[dict[str, Any]] = [
        {
            "cookie": "preview",
            "why": "expires == now (the check is strict)",
            "value": good,
            "now": now,
            "target": target,
        },
        {
            "cookie": "preview",
            "why": "payload changed, signature kept",
            "value": tampered(good),
            "now": now - 60,
            "target": target,
        },
        {
            "cookie": "preview",
            "why": "signed with another purpose's key",
            "value": stranger,
            "now": now - 60,
            "target": target,
        },
        {
            "cookie": "preview",
            "why": "grant for another port",
            "value": good,
            "now": now - 60,
            "target": {**target, "port": grant.port + 1},
        },
        {
            "cookie": "preview",
            "why": "grant for another project",
            "value": good,
            "now": now - 60,
            "target": {**target, "project_id": "project-0002"},
        },
        {
            "cookie": "preview",
            "why": "signature is not ASCII",
            "value": good.rpartition(".")[0] + "." + "é" * 43,
            "now": now - 60,
            "target": target,
            "raises": "TypeError",
            "product_bug": ASCII_BUG,
        },
        {
            "cookie": "oauth_flow",
            "why": "expired",
            "value": oauth.seal(oauth.flow_key(services), expired),
        },
        {
            "cookie": "oauth_flow",
            "why": "payload changed, signature kept",
            "value": tampered(oauth.seal(oauth.flow_key(services), flow)),
        },
        {
            "cookie": "oauth_flow",
            "why": "signed with another purpose's key",
            "value": oauth.seal(other, flow),
        },
        {"cookie": "pending_second_factor", "why": "expired", "value": f"{old}.{sign(other, old)}"},
        {
            "cookie": "pending_second_factor",
            "why": "payload changed, signature kept",
            "value": tampered(f"{pending}.{sign(other, pending)}"),
        },
        {
            "cookie": "pending_second_factor",
            "why": "signed with another purpose's key",
            "value": f"{pending}.{sign(vault.derive('oauth-flow'), pending)}",
        },
    ]
    return rejects


def sign_vectors() -> dict[str, Any]:
    """sign.json: `sign()` and the cookie formats built on it."""
    vault = Vault(MASTER)
    keys = [b"test-secret-key-0001-xxxxxxxxxxx"[:32], vault.derive("gateway-token")]
    cases = [
        {"key_hex": hexed(k), "message": m, "signature": sign(k, m)}
        for k in keys
        for m in ["", "chat-1.3", "ünï.cödé/☃", "a" * 300]
    ]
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
        "how": prose(
            "sign(key, message) = urlsafe_base64(HMAC-SHA256(key, UTF-8 message)) without '='",
            "padding, cut to 43 characters (the whole 32-byte digest). Reading a cookie: split",
            "at the LAST '.', recompute the signature of the payload and compare in constant",
            "time, then check the payload and its expiry. Expiry is strict: a cookie is valid",
            "only while expires > now, so expires == now is refused. The product raises",
            "TypeError when the signature part is not ASCII (see `product_bug`): a port must",
            "answer 'no', never crash. Cookies are '<payload>.<signature>'; the payload formats",
            "are in `cookies`. The keys are the purpose keys of purpose_keys.json.",
        ),
        "cases": cases,
        "cookies": {
            "oauth_flow": {
                "purpose": "oauth-flow",
                "flow": asdict(flow),
                "format": "payload = urlsafe_base64(json.dumps(flow fields in this order, "
                "Python default separators ', ' and ': ')) without '=' padding; "
                "`expires` may be a float",
                "value": oauth.seal(oauth.flow_key(services), flow),
            },
            "preview": {
                "purpose": "preview",
                "grant": asdict(grant),
                "format": "payload = user_id.session_id.project_id.port.expires (expires as an "
                "integer); the ids contain no '.'; valid for the project and port of the request",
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
        "reject": cookie_rejects(vault, services, flow, grant),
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
    cases: list[dict[str, Any]] = [
        {"chat_id": chat, "generation": generation, "token": run_token(key, chat, generation)}
        for chat, generation in [("chat-0001", 1), ("abc", 0), ("a1b2c3d4e5f6", 4096)]
    ]
    parts = cases[0]["token"].split(".")
    reject = [
        {"why": "signature of another key", "token": run_token(bytes(32), "chat-0001", 1)},
        {"why": "generation changed", "token": f"{parts[0]}.{parts[1]}.2.{parts[3]}"},
        {"why": "wrong prefix", "token": f"fwx.{'.'.join(parts[1:])}"},
        {"why": "too few parts", "token": f"{PREFIX}.chat-0001.{parts[3]}"},
        {"why": "generation not a number", "token": f"{PREFIX}.chat-0001.x.{parts[3]}"},
        {
            "why": "signature is not ASCII",
            "token": f"{PREFIX}.chat-0001.1.{'é' * 43}",
            "raises": "TypeError",
            "product_bug": ASCII_BUG,
        },
    ]
    return {
        "how": prose(
            "The key is derive('gateway-token'). Token = 'fwg.' + chat_id + '.' + generation +",
            "'.' + sign(key, chat_id + '.' + generation) (decimal generation; chat ids match",
            "^[a-z0-9][a-z0-9-]{0,63}$ and so hold no '.'). Reading: exactly 4 parts split at",
            "'.', prefix 'fwg', generation all digits, signature equal in constant time. It is",
            "valid while the chat's stored generation is the same and the chat is working on a",
            "turn; nothing else is stored.",
        ),
        "master_hex": hexed(MASTER),
        "key_hex": hexed(key),
        "cases": cases,
        "reject": reject,
    }


def documents() -> dict[str, Any]:
    """The key-handling files of `contracts/vectors/`."""
    return {
        "vectors/fernet.json": fernet_vectors(),
        "vectors/multifernet.json": multifernet_vectors(),
        "vectors/purpose_keys.json": purpose_key_vectors(),
        "vectors/sign.json": sign_vectors(),
        "vectors/run_token.json": run_token_vectors(),
    }
