"""Golden evals: every task of evals/tasks solved by its fake script, run through the real CLI."""

import asyncio
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import Any

from export_golden_common import EVALS_DIR, dump
from export_golden_runs import execute

from forge.evals import (
    EvalResult,
    EvalTask,
    _check_argv,
    fake_script,
    load_tasks,
    python_command,
    results_table,
)
from forge.runtime.proc import run_argv

WORKERS = 4
OUTPUT_CHARS = 300  # as run_eval keeps of a failed check


def check_task(task: EvalTask, repo: Path) -> dict[str, Any]:
    """Run the task's check command in the repo the CLI changed."""
    result = asyncio.run(run_argv(_check_argv(python_command(task.check)), repo, timeout_s=300))
    output = (result.stdout + result.stderr).strip()
    return {"check": {"command": task.check, "exit_code": result.code, "output": output}}


def build_eval(task: EvalTask) -> dict[str, Any]:
    """The golden record of one task: input, normalised event stream, files and check result."""
    script = fake_script(task)
    out = execute(script, task.prompt, f"evals/{task.repo}", lambda repo: check_task(task, repo))
    check = out["check"]
    check["output"] = check["output"][-OUTPUT_CHARS:]  # normalised first, then cut
    return {
        "name": task.name,
        "input": {
            "args": ["--fake", "<script>", "-C", "<repo>", "run", "--json", "--yes", task.prompt],
            "category": task.category,
            "prompt": task.prompt,
            "repo": f"evals/{task.repo}",
            "script": script,
        },
        # Exactly what forge.evals.run_eval decides: the check command passes.
        "passed": check["exit_code"] == 0,
        **out,
    }


def summary_of(records: list[dict[str, Any]]) -> dict[str, Any]:
    """Per-task results and the results table `forge eval` prints, with cost and time fixed at 0."""
    results = [
        EvalResult(name=r["name"], passed=r["passed"], cost_usd=0.0, seconds=0.0) for r in records
    ]
    return {
        "tasks": [
            {"name": r["name"], "category": r["input"]["category"], "passed": r["passed"]}
            for r in records
        ],
        "passed": sum(r.passed for r in results),
        "total": len(results),
        "table": results_table(results),
    }


def build_evals(names: list[str] | None = None) -> dict[str, str]:
    """`evals/<task>.json` -> text for the given tasks (default: all) plus summary.json."""
    tasks = [t for t in load_tasks(EVALS_DIR) if names is None or t.name in names]
    with ThreadPoolExecutor(max_workers=WORKERS) as pool:
        records = list(pool.map(build_eval, tasks))
    files = {f"evals/{r['name']}.json": dump(r) for r in records}
    if names is None:
        files["evals/summary.json"] = dump(summary_of(records))
    return files


def expected_eval_names() -> list[str]:
    """The tasks the sources demand: one per evals/tasks/*.toml."""
    return sorted(t.name for t in load_tasks(EVALS_DIR))
