"""The server's master secret and what is derived from it.

One random master key lives in `<data dir>/secret.key` (readable by the server's user only), never
in the database. Purpose keys are derived from it with HMAC, so a stolen database alone does not
reveal stored API keys or let anyone mint gateway tokens.
"""

import base64
import hashlib
import hmac
import os
import re
import secrets
import sys
from pathlib import Path

from cryptography.fernet import Fernet, InvalidToken, MultiFernet

KEY_FILE = "secret.key"
KEY_BYTES = 32
KEY_HEX = re.compile(rf"[0-9a-fA-F]{{{2 * KEY_BYTES}}}")


class VaultError(Exception):
    """A stored secret could not be decrypted (wrong or rotated master key)."""


class MasterKeyError(ValueError):
    """The master key file holds no key the server could have written."""


def load_master_key(data_dir: Path) -> bytes:
    """The master key, created on first use."""
    path = data_dir / KEY_FILE
    if path.is_file():
        return read_master_key(path)
    data_dir.mkdir(parents=True, exist_ok=True)
    key = secrets.token_bytes(KEY_BYTES)
    flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL
    fd = os.open(path, flags, 0o600)
    with os.fdopen(fd, "w", encoding="ascii") as handle:
        handle.write(key.hex() + "\n")
    if sys.platform != "win32":
        os.chmod(path, 0o600)
    return key


def read_master_key(path: Path) -> bytes:
    """The key in an existing key file: its first word, exactly 64 hex characters (32 bytes)."""
    try:
        words = path.read_text(encoding="ascii").split()
    except UnicodeDecodeError:
        words = []
    # A short key (even "00ff") used to be accepted and would have protected nothing.
    if not words or not KEY_HEX.fullmatch(words[0]):
        raise MasterKeyError(
            f"{path} does not hold a master key: it must start with {2 * KEY_BYTES} hex "
            f"characters ({KEY_BYTES} bytes), as the server writes it. Restore the file from "
            "a backup; a new key cannot read the secrets stored with the old one."
        )
    return bytes.fromhex(words[0])


class Vault:
    """Derived keys and encryption of stored secrets."""

    def __init__(self, master: bytes, previous: list[bytes] | None = None) -> None:
        self.master = master
        keys = [master, *(previous or [])]
        self._fernet = MultiFernet([Fernet(self._fernet_key(k)) for k in keys])

    @staticmethod
    def _fernet_key(master: bytes) -> bytes:
        return base64.urlsafe_b64encode(hmac.new(master, b"fernet", hashlib.sha256).digest())

    def derive(self, purpose: str) -> bytes:
        """A key for one purpose (gateway tokens, sessions, …)."""
        return hmac.new(self.master, purpose.encode("utf-8"), hashlib.sha256).digest()

    def encrypt(self, secret: str) -> str:
        """Encrypt a secret for storage."""
        return self._fernet.encrypt(secret.encode("utf-8")).decode("ascii")

    def decrypt(self, stored: str) -> str:
        """Decrypt a stored secret."""
        try:
            return self._fernet.decrypt(stored.encode("ascii")).decode("utf-8")
        except (InvalidToken, UnicodeError):  # a token or a plaintext that is not text
            raise VaultError("a stored secret cannot be decrypted with this master key") from None


def sign(key: bytes, message: str) -> str:
    """A short URL-safe HMAC signature."""
    digest = hmac.new(key, message.encode("utf-8"), hashlib.sha256).digest()
    return base64.urlsafe_b64encode(digest).decode("ascii").rstrip("=")[:43]


def digits(text: str) -> bool:
    """Whether text is a number in ASCII digits (isdigit() alone also takes '²' or '٣')."""
    return text.isascii() and text.isdigit()


def same_secret(expected: str, given: str) -> bool:
    """Whether a secret someone sent equals the expected one, in constant time."""
    # As bytes: compare_digest raises TypeError for a str that is not ASCII, which turned a
    # stray character in a cookie, header or query into a server error instead of a "no".
    return hmac.compare_digest(
        expected.encode("utf-8", "surrogatepass"), given.encode("utf-8", "surrogatepass")
    )


def signed(key: bytes, message: str, signature: str) -> bool:
    """Whether `signature` is `sign(key, message)`, compared in constant time."""
    return same_secret(sign(key, message), signature)
