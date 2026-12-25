"""Building a release number again, and starting what a build left (docs/umbau/py-round1.md, point
1, M3, M6 and links). The live release from the same source only starts, one in use is never
built anew, a release's containers go before its folder is emptied, and what a build turned into
a link is never mounted (Docker would follow it on the host)."""

import asyncio
from collections.abc import Callable
from pathlib import Path
from typing import Any

import pytest

from docker_standin import FakeDocker, job_of, plan, release_job, runner_for, tarball
from forge_hostworker.docker import DockerResult
from forge_hostworker.runner import HostRunner
from forge_hostworker.wire import ServicePlan, ServiceState
from hostworker_helpers import (
    NO_MOUNT_API,
    NO_MOUNT_WEB,
    SHOP_DB,
    Running,
    answers,
    assert_release,
    assert_state,
    changing,
    having,
    of_release,
    ok,
    on_change_counter,
    plant_link,
    release_dir,
    released,
    runs_with,
    source_of,
    web_health,
    write_under,
)

API2, WEB2 = "forge-shop-staging-api-r2", "forge-shop-staging-web-r2"


def live_services(web: bool) -> list[ServiceState]:
    """Both services of release 2; api is healthy."""
    return [ServiceState(name="api", container=API2, healthy=True),
            ServiceState(name="web", container=WEB2, healthy=web)]  # fmt: skip


def marker(runner: HostRunner, release: int) -> Path:
    """The file that says which source a release was built from."""
    return runner.folder("shop", "staging") / "plans" / f"{release}.built"


# Point 1: the live release once more -----------------------------------------------------------


@pytest.mark.parametrize("was", ["running", "stopped by a job", "stopped with its database"])
async def test_the_live_release_again_only_starts(tmp_path: Path, was: str) -> None:
    runner, docker = await released(tmp_path, 2)
    if was == "stopped by a job":
        assert (await runner.run(job_of("stop"), None, {})).ok
    elif was == "stopped with its database":
        docker.started([SHOP_DB, API2, WEB2], False)
    built, told = marker(runner, 2).read_bytes(), on_change_counter(runner)
    docker.health.clear()
    n = len(docker.calls)
    result = await runner.run(release_job(2), source_of(tmp_path, "2"), {"MAPS_KEY": "s3cr3t"})
    assert result.ok and result.release == 2 and not result.rolled_back, result
    assert result.services == live_services(web=True)
    assert [c for c in changing(docker, n) if c[0] != "start"] == []  # nothing removed or made
    assert_release(docker, 2, running=True)
    assert_release(docker, 1, running=False)
    assert_state(runner, 2, 1)
    assert docker.containers[SHOP_DB]["running"]
    assert len(docker.health) == 2  # both were asked
    assert marker(runner, 2).read_bytes() == built
    assert (release_dir(runner, 2) / "server" / "release.txt").is_file()
    assert told == ["changed"]


def not_healthy(runner: HostRunner, docker: FakeDocker) -> None:
    web_health(runner, lambda: None, False)


def docker_cannot_start_it(runner: HostRunner, docker: FakeDocker) -> None:
    full = DockerResult(1, "", "Error response from daemon: no space left on device")
    docker.hook = answers(having("start", WEB2), full)


def its_container_is_gone(runner: HostRunner, docker: FakeDocker) -> None:
    del docker.containers[WEB2]


@pytest.mark.parametrize(
    ("arm", "left"),
    [(not_healthy, 2), (docker_cannot_start_it, 2), (its_container_is_gone, 1)],
    ids=["not healthy", "docker cannot start it", "its container is gone"],
)
async def test_the_live_release_again_stays_when_it_is_not_healthy(
    tmp_path: Path, arm: Callable[[HostRunner, FakeDocker], None], left: int
) -> None:
    """What is wrong is said, and the live release is left alone: no other could take its place."""
    runner, docker = await released(tmp_path, 2)
    arm(runner, docker)
    n = len(docker.calls)
    result = await runner.run(release_job(2), source_of(tmp_path, "2"), {})
    assert not result.ok and not result.rolled_back and result.release == 2, result
    assert result.services == live_services(web=False)
    assert result.error == "web did not get healthy; the live release stays as it is"
    assert [c for c in changing(docker, n) if c[0] != "start"] == []
    assert len([n for n in of_release(docker, 2) if docker.containers[n]["running"]]) == left
    assert_release(docker, 1, running=False)
    assert_state(runner, 2, 1)


