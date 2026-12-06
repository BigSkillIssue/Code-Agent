"""Golden runs: `forge --fake <script> run --json` on a fresh repo, events normalised."""

import asyncio
import hashlib
import json
import os
import shutil
import subprocess
import sys
import tempfile
from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from export_golden_common import FAKE_DIR, ROOT, Normalizer, dump

from forge.agent import can_run_concurrently
from forge.evals import prepare_repo
from forge.tools import REGISTRY

PYTHON_SLOT = "<python>"
SKIPPED_DIRS = frozenset({".git", "__pycache__", ".pytest_cache", ".forge"})
SEED_README = "# Sample project\n\nA tiny project for golden runs.\n"
# Variables a run sees; nothing else leaks in from the machine that exports.
KEPT_ENV = ("PATH", "SYSTEMROOT", "SystemDrive", "COMSPEC", "PATHEXT", "LANG", "LC_ALL")
FIXED_ENV = {"PYTHONUTF8": "1", "NO_COLOR": "1", "TERM": "dumb", "PYTHONDONTWRITEBYTECODE": "1"}
TIMEOUT_S = 300


@dataclass(frozen=True)
class RunCase:
    """One golden run: which script, which prompt, which repo."""

    name: str
    script: str
    prompt: str
    repo: str | None  # folder relative to the project root; None = a seed repo with a README


RUN_CASES: tuple[RunCase, ...] = (
    RunCase("hello", "hello", "Say hello", None),
    RunCase("fix_buggy", "fix_buggy", "Make the failing test pass", "examples/buggy"),
    RunCase("live_output", "live_output", "Count to three", None),
)


def script_path(name: str) -> Path:
    """The FakeProvider script file of a case."""
    return FAKE_DIR / f"{name}.json"


def golden_script(name: str) -> dict[str, Any]:
    """The script as stored in the golden file: the interpreter in bash commands is a slot."""
    data: dict[str, Any] = json.loads(script_path(name).read_text(encoding="utf-8"))
    for turn in data.get("turns", []):
        for call in turn.get("tool_calls", []):
            command = call["arguments"].get("command", "")
            if call["name"] == "bash" and command.startswith("python -m pytest"):
                # No cache folder, so the repo stays as the test expects it.
                rest = command[len("python") :]
                call["arguments"]["command"] = f"{PYTHON_SLOT}{rest} -p no:cacheprovider"
    return data


def with_interpreter(script: dict[str, Any]) -> dict[str, Any]:
    """The script with the slot replaced by this interpreter (quoted, forward slashes)."""
    text = json.dumps(script).replace(PYTHON_SLOT, '\\"' + Path(sys.executable).as_posix() + '\\"')
    result: dict[str, Any] = json.loads(text)
    return result


def run_env(home: Path) -> dict[str, str]:
    """A clean environment: fixed variables, an empty FORGE_HOME and an empty HOME."""
    env = {name: os.environ[name] for name in KEPT_ENV if name in os.environ}
    env.update(FIXED_ENV)
    env.update({"FORGE_HOME": str(home), "HOME": str(home), "USERPROFILE": str(home)})
    return env


def snapshot(repo: Path) -> dict[str, str]:
    """Every file of a repo as relative posix path -> sha256 (build folders skipped)."""
    found: dict[str, str] = {}
    for path in sorted(repo.rglob("*")):
        rel = path.relative_to(repo)
        if path.is_file() and not SKIPPED_DIRS.intersection(rel.parts):
            found[rel.as_posix()] = hashlib.sha256(path.read_bytes()).hexdigest()
    return found


def changed_files(before: dict[str, str], after: dict[str, str]) -> list[dict[str, str]]:
    """Files added, modified or deleted by a run, sorted by path."""
    out = []
    for rel in sorted(set(before) | set(after)):
        if rel not in after:
            out.append({"path": rel, "status": "deleted", "sha256": ""})
        elif before.get(rel) != after[rel]:
            status = "added" if rel not in before else "modified"
            out.append({"path": rel, "status": status, "sha256": after[rel]})
    return out


def make_repo(source: str | None, target: Path) -> None:
    """A committed copy of a sample repo (or a seed repo with one README) at `target`."""
    if source is not None:
        asyncio.run(prepare_repo(ROOT / source, target))
        return
    with tempfile.TemporaryDirectory() as seed:
        (Path(seed) / "README.md").write_text(SEED_README, encoding="utf-8", newline="\n")
        asyncio.run(prepare_repo(Path(seed), target))


@dataclass
class CliRun:
    """What one CLI process did."""

    code: int
    lines: list[str]
    stderr: str


