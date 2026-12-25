"""What jobs leave behind (docs/umbau/py-round1.md, point 2, M4, M5 and N2): every throwaway
container and network carries `forge.job=<id>`, a job removes its own by that label, and the start
of the worker (`HostRunner.clean_up`) removes what a crashed one left."""

import asyncio
import logging
from pathlib import Path

import pytest

from docker_standin import (
    JOB_ID,
    FakeDocker,
    job_of,
    labels_of,
    plan,
    release_job,
    runner_for,
    value_of,
    values_of,
)
from forge_hostworker.docker import DockerResult
from forge_hostworker.wire import HostJob
from hostworker_helpers import (
    JOB_LABEL,
    SHOP_DB,
    SHOP_NET,
    Running,
    answers,
    docker_fails,
    every_job,
    having,
    nothing_left,
    ok,
    released,
    runs_with,
    source_of,
    web_health,
    write_under,
)

FILES = "forge-shop-staging-files"
OTHER_JOB = "forge.job=" + "b" * 32
LOST = DockerResult(125, "", "docker: error waiting for container: unexpected EOF")
STEP = having("run", "forge.role=check")


async def test_every_throwaway_carries_its_job(tmp_path: Path) -> None:
    """What is made for one job only is found by its label after a crash, whatever job it was."""
    docker = FakeDocker()
    results = await every_job(tmp_path, runner_for(tmp_path, docker))
    assert [k for k, r in results.items() if not ok(r)] == ["android"], results
    kept = {SHOP_DB, "forge-shop-staging-api-r1", "forge-shop-staging-web-r1"}
    for run in docker.runs():
        found = labels_of(run).get("forge.job")
        assert found == (None if value_of(run, "--name") in kept else JOB_ID), run
        if found:  # it is the last one, right before the image
            at = run.index(JOB_LABEL)
            assert run[at - 1] == "--label" and run[at + 1].startswith(("runtime/", "postgres:"))
    created = [c for c in docker.calls if c[:2] == ["network", "create"]]
    internal = [c for c in created if "--internal" in c]
    assert len(internal) == 2  # the check's and the drill's
    for call in internal:
        assert call == ["network", "create", "--internal", "--label", "forge.app=shop",
                        "--label", JOB_LABEL, call[-1]]  # fmt: skip
    assert not [c for c in created if c not in internal and "forge.job" in labels_of(c)]


async def test_the_files_hand_over_carries_the_label(tmp_path: Path) -> None:
    _, docker = await released(tmp_path, 1, storage_gb=1)
    [given] = runs_with(docker, "chown")
    assert given == [
        "run", "--rm", "--runtime=runsc", "--cap-drop", "ALL", "--cap-add", "CHOWN",
        "--security-opt", "no-new-privileges", "--network", "none", "--user", "0:0",
        "-v", f"{FILES}:/data", "--label", JOB_LABEL,
        "runtime/python:3.12", "chown", "1500:1500", "/data",
    ]  # fmt: skip


@pytest.mark.parametrize("how", ["exit 125", "no docker"])
@pytest.mark.parametrize(
    ("kind", "word"),
    [("release", "forge.role=build"), ("migrate", "forge.role=migrate"), ("release", "chown")],
)
async def test_a_throwaway_is_removed_after_every_docker_failure(
    tmp_path: Path, kind: str, word: str, how: str
) -> None:
    docker = FakeDocker()

    def hook(args: list[str]) -> DockerResult | None:
        if not having("run", word)(args):
            return None
        docker.add("orphan", labels_of(args), mounts=values_of(args, "-v"))  # it runs on
        if how == "no docker":
            raise docker_fails()
        return LOST

    docker.hook = hook
    outcome = await Running().run(
        runner_for(tmp_path, docker), job_of(kind, storage_gb=1), source_of(tmp_path, "1")
    )
    assert not ok(outcome)
    assert "orphan" not in docker.containers
    assert ["ps", "-aq", "--filter", f"label={JOB_LABEL}"] in docker.calls
    assert ["rm", "-f", "orphan"] in docker.calls


