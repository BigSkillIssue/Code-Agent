"""Test vectors for the master key: its file and the purpose keys derived from it.

Made with the product's own functions; the keys are obviously fake (bytes 0x00..0x1f).
"""

from pathlib import Path
from tempfile import TemporaryDirectory
from typing import Any

from export_common import MASTER, hexed, prose

from forge_web.hosting import mesh
from forge_web.vault import KEY_FILE, Vault, load_master_key

PURPOSES = [
    "gateway-token",
    "second-factor",
    "oauth-flow",
    "preview",
    "domain-verify",
    mesh.KEY_PURPOSE,
    "fernet",
]


def key_file_rejects() -> list[dict[str, Any]]:
    """What load_master_key does with files that are not a 32-byte hex key."""
    cases = [
        ("not hex", "zz\n", None),
        ("empty file", "", None),
        ("a short key", "00ff\n", None),
        ("31 bytes", hexed(MASTER)[:-2] + "\n", None),
        ("33 bytes", hexed(MASTER) + "00\n", None),
        ("an odd number of hex characters", hexed(MASTER)[:-1] + "\n", None),
        ("two lines: the first word is the key", hexed(MASTER) + "\nextra\n", None),
        ("upper-case hex", hexed(MASTER).upper() + "\n", None),
        ("no final line feed", hexed(MASTER), None),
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
            "first whitespace-separated word, which must be exactly 64 hex characters (either",
            "case), else the server refuses to start (MasterKeyError, SEC-W7: a short key such",
            "as '00ff' used to be accepted). 'fernet' is the one purpose",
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


def documents() -> dict[str, Any]:
    """The master key file of `contracts/vectors/`."""
    return {"vectors/purpose_keys.json": purpose_key_vectors()}
