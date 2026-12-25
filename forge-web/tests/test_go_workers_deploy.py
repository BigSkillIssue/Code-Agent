"""Deploys through the Go host worker (UW09a): an approved commit is checked, released and shown
live, a release that does not start is rolled back, the one before can be started again, and usage
and logs reach the admin. The data folder goes from the Python worker to the Go one and back: the
same key, token and releases, without joining again."""

import json
import secrets
from pathlib import Path
from typing import Any

import httpx
import pytest

from forge_hostworker.wire import HostJob, JobResult
from go_workers import (
    ADMIN,
    Machine,
    MakeMachine,
    admin,
    joined,
    machine_at,
    server,
    stopped,
)
from support import LiveServer
from test_hosting_deploy import app_project, approve_head, deployed, git, settled, until
from test_snapshots import on_server

__all__ = ["admin", "machine_at", "server"]
pytestmark = pytest.mark.go_workers
SERVICES = ["api", "web"]


async def shop(server: LiveServer, admin: httpx.AsyncClient) -> str:
    """An approved app whose server needs the secret MAPS_KEY."""
    project_id, _ = await app_project(server, admin, server.services.dev_user_id)
    workspace = server.services.driver.workspace(project_id)
    manifest = workspace / "forge.app.toml"
    manifest.write_text(manifest.read_text().replace(
        'clients = ["web"]', 'clients = ["web"]\nsecrets = ["MAPS_KEY"]'))  # fmt: skip
    git(workspace, "commit", "-qam", "the maps key")
    await approve_head(server, project_id, server.services.dev_user_id)
    kept = await admin.put(f"/api/projects/{project_id}/hosting/secrets", json={
        "environment": "staging", "name": "MAPS_KEY", "value": "maps-s3cr3t"})  # fmt: skip
    assert kept.status_code == 200, kept.text
    return project_id


async def staged(admin: httpx.AsyncClient, project_id: str) -> dict[str, Any]:
    """A deploy to staging, once it is over."""
    deploy_id = await deployed(admin, project_id, "staging")
    return dict(await until(lambda: settled(admin, project_id, deploy_id)))


async def rolled_back(server: LiveServer, admin: httpx.AsyncClient) -> JobResult:
    """The release before started again (a job the server knows, but no page of it sends yet)."""
    host_id = (await admin.get(f"{ADMIN}/hosts")).json()[0]["id"]
    job = HostJob(id=secrets.token_hex(16), kind="rollback", app="shop", environment="staging")

    async def through_the_queue() -> JobResult:
        await server.services.hosts.send(host_id, "", job)
        return JobResult.model_validate(await server.services.hosts.result(job.id))

    return await on_server(server, through_the_queue())


async def live_release(admin: httpx.AsyncClient) -> int:
    """The release in staging, as the admin page shows it."""
    app = (await admin.get(f"{ADMIN}/apps")).json()[0]
    assert app["live"]["staging"]["url"] == "https://shop.staging.apps.example"
    return int(app["live"]["staging"]["release"])


def answering(node: Machine) -> dict[str, str]:
    """The service containers that answer over HTTP: service -> release."""
    found = {}
    for name, container in node.docker()["containers"].items():
        labels = container["labels"]
        if "forge.service" in labels and container["running"]:
            url = f"http://{container['ip']}:{labels['forge.port']}/"
            told = httpx.get(url, timeout=5, trust_env=False).json()
            assert told["container"] == name
            assert labels["forge.service"] not in found
            found[labels["forge.service"]] = told["release"]
    return found


def app_folder(node: Machine) -> Path:
    return node.data / "apps" / "shop-staging"


def state(node: Machine) -> dict[str, Any]:
    return dict(json.loads((app_folder(node) / "state.json").read_text()))


def environment(node: Machine, release: int) -> dict[str, str]:
    """What the server container of a release got."""
    return dict(node.docker()["containers"][f"forge-shop-staging-api-r{release}"]["env"])


