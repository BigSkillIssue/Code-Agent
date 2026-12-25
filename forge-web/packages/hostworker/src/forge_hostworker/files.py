"""Files and folders of the host worker: written whole or not at all, read by the worker only, and
never mounted into a container where a build has put a link."""

import contextlib
import os
import secrets
import shutil
import tempfile
from collections.abc import Iterator
from pathlib import Path


def write_whole(path: Path, text: str, mode: int = 0o600) -> None:
    """Write a file whole or not at all (OSError); a link at its place is replaced, not followed."""
    handle, name = tempfile.mkstemp(prefix=f".{path.name}.", suffix=".tmp", dir=path.parent)
    try:
        with os.fdopen(handle, "w", encoding="utf-8", newline="") as out:
            out.write(text)
            out.flush()
            os.fsync(out.fileno())
        os.chmod(name, mode)
        os.replace(name, path)
    except BaseException:
        Path(name).unlink(missing_ok=True)
        raise


@contextlib.contextmanager
def env_file(data_dir: Path, env: dict[str, str]) -> Iterator[Path]:
    """A container's environment in a file only the worker reads, there until docker has read it:
    secrets do not go into arguments, which every user of the host sees."""
    path = data_dir / "tmp" / f"{secrets.token_hex(8)}.env"
    path.parent.mkdir(parents=True, exist_ok=True)
    try:
        path.touch(mode=0o600, exist_ok=False)
        path.write_text("".join(f"{k}={v}\n" for k, v in env.items()), encoding="utf-8")
        yield path
    finally:
        path.unlink(missing_ok=True)


@contextlib.contextmanager
def left_whole(path: Path) -> Iterator[Path]:
    """What a job leaves for the client to upload: gone again when the job does not end well."""
    path.parent.mkdir(parents=True, exist_ok=True)
    try:
        yield path
    except BaseException:
        path.unlink(missing_ok=True)
        raise


def remove_tree(path: Path) -> None:
    """Remove whatever is at `path` (OSError when that fails); nothing there is fine."""
    if path.is_symlink() or path.is_file():
        path.unlink(missing_ok=True)
    elif path.exists():
        shutil.rmtree(path)


def fresh_folder(path: Path) -> None:
    """An empty folder only the worker reads."""
    remove_tree(path)
    path.mkdir(mode=0o700, parents=True)


def plain_folder(base: Path, *parts: str) -> bool:
    """Whether the folders below `base` are real ones, or not there yet. Docker follows links when
    it mounts, and a build that may write `base` could put one to / where the next service's folder
    is mounted."""
    path = base
    for part in Path(*parts).parts:
        path = path / part
        if path.is_symlink():
            return False
        if not path.exists():
            return True  # docker makes it; nothing can be behind it
        if not path.is_dir():
            return False
    return True
