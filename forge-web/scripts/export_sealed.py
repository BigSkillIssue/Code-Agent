# ruff: noqa: E501
# (the `how` texts are prose that ships inside the vectors, one sentence per line reads best)
"""Test vectors for the host worker's own cryptography: sealed secrets (X25519, HKDF-SHA256,
ChaCha20-Poly1305) and the `FBK1` backup file format.

Both are made with the product's `seal` and `encrypt_file`; only the random values (ephemeral
key, nonces) are fixed. `FBK1` vectors with a small chunk size are made by shrinking the module's
chunk size for the run; the real size (1 MiB) is covered by a vector that carries digests only.
"""

import base64
import hashlib
import tempfile
from collections.abc import Iterator
from pathlib import Path
from typing import Any
from unittest import mock

from cryptography.hazmat.primitives.asymmetric.x25519 import X25519PrivateKey
from export_common import hexed
from export_random import scripted

from forge_hostworker import wire

RECIPIENT = bytes(range(32, 64))  # the host's X25519 private key, fake
EPHEMERAL = bytes(range(64, 96))  # the sender's one-time private key, fake
BACKUP_KEY = bytes(range(32))
CHUNK_SMALL = 16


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


def sealed_vectors() -> dict[str, Any]:
    """sealed.json: secrets sealed to a host."""
    cases = [
        sealed_case(b'{"DATABASE_URL": "postgres://user:pass@db/app"}', bytes(range(12))),
        sealed_case("ünï 🔐 {}".encode(), bytes([0xEE] * 12)),
        sealed_case(b"", bytes([0x01] * 12)),
    ]
    bad = dict(cases[0]["box"])
    sealed = bytearray(base64.b64decode(bad["sealed"]))
    sealed[0] ^= 1
    bad["sealed"] = base64.b64encode(bytes(sealed)).decode()
    return {
        "how": "seal(recipient_public_b64, data): pick a one-time X25519 key pair; shared = "
        "X25519(ephemeral_private, recipient_public); key = HKDF-SHA256(ikm=shared, length 32, "
        "salt=ephemeral_public(32 raw bytes) || recipient_public(32 raw bytes), "
        "info=b'forge-hostworker secrets v1'); sealed = ChaCha20-Poly1305(key).encrypt(nonce 12 "
        "random bytes, data, no associated data), ciphertext followed by the 16-byte tag. The "
        "result is the JSON object {ephemeral, nonce, sealed}, each standard base64 with padding. "
        "Opening recomputes shared with the recipient's private key and the sent ephemeral key. "
        "The plaintext the server seals is a JSON object of secret names and values (UTF-8).",
        "recipient_private_hex": hexed(RECIPIENT),
        "recipient_public_b64": base64.b64encode(raw_public(RECIPIENT)).decode(),
        "ephemeral_private_hex": hexed(EPHEMERAL),
        "ephemeral_public_b64": base64.b64encode(raw_public(EPHEMERAL)).decode(),
        "info": wire.SEAL_INFO.decode(),
        "generate": cases,
        "reject": [{"why": "one bit of the ciphertext changed", "box": bad}],
    }


def backup_bytes(plain: bytes, prefix: bytes, chunk: int) -> bytes:
    """The FBK1 file of `plain`, made with `chunk`-byte chunks."""
    with tempfile.TemporaryDirectory() as folder, mock.patch.object(wire, "CHUNK", chunk):
        source, target = Path(folder, "plain"), Path(folder, "sealed")
        source.write_bytes(plain)
        with scripted([prefix]):
            wire.encrypt_file(BACKUP_KEY, source, target)
        return target.read_bytes()


def pattern(size: int) -> bytes:
    """A repeatable, non-trivial plaintext of this size (byte i is i mod 251)."""
    return bytes(i % 251 for i in range(size))


def fbk1_vectors() -> dict[str, Any]:
    """fbk1.json: backup files."""
    small = []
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
    good = bytes.fromhex(small[3]["file_hex"])
    step = CHUNK_SMALL + wire.TAG  # one sealed chunk; the header before them is 12 bytes
    return {
        "how": "File = b'FBK1' | nonce_prefix (8 random bytes) | chunk_1 | ... | chunk_n. The plaintext "
        "is cut into chunk_size pieces (1 MiB = 1048576 in production); each piece i (counting from 0) "
        "is sealed with ChaCha20-Poly1305(key 32 bytes), nonce = prefix | u32 big endian i, and "
        "associated data b'more' (b'last' for the final piece), giving piece+16 bytes. The final "
        "piece is the one that reaches the end of the input: an input that is an exact multiple of "
        "the chunk size ends with its last full chunk (no empty piece), and an empty input is one "
        "empty chunk (16 bytes). A reader tries 'more' then 'last' per chunk; data after a 'last' "
        "chunk, no 'last' chunk at all, a wrong magic or a failed tag is an error.",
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
        "reject": [
            {
                "why": "wrong magic",
                "chunk_size": CHUNK_SMALL,
                "file_hex": hexed(b"FBK2" + good[4:]),
            },
            {
                "why": "cut off after the first chunk",
                "chunk_size": CHUNK_SMALL,
                "file_hex": hexed(good[: 12 + step]),
            },
            {
                "why": "last chunk missing its tag byte",
                "chunk_size": CHUNK_SMALL,
                "file_hex": hexed(good[:-1]),
            },
            {
                "why": "chunks swapped",
                "chunk_size": CHUNK_SMALL,
                "file_hex": hexed(
                    good[:12]
                    + good[12 + step : 12 + 2 * step]
                    + good[12 : 12 + step]
                    + good[12 + 2 * step :]
                ),
            },
            {
                "why": "data after the last chunk",
                "chunk_size": CHUNK_SMALL,
                "file_hex": hexed(good + b"\0" * 20),
            },
        ],
    }


def iter_chunks(file: bytes, chunk: int) -> Iterator[bytes]:
    """The plaintext chunks of an FBK1 file, by the product's reader (for tests)."""
    with tempfile.TemporaryDirectory() as folder, mock.patch.object(wire, "CHUNK", chunk):
        path = Path(folder, "sealed")
        path.write_bytes(file)
        yield from wire.decrypt_chunks(BACKUP_KEY, path)


def documents() -> dict[str, Any]:
    """The host-worker crypto files of `contracts/vectors/`."""
    return {"vectors/sealed.json": sealed_vectors(), "vectors/fbk1.json": fbk1_vectors()}