@pytest.mark.parametrize(
    ("kind", "word"),
    [("release", "forge.role=build"), ("migrate", "forge.role=migrate"),
     ("release", "chown"), ("check", "forge.role=check"), ("check", "pg_isready"),
     ("check", "forge.role=build")],
)  # fmt: skip
async def test_a_cut_off_job_removes_its_throwaway_containers(
    tmp_path: Path, kind: str, word: str
) -> None:
    """The build's container keeps running when only the docker client goes; its job is over."""
    docker = FakeDocker()
    docker.block = having(word)
    runner, job = runner_for(tmp_path, docker), Running()
    ended = asyncio.create_task(
        job.run(runner, job_of(kind, storage_gb=1), source_of(tmp_path, "1"))
    )
    await asyncio.wait_for(docker.blocked.wait(), 20)
    job.cut_off()
    assert isinstance(await ended, asyncio.CancelledError)
    nothing_left(docker, runner.data_dir)


@pytest.mark.parametrize("how", ["its time is over", "exit 125"])
async def test_a_step_that_fails_keeps_the_checks_database(tmp_path: Path, how: str) -> None:
    """The clean-up by the job's label takes the step's containers only."""
    docker, later = FakeDocker(), []
    migrations = having("run", "forge.role=check", "upgrade")
    if how == "its time is over":
        docker.overtime = migrations

    def hook(args: list[str]) -> DockerResult | None:
        if migrations(args):
            if how == "exit 125":
                docker.add("orphan", labels_of(args), mounts=values_of(args, "-v"))
                return LOST
        elif STEP(args):
            roles = [c["labels"].get("forge.role") for c in docker.containers.values()]
            later.append((roles.count("database"), roles.count("check")))
        return None

    docker.hook = hook
    runner = runner_for(tmp_path, docker)
    result = await runner.run(job_of("check"), source_of(tmp_path, "1"), {})
    assert not result.ok and result.error == "failed: api: migrations" and len(result.checks) == 3
    assert later == [(1, 0), (1, 0)]  # the check's database, and no container of the step before
    listed = ["ps", "-aq", "--filter", f"label={JOB_LABEL}", "--filter", "label=forge.role=check"]
    assert listed in docker.calls
    nothing_left(docker, runner.data_dir)


# M5: the volume of the app's files -------------------------------------------------------------


@pytest.mark.parametrize(
    "how", ["cut off in volume create", "cut off in chown", "no docker for chown", "chown fails"]
)
async def test_a_volume_that_was_not_handed_over_is_removed(tmp_path: Path, how: str) -> None:
    docker, job = FakeDocker(), Running()

    async def hook(args: list[str]) -> DockerResult | None:
        if how == "cut off in volume create" and args[:2] == ["volume", "create"]:
            docker.volumes.add(FILES)  # the daemon made it; only the client was stopped
            await job.cut_off_here()
        if having("run", "chown")(args) and how != "cut off in volume create":
            # The container is in the volume's way until it is removed.
            docker.add("chown", labels_of(args), mounts=values_of(args, "-v"))
            if how == "cut off in chown":
                await job.cut_off_here()
            if how == "no docker for chown":
                raise docker_fails()
            return LOST
        return None

    docker.hook = hook
    runner, source = runner_for(tmp_path, docker), source_of(tmp_path, "1")
    assert not ok(await job.run(runner, release_job(storage_gb=1), source))
    assert docker.volumes == set()  # else the next job takes one nobody handed over
    docker.hook = lambda args: None
    before = len(runs_with(docker, "chown"))
    again = await runner.run(release_job(storage_gb=1), source, {})
    assert again.ok and len(runs_with(docker, "chown")) == before + 1


