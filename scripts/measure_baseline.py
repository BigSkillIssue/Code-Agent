"""Baseline measurements for the TypeScript rewrite (card U00): start time, peak memory, test time.

Run from the core repository (Linux only; it reads /proc):

    uv run python scripts/measure_baseline.py env --forge-web /path/to/forge-web
    uv run python scripts/measure_baseline.py core --runs 5
    uv run python scripts/measure_baseline.py sandbox --forge-web /path/to/forge-web --runs 3
    uv run python scripts/measure_baseline.py suites --forge-web /path/to/forge-web

`--forge-web` is the `forge-web/` folder of a checkout of the Forge Web branch after `uv sync`.
The sandbox measurement itself lives in `scripts/measure_sandbox.py`.
Every subcommand prints a readable summary; `--json FILE` also writes the raw numbers.
Peak memory is the kernel's high-water mark of resident memory (VmHWM / ru_maxrss), in MiB.
"""

from __future__ import annotations

import argparse
import json
import os
import platform
import re
import shutil
import statistics
import subprocess
import sys
import tempfile
import time
from collections.abc import Callable, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Any

REPO = Path(__file__).resolve().parent.parent
FAKE = REPO / "tests" / "fixtures" / "fake"
BUGGY = REPO / "examples" / "buggy"
MIB = 1024 * 1024


# --- helpers -------------------------------------------------------------------------------


def load() -> str:
    """The 1/5/15-minute load average and CPU count, for the report."""
    one, five, fifteen = os.getloadavg()
    return f"load {one:.2f} {five:.2f} {fifteen:.2f} on {os.cpu_count()} CPUs"


def summary(values: Sequence[float]) -> dict[str, float]:
    """Median and minimum of repeated measurements."""
    return {"median": statistics.median(values), "min": min(values), "n": len(values)}


@dataclass
class Run:
    """One finished child process: wall time, peak RSS of its process tree, exit code, output."""

    seconds: float
    peak_mib: float
    code: int
    stdout: str
    stderr: str


def timed(argv: Sequence[str], cwd: Path | None = None, env: dict[str, str] | None = None) -> Run:
    """Run argv to the end; peak RSS is ru_maxrss from wait4 (the largest process of the tree)."""
    with tempfile.TemporaryFile() as out, tempfile.TemporaryFile() as err:
        start = time.perf_counter()
        proc = subprocess.Popen(argv, cwd=cwd, env=env, stdout=out, stderr=err)
        _pid, status, usage = os.wait4(proc.pid, 0)
        seconds = time.perf_counter() - start
        proc.returncode = os.waitstatus_to_exitcode(status)
        out.seek(0)
        err.seek(0)
        return Run(
            seconds=seconds,
            peak_mib=usage.ru_maxrss * 1024 / MIB,  # Linux reports KiB
            code=proc.returncode,
            stdout=out.read().decode("utf-8", "replace"),
            stderr=err.read().decode("utf-8", "replace"),
        )


def repeat(runs: int, make: Callable[[], Run], check: Callable[[Run], bool]) -> dict[str, Any]:
    """Run `make` several times; median/min of wall time and peak RSS."""
    results = [make() for _ in range(runs)]
    failed = [r for r in results if not check(r)]
    if failed:
        raise SystemExit(f"a measured run failed:\n{failed[0].stdout[-2000:]}{failed[0].stderr}")
    return {
        "seconds": summary([r.seconds for r in results]),
        "peak_mib": summary([r.peak_mib for r in results]),
    }


def version_of(argv: Sequence[str]) -> str:
    """First line of a tool's version output, or 'not found'."""
    try:
        done = subprocess.run(argv, capture_output=True, text=True, timeout=30, check=False)
    except (OSError, subprocess.TimeoutExpired):
        return "not found"
    return (done.stdout or done.stderr).strip().splitlines()[0] if done.returncode == 0 else "?"


# --- env -----------------------------------------------------------------------------------


