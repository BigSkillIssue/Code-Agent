"""Test vectors for the host worker's own cryptography: sealed secrets (X25519, HKDF-SHA256,
ChaCha20-Poly1305) and the `FBK1` backup file format.

Both are made with the product's `seal` and `encrypt_file`; only the random values (ephemeral
key, nonces) are fixed. `FBK1` vectors with a small chunk size are made by shrinking the module's
chunk size for the run; the real size (1 MiB) is covered by a vector that carries digests only.
The `error` of a reject vector is what the product's own reader raised when the exporter ran.
"""

import base64
import hashlib
import tempfile
from pathlib import Path
from typing import Any
from unittest import mock

from cryptography.hazmat.primitives.asymmetric.x25519 import X25519PrivateKey
from export_common import hexed, prose
from export_random import scripted

from forge_hostworker import wire

RECIPIENT = bytes(range(32, 64))  # the host's X25519 private key, fake
EPHEMERAL = bytes(range(64, 96))  # the sender's one-time private key, fake
BACKUP_KEY = bytes(range(32))
OTHER_KEY = bytes(range(32, 64))
CHUNK_SMALL = 16
HEADER = len(wire.MAGIC) + 8  # magic and nonce prefix


class _FixedKey:
    """Stands in for X25519PrivateKey while sealing: `generate()` returns the scripted key."""

    @staticmethod
    def generate() -> X25519PrivateKey:
        """The fixed one-time key."""
        return X25519PrivateKey.from_private_bytes(EPHEMERAL)


def raw_public(private: bytes) -> bytes:
    """The X25519 public key of a private key."""
    return X25519PrivateKey.from_private_bytes(private).public_key().public_bytes_raw()


def sealed_case(plain: bytes, nonce: bytes) -> dict[str, Any]:
    """One sealing with the fixed keys: inputs, the intermediate values and the output."""
    recipient_public = raw_public(RECIPIENT)
    with mock.patch.object(wire, "X25519PrivateKey", _FixedKey), scripted([nonce]):
        box = wire.seal(base64.b64encode(recipient_public).decode(), plain)
    shared = X25519PrivateKey.from_private_bytes(EPHEMERAL).exchange(
        X25519PrivateKey.from_private_bytes(RECIPIENT).public_key()
    )
    return {
        "plaintext_utf8": plain.decode("utf-8"),
        "nonce_hex": hexed(nonce),
        "shared_secret_hex": hexed(shared),
        "key_hex": hexed(wire._key(shared, raw_public(EPHEMERAL), recipient_public)),
        "box": box.model_dump(),
    }


def open_error(box: dict[str, str]) -> str:
    """The exception the product's open_sealed raises for this box (it must raise)."""
    private = X25519PrivateKey.from_private_bytes(RECIPIENT)
    try:
        wire.open_sealed(private, wire.SealedSecrets.model_validate(box))
    except Exception as err:
        return type(err).__name__
    raise AssertionError("the product opened a box that must be refused")


def b64(data: bytes) -> str:
    """Standard base64 as text."""
    return base64.b64encode(data).decode()


def sealed_rejects(good: dict[str, str]) -> list[dict[str, Any]]:
    """Boxes a reader must refuse, each broken in one way."""
    sealed = bytearray(base64.b64decode(good["sealed"]))
    sealed[0] ^= 1
    cases = [
        ("one bit of the ciphertext changed", {**good, "sealed": b64(bytes(sealed))}),
        (
            "ephemeral key of low order (32 zero bytes): the shared secret would be all zeros",
            {**good, "ephemeral": b64(bytes(32))},
        ),
        ("ephemeral key of 31 bytes", {**good, "ephemeral": b64(bytes(31))}),
        ("nonce of 11 bytes", {**good, "nonce": b64(bytes(11))}),
        ("ciphertext shorter than the 16-byte tag", {**good, "sealed": b64(bytes(10))}),
        ("empty ciphertext", {**good, "sealed": ""}),
    ]
    return [{"why": why, "box": box, "error": open_error(box)} for why, box in cases]


