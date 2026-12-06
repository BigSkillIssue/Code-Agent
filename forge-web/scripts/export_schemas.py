"""JSON Schemas of every wire model (sandbox, Mac, host, Windows, devices) and the method table.

The schemas come from the pydantic models themselves. What a schema cannot say (custom validators
such as "a build job has build parameters, and only those") is listed under `x-validators`, with
the validator's docstring, so a port knows what else to check.
"""

import ast
import importlib
import inspect
import re
from pathlib import Path
from typing import Any

from export_common import ROOT
from pydantic import BaseModel, TypeAdapter

# group -> modules whose own models are wire models.
MODULES: dict[str, list[str]] = {
    "sandbox": ["forge_sandbox.protocol", "forge_sandbox.methods"],
    "mac": ["forge_macworker.wire"],
    "host": ["forge_hostworker.wire", "forge_hostworker.mesh_wire", "forge_hostworker.blob_wire"],
    "windows": ["forge_winworker.wire"],
    "devices": ["forge_hostworker.device_wire", "forge_winworker.device_wire"],
}
# Models that only serve as a base class and never travel.
ABSTRACT = {"Params"}
SANDBOX_SRC = ROOT / "packages" / "sandbox" / "src" / "forge_sandbox"
METHOD_NAME = re.compile(r"[a-z]+\.[a-z_]+")

# Arguments of the channel kinds (docs/PROTOCOL.md, "Channel kinds").
CHANNELS: dict[str, dict[str, str | None]] = {
    "chat": {"opened_by": "server", "args": "ChatAttachArgs"},
    "pty": {"opened_by": "server", "args": "PtyAttachArgs"},
    "connect": {"opened_by": "server", "args": "ConnectArgs"},
    "forward": {"opened_by": "daemon", "args": "ForwardArgs"},
}
NOTIFICATIONS = {"procs.exited": {"from": "daemon", "params": {"id": "str", "exit_code": "int"}}}


def models_of(module_name: str) -> dict[str, type[BaseModel]]:
    """The pydantic models a module defines itself (not the ones it imports)."""
    module = importlib.import_module(module_name)
    found = {
        name: cls
        for name, cls in vars(module).items()
        if inspect.isclass(cls)
        and issubclass(cls, BaseModel)
        and cls.__module__ == module_name
        and name not in ABSTRACT
    }
    return dict(sorted(found.items()))


def validators_of(cls: type[BaseModel]) -> list[dict[str, Any]]:
    """The custom validators of a model: what they check, in their own words."""
    decorators = cls.__pydantic_decorators__
    found: list[dict[str, Any]] = []
    for name, field_validator in decorators.field_validators.items():
        found.append(
            {
                "name": name,
                "fields": list(field_validator.info.fields),
                "check": inspect.getdoc(field_validator.func) or "",
            }
        )
    for name, model_validator in decorators.model_validators.items():
        found.append(
            {"name": name, "fields": [], "check": inspect.getdoc(model_validator.func) or ""}
        )
    return sorted(found, key=lambda item: str(item["name"]))


def schema_of(cls: type[BaseModel]) -> dict[str, Any]:
    """The JSON Schema of one model (self-contained, with its `$defs`) plus its extra checks."""
    schema = cls.model_json_schema()
    extra = validators_of(cls)
    if extra:
        schema["x-validators"] = extra
    return schema


def schema_documents() -> dict[str, Any]:
    """`schemas/<group>/<Model>.json` for every model, and `schemas/index.json`."""
    documents: dict[str, Any] = {}
    index: list[dict[str, Any]] = []
    for group, modules in MODULES.items():
        seen: dict[str, dict[str, Any]] = {}
        for module in modules:
            for name, cls in models_of(module).items():
                schema = schema_of(cls)
                source = f"{module}:{name}"
                if name in seen:  # the same model in two workers: it must be the same schema
                    if seen[name]["schema"] != schema:
                        raise SystemExit(f"{source} differs from {seen[name]['entry']['source']}")
                    seen[name]["entry"].setdefault("also", []).append(source)
                    continue
                path = f"schemas/{group}/{name}.json"
                entry: dict[str, Any] = {
                    "group": group,
                    "name": name,
                    "source": source,
                    "file": path,
                    "fields": sorted(cls.model_fields),
                }
                seen[name] = {"schema": schema, "entry": entry}
                documents[path] = schema
                index.append(entry)
    documents["schemas/sandbox/ControlMessage.json"] = control_schema()
    index.append(
        {
            "group": "sandbox",
            "name": "ControlMessage",
            "file": "schemas/sandbox/ControlMessage.json",
            "source": "forge_sandbox.protocol:ControlMessage",
            "fields": ["type"],
            "note": "union of Hello, Request, Response, Notify by `type`",
        }
    )
    documents["schemas/index.json"] = {
        "schemas": index,
        "count": len(index),
        "per_group": {
            group: sum(1 for entry in index if entry["group"] == group) for group in MODULES
        },
    }
    return documents


