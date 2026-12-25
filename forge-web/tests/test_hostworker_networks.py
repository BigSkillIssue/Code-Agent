"""The app's network and its database's address (docs/umbau/py-round1.md, points 3 to 5 and 8).
gVisor's containers cannot ask Docker's name server, so DATABASE_URL holds an address, and it must
stay the same after every restart: the worker picks the network's /24 itself, containers get
addresses of its upper half, and the database a fixed one below."""

import asyncio
from pathlib import Path

import pytest

from docker_standin import JOB_ID, FakeDocker, job_of, plan, release_job, runner_for, value_of
from docker_standin_networks import POOL_SAYS_NO
from forge_hostworker.docker import DockerResult
from forge_hostworker.wire import HostJob, JobResult
from hostworker_helpers import (
    SHOP_DB,
    SHOP_NET,
    answers,
    having,
    host_in,
    nothing_left,
    released,
    run_named,
    runs_with,
    source_of,
    url_host,
)

API = "forge-shop-staging-api-r1"
NO_ADDRESS = f"the database has no usable address on the network {SHOP_NET}"
NOT_MADE = "the app's network could not be made: "
ALL = [f"10.88.{i}.0/24" for i in range(256)]


def networks_made(docker: FakeDocker, name: str = SHOP_NET) -> list[list[str]]:
    """The `network create` calls for one network."""
    return [c for c in docker.calls if c[:2] == ["network", "create"] and c[-1] == name]


async def deployed(tmp_path: Path, docker: FakeDocker, release: int = 1) -> JobResult:
    """The result of a release of the shop."""
    runner = runner_for(tmp_path, docker)
    return await runner.run(release_job(release), source_of(tmp_path, str(release)), {})


@pytest.mark.parametrize(
    ("there", "want"),
    [
        pytest.param([], 0, id="only Docker's own networks"),
        pytest.param([["10.88.0.0/24"]], 1, id="another app's"),
        pytest.param([["10.88.0.0/24"], ["10.88.2.0/24"]], 1, id="a gap"),
        pytest.param([["10.88.0.0/22"]], 4, id="a larger one"),
        pytest.param([["10.88.0.64/26"]], 1, id="a smaller one"),
        pytest.param([["fd00:88::/64", "10.88.0.0/24"], ["10.88.1.0/24"]], 2, id="two subnets"),
        pytest.param([["fd00:88::/64"], ["172.17.0.0/16"], ["10.87.1.0/24"], []], 0, id="others"),
        pytest.param([["10.88.0.0/17"], ALL[128:255]], 255, id="the last one"),
    ],
)
async def test_the_apps_network_is_the_first_free_one(
    tmp_path: Path, there: list[list[str]], want: int
) -> None:
    docker = FakeDocker()
    for i, subnets in enumerate(there):
        docker.add_network(f"other-{i}", None, *subnets)
    result = await deployed(tmp_path, docker)
    assert result.ok, result
    base = f"10.88.{want}."
    assert networks_made(docker) == [
        ["network", "create", "--driver", "bridge", "--subnet", f"{base}0/24",
         "--ip-range", f"{base}128/25", "--label", "forge.app=shop",
         "--label", f"forge.database={base}2", SHOP_NET],
    ]  # fmt: skip
    database = run_named(docker, SHOP_DB)
    at = database.index("--network")
    assert database[at : at + 5] == ["--network", SHOP_NET, "--ip", f"{base}2", "--memory"]
    assert url_host(docker, API) == f"{base}2"
    assert docker.address_of(SHOP_DB) == f"{base}2"


@pytest.mark.parametrize("there", [[ALL[:100], ALL[100:]], [["10.88.0.0/16"]]])
async def test_without_a_free_subnet_nothing_is_made(
    tmp_path: Path, there: list[list[str]]
) -> None:
    docker = FakeDocker()
    for i, subnets in enumerate(there):
        docker.add_network(f"other-{i}", None, *subnets)
    result = await deployed(tmp_path, docker)
    assert not result.ok and result.error == f"{NOT_MADE}no /24 of 10.88.0.0/16 is free"
    assert result.hint and networks_made(docker) == []


@pytest.mark.parametrize(
    "text",
    [
        POOL_SAYS_NO,
        "Error response from daemon: cannot create network 7e1f (br-7e1f): conflicts with network "
        "9c2a (br-9c2a): networks have overlapping IPv4",
    ],
)
async def test_a_subnet_that_overlaps_is_not_the_last_try(tmp_path: Path, text: str) -> None:
    docker = FakeDocker()

    def refuse(args: list[str]) -> DockerResult | None:
        taken = value_of(args, "--subnet") in ("10.88.0.0/24", "10.88.1.0/24")
        return DockerResult(1, "", text) if taken and args[-1] == SHOP_NET else None

    docker.hook = refuse
    result = await deployed(tmp_path, docker)
    assert result.ok, result
    assert docker.networks[SHOP_NET].labels["forge.database"] == "10.88.2.2"
    assert url_host(docker, API) == "10.88.2.2"