def sealed_vectors() -> dict[str, Any]:
    """sealed.json: secrets sealed to a host."""
    cases = [
        sealed_case(b'{"DATABASE_URL": "postgres://user:pass@db/app"}', bytes(range(12))),
        sealed_case("ünï 🔐 {}".encode(), bytes([0xEE] * 12)),
        sealed_case(b"", bytes([0x01] * 12)),
    ]
    return {
        "how": prose(
            "seal(recipient_public_b64, data): pick a one-time X25519 key pair; shared =",
            "X25519(ephemeral_private, recipient_public); key = HKDF-SHA256(ikm=shared, length",
            "32, salt=ephemeral_public(32 raw bytes) || recipient_public(32 raw bytes),",
            "info=b'forge-hostworker secrets v1'); sealed = ChaCha20-Poly1305(key).encrypt(nonce",
            "12 random bytes, data, no associated data), ciphertext followed by the 16-byte tag.",
            "The result is the JSON object {ephemeral, nonce, sealed}, each standard base64 with",
            "padding. Opening recomputes shared with the recipient's private key and the sent",
            "ephemeral key. Check lengths before calling the library (ephemeral 32 bytes, nonce",
            "12, sealed at least 16) or Go and Rust panic, and refuse a shared secret of all",
            "zeros (a low-order ephemeral key): Python's library raises, Go's x/crypto returns",
            "an error. The plaintext the server seals is a JSON object of secret names and",
            "values (UTF-8).",
        ),
        "recipient_private_hex": hexed(RECIPIENT),
        "recipient_public_b64": b64(raw_public(RECIPIENT)),
        "ephemeral_private_hex": hexed(EPHEMERAL),
        "ephemeral_public_b64": b64(raw_public(EPHEMERAL)),
        "info": wire.SEAL_INFO.decode(),
        "generate": cases,
        "reject": sealed_rejects(cases[0]["box"]),
    }


def backup_bytes(plain: bytes, prefix: bytes, chunk: int) -> bytes:
    """The FBK1 file of `plain`, made with `chunk`-byte chunks."""
    with tempfile.TemporaryDirectory() as folder, mock.patch.object(wire, "CHUNK", chunk):
        source, target = Path(folder, "plain"), Path(folder, "sealed")
        source.write_bytes(plain)
        with scripted([prefix]):
            wire.encrypt_file(BACKUP_KEY, source, target)
        return target.read_bytes()


def read_backup(file: bytes, chunk: int, key: bytes, folder: Path) -> bytes:
    """A backup file read by the product's reader (with the chunk size the vector used)."""
    path = folder / "backup.fbk"
    path.write_bytes(file)
    with mock.patch.object(wire, "CHUNK", chunk):
        return b"".join(wire.decrypt_chunks(key, path))


def pattern(size: int) -> bytes:
    """A repeatable, non-trivial plaintext of this size (byte i is i mod 251)."""
    return bytes(i % 251 for i in range(size))


def backup_error(file: bytes, key: bytes) -> str:
    """The exception the product's reader raises for this file (it must raise)."""
    with tempfile.TemporaryDirectory() as folder:
        try:
            read_backup(file, CHUNK_SMALL, key, Path(folder))
        except Exception as err:
            return type(err).__name__
    raise AssertionError("the product read a file that must be refused")


