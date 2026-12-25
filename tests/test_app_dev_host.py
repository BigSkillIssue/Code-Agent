"""`forge app dev` keeps a product on this machine (D5 of docs/umbau/review-phase2.md, a security
fix in both languages): the template's `--host 0.0.0.0` and `--forwarded-allow-ips *` are for
hosting, where a proxy stands in front. The same cases for TypeScript:
ts/packages/core/test/factory/app-dev-host.test.ts."""

import asyncio
import json
from pathlib import Path

import pytest

from forge.app_dev import run_dev
from forge.app_manifest import load_manifest
from forge.app_template import write_app
from forge.ports import SandboxPolicy
from support import ScriptedExecutor

POLICY = SandboxPolicy(mode="full-access", network=True)
RUNTIMES = {"python3.12": ["uv", "run", "--locked"], "node22": []}
UVICORN = ["uvicorn", "a:b"]

# The command in the manifest, and the one that runs during development.
CASES = [
    ([*UVICORN, "--host", "0.0.0.0"], [*UVICORN, "--host", "127.0.0.1"]),
    ([*UVICORN, "--host", "::"], [*UVICORN, "--host", "127.0.0.1"]),
    (["uvicorn", "--host=0.0.0.0", "a:b"], ["uvicorn", "--host=127.0.0.1", "a:b"]),
    (["uvicorn", "--host=::", "a:b"], ["uvicorn", "--host=127.0.0.1", "a:b"]),
    (
        [*UVICORN, "--proxy-headers", "--forwarded-allow-ips", "*"],
        [*UVICORN, "--proxy-headers", "--forwarded-allow-ips", "127.0.0.1"],
    ),
    ([*UVICORN, "--forwarded-allow-ips=*"], [*UVICORN, "--forwarded-allow-ips=127.0.0.1"]),
    # Every occurrence, as the last one counts.
    (
        ["uvicorn", "--host", "127.0.0.1", "--host", "0.0.0.0", "--host=::"],
        ["uvicorn", "--host", "127.0.0.1", "--host", "127.0.0.1", "--host=127.0.0.1"],
    ),
]

# Commands that stay as they are: other addresses, the same words behind other options, an option
# without its value, options that only begin the same.
KEPT = [
    [*UVICORN, "--host", "192.168.1.5", "--forwarded-allow-ips", "10.0.0.1"],
    [*UVICORN, "--host=localhost", "--port", "8000"],
    ["serve", "0.0.0.0", "--glob", "*", "--listen", "::", "--name=::"],
    [*UVICORN, "--host"],
    ["serve", "--hostname", "0.0.0.0", "--hosts=0.0.0.0"],
]


async def dev(product: Path) -> tuple[ScriptedExecutor, list[str]]:
    """Run the product until it says where to open it; the executor and the shown lines."""
    executor = ScriptedExecutor()
    shown: list[str] = []
    stop = asyncio.Event()

    def show(line: str) -> None:
        shown.append(line)
        if line.startswith("open "):
            stop.set()

    run = run_dev(product, executor, POLICY, show, stop, "postgresql://x@db/test")
    assert await asyncio.wait_for(run, 10) == 0
    return executor, shown


async def started(root: Path, runtime: str, command: list[str]) -> list[str]:
    """What `forge app dev` starts for a service with this command, without the runtime's prefix;
    the shown line says the same."""
    toml = (
        f'version = 1\nname = "tally"\n\n[[services]]\nname = "api"\nruntime = "{runtime}"\n'
        f"command = {json.dumps(command)}\nport = 8000\n"
    )
    (root / "forge.app.toml").write_text(toml, encoding="utf-8")
    executor, shown = await dev(root)
    job = next(cmd for cmd in executor.commands if cmd.timeout_s > 3600)
    words = ScriptedExecutor.words(job)
    assert f"[api] {' '.join(words)} (port 8000)" in shown
    prefix = RUNTIMES[runtime]
    assert words[: len(prefix)] == prefix
    return words[len(prefix) :]


@pytest.mark.parametrize("runtime", RUNTIMES)
@pytest.mark.parametrize(("command", "expected"), CASES, ids=lambda words: " ".join(words))
async def test_a_service_listens_on_this_machine_only(
    tmp_path: Path, runtime: str, command: list[str], expected: list[str]
) -> None:
    assert await started(tmp_path, runtime, command) == expected


@pytest.mark.parametrize("runtime", RUNTIMES)
@pytest.mark.parametrize("command", KEPT, ids=lambda words: " ".join(words))
async def test_other_values_stay(tmp_path: Path, runtime: str, command: list[str]) -> None:
    assert await started(tmp_path, runtime, command) == command


async def test_the_template_runs_locally_and_keeps_its_manifest(tmp_path: Path) -> None:
    root = tmp_path / "tally"
    write_app(root, "tally")
    before = (root / "forge.app.toml").read_bytes()
    executor, _ = await dev(root)
    api = next(c for c in executor.commands if c.timeout_s > 3600 and "uvicorn" in (c.argv or []))
    assert not {"0.0.0.0", "*"} & set(api.argv or [])
    assert (root / "forge.app.toml").read_bytes() == before
    manifest = load_manifest(root)
    assert not isinstance(manifest, list)
    assert "0.0.0.0" in manifest.services[0].command  # what hosting runs