def measure_env(forge_web: Path | None) -> dict[str, Any]:
    """Machine, tool versions and the commits measured."""
    info: dict[str, Any] = {
        "os": platform.platform(),
        "cpus": os.cpu_count(),
        "mem_total_mib": meminfo_total(),
        "python": sys.version.split()[0],  # the core's virtual environment
        "uv": version_of(["uv", "--version"]),
        "node": version_of(["node", "--version"]),
        "npm": version_of(["npm", "--version"]),
        "load": load(),
        "core_commit": version_of(["git", "-C", str(REPO), "rev-parse", "HEAD"]),
    }
    if forge_web is not None:
        info["forge_web_commit"] = version_of(["git", "-C", str(forge_web), "rev-parse", "HEAD"])
        info["forge_web_python"] = version_of([str(forge_web / ".venv" / "bin" / "python"), "-V"])
    return info


def meminfo_total() -> int:
    """MemTotal in MiB."""
    for line in Path("/proc/meminfo").read_text().splitlines():
        if line.startswith("MemTotal:"):
            return int(line.split()[1]) // 1024
    return 0


# --- core ----------------------------------------------------------------------------------


def forge_env(home: Path) -> dict[str, str]:
    """The environment of a measured Forge: its own FORGE_HOME, no provider keys needed."""
    return {**os.environ, "FORGE_HOME": str(home)}


def fake_run(script: str, prompt: str, workspace_from: Path | None) -> Run:
    """One `forge run --json --yes --fake SCRIPT PROMPT` in a fresh workspace and Forge home."""
    forge = Path(sys.executable).parent / "forge"
    with tempfile.TemporaryDirectory(prefix="forge-measure-") as tmp:
        workspace = Path(tmp) / "ws"
        if workspace_from is None:
            workspace.mkdir()
        else:
            shutil.copytree(workspace_from, workspace)
        argv = [str(forge), "run", "--json", "--yes", "--fake", str(FAKE / script), prompt]
        return timed(argv, cwd=workspace, env=forge_env(Path(tmp) / "home"))


def session_ok(run: Run) -> bool:
    """The JSON run ended with session_done ok=true."""
    for line in reversed(run.stdout.splitlines()):
        if '"session_done"' in line:
            return bool(json.loads(line).get("ok"))
    return False


def measure_core(runs: int) -> dict[str, Any]:
    """Start time, import time, a whole fake run (two scripts), and the costliest imports."""
    py = sys.executable
    forge = str(Path(py).parent / "forge")
    ok: Callable[[Run], bool] = lambda r: r.code == 0  # noqa: E731
    result: dict[str, Any] = {"load_before": load()}
    result["python -c pass"] = repeat(runs, lambda: timed([py, "-c", "pass"]), ok)
    result["python -c 'import forge.cli'"] = repeat(
        runs, lambda: timed([py, "-c", "import forge.cli"]), ok
    )
    result["forge --version"] = repeat(runs, lambda: timed([forge, "--version"]), ok)
    result["uv run forge --version"] = repeat(
        runs, lambda: timed(["uv", "run", "--project", str(REPO), "forge", "--version"]), ok
    )
    result["fake run hello.json"] = repeat(
        runs, lambda: fake_run("hello.json", "Say hello", None), session_ok
    )
    result["fake run fix_buggy.json"] = repeat(
        runs, lambda: fake_run("fix_buggy.json", "Make the tests pass", BUGGY), session_ok
    )
    result["importtime"] = import_costs(3)
    return result


IMPORT_LINE = re.compile(r"import time:\s+(\d+) \|\s+(\d+) \|(\s*)(\S+)")


def import_costs(runs: int) -> dict[str, Any]:
    """`python -X importtime` over a whole fake hello run: total and top-level package costs."""
    forge_main = [sys.executable, "-X", "importtime", "-m", "forge"]
    totals: list[float] = []
    best: dict[str, float] = {}
    for _ in range(runs):
        with tempfile.TemporaryDirectory(prefix="forge-measure-") as tmp:
            argv = [*forge_main, "run", "--json", "--yes", "--fake", str(FAKE / "hello.json"),
                    "Say hello"]  # fmt: skip
            run = timed(argv, cwd=Path(tmp), env=forge_env(Path(tmp) / "home"))
        total = 0
        for match in IMPORT_LINE.finditer(run.stderr):
            self_us, cumulative_us, _indent, name = match.groups()
            total += int(self_us)
            if "." not in name or name == "forge.cli":  # cumulative: what it pulled in first
                ms = int(cumulative_us) / 1000
                best[name] = min(best.get(name, ms), ms)
        totals.append(total / 1000)
    top = sorted(((v, k) for k, v in best.items() if k.split(".")[0] != "forge"), reverse=True)
    return {
        "total_ms": summary(totals),
        "forge.cli_cumulative_ms": best.get("forge.cli", 0.0),
        "top10_cumulative_ms": {name: round(ms, 1) for ms, name in top[:10]},
    }