def backup_rejects(good: bytes) -> list[dict[str, Any]]:
    """Files a reader must refuse (each entry has the key it is read with)."""
    sealed = CHUNK_SMALL + wire.TAG  # one sealed chunk; the header before them is 12 bytes
    first, second = good[HEADER : HEADER + sealed], good[HEADER + sealed : HEADER + 2 * sealed]
    swapped = good[:HEADER] + second + first + good[HEADER + 2 * sealed :]
    cases: list[tuple[str, bytes, bytes]] = [
        ("empty file", b"", BACKUP_KEY),
        ("header of 11 bytes", good[: HEADER - 1], BACKUP_KEY),
        ("magic and half a nonce prefix", good[: HEADER - 4], BACKUP_KEY),
        ("header only, no chunk at all", good[:HEADER], BACKUP_KEY),
        ("a chunk shorter than the 16-byte tag", good[: HEADER + 10], BACKUP_KEY),
        ("wrong magic", b"FBK2" + good[4:], BACKUP_KEY),
        ("cut off after the first chunk", good[: HEADER + sealed], BACKUP_KEY),
        ("last chunk missing a byte", good[:-1], BACKUP_KEY),
        ("chunks swapped", swapped, BACKUP_KEY),
        ("data after the last chunk", good + b"\0" * 20, BACKUP_KEY),
        ("another key", good, OTHER_KEY),
    ]
    return [
        {
            "why": why,
            "chunk_size": CHUNK_SMALL,
            "file_hex": hexed(data),
            "key_hex": hexed(key),
            "error": backup_error(data, key),
        }
        for why, data, key in cases
    ]


def fbk1_vectors() -> dict[str, Any]:
    """fbk1.json: backup files."""
    small: list[dict[str, Any]] = []
    for name, plain in [
        ("empty", b""),
        ("shorter than a chunk", b"hello backup"),
        ("exactly one chunk", pattern(CHUNK_SMALL)),
        ("three chunks and a bit", pattern(3 * CHUNK_SMALL + 5)),
    ]:
        prefix = bytes([len(small) + 1] * 8)
        small.append(
            {
                "name": name,
                "chunk_size": CHUNK_SMALL,
                "nonce_prefix_hex": hexed(prefix),
                "plaintext_hex": hexed(plain),
                "file_hex": hexed(backup_bytes(plain, prefix, CHUNK_SMALL)),
            }
        )
    full = pattern(wire.CHUNK + 1000)
    prefix = bytes([0x7F] * 8)
    large = backup_bytes(full, prefix, wire.CHUNK)
    return {
        "how": prose(
            "File = b'FBK1' | nonce_prefix (8 random bytes) | chunk_1 | ... | chunk_n. The",
            "plaintext is cut into chunk_size pieces (1 MiB = 1048576 in production); piece i",
            "(counting from 0) is sealed with ChaCha20-Poly1305(key 32 bytes), nonce = prefix |",
            "u32 big endian i, associated data b'more' (b'last' for the final piece), giving",
            "piece+16 bytes. The final piece is the one that reaches the end of the input: an",
            "input that is an exact multiple of the chunk size ends with its last full chunk (no",
            "empty piece), and an empty input is one empty chunk (16 bytes). Reading: the file",
            "needs at least the 12-byte header and one chunk of at least 16 bytes; check these",
            "lengths BEFORE decrypting (a nonce of the wrong length makes Go panic). Try 'more'",
            "then 'last' for each chunk; data after a 'last' chunk, no 'last' chunk at all, a",
            "wrong magic, a wrong key or a failed tag is an error (the product raises",
            "BackupError for every one of them).",
        ),
        "key_hex": hexed(BACKUP_KEY),
        "magic": wire.MAGIC.decode(),
        "production_chunk_size": wire.CHUNK,
        "tag_size": wire.TAG,
        "small": small,
        "large": {
            "chunk_size": wire.CHUNK,
            "nonce_prefix_hex": hexed(prefix),
            "plaintext_size": len(full),
            "plaintext_pattern": "byte i = i mod 251",
            "plaintext_sha256": hashlib.sha256(full).hexdigest(),
            "file_size": len(large),
            "file_sha256": hashlib.sha256(large).hexdigest(),
        },
        "reject": backup_rejects(bytes.fromhex(small[3]["file_hex"])),
    }


def documents() -> dict[str, Any]:
    """The host-worker crypto files of `contracts/vectors/`."""
    return {"vectors/sealed.json": sealed_vectors(), "vectors/fbk1.json": fbk1_vectors()}
