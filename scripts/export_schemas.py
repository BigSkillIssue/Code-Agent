"""Export Forge's wire contracts (events, messages, plan, ports, config, tools) as JSON Schema."""

import json
import sys
from pathlib import Path
from typing import Any

from pydantic import BaseModel, TypeAdapter

from forge import (
    app_manifest,
    apple_listing,
    apple_review,
    blueprint,
    checks,
    config,
    events,
    hooks,
    pipeline,
    plan,
    ports,
    release_review,
    todos,
)
from forge.providers import base
from forge.runtime import attachments
from forge.tools import REGISTRY

ROOT = Path(__file__).resolve().parent.parent
OUT_DIR = ROOT / "contracts" / "schemas"

# Validation mode: it describes what a reader must accept. The wire (serialization) shape of every
# exported model is identical today; tests/test_contracts_export.py fails if that ever changes.
MODE: Any = "validation"

MESSAGE_MODELS: tuple[type[BaseModel], ...] = (
    base.TextPart,
    base.ImagePart,
    base.ToolCall,
    base.ToolResult,
    base.Message,
    base.Usage,
    base.ToolSpec,
    base.Capabilities,
    base.ChatRequest,
    base.StreamItem,
)
PLAN_MODELS: tuple[type[BaseModel], ...] = (
    plan.Question,
    plan.TaskSpec,
    plan.Step,
    plan.Plan,
    todos.Todo,
)
PORT_MODELS: tuple[type[BaseModel], ...] = (
    ports.Turn,
    ports.Conversation,
    ports.Session,
    ports.Command,
    ports.CommandResult,
    ports.SandboxPolicy,
    ports.Answer,
    ports.Approval,
    ports.PageView,
    ports.AppleIssue,
    ports.AppleBuildResult,
    ports.AppleScreen,
)
EVENT_MODELS: tuple[type[BaseModel], ...] = (
    *events.EVENT_TYPES,
    events.GuidelineFinding,
    events.ReleaseFinding,
)
APP_MODELS: tuple[type[BaseModel], ...] = (app_manifest.AppManifest, app_manifest.ManifestProblem)
CONFIG_MODELS: tuple[type[BaseModel], ...] = (config.ForgeConfig,)

API_MODELS: tuple[type[BaseModel], ...] = (
    pipeline.Report,
    attachments.Attachment,
    hooks.HookOutcome,
)
# Models of structured model answers; three modules define a `ReviewAnswer`, so files are named
# `<module>.<Class>`.
STRUCTURED_MODELS: tuple[type[BaseModel], ...] = (
    checks.Verdict,
    blueprint.Blueprint,
    pipeline.ReviewAnswer,
    apple_review.ReviewAnswer,
    release_review.ReviewAnswer,
    apple_listing.PrivacyAnswer,
    apple_listing.AgeRating,
    apple_listing.ListingDraft,
    apple_listing.StoreListing,
)
# Literal fields that tell a reader which variant a JSON object is; the parser rejects objects
# without them, so the schema must require them although pydantic gives them a default.
DISCRIMINATORS = ("kind", "type")

GROUPS: tuple[tuple[str, tuple[type[BaseModel], ...]], ...] = (
    ("events", EVENT_MODELS),
    ("messages", MESSAGE_MODELS),
    ("plan", PLAN_MODELS),
    ("ports", PORT_MODELS),
    ("config", CONFIG_MODELS),
    ("app", APP_MODELS),
    ("api", API_MODELS),
    ("structured", STRUCTURED_MODELS),
)


def dump(data: object) -> str:
    """Deterministic JSON text: sorted keys, two-space indent, one trailing newline."""
    return json.dumps(data, indent=2, sort_keys=True, ensure_ascii=False) + "\n"


def source_of(model: type[BaseModel]) -> str:
    """The `module:Class` a schema comes from."""
    return f"{model.__module__}:{model.__qualname__}"


def require_discriminators(node: Any) -> None:
    """Mark single-value `kind`/`type` fields as required, everywhere in a schema."""
    if isinstance(node, list):
        for item in node:
            require_discriminators(item)
    elif isinstance(node, dict):
        props = node.get("properties")
        if isinstance(props, dict):
            for name in DISCRIMINATORS:
                field = props.get(name)
                if isinstance(field, dict) and "const" in field:
                    node["required"] = sorted({*node.get("required", []), name})
        for value in node.values():
            require_discriminators(value)


def model_schema(model: type[BaseModel], mode: Any = MODE) -> dict[str, Any]:
    """JSON Schema of one pydantic model (the same call `forge config schema` uses)."""
    schema = model.model_json_schema(mode=mode)
    require_discriminators(schema)
    return schema


def tool_entries() -> dict[str, tuple[str, str]]:
    """Per tool: file path -> (source, text) with name, description and the model-facing schema."""
    entries: dict[str, tuple[str, str]] = {}
    for name in sorted(REGISTRY):
        spec = REGISTRY[name].spec
        data = {"name": spec.name, "description": spec.description, "parameters": spec.parameters}
        entries[f"tools/{name}.json"] = (f"forge.tools:{name}", dump(data))
    return entries


def build_schemas() -> dict[str, str]:
    """Every exported file as relative path -> text, including index.json."""
    entries: dict[str, tuple[str, str]] = {}
    for group, models in GROUPS:
        for model in models:
            module = model.__module__.rsplit(".", 1)[-1]
            stem = f"{module}.{model.__name__}" if group == "structured" else model.__name__
            path = f"{group}/{stem}.json"
            if path in entries:
                raise SystemExit(f"schema name collision: {path} ({source_of(model)})")
            entries[path] = (source_of(model), dump(model_schema(model)))
    union = TypeAdapter(events.AnyEvent).json_schema(mode=MODE)
    require_discriminators(union)
    entries["events/AnyEvent.json"] = ("forge.events:AnyEvent", dump(union))
    entries.update(tool_entries())
    index = [{"file": path, "source": entries[path][0]} for path in sorted(entries)]
    files = {path: text for path, (_, text) in entries.items()}
    files["index.json"] = dump({"files": index})
    return files


def write_schemas(files: dict[str, str], out_dir: Path = OUT_DIR) -> list[str]:
    """Write all schemas and delete stale files; returns the relative paths that changed."""
    changed: list[str] = []
    for rel, text in files.items():
        target = out_dir / rel
        if target.is_file() and target.read_bytes() == text.encode("utf-8"):
            continue
        target.parent.mkdir(parents=True, exist_ok=True)
        with target.open("w", encoding="utf-8", newline="\n") as handle:
            handle.write(text)
        changed.append(rel)
    for path in sorted(out_dir.rglob("*.json")):
        rel = path.relative_to(out_dir).as_posix()
        if rel not in files:
            path.unlink()
            changed.append(rel)
    for folder in sorted(out_dir.rglob("*"), reverse=True):
        if folder.is_dir() and not any(folder.iterdir()):
            folder.rmdir()
    return changed


def main() -> int:
    """Regenerate contracts/schemas and report how many files changed."""
    files = build_schemas()
    changed = write_schemas(files)
    print(f"{len(files)} schema files, {len(changed)} changed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
