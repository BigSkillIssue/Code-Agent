"""Export Forge's wire contracts (events, messages, plan, ports, config, tools) as JSON Schema."""

import json
import sys
from pathlib import Path
from typing import Any

from pydantic import BaseModel, TypeAdapter

from forge import app_manifest, config, events, plan, ports, todos
from forge.providers import base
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

GROUPS: tuple[tuple[str, tuple[type[BaseModel], ...]], ...] = (
    ("events", EVENT_MODELS),
    ("messages", MESSAGE_MODELS),
    ("plan", PLAN_MODELS),
    ("ports", PORT_MODELS),
    ("config", CONFIG_MODELS),
    ("app", APP_MODELS),
)


def dump(data: object) -> str:
    """Deterministic JSON text: sorted keys, two-space indent, one trailing newline."""
    return json.dumps(data, indent=2, sort_keys=True, ensure_ascii=False) + "\n"


def source_of(model: type[BaseModel]) -> str:
    """The `module:Class` a schema comes from."""
    return f"{model.__module__}:{model.__qualname__}"


def model_schema(model: type[BaseModel], mode: Any = MODE) -> dict[str, Any]:
    """JSON Schema of one pydantic model (the same call `forge config schema` uses)."""
    return model.model_json_schema(mode=mode)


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
            path = f"{group}/{model.__name__}.json"
            entries[path] = (source_of(model), dump(model_schema(model)))
    union = TypeAdapter(events.AnyEvent).json_schema(mode=MODE)
    entries["events/AnyEvent.json"] = ("forge.events:AnyEvent", dump(union))
    entries.update(tool_entries())
    index = [{"file": path, "source": entries[path][0]} for path in sorted(entries)]
    files = {path: text for path, (_, text) in entries.items()}
    files["index.json"] = dump({"files": index})
    return files


def write_schemas(out_dir: Path = OUT_DIR) -> list[str]:
    """Write all schemas and delete stale files; returns the relative paths that changed."""
    files = build_schemas()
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
    return changed


def main() -> int:
    """Regenerate contracts/schemas and report how many files changed."""
    changed = write_schemas()
    print(f"{len(build_schemas())} schema files, {len(changed)} changed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