@pytest.mark.parametrize(
    ("text", "tries"),
    [(POOL_SAYS_NO, 5), ("Error response from daemon: could not add bridge: permission denied", 1)],
)
async def test_subnets_are_not_tried_for_ever(tmp_path: Path, text: str, tries: int) -> None:
    docker = FakeDocker()
    docker.hook = answers(having("network", "create", SHOP_NET), DockerResult(1, "", text))
    result = await deployed(tmp_path, docker)
    assert not result.ok and result.error == NOT_MADE + text
    assert result.hint == "see the Docker daemon's log"
    tried = [value_of(c, "--subnet") for c in networks_made(docker)]
    assert len(tried) == len(set(tried)) == tries and "" not in tried
    assert runs_with(docker, "forge.env=staging") == []  # no service runs without a network


async def test_networks_that_cannot_be_listed_fail_the_release(tmp_path: Path) -> None:
    docker = FakeDocker()
    away = "Cannot connect to the Docker daemon"
    docker.hook = answers(having("network", "ls"), DockerResult(1, "", away))
    result = await deployed(tmp_path, docker)
    assert not result.ok and result.error == NOT_MADE + away
    assert networks_made(docker) == []  # no guess at a subnet


async def test_apps_that_start_at_once_get_networks_of_their_own(tmp_path: Path) -> None:
    docker = FakeDocker()
    runner = runner_for(tmp_path, docker)

    async def slow(args: list[str]) -> None:
        if args[0] == "network" and (args[1] == "ls" or "--ip-range" in args):
            await asyncio.sleep(0.05)  # all have looked before the first network is made

    docker.hook = slow
    apps = ("shop", "blog", "wiki", "mail")

    async def deploy(app: str) -> JobResult:
        job = HostJob(id=JOB_ID, kind="release", app=app, environment="staging", plan=plan(app=app))
        return await runner.run(job, source_of(tmp_path, app), {})

    for result in await asyncio.gather(*(deploy(app) for app in apps)):
        assert result.ok, result
    found = [docker.networks[f"forge-{app}-staging"].labels.get("forge.database") for app in apps]
    assert None not in found and len(set(found)) == len(apps)
    assert [url_host(docker, f"forge-{app}-staging-api-r1") for app in apps] == found


async def test_a_network_that_goes_while_they_are_read(tmp_path: Path) -> None:
    """A check ends between `network ls` and `network inspect`: docker names the others, exit 1."""
    docker = FakeDocker()
    docker.add_network("a-check", None, "10.88.0.0/24")
    docker.add_network("forge-blog-staging", None, "10.88.1.0/24")

    def goes(args: list[str]) -> DockerResult | None:
        if args[:2] != ["network", "ls"]:
            return None
        listed = docker.do_network(args[1:])
        docker.networks.pop("a-check", None)
        return listed

    docker.hook = goes
    result = await deployed(tmp_path, docker)
    assert result.ok, result
    made = networks_made(docker)
    # What it had just read as taken is not tried.
    assert made and value_of(made[0], "--subnet") not in ("", "10.88.1.0/24")


async def test_the_networks_label_names_the_databases_address(tmp_path: Path) -> None:
    runner, docker = await released(tmp_path, 1)
    del docker.containers[SHOP_DB]  # somebody removed it; its volume and the network are there
    labels = {"forge.app": "shop", "forge.database": "10.88.9.2"}
    docker.add_network(SHOP_NET, labels, "10.88.9.0/24")
    before = len(networks_made(docker))
    result = await runner.run(release_job(2), source_of(tmp_path, "2"), {})
    assert result.ok, result
    assert len(networks_made(docker)) == before  # not made again
    assert docker.address_of(SHOP_DB) == "10.88.9.2"
    assert url_host(docker, "forge-shop-staging-api-r2") == "10.88.9.2"


@pytest.mark.parametrize(
    "label",
    ["the database", "10.88.5.2;x", "10.88.5.2/24", "0.0.0.0", "127.0.0.1", "fd00::2",
     "10.88.5.2 10.88.5.3"],
)  # fmt: skip
async def test_an_odd_label_is_no_address(tmp_path: Path, label: str) -> None:
    docker = FakeDocker()
    docker.add_network(SHOP_NET, {"forge.app": "shop", "forge.database": label}, "10.88.5.0/24")
    result = await deployed(tmp_path, docker)
    assert not result.ok and result.error == NO_ADDRESS and result.hint
    assert runs_with(docker, "forge.env=staging") == []


async def test_a_database_keeps_its_address_when_it_starts_again(tmp_path: Path) -> None:
    runner, docker = await released(tmp_path, 1)
    docker.started([SHOP_DB], False)
    for i in range(3):  # what starts while the database is down cannot take its address
        docker.add(f"passing-{i}", {}, running=False, network=SHOP_NET)
        assert docker.started([f"passing-{i}"], True).code == 0
        assert docker.address_of(f"passing-{i}") != "10.88.0.2"
    result = await runner.run(release_job(2), source_of(tmp_path, "2"), {})
    assert result.ok, result
    assert docker.address_of(SHOP_DB) == "10.88.0.2"  # it runs, at its address
    for release in (1, 2):
        assert url_host(docker, f"forge-shop-staging-api-r{release}") == "10.88.0.2"


