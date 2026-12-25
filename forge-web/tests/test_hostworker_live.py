"""The worker against a real Docker with gVisor and userns-remap, set up as deploy/host/daemon.json
says; the other tests use a stand-in. It needs root (`pytest -m docker`, off by default), makes the
network forge-build when it is missing, and removes everything else it made.

The docker program is the real one: apps reach their database by its address, since gVisor cannot
ask Docker's name server (docs/umbau/py-round1.md, points 3 to 8). Only the test of the builds'
names needs the internet: UDP port 53 of a public name server, this machine's or those of
FORGE_DOCKER_LIVE_DNS (as `run --dns`, with spaces between them)."""

import asyncio
import base64
import os
import shutil
import subprocess
import tempfile
from collections.abc import AsyncIterator
from pathlib import Path

import pytest

from docker_standin import JOB_ID, tarball
from forge_hostworker.backup import outgoing
from forge_hostworker.docker import DockerCli, container_owner
from forge_hostworker.runner import HostRunner, default_user
from forge_hostworker.wire import (
    PLANNED,
    DeployPlan,
    HostJob,
    JobKind,
    JobResult,
    ServicePlan,
    SqlQuery,
)

pytestmark = [
    pytest.mark.docker,
    pytest.mark.skipif(
        not hasattr(os, "geteuid") or os.geteuid() != 0,
        reason="the worker hands release folders to the containers' user: it runs as root on Linux",
    ),
    pytest.mark.skipif(shutil.which("docker") is None, reason="needs the docker program"),
]
APP = "forgelive"
API = f"forge-{APP}-staging-api-r1"
DB = f"forge-{APP}-staging-db"
KEY = {"BACKUP_KEY": base64.b64encode(b"k" * 32).decode()}
SECRETS = {"MAPS_KEY": "s3cret"}
# Answers /healthz with what its environment, its release and its files hold.
SERVER = b"""
import http.server, os, socket, urllib.parse
def database():  # Postgres answers an SSLRequest with N (or S)
    d = urllib.parse.urlsplit(os.environ["DATABASE_URL"])
    with socket.create_connection((d.hostname, d.port), 3) as s:
        s.settimeout(3)
        s.sendall(bytes([0, 0, 0, 8, 4, 210, 22, 47]))
        return "the database answers " + s.recv(1).decode()
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        with open("/data/seen", "a") as f:
            f.write(self.path + "\\n")
        body = " ".join([open("/app/built.txt").read().strip(), os.environ["LOG_LEVEL"],
                         str(os.getuid()),
                         "secret" if os.environ.get("MAPS_KEY") == "s3cret" else "none"]).encode()
        if self.path == "/db":
            try: body = database().encode()
            except OSError as e: body = ("no database: %s" % e).encode()
        print("served", self.path, flush=True)
        self.send_response(200); self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
http.server.HTTPServer(("0.0.0.0", 8000), H).serve_forever()
"""
MIGRATE = (
    "import os, socket, urllib.parse as u; d = u.urlsplit(os.environ['DATABASE_URL']); "
    "socket.create_connection((d.hostname, d.port or 5432), 10); print('reached the database')"
)


def live_plan(release: int, build: list[str] | None = None) -> DeployPlan:
    """A release that needs nothing from the internet: Python's web server, a database, files."""
    made = build or ["sh", "-c", f"echo release-{release} > built.txt"]
    api = ServicePlan(
        name="api", runtime="python3.12", image="python:3.12-slim", root="server",
        build=made, check_build=made, command=["python", "main.py"], port=8000,
        env={"LOG_LEVEL": "info"}, secrets=["MAPS_KEY"], migrate=["python", "-c", MIGRATE],
        test=["python", "-c", "import os; assert os.path.exists('built.txt')"],
    )  # fmt: skip
    return DeployPlan(app=APP, environment="staging", release=release, services=[api],
                      database=True, storage_gb=1)  # fmt: skip


def docker(*args: str) -> str:
    """What the docker program printed."""
    done = subprocess.run(["docker", *args], capture_output=True, text=True, check=False)
    if done.returncode != 0:
        print(f"docker {' '.join(args)}: {done.returncode}: {done.stdout}{done.stderr}")
    return (done.stdout + done.stderr).strip()


def remove_all() -> None:
    """Every container, network and volume of the live app."""
    if ids := docker("ps", "-aq", "--filter", f"label=forge.app={APP}").split():
        docker("rm", "-f", "-v", *ids)
    if ids := docker("network", "ls", "-q", "--filter", f"label=forge.app={APP}").split():
        docker("network", "rm", *ids)
    if names := docker("volume", "ls", "-q", "--filter", f"name=forge-{APP}").split():
        docker("volume", "rm", *names)


