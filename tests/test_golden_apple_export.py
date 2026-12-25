"""The golden Apple data in contracts/golden/apple (U41b, U41c) is current and clean."""

import importlib
import json
import sys
import tempfile
from pathlib import Path
from types import ModuleType

ROOT = Path(__file__).resolve().parents[1]
OUT = ROOT / "contracts" / "golden" / "apple"
HINT = "contracts/golden/apple is out of date: run `uv run python scripts/export_golden_apple.py`"
FILES = {
    "argv.json", "build-report.json", "devices.json", "listing.json", "parse-build.json",
    "schemes.json",
}  # fmt: skip


def load() -> ModuleType:
    """Import the exporter from scripts/ without making it a package."""
    scripts = str(ROOT / "scripts")
    if scripts not in sys.path:
        sys.path.insert(0, scripts)
    return importlib.import_module("export_golden_apple")


def on_disk() -> dict[str, str]:
    """Every generated file as name -> text with `\\n` endings (README.md is by hand)."""
    return {
        p.name: p.read_bytes().decode("utf-8").replace("\r\n", "\n")
        for p in sorted(OUT.glob("*.json"))
    }


def test_the_apple_files_are_current() -> None:
    files = load().build_files()
    assert set(files) == FILES
    assert files == on_disk(), HINT
    assert load().problems(files) == [], HINT


def test_the_export_is_deterministic_and_clean() -> None:
    exporter = load()
    first = exporter.build_files()
    assert first == exporter.build_files()
    private = [str(ROOT), str(Path.home()), tempfile.gettempdir()]
    for name, text in first.items():
        assert text.endswith("\n") and not text.endswith("\n\n") and "\r" not in text, name
        json.loads(text)
        for path in private:
            assert path not in text and json.dumps(path)[1:-1] not in text, name


def test_the_files_hold_what_the_cards_need() -> None:
    files = {name: json.loads(text) for name, text in load().build_files().items()}
    assert len(files["parse-build.json"]["cases"]) >= 30
    assert len(files["build-report.json"]["cases"]) >= 20
    argv = files["argv.json"]
    assert {c["platform"] for c in argv["builds"]} == {"ios", "ipados", "macos", "watchos"}
    assert {c["action"] for c in argv["builds"]} == {"build", "test", "archive"}
    assert len(argv["releases"]) >= 8 and len(argv["projects"]) >= 10
    listing = files["listing.json"]
    texts = [c["listing_json"] for c in listing["valid"]]
    assert all(t.startswith('{\n  "locale"') and not t.endswith("\n") for t in texts)
    assert all(c["errors"] for c in listing["invalid"])
    assert {b["value"] for b in listing["booleans"] if "result" in b} >= {"yes", "false", 0}