async def test_a_release_goes_live_and_its_logs_and_usage_reach_the_admin(
    server: LiveServer, admin: httpx.AsyncClient, machine_at: MakeMachine
) -> None:
    node = machine_at("node")
    await joined(admin, node, ["apps"])
    worker = node.serve(server.url)
    project_id = await shop(server, admin)
    first = await staged(admin, project_id)
    assert (first["status"], first["step"]) == ("live", "done"), first["error"]
    assert {(c["name"], c["ok"]) for c in first["checks"]} == {
        ("api: tests", True), ("api: migrations", True), ("web: tests", True)}  # fmt: skip
    assert await live_release(admin) == 1 and state(node) == {"live": 1, "previous": None}
    assert answering(node) == dict.fromkeys(SERVICES, "1")
    given = environment(node, 1)
    assert given["MAPS_KEY"] == "maps-s3cr3t" and given["MAIL_RELAY_TOKEN"].startswith("fmr_")
    assert given["APP_URL"] == "https://shop.staging.apps.example"
    assert given["DATABASE_URL"].startswith("postgresql")
    assert (app_folder(node) / "releases" / "1" / "server" / "alembic.ini").is_file()
    command_lines = json.dumps([call["argv"] for call in node.calls("docker")])
    for secret in ("maps-s3cr3t", given["MAIL_RELAY_TOKEN"], given["DATABASE_URL"]):
        assert secret not in command_lines  # secrets go through a file only the worker reads
    assert not list((node.data / "tmp").glob("*.env"))

    logs = (await admin.post(f"{ADMIN}/apps/{project_id}/logs",
                             json={"environment": "staging"})).json()  # fmt: skip
    assert logs["ok"], logs["error"]
    assert "forge-shop-staging-api-r1 answers on port 8000" in logs["log_tail"]
    assert "forge-shop-staging-web-r1 answers on port 8080" in logs["log_tail"]
    none = (await admin.post(f"{ADMIN}/apps/{project_id}/logs",
                             json={"environment": "production"})).json()  # fmt: skip
    assert not none["ok"] and none["error"]
    stopped(node, worker)
    assert answering(node) == dict.fromkeys(SERVICES, "1")  # apps outlive their worker
    again = node.serve(server.url)  # a worker reports when it starts, then every five minutes

    async def sampled() -> dict[str, float] | None:
        used = (await admin.get(f"{ADMIN}/apps/{project_id}/usage")).json()
        assert set(used) <= {"staging"}
        return dict(used["staging"]) if used else None

    used = await until(sampled, 20)
    # api, web and the database with 64 MiB each; two volumes of 5 MB and the app's folder.
    assert used["memory_mb_max"] == pytest.approx(3 * 64 * 1024**2 / 1e6)
    assert 10 < used["disk_mb_max"] < 20
    stopped(node, again)


async def test_a_failing_test_or_start_leaves_the_release_before_live(
    server: LiveServer, admin: httpx.AsyncClient, machine_at: MakeMachine
) -> None:
    node = machine_at("node")
    await joined(admin, node, ["apps"])
    worker = node.serve(server.url)
    project_id = await shop(server, admin)
    assert (await staged(admin, project_id))["status"] == "live"
    nothing = await rolled_back(server, admin)
    assert not nothing.ok and nothing.error == "there is no previous release"

    node.control(failing=["pytest"])
    untested = await staged(admin, project_id)
    assert (untested["status"], untested["step"]) == ("failed", "check")
    assert untested["error"] == "the host's checks failed: api: tests"
    assert "test_sign_in" in untested["log_tail"]
    assert await live_release(admin) == 1 and answering(node) == dict.fromkeys(SERVICES, "1")

    node.control(broken=["api"])
    failed = await staged(admin, project_id)
    assert (failed["status"], failed["step"]) == ("failed", "release")
    assert "rolled back: api did not get healthy; the release was removed" in failed["error"]
    assert "release before keeps running" in failed["hint"]
    assert await live_release(admin) == 1 and state(node) == {"live": 1, "previous": None}
    assert answering(node) == dict.fromkeys(SERVICES, "1")

    node.control()
    fourth = await staged(admin, project_id)
    assert (fourth["status"], fourth["release"]) == ("live", 4), fourth["error"]
    assert await live_release(admin) == 4 and state(node) == {"live": 4, "previous": 1}
    assert answering(node) == dict.fromkeys(SERVICES, "4")
    back = await rolled_back(server, admin)
    assert (back.ok, back.rolled_back, back.release) == (True, True, 1), back.error
    assert [(s.name, s.healthy) for s in back.services] == [("api", True), ("web", True)]
    assert state(node) == {"live": 1, "previous": 4}
    assert answering(node) == dict.fromkeys(SERVICES, "1")
    stopped(node, worker)


