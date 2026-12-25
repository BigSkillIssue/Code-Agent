"""Write `contracts/`: JSON Schemas of the wire models, their examples, the method table and the
test vectors.

    uv run python scripts/export_contracts.py            # write the files
    uv run python scripts/export_contracts.py --check    # fail if the files on disk are stale

The files are generated from the Python code and never edited by hand. Running it twice changes
nothing: keys are sorted, nothing depends on time, paths or the machine.
"""

import sys
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).resolve().parent))

import export_auth
import export_caddy_golden
import export_crypto
import export_frames
import export_host_net
import export_keys
import export_schemas
import export_sealed
import export_wire_examples
from export_common import CONTRACTS, files_of, write_all


def build() -> dict[str, str]:
    """Every contract file as `{path below contracts/: text}`, made in memory."""
    documents: dict[str, Any] = {}
    for part in (
        export_schemas.all_documents(),
        export_auth.documents(),
        export_crypto.documents(),
        export_keys.documents(),
        export_sealed.documents(),
        export_frames.documents(),
        export_caddy_golden.documents(),
        export_host_net.documents(),
        export_wire_examples.documents(),
    ):
        overlap = documents.keys() & part.keys()
        if overlap:
            raise SystemExit(f"two exporters write {sorted(overlap)}")
        documents.update(part)
    return files_of(documents)


def stale(files: dict[str, str], root: Path = CONTRACTS) -> list[str]:
    """The files whose content on disk differs from `files` (or are missing), plus unknown ones."""
    problems = [
        name
        for name, text in sorted(files.items())
        if not (root / name).is_file() or (root / name).read_bytes() != text.encode("utf-8")
    ]
    known = set(files)
    problems += [
        f"{path.relative_to(root).as_posix()} (not generated)"
        for path in sorted(root.rglob("*.json"))
        if path.relative_to(root).as_posix() not in known
    ]
    return problems


def main(argv: list[str]) -> int:
    """Write the files, or with --check only compare them."""
    files = build()
    if "--check" in argv:
        problems = stale(files)
        for name in problems:
            print(f"stale: {name}")
        return 1 if problems else 0
    changed = write_all(files)
    print(f"{len(files)} files, {len(changed)} changed")
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
