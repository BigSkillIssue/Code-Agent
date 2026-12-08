"""contracts/examples/: the wire examples of the workers (host, Windows, devices) are current, cover
every model of those groups, and the Python models themselves (both device_wire copies) accept
every valid example as dumped and refuse every invalid one. The Go port reads the same files."""

import importlib
import json
import sys
from pathlib import Path
from typing import Any, cast

import pytest
from pydantic import BaseModel, ValidationError

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "scripts"))

import export_contracts  # noqa: E402
import export_wire_examples  # noqa: E402

CONTRACTS = ROOT / "contracts"
GROUPS = ("host", "windows", "devices")


def load(name: str) -> Any:
    """A contract file's JSON."""
    return json.loads((CONTRACTS / name).read_text(encoding="utf-8"))


def entries() -> list[dict[str, Any]]:
    """The index entries of the worker groups."""
    return [e for e in load("schemas/index.json")["schemas"] if e["group"] in GROUPS]


def model(source: str) -> type[BaseModel]:
    """The class behind `module:Name`, imported fresh from its module (not from the exporter)."""
    module, name = source.split(":")
    return cast(type[BaseModel], getattr(importlib.import_module(module), name))


def examples(entry: dict[str, Any]) -> dict[str, Any]:
    """The example file of an index entry."""
    return cast(dict[str, Any], load(f"examples/{entry['group']}/{entry['name']}.json"))


def sources(entry: dict[str, Any]) -> list[str]:
    """Every module that defines the model (two for the device models)."""
    return [entry["source"], *entry.get("also", [])]


def ids() -> list[str]:
    return [f"{e['group']}/{e['name']}" for e in entries()]


def test_examples_are_current_and_part_of_the_export() -> None:
    """The exporter's files are on disk byte for byte, and export_contracts writes them too."""
    built = export_contracts.build()
    documents = export_wire_examples.documents()
    assert documents and all(path.startswith("examples/") for path in documents)
    for path in documents:
        assert path in built, path
        assert (CONTRACTS / path).read_text(encoding="utf-8") == built[path], path
    on_disk = {p.relative_to(CONTRACTS).as_posix() for p in (CONTRACTS / "examples").rglob("*")}
    on_disk -= {f"examples/{group}" for group in GROUPS}
    assert on_disk == set(documents)


def test_every_worker_model_has_examples() -> None:
    """One file per schema of the three groups: valid and invalid cases, the first valid one with
    every field, and every optional field left out somewhere (so its default is shown)."""
    index = load("schemas/index.json")
    assert len(entries()) == sum(index["per_group"][group] for group in GROUPS)
    files = {p.relative_to(CONTRACTS).as_posix() for p in (CONTRACTS / "examples").rglob("*.json")}
    assert files == {f"examples/{e['group']}/{e['name']}.json" for e in entries()}
    for entry in entries():
        found, schema = examples(entry), load(entry["file"])
        assert found["model"] == entry["name"] and found["source"] == entry["source"]
        assert found["valid"] and found["invalid"], entry["name"]
        assert set(found["valid"][0]["input"]) == set(schema["properties"]), entry["name"]
        optional = set(schema["properties"]) - set(schema.get("required", []))
        for field in optional:
            assert any(field not in case["input"] for case in found["valid"]), (entry, field)
        whys = [case["why"] for case in found["valid"] + found["invalid"]]
        assert len(whys) == len(set(whys)), entry["name"]


@pytest.mark.parametrize("entry", entries(), ids=ids())
def test_python_accepts_every_valid_example_as_dumped(entry: dict[str, Any]) -> None:
    """Read as JSON (as on the wire), each valid input gives the dump, and the dump reads back."""
    for source in sources(entry):
        cls = model(source)
        for case in examples(entry)["valid"]:
            read = cls.model_validate_json(json.dumps(case["input"]))
            assert read.model_dump(mode="json") == case["dump"], (source, case["why"])
            again = cls.model_validate_json(json.dumps(case["dump"]))
            assert again.model_dump(mode="json") == case["dump"], (source, case["why"])
            assert json.loads(read.model_dump_json()) == case["dump"], (source, case["why"])


@pytest.mark.parametrize("entry", entries(), ids=ids())
def test_python_refuses_every_invalid_example(entry: dict[str, Any]) -> None:
    """Each invalid input is refused by every module that defines the model."""
    for source in sources(entry):
        cls = model(source)
        for case in examples(entry)["invalid"]:
            with pytest.raises(ValidationError):
                cls.model_validate_json(json.dumps(case["input"]))


def test_the_python_tests_cases_are_examples() -> None:
    """The cases of the Python tests that check these models directly are kept as invalid examples
    (the Go tests run over them), under the words the exporter gives them."""
    expected = {
        "host/ServicePlan": {"secrets hold values", "env sets PORT", "root ../x", "root /etc",
                             "bad image", "python without command", "runtime ruby",
                             "health without slash"},
        "host/HostJob": {"the plan of another app", "a stop job with a plan"},
        "host/DeployPlan": {"the same service twice"},
        "host/JoinRequest": {"wg key not base64", "wg key of 31 bytes", "key of 33 bytes",
                             "endpoint without port", "endpoint port 0", "endpoint port 70000",
                             "endpoint [not-an-ip]", "endpoint with a space"},
        "host/MeshView": {f"address {a}" for a in ("10.89.0.2", "10.90.0.1", "10.90.0.0",
                                                   "300.1.1.1", "10.90.0.2/24")},
        "host/MeshRule": {"from after to", "a source outside"},
        "host/MeshPeer": {"label with a line break", "label Forge Web", "short key",
                          "outside the network", "a whole network", "the broadcast address",
                          "endpoint with a line break", "endpoint without port"},
    }  # fmt: skip
    for name, whys in expected.items():
        group, model_name = name.split("/")
        found = load(f"examples/{group}/{model_name}.json")
        assert whys <= {case["why"] for case in found["invalid"]}, name
    poll = load("examples/host/PollAnswer.json")["valid"]
    dumps = {case["why"]: case["dump"] for case in poll}
    assert dumps["an older server"] == {"job": None, "roles": ["apps"], "mesh_revision": 0}
    assert dumps["an unknown role is left out"]["roles"] == ["storage"]
    static = load("examples/host/ServicePlan.json")["valid"][1]
    assert static["why"] == "static without command" and static["dump"]["command"] == []
