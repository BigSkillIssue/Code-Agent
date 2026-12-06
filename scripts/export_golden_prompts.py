"""Golden prompts: every prompt constant and every rendered system prompt, as raw UTF-8 text."""

from typing import Any

from export_golden_common import dump

from forge import prompts

# Model ids standing for the families the renderer distinguishes: none, gemini, local.
MODELS: dict[str, str] = {"generic": "gpt-5", "gemini": "gemini-2.5-pro", "local": "llama3.1:8b"}

# Prompts whose tail holds the ENVIRONMENT section: these are the roles' system prompts.
ENVIRONMENT_MARK = "Working directory: {cwd}"


def fixed_slots() -> dict[str, str]:
    """A value for every slot; composed sections are built by the real prompts, as agent.py does."""
    skills = (
        "- review: Review a diff (.forge/skills/review/SKILL.md)\n- deploy: Ship it (deploy.md)"
    )
    attached = "- /work/repo/notes.txt (notes.txt, text/plain, 1.2 KB)"
    slots = {
        "cwd": "/work/repo",
        "os": "Linux 6.1.0",
        "shell": "bash",
        "date": "2026-01-02",
        "memory": '<memory path="AGENTS.md" scope="project">\nExample memory.\n</memory>',
        "repo_map": "calc.py:\n  def add(a, b)\n  def multiply(a, b)",
        "context": "Git: branch main, clean.\nRepo map: calc.py",
        "schema": '{"type": "object", "properties": {"goal": {"type": "string"}}}',
        "spec": '{\n  "goal": "Fix add()",\n  "size": "trivial"\n}',
        "plan": "[ ] 1. Fix add() in calc.py\n[ ] 2. Run the tests",
        "step": "Step 1: Fix add() in calc.py\nDone when: test_add passes",
        "failure": "step 1 failed: test_add still fails",
        "criterion": "add() returns the sum of its arguments",
        "diff": "--- a/calc.py\n+++ b/calc.py\n@@ -3 +3 @@\n-    return a - b\n+    return a + b",
        "transcript": "user: fix add()\nassistant: reading calc.py",
        "question": "What does add() return?",
        "page": "<html><body>add() returns a + b.</body></html>",
        "query": "python add function",
        "role": "coder",
        "agent_prompt": "You review documentation changes only.",
        "material": "Example material for the reviewer.",
        "files": attached,
        "notes": "The user prefers short answers.",
        "turns": "<turn>\nUser: fix add()\nResult (done): fixed\n</turn>",
        "tools": "- mcp__demo__search\n- mcp__demo__fetch",
    }
    slots["skills"] = prompts.render("skills", skills=skills)
    slots["deferred_tools"] = prompts.render("deferred_tools", tools=slots["tools"])
    slots["apple"] = prompts.render("apple")
    slots["attachments"] = "\n" + prompts.render("attached", files=attached)
    slots["conversation"] = prompts.render(
        "conversation", notes=slots["notes"], turns=slots["turns"]
    )
    return slots


def constants() -> dict[str, str]:
    """Every module-level text constant of prompts.py (the building blocks)."""
    found = {
        name: value
        for name, value in vars(prompts).items()
        if name.isupper() and isinstance(value, str) and name != "PROMPTS_VERSION"
    }
    return dict(sorted(found.items()))


def slots_for(name: str, slots: dict[str, str]) -> dict[str, str]:
    """Only the slots a prompt's tail uses, so `render` gets exactly what it needs."""
    _, tail = prompts.PROMPTS[name]
    return {k: slots[k] for k in sorted(prompts.slots_of(tail))}


def role_prompts() -> list[str]:
    """The prompt names that are an agent's system prompt (they carry the environment section)."""
    return sorted(n for n, (_, tail) in prompts.PROMPTS.items() if ENVIRONMENT_MARK in tail)


def build_prompts() -> dict[str, str]:
    """`prompts/...` relative path -> text: constants, rendered prompts, system prompts, index."""
    slots = fixed_slots()
    files: dict[str, str] = {}
    index: list[dict[str, Any]] = []
    for name, text in constants().items():
        files[f"prompts/constants/{name}.txt"] = text
        index.append({"file": f"prompts/constants/{name}.txt", "kind": "constant", "name": name})
    for name in sorted(prompts.PROMPTS):
        used = slots_for(name, slots)
        path = f"prompts/render/{name}.txt"
        files[path] = prompts.render(name, **used)
        index.append(
            {"file": path, "kind": "render", "name": name, "model": "", "slots": sorted(used)}
        )
    for family, model in MODELS.items():
        for name in role_prompts():
            used = slots_for(name, slots)
            path = f"prompts/system/{family}/{name}.txt"
            files[path] = prompts.render(name, model=model, **used)
            index.append(
                {
                    "file": path,
                    "kind": "system",
                    "name": name,
                    "model": model,
                    "slots": sorted(used),
                }
            )
    meta = {
        "version": prompts.PROMPTS_VERSION,
        "source": "forge.prompts",
        "slots": slots,
        "known_slots": sorted(prompts.KNOWN_SLOTS),
        "overrides": prompts.OVERRIDES,
        "local_families": list(prompts.LOCAL_FAMILIES),
        "model_families": {model: prompts.model_family(model) for model in MODELS.values()},
        "files": sorted(index, key=lambda item: item["file"]),
    }
    files["prompts/index.json"] = dump(meta)
    return {path: text.replace("\r\n", "\n") for path, text in files.items()}


def expected_prompt_names() -> list[str]:
    """The prompts the sources demand: every entry of PROMPTS."""
    return sorted(prompts.PROMPTS)