@pytest.mark.parametrize(
    "inspect",
    [
        pytest.param(DockerResult(0, "[{}]", ""), id="found"),
        pytest.param(
            DockerResult(
                1, "", "Cannot connect to the Docker daemon at unix:///var/run/docker.sock"
            ),
            id="daemon away",
        ),
        pytest.param(
            DockerResult(124, "", "docker volume took longer than 600s"), id="inspect too slow"
        ),
    ],
)
async def test_a_volume_that_was_there_is_never_removed(
    tmp_path: Path, inspect: DockerResult
) -> None:
    docker, job = FakeDocker(), Running()
    docker.volumes.add(FILES)  # the customers' files
    docker.failing.add("chown")
    docker.hook = lambda args: inspect if args == ["volume", "inspect", FILES] else None
    runner = runner_for(tmp_path, docker)
    web_health(runner, job.cut_off, False)
    assert not ok(await job.run(runner, release_job(storage_gb=1), source_of(tmp_path, "1")))
    assert docker.volumes == {FILES}
    if inspect.code:  # nobody knows whether it is there: nothing is made
        assert ["volume", "create"] not in [c[:2] for c in docker.calls]


# N2: dumps -------------------------------------------------------------------------------------


async def test_a_cut_off_backup_leaves_no_half_dump(tmp_path: Path) -> None:
    runner, docker = await released(tmp_path, 1)
    backups = runner.folder("shop", "staging") / "backups"
    docker.block, job = having("pg_dump"), Running()
    ended = asyncio.create_task(job.run(runner, job_of("backup")))
    await asyncio.wait_for(docker.blocked.wait(), 20)
    # While it is written it has a name that nobody takes for a dump, if the worker dies here.
    [half] = [p.name for p in backups.iterdir()]
    assert half.startswith(".dump-") and half.endswith(".part")
    job.cut_off()
    assert isinstance(await ended, asyncio.CancelledError)
    assert list(backups.iterdir()) == []


async def test_half_written_dumps_are_removed(tmp_path: Path) -> None:
    """Those of a worker that was killed hold customer data, and no job names them again."""
    runner, _ = await released(tmp_path, 1)
    backups = runner.folder("shop", "staging") / "backups"
    part = backups / ".dump-123.part"
    write_under(backups / "1000-r0.dump", "old")
    write_under(backups / "notes.txt", "keep")
    write_under(part, "customer data")
    assert (await runner.run(job_of("backup"), None, {})).ok
    kept = sorted(p.name for p in backups.iterdir())
    assert len(kept) == 3 and kept[0] == "1000-r0.dump" and kept[2] == "notes.txt"
    write_under(part, "customer data")
    await runner.clean_up()
    assert sorted(p.name for p in backups.iterdir()) == kept


async def test_a_backup_leaves_the_dump_another_app_is_writing(tmp_path: Path) -> None:
    runner, docker = await released(tmp_path, 1)
    release = HostJob(id=JOB_ID, kind="release", app="shop", environment="production",
                      plan=plan(environment="production"))  # fmt: skip
    backup = HostJob(id=JOB_ID, kind="backup", app="shop", environment="production")
    assert (await runner.run(release, source_of(tmp_path, "p"), {})).ok
    backups = runner.folder("shop", "production") / "backups"
    during: list[bool] = []

    async def hook(args: list[str]) -> None:
        if "pg_dump" in args and args[1] == "forge-shop-production-db":
            before = {p.name for p in backups.iterdir()}
            staging = await runner.run(job_of("backup"), None, {})
            during.append(staging.ok and {p.name for p in backups.iterdir()} == before)

    docker.hook = hook
    result = await runner.run(backup, None, {})
    assert result.ok and during == [True]
    assert len(list(backups.glob("*-r1.dump"))) == 1


# Point 2: the start of the worker --------------------------------------------------------------


