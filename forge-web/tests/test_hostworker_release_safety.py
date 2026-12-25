"""Releases and rollbacks that end early (docs/umbau/py-round1.md, M1, M2 and N1). Until the new
release is healthy, a failure takes back all it started and the live one stays; from then on the
switch is finished, even when the job is cut off (by its time limit, or by the worker's end)."""

import asyncio
import contextlib
import json
from collections.abc import Callable
from pathlib import Path

import httpx
import pytest
from cryptography.hazmat.primitives.asymmetric.x25519 import X25519PrivateKey

from docker_standin import FakeDocker, job_of, labels_of, release_job, runner_for, tarball
from forge_hostworker.client import HostClient
from forge_hostworker.runner import HostRunner
from forge_hostworker.wire import JobResult, public_key, seal
from hostworker_helpers import (
    NO_MOUNT_WEB,
    Running,
    answers,
    assert_release,
    assert_state,
    docker_fails,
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

WEB2 = "forge-shop-staging-web-r2"
WEB1 = "forge-shop-staging-web-r1"
Arm = Callable[[HostRunner, FakeDocker, Running], None]


def cut_off_in_the_second_health_check(r: HostRunner, d: FakeDocker, job: Running) -> None:
    web_health(r, job.cut_off, False)


def cut_off_in_the_second_docker_run(r: HostRunner, d: FakeDocker, job: Running) -> None:
    async def hook(args: list[str]) -> None:
        if args[0] == "run" and WEB2 in args:
            d.add(WEB2, labels_of(args))  # the daemon made it; only the client was stopped
            await job.cut_off_here()

    d.hook = hook


def cut_off_while_the_logs_are_read(r: HostRunner, d: FakeDocker, job: Running) -> None:
    async def hook(args: list[str]) -> None:
        if args[0] == "logs":
            await job.cut_off_here()

    web_health(r, lambda: None, False)
    d.hook = hook


def docker_cannot_run_the_second_service(r: HostRunner, d: FakeDocker, job: Running) -> None:
    d.hook = answers(having("run", WEB2), docker_fails())


def docker_cannot_inspect_the_second_service(r: HostRunner, d: FakeDocker, job: Running) -> None:
    d.hook = answers(having("inspect", WEB2), docker_fails())


def the_plan_cannot_be_kept(r: HostRunner, d: FakeDocker, job: Running) -> None:
    write_under(r.folder("shop", "staging") / "plans" / "2.json" / "x", "in the way")


@pytest.mark.parametrize(
    "arm",
    [
        cut_off_in_the_second_health_check,
        cut_off_in_the_second_docker_run,
        cut_off_while_the_logs_are_read,
        docker_cannot_run_the_second_service,
        docker_cannot_inspect_the_second_service,
        the_plan_cannot_be_kept,
    ],
    ids=lambda f: f.__name__,
)
async def test_a_release_that_fails_after_its_first_start_leaves_no_container(
    tmp_path: Path, arm: Arm
) -> None:
    runner, docker = await released(tmp_path, 1)
    job = Running()
    arm(runner, docker, job)
    outcome = await job.run(runner, release_job(2), source_of(tmp_path, "2"))
    assert not ok(outcome), outcome
    assert not job.was_cut_off or isinstance(outcome, asyncio.CancelledError)
    assert of_release(docker, 2) == []
    assert_release(docker, 1, running=True)
    assert_state(runner, 1, None)


async def test_a_link_in_any_service_stops_the_release_before_its_first_start(
    tmp_path: Path,
) -> None:
    runner, docker = await released(tmp_path, 1)

    def build(args: list[str]) -> None:
        if having("run", "forge.role=build", "runtime/static:1")(args):
            plant_link(release_dir(runner, 2) / "web" / "dist", tmp_path / "outside")

    docker.hook = build
    result = await runner.run(release_job(2), source_of(tmp_path, "2"), {})
    assert not result.ok and result.error == NO_MOUNT_WEB
    assert runs_with(docker, "forge.release=2") == []  # not even api, which has no link
    assert_release(docker, 1, running=True)
    assert_state(runner, 1, None)


@pytest.mark.parametrize("how", ["cut off in the health check", "cut off in docker start",
                                 "docker cannot start"])  # fmt: skip
async def test_a_rollback_that_fails_stops_what_it_started(tmp_path: Path, how: str) -> None:
    runner, docker = await released(tmp_path, 2)
    job = Running()
    if how == "cut off in the health check":
        web_health(runner, job.cut_off, False)

    async def hook(args: list[str]) -> None:
        if args[0] != "start" or args[-1] != WEB1:
            return
        if how == "cut off in docker start":
            docker.started([WEB1], True)  # the daemon started it; only the client was stopped
            await job.cut_off_here()
        if how == "docker cannot start":
            raise docker_fails()

    docker.hook = hook
    outcome = await job.run(runner, job_of("rollback"))
    assert not ok(outcome)
    assert not job.was_cut_off or isinstance(outcome, asyncio.CancelledError)
    assert_release(docker, 1, running=False)  # stopped again, and kept for the next rollback
    assert_release(docker, 2, running=True)
    assert_state(runner, 2, 1)


@pytest.mark.parametrize("moment", ["health", "ps", "stop"])
@pytest.mark.parametrize(("kind", "old", "new"), [("release", 1, 2), ("rollback", 2, 1)])
async def test_a_healthy_release_is_switched_to_even_when_the_job_ends(
    tmp_path: Path, kind: str, old: int, new: int, moment: str
) -> None:
    runner, docker = await released(tmp_path, 1 if kind == "release" else 2)
    job, told = Running(), on_change_counter(runner)
    if moment == "health":
        web_health(runner, job.cut_off, True)  # healthy, and the job's time is over

    async def hook(args: list[str]) -> None:
        now = args[0] == moment and (moment == "stop" or f"label=forge.release={old}" in args)
        if now and not job.was_cut_off:
            await job.cut_off_here()

    docker.hook = hook
    source = source_of(tmp_path, "2") if kind == "release" else None
    result = await job.run(runner, job_of(kind, 2), source)
    assert job.was_cut_off
    assert isinstance(result, JobResult) and result.ok, result
    assert result.release == new and len(result.services) == 2
    assert_release(docker, old, running=False)
    assert_release(docker, new, running=True)
    assert_state(runner, new, old)
    assert told == ["changed"]


@pytest.mark.parametrize("how", ["docker ps", "docker rm", "its marker"])
async def test_an_oldest_release_that_stays_does_not_fail_the_new_one(
    tmp_path: Path, how: str
) -> None:
    runner, docker = await released(tmp_path, 2)
    if how == "its marker":  # a folder cannot be removed as a file
        marker = runner.folder("shop", "staging") / "plans" / "1.built"
        marker.unlink()
        write_under(marker / "x", "in the way")
    elif how == "docker ps":
        docker.hook = answers(having("ps", "label=forge.release=1"), docker_fails())
    else:
        docker.hook = answers(having("rm", "forge-shop-staging-api-r1"), docker_fails())
    told = on_change_counter(runner)
    outcome = await Running().run(runner, release_job(3), source_of(tmp_path, "3"))
    assert isinstance(outcome, JobResult) and outcome.ok, outcome
    assert outcome.release == 3 and told == ["changed"]
    assert_release(docker, 3, running=True)
    assert_release(docker, 2, running=False)
    assert_state(runner, 3, 2)
    if how == "its marker":  # else release 1, deployed again, would be taken as built
        assert release_dir(runner, 1).is_dir()


async def test_the_logs_are_read_before_the_containers_go(tmp_path: Path) -> None:
    _, docker = await released(tmp_path, 1)
    api = "forge-shop-staging-api-r2"
    docker.logs[api] = "x" * 5000 + "Traceback: boom"
    bad = runner_for(tmp_path, docker, unhealthy={":8000"})
    result = await bad.run(release_job(2), source_of(tmp_path, "2"), {})
    assert not result.ok and result.rolled_back and result.release == 1
    assert result.error == "api did not get healthy; the release was removed"
    assert result.log_tail == "--- api\n" + docker.logs[api][-4000:]
    read = docker.calls.index(["logs", "--tail", "100", api])
    assert ["rm", "-f", api, WEB2] in docker.calls[read:]
    assert of_release(docker, 2) == []


async def test_the_client_reports_a_release_that_ended_too_late_as_what_it_is(
    tmp_path: Path,
) -> None:
    """The job's time is over right after its last health check: the switch is finished, and the
    server hears "ok", not "the job took too long"."""
    runner, docker = await released(tmp_path, 1)
    host, stop = X25519PrivateKey.generate(), asyncio.Event()
    job = release_job(2).model_copy(update={"timeout_s": 0.5})
    offered, reported = [job], []
    source = tarball(tmp_path / "late.tgz").read_bytes()
    sealed = seal(public_key(host), json.dumps({"MAPS_KEY": "s3cr3t"}).encode())

    async def late(url: str, timeout_s: float) -> bool:
        if ":8080" in url:
            with contextlib.suppress(asyncio.CancelledError):  # healthy just when the time ends
                await asyncio.sleep(30)
        return True

    runner.health = late

    def server(request: httpx.Request) -> httpx.Response:
        path = request.url.path
        if path == "/api/host/poll":
            shown = offered.pop().model_dump(mode="json") if offered else None
            return httpx.Response(200, json={"job": shown})
        if path.endswith("/source"):
            return httpx.Response(200, content=source)
        if path.endswith("/secrets"):
            return httpx.Response(200, content=sealed.model_dump_json())
        if path.endswith("/result"):
            reported.append(JobResult.model_validate_json(request.content))
            stop.set()
            return httpx.Response(204)
        return httpx.Response(404)

    client = HostClient("https://forge.example", "fhw_token", runner, host,
                        transport=httpx.MockTransport(server))  # fmt: skip
    await asyncio.wait_for(client.serve(stop), 20)
    [result] = reported
    assert result.ok and result.release == 2, result
    assert_release(docker, 1, running=False)
    assert_state(runner, 2, 1)
