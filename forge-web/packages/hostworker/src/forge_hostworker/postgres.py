"""One PostgreSQL 16 per app and environment: its own gVisor container on the app's network,
its data in a volume of its own, its password kept on the host (readable by the worker only).
Also a throwaway one for the host's checks (its data in memory), and the dump before a
migration (`<data>/apps/<app>-<environment>/backups/`, the newest few kept)."""

import asyncio
import json
import os
import secrets
import tempfile
import time
from pathlib import Path

from forge_hostworker.docker import Docker, HostError
from forge_hostworker.files import env_file
from forge_hostworker.networks import database_ip, running_ip
from forge_hostworker.throwaway import clear_dumps, job_label
from forge_hostworker.wire import DeployPlan

IMAGE = "postgres:16"
READY_TIMEOUT_S = 90
DUMP_TIMEOUT_S = 3600
KEEP_DUMPS = 5
MEMORY_MB = 512  # of a throwaway one
# The official image starts as root to set up its folder, then runs as `postgres`.
CAPABILITIES = ("CHOWN", "DAC_OVERRIDE", "FOWNER", "SETGID", "SETUID")


def container(app: str, environment: str) -> str:
    """The database container's name."""
    return f"forge-{app}-{environment}-db"


def password(folder: Path) -> str:
    """The app's database password, made once."""
    path = folder / "db.json"
    if path.is_file():
        return str(json.loads(path.read_text(encoding="utf-8"))["password"])
    folder.mkdir(parents=True, exist_ok=True)
    chosen = secrets.token_urlsafe(24)
    path.touch(mode=0o600)
    path.write_text(json.dumps({"password": chosen}), encoding="utf-8")
    return chosen


def run_args(name: str, network: str, env: Path, memory_mb: int, app: str, *, address: str = "",
             job_id: str = "", mounts: tuple[str, ...] = ()) -> list[str]:  # fmt: skip
    """`docker run` for the database, at `address` on its network. A job's own one keeps its data in
    memory, with `mounts` (host:container:ro) besides; an app's keeps it in its volume."""
    caps = [arg for cap in CAPABILITIES for arg in ("--cap-add", cap)]
    data = "/var/lib/postgresql/data"
    return [
        "run", "-d", "--name", name, "--runtime=runsc", "--cap-drop", "ALL", *caps,
        "--security-opt", "no-new-privileges", "--restart", "unless-stopped",
        "--network", network, *(["--ip", address] if address else []),
        "--memory", f"{memory_mb}m", "--pids-limit", "256", "--read-only",
        "--tmpfs", "/tmp", "--tmpfs", "/var/run/postgresql",
        *(["--tmpfs", data] if job_id else ["-v", f"{name}-data:{data}"]),
        *[arg for mount in mounts for arg in ("-v", mount)],
        "--env-file", str(env), "--label", f"forge.app={app}", "--label", "forge.role=database",
        *(job_label(job_id) if job_id else []), IMAGE,
    ]  # fmt: skip


def first_env(chosen: str) -> dict[str, str]:
    """The environment that makes the database's user and database at its first start."""
    return {"POSTGRES_USER": "app", "POSTGRES_DB": "app", "POSTGRES_PASSWORD": chosen}


def url(chosen: str, address: str) -> str:
    """A database's URL. It holds the address: inside gVisor nobody answers for Docker's names."""
    return f"postgresql://app:{chosen}@{address}:5432/app"


async def ensure_database(
    docker: Docker, plan: DeployPlan, network: str, folder: Path, data_dir: Path
) -> str:
    """Start the app's database if needed and wait until it answers; its URL for the app. It gets
    the address its network keeps for it; on an older network Docker's choice is asked for."""
    name = container(plan.app, plan.environment)
    address = await database_ip(docker, network)
    chosen = password(folder)
    if not await wake(docker, name):
        with env_file(data_dir, first_env(chosen)) as env:
            started = await docker(
                *run_args(name, network, env, plan.limits.memory_mb, plan.app, address=address)
            )
        if started.code != 0:
            raise HostError(
                f"the database could not start: {started.tail()[-500:]}",
                hint="see `docker logs` of the database container",
            )
    await wait_ready(docker, name)
    return url(chosen, address or await running_ip(docker, network, name))


