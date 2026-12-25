"""One service of a release: its container's name, `docker run` arguments, environment and mounts,
and whether it is healthy."""

import asyncio
import time
from collections.abc import Awaitable, Callable
from pathlib import Path
from typing import TYPE_CHECKING

import httpx

from forge_hostworker.docker import HostError, hardened
from forge_hostworker.files import plain_folder
from forge_hostworker.networks import ask_address, network
from forge_hostworker.resolvconf import resolv_conf, resolv_mount
from forge_hostworker.storage import files_mount
from forge_hostworker.wire import DeployPlan, ServicePlan

if TYPE_CHECKING:  # the runner imports this module
    from forge_hostworker.runner import HostRunner

PATH = "/app/.venv/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
Health = Callable[[str, float], Awaitable[bool]]


def service_container(app: str, environment: str, service: str, release: int) -> str:
    """A service container's name."""
    return f"forge-{app}-{environment}-{service}-r{release}"


def container_names(plan: DeployPlan) -> list[str]:
    """The names of a release's containers."""
    return [service_container(plan.app, plan.environment, s.name, plan.release)
            for s in plan.services]  # fmt: skip


def service_env(service: ServicePlan, url: str, secret_values: dict[str, str]) -> dict[str, str]:
    """A service's environment: its settings, the database's URL and the secrets it names."""
    env = {**service.env, "PORT": str(service.port), "PATH": PATH, "HOME": "/tmp"}
    env |= {"DATABASE_URL": url} if url else {}
    return env | {key: secret_values[key] for key in service.secrets if key in secret_values}


def mounted(service: ServicePlan) -> tuple[str, ...]:
    """The part of the release a service mounts: its root, or a static one's build output."""
    return (service.root, service.output) if service.runtime == "static" else (service.root,)


def check_mount(service: ServicePlan, folder: Path, *parts: str) -> None:
    """Refuse to mount a folder of a release where a build has put a link."""
    if not plain_folder(folder, *parts):
        raise HostError(f"the service {service.name} has a root or output Docker cannot mount")


def check_mounts(plan: DeployPlan, release_dir: Path) -> None:
    """Refuse a release with such a link before anything of it starts."""
    for service in plan.services:
        check_mount(service, release_dir, *mounted(service))


def run_args(plan: DeployPlan, service: ServicePlan, release_dir: Path, name: str, env_file: Path,
             user: str, data_dir: Path) -> list[str]:  # fmt: skip
    """`docker run` for one service: gVisor, read-only, no capabilities, limits, its network."""
    folder, limits = release_dir.joinpath(*mounted(service)), plan.limits
    # The runtime image of a static service serves /srv; the build's output is it.
    static = service.runtime == "static"
    mount = ["-v", f"{folder}:/srv:ro"] if static else ["-v", f"{folder}:/app:ro", "-w", "/app"]
    labels = {
        "forge.app": plan.app,
        "forge.env": plan.environment,
        "forge.release": plan.release,
        "forge.service": service.name,
        "forge.port": service.port,
        "forge.route": service.route or "",
    }
    return [
        "run", "-d", "--name", name, *hardened(user), "--read-only",
        "--tmpfs", "/tmp:rw,size=256m", "--restart", "unless-stopped",
        "--network", network(plan.app, plan.environment), *resolv_mount(resolv_conf(data_dir)),
        "--memory", f"{limits.memory_mb}m", "--cpus", str(limits.cpus),
        "--pids-limit", str(limits.pids), "--env-file", str(env_file),
        *mount, *files_mount(plan, service.runtime),
        *[arg for key, value in labels.items() for arg in ("--label", f"{key}={value}")],
        service.image, *service.command,
    ]  # fmt: skip


async def http_health(url: str, timeout_s: float) -> bool:
    """Whether `url` answers below 500 within the time (asked every second)."""
    deadline = time.monotonic() + timeout_s
    async with httpx.AsyncClient(timeout=5) as client:
        while True:
            try:
                if (await client.get(url)).status_code < 500:
                    return True
            except httpx.HTTPError:
                pass
            if time.monotonic() > deadline:
                return False
            await asyncio.sleep(1)


async def healthy(runner: "HostRunner", plan: DeployPlan, service: ServicePlan, name: str) -> bool:
    """Whether the service answers its health path on the app's network."""
    found = await ask_address(runner.docker, network(plan.app, plan.environment), name)
    address = found.out.strip()
    if found.code != 0 or not address:
        return False
    return await runner.health(
        f"http://{address}:{service.port}{service.health}", runner.health_timeout_s
    )