def control_schema() -> dict[str, Any]:
    """The schema of the union of control-channel messages (hello, request, response, notify)."""
    from forge_sandbox.protocol import ControlMessage

    return TypeAdapter(ControlMessage).json_schema()


def registrations(path: Path) -> list[tuple[str, str | None, str, str]]:
    """The handler-table entries of one source file: (method name, parameter model, handler name,
    kind). Read from the syntax tree; any `method(...)` call that is not a table entry in one of the
    known shapes stops the export, so a new shape is never skipped silently."""
    tree = ast.parse(path.read_text(encoding="utf-8"))
    found: list[tuple[str, str | None, str, str]] = []
    calls_seen = tabled = 0
    for node in ast.walk(tree):
        if (
            isinstance(node, ast.Call)
            and isinstance(node.func, ast.Name)
            and node.func.id == "method"
        ):
            calls_seen += 1
        if not isinstance(node, ast.Dict):
            continue
        for key, value in zip(node.keys, node.values, strict=True):
            if not (isinstance(key, ast.Constant) and isinstance(key.value, str)):
                continue
            if not METHOD_NAME.fullmatch(key.value):
                continue
            if not is_handler(value):  # e.g. Forge config overrides in worker.py
                continue
            found.append((key.value, *entry_of(value, path)))
            tabled += isinstance(value, ast.Call)
    if calls_seen != tabled:
        raise SystemExit(
            f"{path.name}: {calls_seen - tabled} method(...) call(s) outside a handler table"
        )
    return found


def is_handler(value: ast.expr) -> bool:
    """A table value of one of the two known shapes: `method(...)` or `self.<handler>`."""
    if isinstance(value, ast.Call):
        return isinstance(value.func, ast.Name) and value.func.id == "method"
    return isinstance(value, ast.Attribute) and ast.unparse(value).startswith("self.")


def entry_of(value: ast.expr, path: Path) -> tuple[str | None, str, str]:
    """(parameter model, handler name, kind) of one table value: `method(Model, handler)` or a
    bare `self.handler` (a handler that takes the raw parameters)."""
    if isinstance(value, ast.Call):
        model, handler = value.args
        if not isinstance(model, ast.Name):
            raise SystemExit(f"{path.name}: unexpected parameter model {ast.unparse(model)}")
        return model.id, ast.unparse(handler).removeprefix("self."), "validated"
    if isinstance(value, ast.Attribute):
        return None, ast.unparse(value).removeprefix("self."), "raw"
    raise SystemExit(f"{path.name}: unexpected handler {ast.unparse(value)}")


def method_table() -> dict[str, Any]:
    """Every control-channel method with its parameter model and handler, read from the tables."""
    methods: dict[str, Any] = {}
    for path in sorted(SANDBOX_SRC.rglob("*.py")):
        if path.name == "methods.py":
            continue
        module = ".".join(["forge_sandbox", *path.relative_to(SANDBOX_SRC).with_suffix("").parts])
        for name, model, handler, kind in registrations(path):
            if name in methods:
                raise SystemExit(f"{name} is registered twice")
            methods[name] = {"params": model, "handler": handler, "kind": kind, "module": module}
    return {
        "methods": dict(sorted(methods.items())),
        "notifications": NOTIFICATIONS,
        "channels": CHANNELS,
        "count": len(methods),
        "note": "params null: the handler takes the raw parameter object without a model "
        "(kind `raw`, procs.list); every parameter model forbids unknown keys and is in "
        "schemas/sandbox/<model>.json.",
    }


def all_documents() -> dict[str, Any]:
    """Everything this module exports."""
    documents = schema_documents()
    documents["methods.json"] = method_table()
    return documents