async def test_the_live_release_again_cut_off_keeps_running(tmp_path: Path) -> None:
    runner, docker = await released(tmp_path, 2)
    job = Running()
    web_health(runner, job.cut_off, False)
    n = len(docker.calls)
    outcome = await job.run(runner, release_job(2), source_of(tmp_path, "2"))
    assert isinstance(outcome, asyncio.CancelledError)
    assert [c for c in changing(docker, n) if c[0] != "start"] == []
    assert_release(docker, 2, running=True)
    assert_state(runner, 2, 1)


async def test_the_live_release_again_with_a_link_is_not_started(tmp_path: Path) -> None:
    runner, docker = await released(tmp_path, 2)
    plant_link(release_dir(runner, 2) / "web" / "dist", tmp_path / "outside")
    n = len(docker.calls)
    result = await runner.run(release_job(2), source_of(tmp_path, "2"), {})
    assert not result.ok and result.error == NO_MOUNT_WEB
    assert changing(docker, n) == []
    assert_release(docker, 2, running=True)
    assert_state(runner, 2, 1)


# M3: building a release number again -----------------------------------------------------------


@pytest.mark.parametrize("kind", ["release", "migrate"])
async def test_a_release_built_again_loses_its_containers_first(tmp_path: Path, kind: str) -> None:
    runner, docker = await released(tmp_path, 1)
    # A worker that crashed while it started release 2 left these; the plan no longer names worker.
    old = release_dir(runner, 2) / "old.txt"
    write_under(old, "old")
    for service in ("api", "worker"):
        docker.add(f"forge-shop-staging-{service}-r2",
                   {"forge.app": "shop", "forge.env": "staging", "forge.release": "2",
                    "forge.service": service})  # fmt: skip
    wrong: list[str] = []

    def look(args: list[str]) -> None:
        left = of_release(docker, 2)
        if having("run", "forge.role=build")(args) and left:
            wrong.append(f"built while {left} still mount the folder")
        if args[0] == "rm" and len(left) == 2 and not old.exists():
            wrong.append("the folder was emptied before the containers went")

    docker.hook = look
    result = await runner.run(job_of(kind, 2), source_of(tmp_path, "2"), {})
    assert result.ok, result
    assert wrong == []
    assert "forge-shop-staging-worker-r2" not in docker.containers and not old.exists()
    if kind == "migrate":
        assert_release(docker, 1, running=True)


@pytest.mark.parametrize("why", ["another source", "no marker"])
@pytest.mark.parametrize("release", [2, 1], ids=["live", "previous"])
@pytest.mark.parametrize("kind", ["release", "migrate"])
async def test_a_release_in_use_is_not_built_from_another_source(
    tmp_path: Path, kind: str, release: int, why: str
) -> None:
    runner, docker = await released(tmp_path, 2)
    source = source_of(tmp_path, "other")
    if why == "no marker":  # nobody knows what it was built from, so it would be built anew too
        source = source_of(tmp_path, str(release))
        marker(runner, release).unlink()
    was = marker(runner, release).read_bytes() if why != "no marker" else None
    n = len(docker.calls)
    result = await runner.run(job_of(kind, release), source, {})
    assert not result.ok
    assert result.error == f"release {release} is in use and was built from another source"
    assert result.hint == "deploy again to get a new release number"
    assert changing(docker, n) == []
    kept = release_dir(runner, release) / "server" / "release.txt"
    assert kept.read_text(encoding="utf-8") == str(release)
    assert (marker(runner, release).read_bytes() if was else None) == was
    assert was or not marker(runner, release).exists()
    assert_release(docker, 2, running=True)
    assert_release(docker, 1, running=False)
    assert_state(runner, 2, 1)


# Links a build planted -------------------------------------------------------------------------


@pytest.mark.parametrize(
    ("link", "want"), [("web/dist", NO_MOUNT_WEB), ("web", NO_MOUNT_WEB), ("server", NO_MOUNT_API)]
)
@pytest.mark.parametrize("kind", ["rollback", "start"])
async def test_a_kept_release_with_a_link_is_not_started_again(
    tmp_path: Path, kind: str, link: str, want: str
) -> None:
    runner, docker = await released(tmp_path, 2)
    if kind == "start":
        assert (await runner.run(job_of("stop"), None, {})).ok
    plant_link(release_dir(runner, 2 if kind == "start" else 1) / link, tmp_path / "outside")
    result = await runner.run(job_of(kind), None, {})
    assert not result.ok and result.error == want, result
    assert [c for c in docker.calls if c[0] == "start"] == []
    assert_release(docker, 1, running=False)
    assert_release(docker, 2, running=kind == "rollback")
    assert_state(runner, 2, 1)


