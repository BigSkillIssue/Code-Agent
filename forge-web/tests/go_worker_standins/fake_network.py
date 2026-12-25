"""Stand-ins for `wg`, `wg-quick`, `iptables` and `iptables-restore`: they change no network.

They keep whether the interface is up in wg.json and record every call with its input.
"""

import base64
import hashlib
import os
import sys
from pathlib import Path

from common import load, locked, record, save

STATE = "wg.json"


def public_half(private: str) -> str:
    """A key that belongs to the private one (no real curve: nobody computes with it here)."""
    return base64.b64encode(hashlib.sha256(private.strip().encode()).digest()).decode()


def wg(argv: list[str], folder: Path) -> int:
    """`genkey`, `pubkey`, `show` and `syncconf`."""
    given = sys.stdin.read() if argv[:1] == ["pubkey"] else ""
    record(folder, "wg", argv)  # never what came in: it is a private key
    if argv[:1] == ["genkey"]:
        print(base64.b64encode(os.urandom(32)).decode())
        return 0
    if argv[:1] == ["pubkey"]:
        print(public_half(given))
        return 0
    if argv[:1] == ["show"]:
        with locked(folder):
            return 0 if load(folder, STATE).get("up") else 1
    if argv[:1] == ["syncconf"]:
        return 0 if Path(argv[2]).is_file() else 1
    print(f"wg stand-in: {argv}", file=sys.stderr)
    return 64


def wg_quick(argv: list[str], folder: Path) -> int:
    """`up`, `down` and `strip`."""
    record(folder, "wg-quick", argv)
    config = Path(argv[1])
    if argv[0] == "strip":
        lines = config.read_text(encoding="utf-8").splitlines()
        print("\n".join(line for line in lines if not line.startswith(("Address", "#"))))
        return 0
    with locked(folder):
        up = bool(load(folder, STATE).get("up"))
        if up == (argv[0] == "up") or not config.is_file():
            return 1
        save(folder, STATE, {"up": argv[0] == "up"})
    return 0


def iptables(argv: list[str], folder: Path) -> int:
    """`-C` finds no rule, everything else works."""
    record(folder, "iptables", argv)
    return 1 if argv[:1] == ["-C"] else 0


def iptables_restore(argv: list[str], folder: Path) -> int:
    """Takes any rules."""
    record(folder, "iptables-restore", argv, stdin=sys.stdin.read())
    return 0