async def wake(docker: Docker, name: str) -> bool:
    """Start a database that is there but stopped; whether there is one."""
    state = await docker("container", "inspect", "-f", "{{.State.Running}}", name)
    if state.code != 0:
        return False
    if state.out.strip() != "true":
        await docker("start", name)  # one that does not start does not get ready either
    return True


async def answers(docker: Docker, name: str) -> bool:
    """Whether there is such a database and it gets ready."""
    if not await wake(docker, name):
        return False
    try:
        await wait_ready(docker, name)
    except HostError:
        return False
    return True


async def wait_ready(docker: Docker, name: str, timeout_s: float = READY_TIMEOUT_S) -> None:
    """Until the database accepts connections. Asked over TCP, since the image's own set-up runs
    a server that only its socket reaches."""
    loop = asyncio.get_running_loop()
    deadline = loop.time() + timeout_s
    while True:
        ready = await docker("exec", name, "pg_isready", "-h", "127.0.0.1", "-U", "app",
                             "-d", "app", timeout=30)  # fmt: skip
        if ready.code == 0:
            return
        if loop.time() > deadline:
            raise HostError("the database did not get ready", hint=f"see `docker logs {name}`")
        await asyncio.sleep(1)


async def throwaway_database(docker: Docker, data_dir: Path, job_id: str, network: str, app: str,
                             mounts: tuple[str, ...] = ()) -> str:  # fmt: skip
    """The database `<network>-db` for the host's checks and restore drills; its URL (the job
    removes the container with the network)."""
    name, chosen = f"{network}-db", secrets.token_urlsafe(16)
    with env_file(data_dir, first_env(chosen)) as env:
        started = await docker(
            *run_args(name, network, env, MEMORY_MB, app, job_id=job_id, mounts=mounts)
        )
    if started.code != 0:
        raise HostError(f"the check's database could not start: {started.tail()[-500:]}",
                        hint="see the Docker daemon's log")  # fmt: skip
    await wait_ready(docker, name)
    return url(chosen, await running_ip(docker, network, name))


async def pg_dump(docker: Docker, name: str, target: Path) -> None:
    """Dump the database (pg_dump's own format) into a file."""
    dumped = await docker("exec", name, "pg_dump", "-U", "app", "-d", "app", "-Fc",
                                        timeout=DUMP_TIMEOUT_S, out=target)  # fmt: skip
    if dumped.code != 0:
        raise HostError(f"pg_dump failed: {dumped.tail()[-500:]}", hint=f"see `docker logs {name}`")


async def dump_database(docker: Docker, app: str, environment: str, folder: Path, tag: str) -> Path:
    """The app's database dumped into its folder; the newest few kept."""
    name = container(app, environment)
    if not await wake(docker, name):
        raise HostError("the app has no database on this host yet", hint="nothing to back up")
    await wait_ready(docker, name)
    backups = folder / "backups"
    backups.mkdir(parents=True, exist_ok=True)
    # Another name until it is complete, or a dump cut off by a crash would pass for one (0600: it
    # holds the data of the app's users).
    handle, part = tempfile.mkstemp(prefix=".dump-", suffix=".part", dir=backups)
    os.close(handle)
    target = backups / f"{int(time.time())}-{tag}.dump"
    try:
        await pg_dump(docker, name, Path(part))
        os.replace(part, target)
    finally:
        Path(part).unlink(missing_ok=True)
    clear_dumps(backups)
    for old in sorted(backups.glob("*.dump"))[:-KEEP_DUMPS]:
        old.unlink(missing_ok=True)
    return target