def moved(root_api: str, root_web: str, output: str = "dist") -> dict[str, Any]:
    """The plan's services in other folders."""
    api, web = plan().services
    return {"services": [api.model_copy(update={"root": root_api}),
                         web.model_copy(update={"root": root_web, "output": output})]}  # fmt: skip


PLAIN = moved("server", "web")
DEEPER = moved("apps/server", "sites/web")  # there is a folder on the way
NESTED = moved("apps/server", "sites/web", "dist/app")
API, WEB = "runtime/python:3.12", "runtime/static:1"


async def refused_behind(
    tmp_path: Path, kind: str, builder: str, link: str, changes: dict[str, Any], want: str
) -> FakeDocker:
    """Runs the job; the build in the image `builder` plants the link."""
    docker = FakeDocker()
    runner = runner_for(tmp_path, docker)
    source = tarball(tmp_path / "s.tgz", {"apps/server/x.py": b"x",
                                          "sites/web/dist/app/index.html": b"x"})  # fmt: skip
    planted: list[str] = []

    def build(args: list[str]) -> None:
        if having("run", "forge.role=build", builder)(args):
            plant_link(release_dir(runner, 1) / link, tmp_path / "outside")
            planted.append(link)

    docker.hook = build
    result = await runner.run(job_of(kind, 1, **changes), source, {})
    assert planted == [link]
    assert not result.ok and result.error == want, result
    return docker


@pytest.mark.parametrize(
    ("link", "changes"), [("web", PLAIN), ("sites", DEEPER), ("sites/web", DEEPER)]
)
async def test_a_build_behind_a_link_is_refused(
    tmp_path: Path, link: str, changes: dict[str, Any]
) -> None:
    docker = await refused_behind(tmp_path, "release", API, link, changes, NO_MOUNT_WEB)
    assert len(runs_with(docker, "forge.role=build")) == 1  # only the api's


@pytest.mark.parametrize(
    ("link", "changes"), [("server", PLAIN), ("apps", DEEPER), ("apps/server", DEEPER)]
)
async def test_a_migration_behind_a_link_is_refused(
    tmp_path: Path, link: str, changes: dict[str, Any]
) -> None:
    docker = await refused_behind(tmp_path, "migrate", WEB, link, changes, NO_MOUNT_API)
    assert runs_with(docker, "forge.role=migrate") == []


@pytest.mark.parametrize(
    ("link", "changes", "want"),
    [
        ("server", PLAIN, NO_MOUNT_API),
        ("apps", DEEPER, NO_MOUNT_API),
        ("web/dist", PLAIN, NO_MOUNT_WEB),
        ("web", PLAIN, NO_MOUNT_WEB),
        ("sites/web/dist", NESTED, NO_MOUNT_WEB),
        ("sites/web/dist/app", NESTED, NO_MOUNT_WEB),
        ("sites", NESTED, NO_MOUNT_WEB),
    ],
)
async def test_a_service_behind_a_link_is_refused(
    tmp_path: Path, link: str, changes: dict[str, Any], want: str
) -> None:
    docker = await refused_behind(tmp_path, "release", WEB, link, changes, want)
    assert runs_with(docker, "forge.release=1") == []


# M6: a service name that reads as another environment -------------------------------------------


def named(name: str) -> dict[str, list[ServicePlan]]:
    """The plan with another name for its web service."""
    api, web = plan().services
    return {"services": [api, web.model_copy(update={"name": name})]}


@pytest.mark.parametrize("kind", ["release", "migrate"])
@pytest.mark.parametrize("name", ["staging-web", "production-web", "production-"])
async def test_a_service_name_that_reads_as_an_environment_is_reserved(
    tmp_path: Path, name: str, kind: str
) -> None:
    """shop's service production-web in staging would have the container of the app shop-staging's
    web in production."""
    docker = FakeDocker()
    runner = runner_for(tmp_path, docker)
    outcome = await Running().run(runner, job_of(kind, 1, **named(name)), source_of(tmp_path, "1"))
    assert not ok(outcome) and getattr(outcome, "error", "") == (
        f"the service name {name} is reserved"
    )
    assert getattr(outcome, "hint", "") == (
        "a service name must not start with staging- or production-"
    )
    assert changing(docker) == []


@pytest.mark.parametrize("name", ["staging", "production", "stagingweb", "web-staging-x"])
async def test_other_service_names_stay_allowed(tmp_path: Path, name: str) -> None:
    runner = runner_for(tmp_path, FakeDocker())
    assert (await runner.run(release_job(**named(name)), source_of(tmp_path, "1"), {})).ok