@pytest.fixture
async def live() -> AsyncIterator[HostRunner]:
    """A runner on a data folder like the service's (0700, root's), cleaned up after the test."""
    from forge_hostworker.resolvconf import name_servers, write_resolv_conf

    data = Path(tempfile.mkdtemp(prefix="forge-live-", dir="/var/lib"))
    try:
        servers = name_servers(os.environ.get("FORGE_DOCKER_LIVE_DNS", "").split())  # as `run` does
        write_resolv_conf(data, servers)
        cli, user = DockerCli(), default_user()
        owner = await container_owner(cli, user, True)
        yield HostRunner(cli, data, user=user, owner=owner)
    finally:
        remove_all()
        shutil.rmtree(data, ignore_errors=True)


async def test_builds_find_names_under_gvisor(live: HostRunner, tmp_path: Path) -> None:
    """A build finds a public name although gVisor cannot ask Docker's name server, and doctor
    says so as well."""
    look_up = (
        "import socket; socket.getaddrinfo('pypi.org', 443); open('built.txt', 'w').write('found')"
    )
    job = HostJob(id=JOB_ID, kind="release", app=APP, environment="staging",
                  plan=live_plan(1, ["python", "-c", look_up]))  # fmt: skip
    result = await live.run(job, tarball(tmp_path / "s.tgz", {"server/main.py": SERVER}), {})
    assert result.ok, result
    doctor = ["forge-host-worker", "doctor", "--data", str(live.data_dir)]
    said = await asyncio.to_thread(subprocess.run, doctor, capture_output=True, text=True)
    assert "ok   names: a gVisor container finds pypi.org" in said.stdout, said.stdout


def says(container: str, path: str) -> str:
    """What the app answers, asked from inside its container."""
    ask = f"import urllib.request as u; print(u.urlopen('http://127.0.0.1:8000{path}').read().decode())"
    return docker("exec", container, "python", "-c", ask)


async def database_answers(when: str) -> None:
    """Wait until the app reaches its database: both have just been started."""
    got = ""
    for _ in range(30):
        got = await asyncio.to_thread(says, API, "/db")
        if got.startswith("the database answers"):
            return
        await asyncio.sleep(2)
    raise AssertionError(f"{when} the app says {got!r}")


async def test_an_apps_whole_life(live: HostRunner, tmp_path: Path) -> None:
    source = tarball(tmp_path / "s.tgz", {"server/main.py": SERVER})

    async def run(kind: JobKind, release: int = 1, packed: Path | None = None,
                  values: dict[str, str] | None = None) -> JobResult:  # fmt: skip
        plan = live_plan(release) if kind in PLANNED else None
        job = HostJob(id=JOB_ID, kind=kind, app=APP, environment="staging", plan=plan)
        result = await live.run(job, packed, values or {})
        assert result.ok, (kind, release, result)
        return result

    await run("check", 1, source)
    assert "reached the database" in (await run("migrate", 1, source)).log_tail
    await run("release", 1, source, SECRETS)
    assert says(API, "/x") == f"release-1 info {live.user.split(':')[0]} secret"
    assert "gvisor" in docker("exec", API, "cat", "/proc/version").lower()
    await database_answers("after the release")
    docker("restart", DB, API)
    await database_answers("after docker restart")
    docker("stop", API, DB)
    docker("start", API, DB)  # the app first: it must not take the database's address
    await database_answers("after a start in the other order")

    started = docker("inspect", "-f", "{{.Id}} {{.State.StartedAt}}", API)
    await run("release", 1, source, SECRETS)  # the same once more, as after a lost answer
    assert docker("inspect", "-f", "{{.Id}} {{.State.StartedAt}}", API) == started
    await run("release", 2, source, SECRETS)
    back = await run("rollback")
    assert back.release == 1 and back.rolled_back
    await run("stop")
    await run("start")
    assert "served /healthz" in (await run("logs")).log_tail

    async def query(text: str, write: bool) -> str:
        job = HostJob(id=JOB_ID, kind="sql", app=APP, environment="staging",
                      sql=SqlQuery(query=text, write=write, timeout_s=15))  # fmt: skip
        return (await live.run(job, None, {})).log_tail

    docker("exec", DB, "psql", "-U", "app", "-d", "app", "-c", "create table t(n int)")
    await query("insert into t values (7)", True)
    assert "7" in await query("select n from t", False)
    sneaky = "with w as (insert into t values (8) returning n) select n from w"
    assert "read-only" in await query(sneaky, False)

    await run("archive", values=KEY)
    drilled = await run("restore_drill", packed=outgoing(live.data_dir, JOB_ID), values=KEY)
    [check] = drilled.checks
    assert check.detail.startswith("1 tables")
    await live.usage()

    await run("delete")
    for what in (
        ("ps", "-aq", "--filter", f"label=forge.app={APP}"),
        ("network", "ls", "-q", "--filter", f"name=forge-{APP}"),
        ("volume", "ls", "-q", "--filter", f"name=forge-{APP}"),
        ("ps", "-aq", "--filter", "label=forge.job"),
        ("network", "ls", "-q", "--filter", "label=forge.job"),
    ):
        assert docker(*what) == "", what
