"""Shared helpers of the contract exporters: where files go and how they are written.

Every exporter builds its files in memory as `{relative path: text}`, so the same code writes
them and lets a test check that the files on disk are current.
"""

import json
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parent.parent
CONTRACTS = ROOT / "contracts"

# Fixed, obviously fake inputs: no real key ever appears in a vector.
MASTER = bytes(range(32))  # 0x00..0x1f
OLD_MASTER = bytes(range(32, 64))  # 0x20..0x3f
OLDER_MASTER = bytes(range(64, 96))  # 0x40..0x5f
FIXED_TIME = 1_700_000_000  # 2023-11-14T22:13:20Z


def dump(value: Any) -> str:
    """JSON the way every contract file is written: sorted keys, 2 spaces, UTF-8, one final LF."""
    return json.dumps(value, indent=2, sort_keys=True, ensure_ascii=False) + "\n"


def files_of(documents: dict[str, Any]) -> dict[str, str]:
    """`{path: JSON value}` as `{path: file text}`."""
    return {path: dump(value) for path, value in documents.items()}


def write_all(files: dict[str, str], root: Path = CONTRACTS) -> list[str]:
    """Write the files (LF line endings, UTF-8) and return the paths that changed."""
    changed: list[str] = []
    for relative, text in sorted(files.items()):
        target = root / relative
        target.parent.mkdir(parents=True, exist_ok=True)
        data = text.encode("utf-8")
        if not target.exists() or target.read_bytes() != data:
            target.write_bytes(data)
            changed.append(relative)
    return changed


def hexed(data: bytes) -> str:
    """Bytes as lower-case hex."""
    return data.hex()
