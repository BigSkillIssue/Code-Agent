"""Export Forge's golden runs, eval results and rendered prompts to contracts/golden."""

import argparse
import sys
import time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from export_golden_common import GOLDEN, read_files, write_files
from export_golden_evals import build_evals
from export_golden_prompts import build_prompts
from export_golden_runs import build_runs

# The folders this exporter owns; providers/ and templates/ belong to their own exporters.
OWNED = ("runs", "evals", "prompts")


def build_all() -> dict[str, str]:
    """Every owned file as path relative to contracts/golden -> text."""
    return {**build_runs(), **build_evals(), **build_prompts()}


def split_by_folder(files: dict[str, str]) -> dict[str, dict[str, str]]:
    """Group `runs/x.json` style paths by their first folder."""
    groups: dict[str, dict[str, str]] = {name: {} for name in OWNED}
    for path, text in files.items():
        folder, rest = path.split("/", 1)
        groups[folder][rest] = text
    return groups


def write_all(files: dict[str, str]) -> list[str]:
    """Write the files and delete stale ones; returns the relative paths that changed."""
    changed: list[str] = []
    for folder, group in split_by_folder(files).items():
        changed += [f"{folder}/{rel}" for rel in write_files(group, GOLDEN / folder)]
    return changed


def check_all(files: dict[str, str]) -> list[str]:
    """Paths that are missing, stale or orphaned on disk (empty when everything is current)."""
    problems: list[str] = []
    for folder, group in split_by_folder(files).items():
        disk = read_files(GOLDEN / folder)
        for rel in sorted(set(group) | set(disk)):
            if rel not in disk:
                problems.append(f"missing: {folder}/{rel}")
            elif rel not in group:
                problems.append(f"orphan: {folder}/{rel}")
            elif disk[rel] != group[rel]:
                problems.append(f"stale: {folder}/{rel}")
    return problems


def main(argv: list[str] | None = None) -> int:
    """Regenerate contracts/golden (or only check it with --check) and report."""
    parser = argparse.ArgumentParser(description="Export golden runs, evals and prompts.")
    parser.add_argument("--check", action="store_true", help="change nothing; fail if not current")
    args = parser.parse_args(argv)
    started = time.monotonic()
    files = build_all()
    if args.check:
        problems = check_all(files)
        for problem in problems:
            print(problem)
        print(f"{len(files)} golden files, {len(problems)} out of date")
        return 1 if problems else 0
    changed = write_all(files)
    seconds = time.monotonic() - started
    print(f"{len(files)} golden files, {len(changed)} changed ({seconds:.0f}s)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
