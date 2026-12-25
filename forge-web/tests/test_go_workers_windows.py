"""Windows builds with the Go Windows worker (UW09a): it builds, tests and packs, a signing machine
signs, failures come back with a readable reason, it runs as many jobs at once as it has slots, and
SIGTERM ends it with its jobs. dotnet and vpk are stand-ins, so this runs on Linux (`--direct`)."""

from pathlib import Path
from typing import Any

import httpx
import pytest

from go_workers import (
    VERSION,
    Machine,
    MakeMachine,
    Program,
    admin,
    machine_at,
    stopped,
)
from go_workers import server as hosting_server
from support import LiveServer
from test_hosting_deploy import app_project, until
from test_winworker import RELEASE, finished, started, windows_project, worker_token

__all__ = ["admin", "hosting_server", "machine_at"]
pytestmark = pytest.mark.go_workers


@pytest.fixture
def server(hosting_server: LiveServer) -> LiveServer:
    """The server with Windows builds on."""
    hosting_server.services.settings.stores.windows_enabled = True
    return hosting_server


def serve(machine: Machine, url: str, token: str, *more: str) -> Program:
    """`forge-winworker run` on this machine, straight on it (no Windows Sandbox on Linux)."""
    argv = [str(machine.programs / "forge-winworker"), "run", "--server", url,
            "--work", str(work(machine)), *(more or ("--direct",))]  # fmt: skip
    return machine.start(argv, {"WIN_WORKER_TOKEN": token})


def work(machine: Machine) -> Path:
    return machine.folder / "work"


async def ended(web: httpx.AsyncClient, project_id: str, build: dict[str, Any]) -> dict[str, Any]:
    """The build once it is built or failed."""
    return dict(await until(lambda: finished(web, project_id, build["id"]), 30))


def commands(machine: Machine, program: str) -> list[list[str]]:
    return [call["argv"] for call in machine.calls(program)]


async def test_an_app_is_built_tested_and_packed(
    server: LiveServer, admin: httpx.AsyncClient, machine_at: MakeMachine
) -> None:
    machine = machine_at("windows")
    token = await worker_token(admin)
    worker = serve(machine, server.url, token)
    project_id = await windows_project(server, admin)
    first = await started(admin, project_id)
    done = await ended(admin, project_id, first)
    assert done["status"] == "built", done["error"]
    assert (done["version"], done["tests_passed"], done["signed"]) == ("1.0.1", 3, False)
    assert set(done["files"]) == RELEASE | {"Shop-1.0.1-full.nupkg"}
    url = f"/api/projects/{project_id}/windows/builds/{first['id']}/package"
    setup = await admin.get(url)
    assert setup.status_code == 200 and setup.content.startswith(b"MZ")
    again = await ended(admin, project_id, await started(admin, project_id))
    assert again["version"] == "1.0.2" and "Shop-1.0.2-full.nupkg" in again["files"]
    publish = next(c for c in commands(machine, "dotnet") if c[1] == "publish")
    assert "-p:Version=1.0.1" in publish
    pack = commands(machine, "vpk")[0]
    assert "--signTemplate" not in pack and pack[pack.index("--packTitle") + 1] == "Shop"
    jobs = [c for name in ("dotnet", "vpk") for c in machine.calls(name) if "env" in c]
    assert jobs and all("WIN_WORKER_TOKEN" not in call["env"] for call in jobs)
    shown = (await admin.get("/api/admin/stores/windows/workers")).json()[0]
    assert shown["version"] == VERSION and token not in worker.output()
    stopped(machine, worker)
    assert not list((work(machine) / "jobs").iterdir())  # nothing stays on the machine


async def test_a_signing_machine_signs_and_never_builds(
    server: LiveServer, admin: httpx.AsyncClient, machine_at: MakeMachine
) -> None:
    builder, signer = machine_at("builder"), machine_at("signer")
    template = "signtool sign /fd sha256 {{file}}"
    building = serve(builder, server.url, await worker_token(admin, "build"))
    signing = serve(signer, server.url, await worker_token(admin, "sign", signs=True),
                    "--sign-template", template)  # fmt: skip
    project_id = await windows_project(server, admin)
    build = await started(admin, project_id)
    assert build["signed"] is True  # a signing machine is there
    done = await ended(admin, project_id, build)
    assert done["status"] == "built" and done["signed"] is True, done["error"]
    assert done["log_tail"] == "(the signing machine keeps its log)"
    assert "vpk packed Shop" in signing.output()  # and it does keep it
    (signer.state / "unsigned").touch()  # a signing command that signs nothing is found out
    failed = await ended(admin, project_id, await started(admin, project_id))
    assert failed["status"] == "failed" and "not signed" in failed["error"]
    assert commands(builder, "vpk") == []  # the build machine packs nothing
    assert commands(signer, "dotnet") == []  # and the signing machine builds nothing
    pack = commands(signer, "vpk")[0]
    assert pack[pack.index("--signTemplate") + 1] == template
    assert "--skipVeloAppCheck" in pack  # vpk never starts the product's program
    stopped(builder, building)
    stopped(signer, signing)


