"""The Go host worker next to the real server (UW09a): it joins with an admin's one-time code, asks
for work as its roles allow, joins Forge's network, reports its disk, and ends cleanly on SIGTERM.
Deploys, snapshots and Windows builds are in the other `test_go_workers_*.py` files."""

import json
import secrets
import stat
import subprocess
from typing import Any

import httpx
import pytest
from cryptography.hazmat.primitives.asymmetric.x25519 import X25519PrivateKey
from sqlalchemy import select, update

from forge_hostworker.wire import HostJob, JobResult, public_key
from forge_web.db.hosting_models import HostJobRow, HostServer
from go_workers import (
    ADMIN,
    VERSION,
    Machine,
    MakeMachine,
    admin,
    host_seen,
    join_code,
    joined,
    machine_at,
    server,
    stopped,
)
from support import LiveServer
from test_hosting_deploy import app_project, until

__all__ = ["admin", "machine_at", "server"]
pytestmark = pytest.mark.go_workers
NOT_VALID = "this join code is not valid (wrong, used or expired); an admin makes a new one"


async def host_row(server: LiveServer, host_id: str) -> HostServer:
    async with server.services.db.session() as session:
        row = await session.get(HostServer, host_id)
    assert row is not None
    return row


async def done_by(server: LiveServer, host_id: str, kind: str, **more: Any) -> JobResult:
    """Queue a job for this host whatever its roles, and wait for the worker's report."""
    job = HostJob(id=secrets.token_hex(16), kind=kind, app="shop", environment="staging", **more)
    async with server.services.db.session() as session, session.begin():
        session.add(HostJobRow(id=job.id, host_id=host_id, app=job.app, kind=kind, status="queued",
                               job=job.model_dump_json(), created_at=0.0))  # fmt: skip

    async def reported() -> str:
        async with server.services.db.session() as session:
            row = await session.scalar(select(HostJobRow).where(HostJobRow.id == job.id))
        assert row is not None
        return str(row.result) if row.status == "done" else ""

    return JobResult.model_validate_json(await until(reported, 20))


def printed_by_wg(machine: Machine) -> str:
    """The public half of the machine's WireGuard key, as its `wg pubkey` prints it."""
    return subprocess.run([str(machine.bin / "wg"), "pubkey"], capture_output=True, text=True,
                          input=(machine.data / "wg.key").read_text(), check=True,
                          env=machine.environment()).stdout.strip()  # fmt: skip


def private_files(machine: Machine) -> dict[str, bytes]:
    """The keys and the token; nobody else may read them."""
    files = [machine.data / name for name in ("host.key", "token", "wg.key")]
    assert [stat.S_IMODE(path.stat().st_mode) for path in files] == [0o600] * 3
    return {path.name: path.read_bytes() for path in files}


async def test_join_makes_the_keys_and_trades_the_code_for_the_token(
    server: LiveServer, admin: httpx.AsyncClient, machine_at: MakeMachine
) -> None:
    node = machine_at("node")
    code = await join_code(admin, ["storage", "apps"], "node-1")
    done = node.join(server.url, code, "--endpoint", "203.0.113.7:51820")
    assert done.returncode == 0, done.stderr
    listed = (await admin.get(f"{ADMIN}/hosts")).json()
    assert [(h["name"], h["roles"], h["endpoint"], h["online"]) for h in listed] == [
        ("node-1", ["apps", "storage"], "203.0.113.7:51820", False)
    ]
    assert done.stdout.startswith(f"joined as node-1 ({listed[0]['id']}), roles: apps, storage; ")
    files = private_files(node)
    token = files["token"].decode().strip()
    assert token.startswith("fhw_") and token not in done.stdout + done.stderr
    row = await host_row(server, listed[0]["id"])
    assert row.public_key == public_key(X25519PrivateKey.from_private_bytes(files["host.key"]))
    assert row.wg_public_key == printed_by_wg(node)
    assert row.token_hash not in token and code not in json.dumps(listed)  # only its hash is kept