# --- suites --------------------------------------------------------------------------------


def suite(name: str, argv: Sequence[str], cwd: Path, counts: re.Pattern[str]) -> dict[str, Any]:
    """Run one test suite once: wall time, exit code and the tally line."""
    before = load()
    run = timed(argv, cwd=cwd)
    text = run.stdout + run.stderr
    tally = [m.group(0) for m in counts.finditer(text)]
    return {
        "suite": name,
        "command": " ".join(argv),
        "cwd": str(cwd),
        "load_before": before,
        "load_after": load(),
        "seconds": round(run.seconds, 1),
        "exit_code": run.code,
        "tally": tally[-1] if tally else text[-300:],
    }


PYTEST_TALLY = re.compile(r"^\d+ (passed|failed).*$", re.MULTILINE)
VITEST_TALLY = re.compile(r"^\s*Tests\s+.*$", re.MULTILINE)


def measure_suites(forge_web: Path | None) -> list[dict[str, Any]]:
    """The core suite, Forge Web's Python suite and its frontend suite (each once)."""
    results = [suite("core pytest", ["uv", "run", "pytest", "-q"], REPO, PYTEST_TALLY)]
    if forge_web is not None:
        results.append(
            suite("forge-web pytest", ["uv", "run", "pytest", "-q"], forge_web, PYTEST_TALLY)
        )
        frontend = forge_web / "frontend"
        if (frontend / "node_modules").exists():
            results.append(suite("forge-web npm test", ["npm", "test"], frontend, VITEST_TALLY))
        else:
            results.append({"suite": "forge-web npm test", "skipped": "run `npm ci` first"})
    return results


# --- main ----------------------------------------------------------------------------------


def build_parser() -> argparse.ArgumentParser:
    """Subcommands env, core, sandbox, suites."""
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0] if __doc__ else "")
    parser.add_argument("what", choices=["env", "core", "sandbox", "suites"])
    parser.add_argument("--forge-web", type=Path, help="the forge-web/ folder (after uv sync)")
    parser.add_argument("--runs", type=int, default=5, help="repetitions for time and memory")
    parser.add_argument("--idle", type=float, default=3.0, help="seconds the daemon idles first")
    parser.add_argument("--json", type=Path, help="also write the results to this file")
    return parser


def main(argv: Sequence[str] | None = None) -> int:
    """Measure one thing and print it."""
    if not sys.platform.startswith("linux"):
        raise SystemExit("this script reads /proc: Linux only")
    args = build_parser().parse_args(argv)
    forge_web: Path | None = args.forge_web.resolve() if args.forge_web else None
    if args.what == "env":
        result: Any = measure_env(forge_web)
    elif args.what == "core":
        result = measure_core(args.runs)
    elif args.what == "sandbox":
        if forge_web is None:
            raise SystemExit("sandbox needs --forge-web")
        from measure_sandbox import measure_sandbox  # scripts/ is on sys.path when run

        result = measure_sandbox(forge_web, args.runs, args.idle)
    else:
        result = measure_suites(forge_web)
    text = json.dumps(rounded(result), indent=2)
    print(text)
    if args.json:
        args.json.write_text(text + "\n", encoding="utf-8")
    return 0


def rounded(value: Any) -> Any:
    """Floats to three decimals, all the way down."""
    if isinstance(value, float):
        return round(value, 3)
    if isinstance(value, dict):
        return {k: rounded(v) for k, v in value.items()}
    if isinstance(value, list):
        return [rounded(v) for v in value]
    return value


if __name__ == "__main__":
    raise SystemExit(main())