async def test_failures_come_back_with_a_reason(
    server: LiveServer, admin: httpx.AsyncClient, machine_at: MakeMachine
) -> None:
    machine = machine_at("windows")
    worker = serve(machine, server.url, await worker_token(admin))
    project_id = await windows_project(server, admin)
    (machine.state / "failing").touch()
    build = await started(admin, project_id)
    failed = await ended(admin, project_id, build)
    assert failed["status"] == "failed" and failed["error"] == "the Windows app's tests failed"
    assert failed["tests_failed"] == 1 and "AccountTests" in failed["log_tail"]
    url = f"/api/projects/{project_id}/windows/builds/{build['id']}/package"
    assert (await admin.get(url)).status_code == 409
    plain, _ = await app_project(server, admin, server.services.dev_user_id)
    none = await ended(admin, plain, await started(admin, plain))
    assert "windows/App" in none["error"] and "--windows" in none["hint"]
    stopped(machine, worker)


async def test_a_machine_without_velopack_says_so(
    server: LiveServer, admin: httpx.AsyncClient, machine_at: MakeMachine
) -> None:
    machine = machine_at("windows")
    (machine.bin / "vpk").unlink()
    worker = serve(machine, server.url, await worker_token(admin))
    project_id = await windows_project(server, admin)
    failed = await ended(admin, project_id, await started(admin, project_id))
    stopped(machine, worker)
    assert failed["status"] == "failed"
    assert failed["error"].startswith("the Windows worker could not run the job: ")
    assert "vpk" in failed["error"]


def most_at_once(machine: Machine) -> int:
    """How many test runs overlapped at most, from the stand-in's own times."""
    now = most = 0
    for argv in commands(machine, "dotnet"):  # in the order of time
        now += {"test": 1, "test-ended": -1}.get(argv[1], 0)
        most = max(most, now)
    return most


@pytest.mark.parametrize("slots", [1, 2])
async def test_a_machine_runs_as_many_jobs_at_once_as_it_has_slots(
    server: LiveServer, admin: httpx.AsyncClient, machine_at: MakeMachine, slots: int
) -> None:
    machine = machine_at("windows")
    hold = machine.state / "hold"
    hold.touch()  # every test run waits
    worker = serve(machine, server.url, await worker_token(admin), "--direct", "--slots",
                   str(slots))  # fmt: skip
    projects = [await windows_project(server, admin) for _ in range(slots + 1)]
    builds = [(project_id, await started(admin, project_id)) for project_id in projects]

    async def statuses() -> list[str]:
        found = []
        for project_id, _ in builds:
            listed = await admin.get(f"/api/projects/{project_id}/windows/builds")
            found.append(listed.json()[0]["status"])
        return sorted(found)

    async def full() -> bool:
        """Every slot has a test run, and the build too many is ready and waits."""
        return (len(commands(machine, "dotnet")) == slots
                and await statuses() == ["queued", *["running"] * slots])  # fmt: skip

    await until(full, 30)
    hold.unlink()
    for project_id, build in builds:
        done = await ended(admin, project_id, build)
        assert done["status"] == "built", done["error"]
    assert most_at_once(machine) == slots
    stopped(machine, worker)


async def test_sigterm_ends_a_running_job_with_the_worker(
    server: LiveServer, admin: httpx.AsyncClient, machine_at: MakeMachine
) -> None:
    machine = machine_at("windows")
    (machine.state / "hold").touch()
    worker = serve(machine, server.url, await worker_token(admin))
    await started(admin, await windows_project(server, admin))

    async def testing() -> bool:
        return bool(commands(machine, "dotnet"))

    await until(testing, 30)
    assert len(machine.processes()) == 2  # the worker and its test run
    stopped(machine, worker)
    assert not list((work(machine) / "jobs").iterdir())