async def test_a_wrong_or_used_code_and_a_second_join_are_refused(
    server: LiveServer, admin: httpx.AsyncClient, machine_at: MakeMachine
) -> None:
    node, other = machine_at("node"), machine_at("other")
    code = await join_code(admin, ["apps"])
    assert node.join(server.url, code).returncode == 0
    before = private_files(node)
    again = node.join(server.url, await join_code(admin, ["apps"], "node-2"))
    assert again.returncode == 2 and "this host has joined" in again.stderr
    assert private_files(node) == before  # the token it has keeps working
    fresh = await join_code(admin, ["apps"], "node-3")
    changed = fresh[:-4] + ("AAAA" if fresh[-4:] != "AAAA" else "BBBB")
    for refused in (code, changed, "fjn_0123456789abcdef_never-made"):
        answer = other.join(server.url, refused)
        assert answer.returncode == 2 and NOT_VALID in answer.stderr
    garbled = other.join(server.url, "not-a-code")
    assert garbled.returncode == 2 and "a join code starts with fjn_" in garbled.stderr
    assert not (other.data / "token").exists()
    assert [h["name"] for h in (await admin.get(f"{ADMIN}/hosts")).json()] == ["node-1"]
    assert other.join(server.url, fresh).returncode == 0  # the wrong guesses spent nothing


async def test_a_running_worker_is_online_in_the_network_and_ends_on_sigterm(
    server: LiveServer, admin: httpx.AsyncClient, machine_at: MakeMachine
) -> None:
    node = machine_at("node")
    host_id = await joined(admin, node, ["apps"])
    worker = node.serve(server.url)
    seen = await until(lambda: host_seen(admin), 20)
    assert (seen["version"], seen["roles"]) == (VERSION, ["apps"]), worker.output()

    async def reported() -> float:
        return (await host_row(server, host_id)).disk_free_gb

    assert await until(reported, 20) > 0  # the first report comes at once, not after minutes

    async def network_up() -> bool:
        return any(call["argv"][1] == "up" for call in node.calls("wg-quick"))

    await until(network_up, 20)
    config = node.wg_config.read_text(encoding="utf-8")
    address = (await host_row(server, host_id)).mesh_ip
    assert address and f"Address = {address}/" in config
    assert stat.S_IMODE(node.wg_config.stat().st_mode) == 0o600  # it has the private key
    rules = [call["stdin"] for call in node.calls("iptables-restore")]
    assert rules and all(rule.startswith("*filter") for rule in rules)
    stopped(node, worker)
    async with server.services.db.session() as session, session.begin():
        await session.execute(update(HostServer).values(disk_free_gb=0.0))
    restarted = node.serve(server.url)  # the same folder: no new join
    assert await until(reported, 20) > 0
    stopped(node, restarted)


async def test_a_worker_runs_only_the_jobs_of_its_roles(
    server: LiveServer, admin: httpx.AsyncClient, machine_at: MakeMachine
) -> None:
    blob = {"id": "b" * 32, "owner": "p" * 8, "size": 1, "sha256": "0" * 64}
    store = machine_at("store")
    store_id = await joined(admin, store, ["storage"], "store-1")
    keeping = store.serve(server.url)
    await until(lambda: host_seen(admin, "store-1"), 20)
    project_id, _ = await app_project(server, admin, server.services.dev_user_id)
    nowhere = await admin.post(f"/api/projects/{project_id}/deploys",
                               json={"environment": "staging"})  # fmt: skip
    assert nowhere.status_code == 409 and "no host with the apps role" in nowhere.text
    refused = await done_by(server, store_id, "stop")
    assert not refused.ok
    assert refused.error == "this host does not have the apps role, so it runs no apps"
    assert (await done_by(server, store_id, "blob_delete", blob=blob)).ok
    asked = {" ".join(call["argv"][1:3]) for call in store.calls("docker")}
    looks = {"info --format", "ps -aq", "network ls"}  # the last two: what cut-off jobs left
    assert asked <= looks, asked  # no container was touched

    runner = machine_at("runner")
    runner_id = await joined(admin, runner, ["apps"], "runner-1")
    running = runner.serve(server.url)
    await until(lambda: host_seen(admin, "runner-1"), 20)
    refused = await done_by(server, runner_id, "blob_delete", blob=blob)
    assert not refused.ok
    assert refused.error == "this host does not have the storage role, so it keeps no blobs"
    assert (await done_by(server, runner_id, "stop")).ok
    stopped(store, keeping)
    stopped(runner, running)
