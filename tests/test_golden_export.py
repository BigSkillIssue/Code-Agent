"""The golden runs, evals and prompts in contracts/golden are current and complete."""

import importlib
import json
import sys
import tempfile
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from types import ModuleType

import pytest

ROOT = Path(__file__).resolve().parents[1]
GOLDEN = ROOT / "contracts" / "golden"
HINT = "contracts/golden is out of date: run `uv run python scripts/export_golden.py`"
# A cheap selection; `export_golden.py --check` verifies everything.
RUN_SAMPLE = ["hello"]
EVAL_SAMPLE = ["add-divide", "large-stock"]


def load(name: str) -> ModuleType:
    """Import one of the exporter modules from scripts/ without making it a package."""
    scripts = str(ROOT / "scripts")
    if scripts not in sys.path:
        sys.path.insert(0, scripts)
    return importlib.import_module(name)


def on_disk(folder: str) -> dict[str, str]:
    """Every golden file below `folder` as path relative to contracts/golden -> text (LF)."""
    base = GOLDEN / folder
    return {
        p.relative_to(GOLDEN).as_posix(): p.read_bytes().decode("utf-8").replace("\r\n", "\n")
        for p in sorted(base.rglob("*"))
        if p.is_file()
    }


def assert_current(expected: dict[str, str], actual: dict[str, str]) -> None:
    """Fail with the exporter hint when a regenerated file differs from the committed one."""
    missing = sorted(set(expected) - set(actual))
    stale = sorted(p for p in expected if p in actual and expected[p] != actual[p])
    assert not (missing or stale), f"{HINT}; missing={missing} stale={stale}"


def forbidden_strings() -> list[str]:
    """Local folders in plain and JSON-escaped form."""
    paths = [str(ROOT), str(Path.home()), tempfile.gettempdir()]
    return [form for p in paths for form in (p, json.dumps(p)[1:-1])]


def test_prompts_are_current() -> None:
    expected = load("export_golden_prompts").build_prompts()
    assert_current(expected, on_disk("prompts"))
    assert expected == load("export_golden_prompts").build_prompts()


@pytest.mark.skipif(sys.platform == "win32", reason="runs and eval checks need a POSIX shell")
def test_sample_runs_and_evals_are_current() -> None:
    runs, evals = load("export_golden_runs"), load("export_golden_evals")
    with ThreadPoolExecutor(max_workers=2) as pool:  # two CLI processes at once keep this short
        run_job = pool.submit(runs.build_runs, RUN_SAMPLE)
        eval_job = pool.submit(evals.build_evals, EVAL_SAMPLE)
        run_files, eval_files = run_job.result(), eval_job.result()
    assert sorted(run_files) == sorted(f"runs/{n}.json" for n in RUN_SAMPLE)
    assert sorted(eval_files) == sorted(f"evals/{n}.json" for n in EVAL_SAMPLE)
    assert_current(run_files, on_disk("runs"))
    assert_current(eval_files, on_disk("evals"))


def test_files_match_the_sources() -> None:
    runs, evals, prompts = (load(f"export_golden_{n}") for n in ("runs", "evals", "prompts"))
    assert sorted(on_disk("runs")) == sorted(f"runs/{n}.json" for n in runs.expected_run_names())
    names = [f"evals/{n}.json" for n in evals.expected_eval_names()]
    assert sorted(on_disk("evals")) == sorted([*names, "evals/summary.json"])
    rendered = {p for p in on_disk("prompts") if p.startswith("prompts/render/")}
    assert rendered == {f"prompts/render/{n}.txt" for n in prompts.expected_prompt_names()}
    index = json.loads(on_disk("prompts")["prompts/index.json"])
    assert {item["file"] for item in index["files"]} | {"prompts/index.json"} == set(
        on_disk("prompts")
    )


def test_every_eval_task_passes_and_the_summary_agrees() -> None:
    files = on_disk("evals")
    summary = json.loads(files.pop("evals/summary.json"))
    records = [json.loads(text) for text in files.values()]
    assert summary["total"] == len(records) == summary["passed"]
    assert all(r["passed"] and r["exit_code"] == 0 for r in records)


def test_files_are_clean() -> None:
    for folder in ("runs", "evals", "prompts"):
        for path, text in on_disk(folder).items():
            assert "\r" not in text.replace("\r\n", "\n"), path
            for private in forbidden_strings():
                assert private not in text, f"{path} contains a local path ({private})"
            if path.endswith(".json"):
                assert text.endswith("\n") and json.loads(text) is not None, path


def test_canonical_order_sorts_only_concurrent_reads() -> None:
    runs = load("export_golden_runs")

    def started(call_id: str, name: str) -> dict[str, object]:
        return {"kind": "tool_started", "call": {"id": call_id, "name": name}}

    def finished(call_id: str) -> dict[str, object]:
        return {"kind": "tool_finished", "result": {"call_id": call_id}}

    def asked(*ids: str) -> dict[str, object]:
        return {"kind": "model_done", "message": {"tool_calls": [{"id": i} for i in ids]}}

    ids = ("call_2", "call_10")  # position in the request decides, not the text of the id
    reads = [asked(*ids), started("call_10", "read_file"), started("call_2", "read_file")]
    reads += [finished("call_10"), finished("call_2")]
    got = [runs.call_id_of(e) for e in runs.canonical_order(reads) if e["kind"] != "model_done"]
    assert got == ["call_2", "call_10", "call_2", "call_10"]
    edits = [asked(*ids), started("call_10", "edit_file"), started("call_2", "edit_file")]
    edits += [finished("call_10"), finished("call_2")]
    assert runs.canonical_order(edits) == edits


def test_normalizer_replaces_folders_ids_and_times() -> None:
    common = load("export_golden_common")
    norm = common.Normalizer({"<repo>": Path("/work/r")}, ["abc123"])
    event = {"session_id": "abc123", "ts": 1.5, "text": "in /work/r/a.py 3 passed in 0.52s"}
    assert norm.walk(event) == {
        "session_id": "S1",
        "ts": 0,
        "text": "in <repo>/a.py 3 passed in 0.00s",
    }


def test_sent_prompts_follow_the_product() -> None:
    files = on_disk("prompts")
    overrides = load("export_golden_prompts").prompts.OVERRIDES
    sent = {p: t for p, t in files.items() if p.startswith("prompts/sent/")}
    assert len(sent) == 26
    for path, text in sent.items():
        for family in overrides.values():
            for line in family.values():
                assert line not in text, f"{path}: the product never applies OVERRIDES"
    for role in ("apple_reviewer", "apple_writer", "release_reviewer", "architect"):
        assert "Apple apps (Swift" not in sent[f"prompts/sent/full/{role}.txt"], role
    assert "Apple apps (Swift" in sent["prompts/sent/full/coder.txt"]
