"""Snapshots on a storage node that is the Go host worker (UW09a): sealed files go there and come
back for a restore, a file that changed on the way or on the node is refused, a full node says so,
and a deleted snapshot leaves the node. The Python worker reads what Go kept, and the other way."""

import hashlib
import shutil
import stat
from pathlib import Path

import httpx
import pytest

from forge_web.db.snapshot_models import ProjectSnapshot
from go_workers import (
    Machine,
    MakeMachine,
    admin,
    host_seen,
    joined,
    machine_at,
    short_waits,
    stopped,
)
from support import LiveServer
from test_hosting_deploy import until
from test_snapshots import git, live, on_server, rows, stored

__all__ = ["admin", "live", "machine_at"]
pytestmark = pytest.mark.go_workers


@pytest.fixture
def server(live: LiveServer, monkeypatch: pytest.MonkeyPatch) -> LiveServer:
    """The server of the snapshot tests: its scripted run writes made.txt."""
    short_waits(monkeypatch)
    return live


async def first_snapshot(server: LiveServer, web: httpx.AsyncClient) -> ProjectSnapshot:
    """The snapshot after a run, still on the server."""
    project_id = (await web.post("/api/projects", json={"name": "Shop"})).json()["id"]
    chat = (await web.post(f"/api/projects/{project_id}/chats", json={})).json()["id"]
    sent = await web.post(f"/api/chats/{chat}/messages", json={"text": "Write made.txt"})
    assert sent.status_code == 202, sent.text
    snapshot = (await stored(server, 1))[0]
    assert snapshot.node_id is None
    return snapshot


def kept_at(node: Machine, snapshot: ProjectSnapshot) -> Path:
    return node.data / "blobs" / snapshot.project_id / snapshot.id


def is_whole(node: Machine, snapshot: ProjectSnapshot) -> None:
    """The node has the sealed file, unchanged, and only its worker may read it."""
    blob = kept_at(node, snapshot)
    data = blob.read_bytes()
    assert (len(data), hashlib.sha256(data).hexdigest()) == (snapshot.size, snapshot.sha256)
    assert stat.S_IMODE(blob.stat().st_mode) == 0o600
    assert b"git bundle" not in data  # sealed: the node cannot read the project


async def restored(web: httpx.AsyncClient, snapshot: ProjectSnapshot) -> str:
    """The branch the snapshot came back as."""
    url = f"/api/projects/{snapshot.project_id}/snapshots/{snapshot.id}/restore"
    answer = await web.post(url)
    assert answer.status_code == 200, answer.text
    return str(answer.json()["branch"])


async def reread(server: LiveServer, snapshot: ProjectSnapshot) -> ProjectSnapshot:
    return next(row for row in await rows(server.services.db) if row.id == snapshot.id)


async def test_snapshots_go_to_the_node_come_back_and_are_deleted(
    server: LiveServer, admin: httpx.AsyncClient, machine_at: MakeMachine
) -> None:
    first = await first_snapshot(server, admin)
    workspace = server.services.driver.workspace(first.project_id)
    node, snapshots = machine_at("node"), server.services.snapshots
    host_id = await joined(admin, node, ["storage"], "vault-1")
    worker = node.serve(server.url)
    await until(lambda: host_seen(admin, "vault-1"), 20)
    assert await on_server(server, snapshots.tick()) == (0, 1)  # none deleted, one moved
    assert (await reread(server, first)).node_id == host_id
    is_whole(node, first)
    assert not snapshots.store.path(first.project_id, first.id).exists()
    branch = await restored(admin, first)
    assert git(workspace, "show", f"{branch}:made.txt") == "by the agent"
    stopped(node, worker)

    worker = node.serve(server.url, python=True)
    again = await restored(admin, first)  # Python sends what Go kept
    assert again != branch and git(workspace, "show", f"{again}:made.txt") == "by the agent"
    (workspace / "made.txt").write_text("changed later\n")
    second = await on_server(server, snapshots.snapshot(first.project_id))
    assert second is not None and (await reread(server, second)).node_id == host_id
    is_whole(node, second)
    stopped(node, worker)

    worker = node.serve(server.url)
    branch = await restored(admin, second)  # and Go sends what Python kept
    assert git(workspace, "show", f"{branch}:made.txt") == "changed later"
    both = await rows(server.services.db, "stored")
    assert await on_server(server, snapshots.store.drop(both)) == 2

    async def gone() -> bool:
        return not any(kept_at(node, snapshot).exists() for snapshot in both)

    await until(gone, 20)
    stopped(node, worker)


async def test_a_full_node_or_a_changed_file_is_found_out(
    server: LiveServer, admin: httpx.AsyncClient, machine_at: MakeMachine
) -> None:
    snapshot = await first_snapshot(server, admin)
    node, snapshots = machine_at("node"), server.services.snapshots
    await joined(admin, node, ["storage"], "vault-1")
    here = snapshots.store.path(snapshot.project_id, snapshot.id)
    whole = here.read_bytes()

    async def refused() -> str:
        """The snapshot could not be moved: it stays here, and why."""
        assert await on_server(server, snapshots.tick()) == (0, 0)
        row = await reread(server, snapshot)
        assert (row.state, row.node_id) == ("stored", None) and here.is_file()
        folder = kept_at(node, snapshot).parent
        assert not folder.exists() or not list(folder.iterdir())  # not a part of it either
        return row.error.removeprefix("the storage node did not keep it: ")

    worker = node.serve(server.url, "--blob-quota-gb", "0.0000001")  # 100 bytes
    await until(lambda: host_seen(admin, "vault-1"), 20)
    assert await refused() == "no room for the blob on this node"
    stopped(node, worker)

    worker = node.serve(server.url)
    here.write_bytes(whole[:-1] + bytes([whole[-1] ^ 1]))
    assert await refused() == "the blob arrived changed or cut off"
    here.write_bytes(whole + b"more")
    assert await refused() == "the blob is larger than announced"
    here.write_bytes(whole)
    assert await on_server(server, snapshots.tick()) == (0, 1)
    is_whole(node, snapshot)

    kept_at(node, snapshot).write_bytes(whole[:-1] + bytes([whole[-1] ^ 1]))
    url = f"/api/projects/{snapshot.project_id}/snapshots/{snapshot.id}/restore"
    changed = await admin.post(url)
    assert changed.status_code == 409 and "Forge Web refused the blob (422)" in changed.text
    shutil.rmtree(node.data / "blobs")
    missing = await admin.post(url)
    assert missing.status_code == 409 and "the blob is not on this node" in missing.text
    stopped(node, worker)
