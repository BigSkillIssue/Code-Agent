"""What the tests of the host worker's first fix round share (docs/umbau/py-round1.md): jobs that
are cut off, releases that are there already, links a build planted, what a job may leave."""

import asyncio
import base64
import re
import shutil
from collections.abc import Callable
from pathlib import Path
from typing import Any

import pytest

from docker_standin import (
    JOB_ID,
    FakeDocker,
    Matches,
    job_of,
    release_job,
    runner_for,
    tarball,
    value_of,
)
from forge_hostworker.backup import outgoing
from forge_hostworker.docker import DockerResult
from forge_hostworker.runner import HostRunner
from forge_hostworker.wire import AndroidBuild, HostJob, JobResult

SHOP_NET = "forge-shop-staging"
SHOP_DB = "forge-shop-staging-db"
JOB_LABEL = f"forge.job={JOB_ID}"
NO_MOUNT_WEB = "the service web has a root or output Docker cannot mount"
NO_MOUNT_API = "the service api has a root or output Docker cannot mount"
Outcome = JobResult | BaseException


def docker_fails() -> OSError:
    """What the worker gets when the docker program itself does not start."""
    return OSError("fork/exec docker: too many open files")


class Running:
    """One job that the test, or a call of its docker, can cut off: as the job's time limit
    (`wait_for`) and the worker's end do it, by cancelling the job's task."""

    def __init__(self) -> None:
        self.task: asyncio.Task[JobResult] | None = None
        self.was_cut_off = False

    async def run(self, runner: HostRunner, job: HostJob, source: Path | None = None,
                  values: dict[str, str] | None = None) -> Outcome:  # fmt: skip
        """The job's result, or what it raised."""
        self.task = asyncio.create_task(runner.run(job, source, values or {}))
        done, _ = await asyncio.wait({self.task}, timeout=30)
        assert done, "the job did not end"
        if self.task.cancelled():
            return asyncio.CancelledError()
        return self.task.exception() or self.task.result()

    def cut_off(self) -> None:
        """Cancel the job; it notices at its next wait."""
        assert self.task is not None
        self.was_cut_off = True
        self.task.cancel()

    async def cut_off_here(self) -> None:
        """Cancel the job in the call it waits for now."""
        self.cut_off()
        await asyncio.sleep(0)


def ok(outcome: Outcome) -> bool:
    """Whether the job ended with a good result."""
    return isinstance(outcome, JobResult) and outcome.ok


def source_of(tmp_path: Path, name: str) -> Path:
    """A packed source of its own (server/release.txt holds its name), packed once per name."""
    path = tmp_path / f"{name}.tgz"
    return path if path.exists() else tarball(path, {"server/release.txt": name.encode()})


async def released(tmp_path: Path, releases: int, **changes: Any) -> tuple[HostRunner, FakeDocker]:
    """A host after the shop's releases 1 to `releases`, each from the source of its number."""
    docker = FakeDocker()
    runner = runner_for(tmp_path, docker)
    for n in range(1, releases + 1):
        result = await runner.run(release_job(n, **changes), source_of(tmp_path, str(n)), {})
        assert result.ok, result
    return runner, docker


def having(*words: str) -> Matches:
    """Matches the calls that hold all these arguments."""
    return lambda args: set(words) <= set(args)


def answers(match: Matches, answer: DockerResult | BaseException) -> Callable[[list[str]], Any]:
    """A hook that gives the matching calls this answer (an exception is raised)."""

    def hook(args: list[str]) -> DockerResult | None:
        if not match(args):
            return None
        if isinstance(answer, BaseException):
            raise answer
        return answer

    return hook


def web_health(runner: HostRunner, do: Callable[[], object], healthy: bool) -> None:
    """The health check of web calls `do` and answers `healthy`; api is healthy."""

    async def health(url: str, timeout_s: float) -> bool:
        if ":8080" not in url:
            return True
        do()
        return healthy

    runner.health = health


def on_change_counter(runner: HostRunner) -> list[str]:
    """Counts how often the edge is told that something changed."""
    told: list[str] = []

    async def changed() -> None:
        told.append("changed")

    runner.on_change = changed
    return told


def runs_with(docker: FakeDocker, *words: str) -> list[list[str]]:
    """The `docker run` calls that hold all these arguments."""
    return [c for c in docker.runs() if having(*words)(c)]


def run_named(docker: FakeDocker, name: str) -> list[str]:
    """The last `docker run` of the container."""
    return [c for c in docker.runs() if value_of(c, "--name") == name][-1]


def changing(docker: FakeDocker, since: int = 0) -> list[list[str]]:
    """The calls that made, started, stopped or removed something."""
    return [c for c in docker.calls[since:] if c[0] in ("run", "rm", "start", "stop", "kill")
            or (c[0] in ("network", "volume") and c[1] in ("create", "rm"))]  # fmt: skip