async def test_the_start_removes_what_cut_off_jobs_left(tmp_path: Path) -> None:
    """A crash leaves the containers of every kind of job (a build, a check's database, an
    emulator, stopped ones too) and the networks of checks and drills."""
    runner, docker = await released(tmp_path, 1)
    kept = list(docker.containers)
    job, other = {"forge.job": JOB_ID}, {"forge.job": "b" * 32}
    phone = "forge-device-" + "d" * 16
    docker.add("build-a", {"forge.app": "shop"} | job)
    docker.add("check-b-db", {"forge.app": "blog", "forge.role": "database"} | other, running=False)
    docker.add(phone, {"forge.app": "lehm", "forge.role": "device", "forge.job": "d" * 32})
    docker.add_network("forge-check-b", {"forge.app": "blog"} | other, "10.88.1.0/24")
    docker.add_network("forge-drill-c", {"forge.app": "shop"} | job, "10.88.2.0/24")
    # Docker keeps the network until this one is gone.
    docker.add("check-b-step", {"forge.app": "blog"} | other, network="forge-check-b")
    docker.add_network("a-neighbour", {"com.docker.compose.project": "x"}, "10.88.3.0/24")
    await runner.clean_up()
    assert list(docker.containers) == kept
    assert ["ps", "-aq", "--filter", "label=forge.job"] in docker.calls
    assert ["rm", "-f", "build-a", "check-b-db", phone, "check-b-step"] in docker.calls
    assert set(docker.networks) == {
        "bridge", "host", "none", "forge-build", SHOP_NET, "a-neighbour"}  # fmt: skip
    n = len(docker.calls)
    await runner.clean_up()  # nothing to do
    assert not [c for c in docker.calls[n:] if "rm" in c[:2]]


@pytest.mark.parametrize("raises", [False, True])
@pytest.mark.parametrize("command", ["ps", "rm", "network"])
async def test_docker_trouble_does_not_keep_the_start_from_cleaning_up(
    tmp_path: Path, command: str, raises: bool
) -> None:
    docker = FakeDocker()
    docker.add("build-a", {"forge.job": JOB_ID})
    away = DockerResult(1, "", "Cannot connect to the Docker daemon")
    docker.hook = answers(lambda args: args[0] == command, docker_fails() if raises else away)
    runner = runner_for(tmp_path, docker)
    secret = runner.data_dir / "tmp" / "0123456789abcdef.env"
    write_under(secret, "SECRET=x\n")
    await runner.clean_up()  # it says so in the log; the worker starts all the same
    assert not secret.exists()
    if command == "network":
        assert "build-a" not in docker.containers


async def test_one_network_that_stays_does_not_keep_the_others(
    tmp_path: Path, caplog: pytest.LogCaptureFixture
) -> None:
    docker = FakeDocker()
    for i, name in enumerate(("forge-check-a", "forge-check-b", "forge-check-c")):
        docker.add_network(name, {"forge.job": JOB_ID}, f"10.88.{i}.0/24")
    docker.add("somebody", {}, network="forge-check-a")
    with caplog.at_level(logging.WARNING, logger="forge_hostworker"):
        await runner_for(tmp_path, docker).clean_up()
    assert [n for n in docker.networks if n.startswith("forge-")] == ["forge-check-a"]
    assert "network forge-check-a has active endpoints" in caplog.text


async def test_the_start_empties_the_folders_of_jobs(tmp_path: Path) -> None:
    runner, _ = await released(tmp_path, 1)
    data = runner.data_dir
    gone = ["tmp/0123456789abcdef.env", "checks/abc123/x.py", f"drills/{JOB_ID}/db.dump",
            f"android/{JOB_ID}/gradlew", f"archives/{JOB_ID}/backup.tar",
            f"devices/{JOB_ID}/apk/app-debug.apk", f"outgoing/.{JOB_ID}.fbk.7.part"]  # fmt: skip
    kept = [f"outgoing/{JOB_ID}.fbk", f"outgoing/{JOB_ID}.aab", "host.key", "token",
            "blobs/x/.a.7.part"]  # fmt: skip
    for name in gone + kept:
        write_under(data / name, "x")
    await runner.clean_up()
    assert [n for n in gone if (data / n).exists()] == []
    for folder in ("tmp", "checks", "drills", "android", "archives", "devices"):
        assert not (data / folder).exists(), folder
    assert [n for n in kept if not (data / n).exists()] == []
    assert (data / "apps" / "shop-staging" / "state.json").is_file()


async def test_the_start_without_a_data_folder_makes_none(tmp_path: Path) -> None:
    runner = runner_for(tmp_path, FakeDocker())
    (runner.data_dir / "resolv.conf").unlink()
    runner.data_dir.rmdir()
    await runner.clean_up()
    assert not runner.data_dir.exists()
