"""Shared helpers of the golden exporters: deterministic JSON, normalisation, file writing."""

import json
import re
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parent.parent
GOLDEN = ROOT / "contracts" / "golden"
EVALS_DIR = ROOT / "evals"
FAKE_DIR = ROOT / "tests" / "fixtures" / "fake"

SESSION = "S1"
# Fields that hold a point in time or a duration; they are replaced by 0.
TIME_FIELDS = frozenset({"ts", "seconds", "elapsed_s", "duration_s"})
PYTEST_TIME = re.compile(r"\bin \d+(?:\.\d+)?s\b")
BASH_DURATION = re.compile(r"\bduration: \d+(?:\.\d+)?s\b")
REPORT_TOKENS = re.compile(r"\((\d+) in, (\d+) out tokens\)")
# Fields whose value depends on the machine (the estimate counts the system prompt, which holds
# the working folder, the OS release, the shells and the date).
MACHINE_FIELDS = frozenset({"input_tokens"})


def dump(data: object) -> str:
    """Deterministic JSON text: sorted keys, two-space indent, one trailing newline."""
    return json.dumps(data, indent=2, sort_keys=True, ensure_ascii=False) + "\n"


def path_forms(path: Path) -> list[str]:
    """Every spelling of a path an event may contain, longest first."""
    forms: set[str] = set()
    for variant in (path, path.resolve()):
        forms.update({str(variant), variant.as_posix()})
    return sorted((f for f in forms if f), key=len, reverse=True)


class Normalizer:
    """Replaces everything that changes between runs by a fixed placeholder."""

    def __init__(self, places: dict[str, Path], session_ids: list[str] | None = None) -> None:
        """`places` maps a placeholder such as `<repo>` to the real folder it stands for."""
        pairs = [(name, form) for name, path in places.items() for form in path_forms(path)]
        self.places = sorted(pairs, key=lambda item: len(item[1]), reverse=True)
        self.session_ids = session_ids or []

    def text(self, value: str) -> str:
        """Normalise one string: folders, session ids and pytest timings."""
        for name, form in self.places:
            value = value.replace(form, name)
        for sid in self.session_ids:
            value = value.replace(sid, SESSION)
        value = PYTEST_TIME.sub("in 0.00s", value)
        value = BASH_DURATION.sub("duration: 0.0s", value)
        return REPORT_TOKENS.sub(r"(0 in, \2 out tokens)", value)

    def walk(self, node: Any, key: str = "") -> Any:
        """Normalise a parsed JSON value; time fields become 0."""
        if isinstance(node, dict):
            return {k: self.walk(v, k) for k, v in node.items()}
        if isinstance(node, list):
            return [self.walk(item, key) for item in node]
        if isinstance(node, str):
            return self.text(node)
        if key in TIME_FIELDS | MACHINE_FIELDS and isinstance(node, int | float):
            return 0
        return node


def write_files(files: dict[str, str], out_dir: Path) -> list[str]:
    """Write text files (LF only), delete stale ones; returns the relative paths that changed."""
    changed: list[str] = []
    for rel, text in files.items():
        target = out_dir / rel
        if target.is_file() and target.read_bytes() == text.encode("utf-8"):
            continue
        target.parent.mkdir(parents=True, exist_ok=True)
        with target.open("w", encoding="utf-8", newline="\n") as handle:
            handle.write(text)
        changed.append(rel)
    for path in sorted(p for p in out_dir.rglob("*") if p.is_file()) if out_dir.is_dir() else []:
        rel = path.relative_to(out_dir).as_posix()
        if rel not in files:
            path.unlink()
            changed.append(rel)
    for folder in sorted(out_dir.rglob("*"), reverse=True) if out_dir.is_dir() else []:
        if folder.is_dir() and not any(folder.iterdir()):
            folder.rmdir()
    return changed


def read_files(out_dir: Path) -> dict[str, str]:
    """Every file under `out_dir` as relative path -> text with `\\n` endings."""
    if not out_dir.is_dir():
        return {}
    return {
        p.relative_to(out_dir).as_posix(): p.read_bytes().decode("utf-8").replace("\r\n", "\n")
        for p in sorted(out_dir.rglob("*"))
        if p.is_file()
    }
