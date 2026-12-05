"""The exported JSON Schemas in contracts/schemas are current and complete."""

import importlib.util
import json
from pathlib import Path
from types import ModuleType

from forge import events
from forge.tools import REGISTRY

ROOT = Path(__file__).resolve().parent.parent
SCHEMAS = ROOT / "contracts" / "schemas"
HINT = "contracts/schemas is out of date: run `uv run python scripts/export_schemas.py`"


def load_exporter() -> ModuleType:
    """Import scripts/export_schemas.py without making scripts/ a package."""
    spec = importlib.util.spec_from_file_location(
        "export_schemas", ROOT / "scripts" / "export_schemas.py"
    )
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def on_disk() -> dict[str, str]:
    """Every exported file as relative path -> text, read with `\\n` endings untouched."""
    return {
        p.relative_to(SCHEMAS).as_posix(): p.read_bytes().decode("utf-8")
        for p in SCHEMAS.rglob("*.json")
    }


def test_schemas_are_current() -> None:
    expected = load_exporter().build_schemas()
    actual = on_disk()
    missing = sorted(set(expected) - set(actual))
    orphans = sorted(set(actual) - set(expected))
    stale = sorted(p for p in set(expected) & set(actual) if expected[p] != actual[p])
    assert not (missing or orphans or stale), (
        f"{HINT}; missing={missing} orphans={orphans} stale={stale}"
    )


def test_export_is_deterministic_and_clean() -> None:
    exporter = load_exporter()
    first = exporter.build_schemas()
    assert first == exporter.build_schemas()
    for path, text in first.items():
        assert text.endswith("\n") and "\r" not in text, path
        assert json.loads(text) is not None
        assert str(ROOT) not in text, f"{path} contains an absolute path"


def test_sixteen_events_and_a_union() -> None:
    assert len(events.EVENT_TYPES) == 16
    files = on_disk()
    for event in events.EVENT_TYPES:
        assert f"events/{event.__name__}.json" in files
    union = json.loads(files["events/AnyEvent.json"])
    assert len(union["oneOf"]) == 16


def test_every_tool_has_a_file() -> None:
    files = on_disk()
    assert len(REGISTRY) == 45
    for name, tool in REGISTRY.items():
        data = json.loads(files[f"tools/{name}.json"])
        assert data == {
            "name": name,
            "description": tool.spec.description,
            "parameters": tool.spec.parameters,
        }
    assert {p for p in files if p.startswith("tools/")} == {f"tools/{n}.json" for n in REGISTRY}


def test_index_lists_every_file() -> None:
    files = on_disk()
    listed = {e["file"] for e in json.loads(files["index.json"])["files"]}
    assert listed == set(files) - {"index.json"}


def test_validation_and_serialization_schemas_agree() -> None:
    exporter = load_exporter()
    for _, models in exporter.GROUPS:
        for model in models:
            assert exporter.model_schema(model, "validation") == exporter.model_schema(
                model, "serialization"
            ), f"{model.__name__}: export *.input.json and *.output.json separately"