async def test_the_log_of_a_release_that_crashed_is_on_the_deploy_page(
    server: LiveServer, admin: httpx.AsyncClient, machine_at: MakeMachine
) -> None:
    node = machine_at("node")
    await joined(admin, node, ["apps"])
    worker = node.serve(server.url)
    project_id = await shop(server, admin)
    node.control(crashing=["api"])
    failed = await staged(admin, project_id)
    assert (failed["status"], failed["step"]) == ("failed", "release")
    assert "api did not get healthy; the release was removed" in failed["error"]
    assert answering(node) == {}
    stopped(node, worker)
    assert "KeyError: 'MAPS_KEY'" in failed["log_tail"]  # what the app said before it ended


async def test_the_data_folder_moves_from_python_to_go_and_back(
    server: LiveServer, admin: httpx.AsyncClient, machine_at: MakeMachine
) -> None:
    node = machine_at("node")
    host_id = await joined(admin, node, ["apps"], python=True)
    kept = {name: (node.data / name).read_bytes() for name in ("host.key", "token", "wg.key")}

    def same_host() -> None:
        assert {name: (node.data / name).read_bytes() for name in kept} == kept

    worker = node.serve(server.url, python=True)
    project_id = await shop(server, admin)
    assert (await staged(admin, project_id))["status"] == "live"
    first = environment(node, 1)
    stopped(node, worker)

    worker = node.serve(server.url)  # Go goes on with what Python made
    second = await staged(admin, project_id)
    assert second["status"] == "live", second["error"]
    assert state(node) == {"live": 2, "previous": 1}
    assert answering(node) == dict.fromkeys(SERVICES, "2")
    assert environment(node, 2)["MAPS_KEY"] == "maps-s3cr3t"  # the old key opens new secrets
    assert environment(node, 2)["DATABASE_URL"] == first["DATABASE_URL"]
    assert len(list((app_folder(node) / "backups").iterdir())) == 1
    back = await rolled_back(server, admin)  # to the release Python made
    assert (back.ok, back.release) == (True, 1), back.error
    assert answering(node) == dict.fromkeys(SERVICES, "1")
    stopped(node, worker)
    same_host()

    worker = node.serve(server.url, python=True)
    back = await rolled_back(server, admin)  # and Python to the one Go made
    assert (back.ok, back.release) == (True, 2), back.error
    assert state(node) == {"live": 2, "previous": 1}
    assert answering(node) == dict.fromkeys(SERVICES, "2")
    third = await staged(admin, project_id)
    assert third["status"] == "live", third["error"]
    assert state(node) == {"live": 3, "previous": 2}
    assert answering(node) == dict.fromkeys(SERVICES, "3")
    assert environment(node, 3)["DATABASE_URL"] == first["DATABASE_URL"]
    stopped(node, worker)
    same_host()
    assert [h["id"] for h in (await admin.get(f"{ADMIN}/hosts")).json()] == [host_id]
