"""Golden system prompts as the product sends them: built with agent.py's own functions."""

import os
import tempfile
from collections.abc import Iterator
from contextlib import contextmanager
from pathlib import Path
from typing import Any

from forge import prompts
from forge.agent import prompt_for, prompt_slots
from forge.config import ForgeConfig
from forge.ctx import Ctx, CustomRole
from forge.hooks import Hooks
from forge.local.auto_renderer import AutoRenderer
from forge.local.local_executor import LocalExecutor
from forge.local.memory_bus import MemoryBus
from forge.local.memory_store import MemoryStore
from forge.ports import Conversation, Session, Turn
from forge.runtime.attachments import Attachment
from forge.runtime.ledger import ReadLedger
from forge.runtime.permissions import Permissions

# Machine facts that `prompt_slots` reads from the running computer; fixed so the files are stable.
MACHINE = {"cwd": "/work/repo", "os": "Linux 6.1.0", "shell": "bash", "date": "2026-01-02"}
CUSTOM_ROLE = "docs-writer"
SUB_AGENT = "sub-1"

# role -> (agent id, role, session mode) as the pipeline and the team start them.
ROLES: dict[str, tuple[str, str, str]] = {
    "planner": ("main", "planner", ""),
    "replanner": ("main", "replanner", ""),
    "coder": ("main", "coder", "solo"),
    "team_lead": ("main", "coder", "team"),
    "team_member": ("worker-1", "coder", "team"),
    "custom_agent": ("main", CUSTOM_ROLE, ""),
    "explore": (SUB_AGENT, "explore", ""),
    "researcher": (SUB_AGENT, "researcher", ""),
    "browser": (SUB_AGENT, "browser", ""),
    "apple_reviewer": (SUB_AGENT, "apple_reviewer", ""),
    "apple_writer": (SUB_AGENT, "apple_writer", ""),
    "release_reviewer": (SUB_AGENT, "release_reviewer", ""),
    "architect": (SUB_AGENT, "architect", ""),
}

SCENARIOS = {
    "plain": "no memory file, no skills, no MCP tools, no Apple builder, no attachments, no talk",
    "full": "AGENTS.md, a skill, deferred MCP tools, an Apple builder, an attachment, old turns",
}


class DeferredTools:
    """A stand-in for the MCP hub that only lists deferred tools."""

    def deferred_listing(self) -> list[str]:
        """The tool names the system prompt shows."""
        return ["- mcp__demo__search", "- mcp__demo__fetch"]


@contextmanager
def private_home(home: Path) -> Iterator[None]:
    """HOME and FORGE_HOME point at an empty folder, so no user memory or skill leaks in."""
    names = ("HOME", "USERPROFILE", "FORGE_HOME")
    saved = {name: os.environ.get(name) for name in names}
    os.environ.update({name: str(home) for name in names})
    try:
        yield
    finally:
        for name, value in saved.items():
            if value is None:
                os.environ.pop(name, None)
            else:
                os.environ[name] = value


def fill_project(root: Path) -> None:
    """Write the memory file and the skill of the `full` scenario."""
    (root / "AGENTS.md").write_text("Example memory.\n", encoding="utf-8", newline="\n")
    skill = root / ".forge" / "skills" / "review"
    skill.mkdir(parents=True)
    text = "---\nname: review\ndescription: Review a diff\n---\nSteps.\n"
    (skill / "SKILL.md").write_text(text, encoding="utf-8", newline="\n")


def make_ctx(root: Path, role: str, scenario: str) -> Ctx:
    """A Ctx for one agent of one scenario, over in-memory ports."""
    agent_id, agent_role, mode = ROLES[role]
    cfg = ForgeConfig()
    talk = Conversation()
    if scenario == "full":
        turn = Turn(prompt="fix add()", result="fixed", files=["calc.py"])
        talk = Conversation(notes="The user prefers short answers.", turns=[turn])
    session = Session(
        id="S1",
        project_root=str(root),
        created_at=0.0,
        status="active",
        conversation=talk,
    )
    ctx = Ctx(
        session=session,
        cfg=cfg,
        root=root,
        cwd=root,
        store=MemoryStore(),
        bus=MemoryBus(),
        executor=LocalExecutor(root),
        renderer=AutoRenderer(),
        ledger=ReadLedger(),
        permissions=Permissions(cfg),
        hooks=Hooks(cfg),
        agent_id=agent_id,
        role=agent_role,
    )
    ctx.state.mode = mode
    if role == "custom_agent":
        ctx.state.custom_roles[CUSTOM_ROLE] = CustomRole(prompt="You review documentation only.")
    if scenario == "full":
        ctx.state.mcp = DeferredTools()  # type: ignore[assignment]
        ctx.state.apple = object()  # type: ignore[assignment]
        ctx.state.attachments = [
            Attachment(path="notes.txt", name="notes.txt", media_type="text/plain", size=1200)
        ]
    return ctx


def sent_system_prompt(root: Path, role: str, scenario: str) -> tuple[str, str]:
    """(prompt name, text) exactly as `run_agent` builds the system prompt for the role."""
    ctx = make_ctx(root, role, scenario)
    name = prompt_for(ctx, ctx.role)
    slots = {**prompt_slots(ctx), **MACHINE}
    return name, prompts.render(name, **slots)


def build_sent() -> tuple[dict[str, str], list[dict[str, Any]]]:
    """`prompts/sent/<scenario>/<role>.txt` -> text, and the index entries describing them."""
    files: dict[str, str] = {}
    index: list[dict[str, Any]] = []
    with tempfile.TemporaryDirectory() as folder, private_home(Path(folder, "home")):
        Path(folder, "home").mkdir()
        for scenario in SCENARIOS:
            root = Path(folder, scenario).resolve()
            root.mkdir()
            if scenario == "full":
                fill_project(root)
            for role in ROLES:
                name, text = sent_system_prompt(root, role, scenario)
                path = f"prompts/sent/{scenario}/{role}.txt"
                files[path] = text.replace(str(root), MACHINE["cwd"])
                index.append(
                    {"file": path, "kind": "sent", "name": name, "role": role, "scenario": scenario}
                )
    return files, index
