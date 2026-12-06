"""The golden provider recordings and template manifests in contracts/golden are current."""

import importlib.util
import json
from pathlib import Path
from types import ModuleType

import pytest

ROOT = Path(__file__).resolve().parent.parent
GOLDEN = ROOT / "contracts" / "golden"
HINT = "run `uv run python scripts/export_golden_providers.py` / `export_golden_templates.py`"


def load_exporter(name: str) -> ModuleType:
    """Import scripts/<name>.py without making scripts/ a package."""
    spec = importlib.util.spec_from_file_location(name, ROOT / "scripts" / f"{name}.py")
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def forbidden_strings() -> list[str]:
    """Local paths in plain and JSON-escaped form."""
    paths = [str(ROOT), str(Path.home())]
    return [form for p in paths for form in (p, json.dumps(p)[1:-1])]


def read_json(path: Path) -> dict[str, object]:
    """A JSON file as data."""
    data: dict[str, object] = json.loads(path.read_text(encoding="utf-8"))
    return data


def test_provider_recordings_are_current() -> None:
    exporter = load_exporter("export_golden_providers")
    files = exporter.build_files()
    assert exporter.out_of_date(files, GOLDEN / "providers") == [], HINT
    assert len([f for f in files if f.startswith("openai_chat/")]) >= 30
    assert len([f for f in files if f.startswith("openai_responses/")]) >= 15


def test_provider_recordings_are_deterministic_and_clean() -> None:
    exporter = load_exporter("export_golden_providers")
    first = exporter.build_files()
    assert exporter.build_files() == first
    for rel, text in first.items():
        assert "\r" not in text, rel
        assert not any(bad in text for bad in forbidden_strings()), rel
        assert "sk-" not in text.replace("sk-test", ""), rel


def test_provider_recordings_hold_requests_waits_and_results() -> None:
    folder = GOLDEN / "providers" / "openai_chat"
    exhausted = read_json(folder / "retries_are_exhausted.json")
    assert exhausted["sleeps"] == [1, 2, 4, 8, 16]
    assert isinstance(exhausted["exchanges"], list) and len(exhausted["exchanges"]) == 6
    expected = exhausted["expected"]
    assert isinstance(expected, dict) and expected["error"]["kind"] == "overloaded"
    text = read_json(folder / "text_and_usage.json")
    exchanges = text["exchanges"]
    assert isinstance(exchanges, list)
    assert exchanges[0]["request"]["headers"]["authorization"] == "Bearer sk-test"
    final = text["expected"]["items"][-1]  # type: ignore[index]
    assert final["done"]["parts"][0]["text"] == "Hello"


def test_template_manifests_are_current() -> None:
    exporter = load_exporter("export_golden_templates")
    files = exporter.build_files()
    assert exporter.out_of_date(files, GOLDEN / "templates") == [], HINT
    assert len([f for f in files if f.startswith("manifests/fullstack/")]) == 32
    assert exporter.build_files() == files
    for rel, text in files.items():
        assert not any(bad in text for bad in forbidden_strings()), rel


def test_image_hash_ignores_the_zlib_level() -> None:
    import struct
    import zlib

    from forge.apple_template import gradient_png

    exporter = load_exporter("export_golden_templates")
    original = gradient_png(16, (10, 20, 30), (200, 100, 50))
    idat = original.index(b"IDAT")
    (length,) = struct.unpack(">I", original[idat - 4 : idat])
    raw = zlib.decompress(original[idat + 4 : idat + 4 + length])
    body = b"IDAT" + zlib.compress(raw, 1)
    chunk = struct.pack(">I", len(body) - 4) + body + struct.pack(">I", zlib.crc32(body))
    rebuilt = original[: idat - 4] + chunk + original[idat + 8 + length :]
    assert rebuilt != original
    assert exporter.png_content_hash(rebuilt) == exporter.png_content_hash(original)


def test_cli_features_come_from_the_cli() -> None:
    exporter = load_exporter("export_golden_templates")
    assert exporter.cli_features(("digital_goods",)) == ["payments", "apple", "digital_goods"]
    assert exporter.cli_features(("android",)) == ["android"]


def test_template_rejections_are_current_and_index_is_complete() -> None:
    exporter = load_exporter("export_golden_templates")
    out = GOLDEN / "templates"
    on_disk = (out / "rejections.json").read_bytes().decode("utf-8").replace("\r\n", "\n")
    assert on_disk == exporter.rejections(), HINT
    index = read_json(out / "index.json")["files"]
    assert isinstance(index, list)
    assert sorted([*index, "index.json"]) == sorted(exporter.on_disk(out))
    assert not any(Path(rel).is_absolute() or ".." in rel for rel in index)


@pytest.mark.parametrize("folder", ["openai_chat", "openai_responses"])
def test_every_recording_is_indexed(folder: str) -> None:
    index = read_json(GOLDEN / "providers" / "index.json")["files"]
    assert isinstance(index, list)
    on_disk = sorted(p.name for p in (GOLDEN / "providers" / folder).glob("*.json"))
    assert on_disk == sorted(Path(f).name for f in index if f.startswith(f"{folder}/"))
