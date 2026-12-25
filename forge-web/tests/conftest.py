"""Shared fixtures for Forge Web tests."""

import shutil
import subprocess
import sys
from pathlib import Path

import pytest

from forge_web.settings import WebSettings, load_settings


@pytest.fixture
def data_dir(tmp_path: Path) -> Path:
    """An empty data folder for one test."""
    path = tmp_path / "data"
    path.mkdir()
    return path


@pytest.fixture
def settings(data_dir: Path) -> WebSettings:
    """Default settings rooted in the test's data folder, ignoring the real environment."""
    return load_settings(data_dir / "forge-web.toml", environ={"FORGE_WEB_DATA_DIR": str(data_dir)})


@pytest.fixture(scope="session")
def go_programs(tmp_path_factory: pytest.TempPathFactory) -> Path:
    """The folder with `forge-hostworker` and `forge-winworker`, built once (`-m go_workers`)."""
    if sys.platform != "linux":
        pytest.skip("the stand-in containers need Linux: every 127.x address, /proc and fork")
    go = shutil.which("go")
    if go is None:
        pytest.skip("Go is not installed (see go/go.mod for the version)")
    from go_workers import VERSION

    out = tmp_path_factory.mktemp("go-programs")
    built = subprocess.run(
        [go, "build", "-trimpath", "-buildvcs=false", "-ldflags", f"-X main.version={VERSION}",
         "-o", f"{out}/", "./cmd/forge-hostworker", "./cmd/forge-winworker"],
        cwd=Path(__file__).resolve().parents[1] / "go", capture_output=True, text=True, timeout=600,
    )  # fmt: skip
    assert built.returncode == 0, built.stderr
    return out