async def test_a_network_without_the_label_stays_as_it_is(tmp_path: Path) -> None:
    """An older worker's network: Docker gives the database its address, another one after a
    restart, so the worker asks for it whenever it hands out the URL."""
    docker = FakeDocker()
    docker.add_network(SHOP_NET, {"forge.app": "shop"}, "172.18.0.0/16")
    assert (await deployed(tmp_path, docker)).ok
    assert "--ip" not in run_named(docker, SHOP_DB)  # Docker refuses it here
    first = docker.address_of(SHOP_DB)
    assert first and url_host(docker, API) == first
    docker.started([SHOP_DB], False)
    docker.add("taker", {}, running=False, network=SHOP_NET)
    docker.started(["taker"], True)
    assert (await deployed(tmp_path, docker, 2)).ok
    second = docker.address_of(SHOP_DB)
    assert second != first and url_host(docker, "forge-shop-staging-api-r2") == second
    changed = [c for c in docker.calls if c[0] == "network" and c[1] not in ("inspect", "ls")
               and c[-1] != "forge-build"]  # fmt: skip
    assert changed == []


ODD = {
    "nothing": DockerResult(0, "", ""),
    "an empty line": DockerResult(0, "\n", ""),
    "a word": DockerResult(0, "invalid IP\n", ""),
    "no value": DockerResult(0, "<no value>\n", ""),
    "two addresses": DockerResult(0, "10.0.0.9 10.0.0.10\n", ""),
    "two lines": DockerResult(0, "10.0.0.9\n10.0.0.10\n", ""),
    "a network": DockerResult(0, "10.88.0.2/24\n", ""),
    "every address": DockerResult(0, "0.0.0.0\n", ""),
    "itself": DockerResult(0, "127.0.0.1\n", ""),
    "IPv6": DockerResult(0, "fd00::2\n", ""),
    "a port": DockerResult(0, "10.0.0.9:5432\n", ""),
    "no container": DockerResult(1, "", "Error response from daemon: No such container: x"),
    "exit 1 with it": DockerResult(1, "10.0.0.9\n", "template parsing error"),
}


def asks_address(args: list[str]) -> bool:
    """The call that asks docker for the address of a database."""
    return "inspect" in args and args[-1].endswith("-db") and "IPAddress" in " ".join(args)


@pytest.mark.parametrize("name", ODD)
async def test_without_an_address_there_is_no_url(tmp_path: Path, name: str) -> None:
    docker = FakeDocker()
    docker.add_network(SHOP_NET, {"forge.app": "shop"}, "172.18.0.0/16")
    docker.hook = answers(asks_address, ODD[name])
    runner = runner_for(tmp_path, docker)
    source = source_of(tmp_path, "1")
    for job in (release_job(), job_of("migrate")):
        result = await runner.run(job, source, {})
        assert not result.ok and result.error == NO_ADDRESS and result.hint, job.kind
    assert runs_with(docker, "forge.env=staging") == runs_with(docker, "forge.role=migrate") == []
    assert [c for c in docker.calls if asks_address(c)]

    checked = await runner.run(job_of("check"), source, {})
    assert not checked.ok
    assert checked.error.startswith(
        "the database has no usable address on the network forge-check-"
    )
    assert runs_with(docker, "forge.role=check") == []
    nothing_left(docker, runner.data_dir)


async def test_a_checks_steps_get_the_address_of_its_database(tmp_path: Path) -> None:
    docker = FakeDocker()
    at: list[str] = []

    def look(args: list[str]) -> None:
        if "forge.role=check" in args:
            at.extend(docker.address_of(n) for n in docker.containers if n.endswith("-db"))

    docker.hook = look
    result = await runner_for(tmp_path, docker).run(job_of("check"), source_of(tmp_path, "1"), {})
    assert result.ok, result
    steps = runs_with(docker, "forge.role=check")
    [database] = runs_with(docker, "forge.role=database")
    assert "--ip" not in database and len(steps) == len(at) == 3 and at[0]
    assert [host_in(" ".join(step)) for step in steps] == at


async def test_the_database_is_asked_over_its_network_address(tmp_path: Path) -> None:
    """While postgres sets a new volume up, it answers on its socket only: `pg_isready` without -h
    says "ready" too early, and the first migration is refused."""
    runner, docker = await released(tmp_path, 1)
    assert (await runner.run(job_of("check"), source_of(tmp_path, "1"), {})).ok
    assert (await runner.run(job_of("backup"), None, {})).ok
    asked = [c for c in docker.calls if "pg_isready" in c]
    assert len(asked) >= 3
    for call in asked:
        assert call == ["exec", call[1], "pg_isready", "-h", "127.0.0.1", "-U", "app", "-d", "app"]
