"""What the stand-in programs share: their state folder, a call log and a lock.

Every program runs as its own process and several run at once, so the state is a JSON file that is
read and written under a lock. Only the standard library: these files know nothing of the workers.
"""

import fcntl
import json
import time
from collections.abc import Iterator
from contextlib import contextmanager
from pathlib import Path
from typing import Any


@contextmanager
def locked(folder: Path) -> Iterator[None]:
    """One stand-in at a time in this state folder."""
    with (folder / "lock").open("w") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        try:
            yield
        finally:
            fcntl.flock(lock, fcntl.LOCK_UN)  # said aloud: a forked service holds a copy of it


def load(folder: Path, name: str) -> dict[str, Any]:
    """A state file, {} when there is none."""
    path = folder / name
    return dict(json.loads(path.read_text(encoding="utf-8"))) if path.is_file() else {}


def save(folder: Path, name: str, state: dict[str, Any]) -> None:
    """Write a state file in one step."""
    part = folder / f"{name}.part"
    part.write_text(json.dumps(state), encoding="utf-8")
    part.replace(folder / name)


def record(folder: Path, program: str, argv: list[str], **more: Any) -> None:
    """Add one line to the call log."""
    line = json.dumps({"at": time.monotonic(), "argv": [program, *argv], **more})
    with locked(folder), (folder / "calls.jsonl").open("a", encoding="utf-8") as calls:
        calls.write(line + "\n")