def run_cli(script: Path, prompt: str, repo: Path, home: Path) -> CliRun:
    """`forge --fake SCRIPT -C REPO run --json --yes PROMPT` as a real process."""
    argv = [sys.executable, "-m", "forge", "--fake", str(script), "-C", str(repo)]
    argv += ["run", "--json", "--yes", prompt]
    proc = subprocess.run(
        argv,
        cwd=repo,
        env=run_env(home),
        capture_output=True,
        text=True,
        encoding="utf-8",
        timeout=TIMEOUT_S,
    )
    lines = [line for line in proc.stdout.splitlines() if line.strip()]
    return CliRun(proc.returncode, lines, proc.stderr)


TOOL_RANK = {"tool_started": 0, "tool_output": 1, "tool_finished": 2}


def call_id_of(event: dict[str, Any]) -> str:
    """The id of the tool call a tool_* event belongs to."""
    if event["kind"] == "tool_started":
        return str(event["call"]["id"])
    if event["kind"] == "tool_output":
        return str(event["call_id"])
    return str(event["result"]["call_id"])


def batch_is_concurrent(batch: list[dict[str, Any]]) -> bool:
    """True when the agent ran this batch's calls together (several, all independent reads)."""
    names = [e["call"]["name"] for e in batch if e["kind"] == "tool_started"]
    return len(names) > 1 and all(can_run_concurrently(REGISTRY.get(n)) for n in names)


def canonical_order(events: list[dict[str, Any]]) -> list[dict[str, Any]]:
    """Put the events of concurrently run tool calls in the order the model asked for them.

    A batch is a maximal run of consecutive tool_started/tool_output/tool_finished events. When it
    holds several calls that are all concurrency-safe, they finished in whatever order the
    scheduler picked, so the batch is sorted by (event kind, position of the call in the model's
    request). Other batches keep their order.
    """
    out: list[dict[str, Any]] = []
    batch: list[dict[str, Any]] = []
    asked: list[str] = []
    for event in [*events, {"kind": "end"}]:
        if event["kind"] in TOOL_RANK:
            batch.append(event)
            continue
        if batch_is_concurrent(batch):
            batch.sort(key=lambda e: (TOOL_RANK[e["kind"]], asked.index(call_id_of(e))))
        out += batch
        batch = []
        out.append(event)
        if event["kind"] == "model_done":
            asked = [call["id"] for call in event["message"]["tool_calls"]]
    return out[:-1]


def normalizer_for(events: list[dict[str, Any]], repo: Path, home: Path, tmp: Path) -> Normalizer:
    """The normaliser for one run: its folders, the interpreter and the session ids seen."""
    ids = sorted({e["session_id"] for e in events if "session_id" in e})
    places = {"<repo>": repo, "<home>": home, "<python>": Path(sys.executable), "<tmp>": tmp}
    return Normalizer(places, ids)


def execute(
    script: dict[str, Any],
    prompt: str,
    repo_source: str | None,
    after: Callable[[Path], dict[str, Any]] | None = None,
) -> dict[str, Any]:
    """Run one script in a fresh repo; `after(repo)` adds checks. Returns the normalised result."""
    with tempfile.TemporaryDirectory() as folder:
        tmp = Path(folder).resolve()
        repo, home = tmp / "repo", tmp / "home"
        home.mkdir()
        make_repo(repo_source, repo)
        file = tmp / "script.json"
        file.write_text(json.dumps(with_interpreter(script)), encoding="utf-8", newline="\n")
        before = snapshot(repo)
        run = run_cli(file, prompt, repo, home)
        raw = canonical_order([json.loads(line) for line in run.lines])
        norm = normalizer_for(raw, repo, home, tmp)
        files = changed_files(before, snapshot(repo))
        extra = norm.walk(after(repo)) if after else {}
        shutil.rmtree(home, ignore_errors=True)
    result = {"exit_code": run.code, "events": norm.walk(raw), "files_changed": files}
    return {**result, **extra}


def build_run(case: RunCase) -> dict[str, Any]:
    """The golden record of one case: its input and what the CLI produced."""
    script = golden_script(case.script)
    out = execute(script, case.prompt, case.repo)
    args = ["--fake", "<script>", "-C", "<repo>", "run", "--json", "--yes", case.prompt]
    return {
        "name": case.name,
        "input": {
            "args": args,
            "prompt": case.prompt,
            "repo": case.repo or "<seed>",
            "script_file": f"tests/fixtures/fake/{case.script}.json",
            "script": script,
        },
        "exit_code": out["exit_code"],
        "events": out["events"],
        "files_changed": out["files_changed"],
    }


def build_runs(names: list[str] | None = None) -> dict[str, str]:
    """`runs/<name>.json` -> text for the given cases (default: all)."""
    cases = [c for c in RUN_CASES if names is None or c.name in names]
    return {f"runs/{case.name}.json": dump(build_run(case)) for case in cases}


def expected_run_names() -> list[str]:
    """The cases the sources demand: one per script in tests/fixtures/fake."""
    return sorted(path.stem for path in FAKE_DIR.glob("*.json"))