def of_release(docker: FakeDocker, release: int) -> list[str]:
    """The service containers of one release that are there."""
    return [n for n, c in docker.containers.items()
            if c["labels"].get("forge.release") == str(release)]  # fmt: skip


def assert_release(docker: FakeDocker, release: int, running: bool) -> None:
    """Both services of the release are there, and run (or not)."""
    names = [f"forge-shop-staging-{service}-r{release}" for service in ("api", "web")]
    assert {n: docker.containers.get(n, {}).get("running") for n in names} == dict.fromkeys(
        names, running
    )


def assert_state(runner: HostRunner, live: int, previous: int | None) -> None:
    """state.json names these releases."""
    assert runner.state("shop", "staging").model_dump() == {"live": live, "previous": previous}


def release_dir(runner: HostRunner, release: int) -> Path:
    """The folder of one release of the shop."""
    return runner.folder("shop", "staging") / "releases" / str(release)


def write_under(path: Path, text: str) -> None:
    """A file with its folders."""
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text, encoding="utf-8")


def plant_link(path: Path, outside: Path) -> None:
    """Replace what is there by a link to a folder outside, as the code of a build could."""
    (outside / "dist").mkdir(parents=True, exist_ok=True)
    if path.is_dir() and not path.is_symlink():
        shutil.rmtree(path)
    path.symlink_to(outside)


def url_host(docker: FakeDocker, container: str) -> str:
    """The host of the DATABASE_URL a container got ("" without one)."""
    return host_in(docker.env_files.get(container, ""))


def host_in(text: str) -> str:
    """The host of the first database URL in a text."""
    found = re.search(r"DATABASE_URL=postgresql://app:[^@\s]+@(.*?):5432/app", text)
    return found[1] if found else ""


def nothing_left(docker: FakeDocker, data: Path) -> None:
    """Nothing of a job is left: no folder of its work, no container, no network, no half file."""
    for name in ("tmp", "checks", "drills", "android", "archives", "devices"):
        folder = data / name
        assert not folder.is_dir() or not list(folder.iterdir()), name
    assert not [n for n, c in docker.containers.items() if "forge.job" in c["labels"]]
    assert not [n for n in docker.containers if n.startswith("rm-")]  # the stand-in's `run --rm`
    assert not [n for n in docker.networks if n.startswith(("forge-check-", "forge-drill-"))]


async def every_job(tmp_path: Path, runner: HostRunner) -> dict[str, Outcome]:
    """One job of every kind that starts throwaway containers, one after the other."""
    changes: dict[str, Any] = {"storage_gb": 1}
    source = tarball(tmp_path / "all.tgz", {"android/gradlew": b"#!/bin/sh\n"})
    values = {"BACKUP_KEY": base64.b64encode(b"k" * 32).decode()}
    found: dict[str, Outcome] = {}
    for kind in ("check", "migrate", "release"):
        found[kind] = await runner.run(job_of(kind, **changes), source, {})
    archive = job_of("archive")
    found["archive"] = await runner.run(archive, None, values)
    backup = tmp_path / "backup.fbk"
    shutil.move(outgoing(runner.data_dir, archive.id), backup)
    build = AndroidBuild(image="runtime/android:35", version_code=7, version_name="1.0")
    android = HostJob(id=JOB_ID, kind="android", app="shop", environment="staging", android=build)
    # The stand-in's Gradle makes no bundle, so this one fails, but its container ran.
    found["android"] = await runner.run(android, source, {})
    found["restore_drill"] = await runner.run(job_of("restore_drill"), backup, values)
    return found


def docker_script(tmp_path: Path, answers: str = "") -> Path:
    """A docker program that writes its calls to `calls` and answers as a host with gVisor does;
    `answers` are more branches of its `case`, asked first."""
    fake = tmp_path / "docker"
    fake.write_text(
        f'#!/bin/sh\necho "$*" >> \'{tmp_path / "calls"}\'\ncase "$*" in\n{answers}'
        '  *Runtimes*) echo \'{"runc": {}, "runsc": {}}\' ;;\n'
        "  *SecurityOptions*) echo '[\"name=seccomp,profile=builtin\"]' ;;\n"
        "  'network inspect forge-build'*) echo 10.89.0.0/24 ;;\nesac\n",
        encoding="utf-8",
    )
    fake.chmod(0o755)
    return fake


def host_files(tmp_path: Path, patch: pytest.MonkeyPatch, *texts: str | None) -> None:
    """The host's own resolv.conf files hold these texts (None: no such file)."""
    from forge_hostworker import resolvconf

    files = [tmp_path / f"host-{i}.conf" for i in range(len(texts))]
    for path, text in zip(files, texts, strict=True):
        if text is not None:
            path.write_text(text, encoding="utf-8")
    patch.setattr(resolvconf, "HOST_FILES", tuple(files))
