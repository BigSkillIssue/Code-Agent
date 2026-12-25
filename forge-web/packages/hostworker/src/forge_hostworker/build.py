"""Building a release: each service's build command in a throwaway gVisor container that gets no
secrets and reaches only the build network (package registries; the firewall in `firewall.py`
keeps it there).
"""

import hashlib
from pathlib import Path

from forge_hostworker.docker import Docker, DockerResult, hardened
from forge_hostworker.resolvconf import resolv_conf, resolv_mount
from forge_hostworker.service import check_mount
from forge_hostworker.throwaway import job_label, run_throwaway
from forge_hostworker.wire import DeployPlan, ServicePlan

BUILD_TIMEOUT_S = 1800


def file_digest(path: Path) -> str:
    """The SHA-256 of a file (which source a build was made from)."""
    with path.open("rb") as packed:
        return hashlib.file_digest(packed, "sha256").hexdigest()


def build_args(plan: DeployPlan, service: ServicePlan, release_dir: Path, user: str,
               data_dir: Path, job_id: str) -> list[str]:  # fmt: skip
    """`docker run` for one service's build: no secrets, no app network, nothing kept."""
    return [
        "run", "--rm", *hardened(user), "--read-only", "--tmpfs", "/tmp:rw,exec,size=1024m",
        "--network", plan.build_image_network, *resolv_mount(resolv_conf(data_dir)),
        "--memory", "2048m", "--cpus", "2", "--pids-limit", "1024",
        "-v", f"{release_dir / service.root}:/app", "-w", "/app", "-e", "HOME=/tmp",
        "--label", f"forge.app={plan.app}", "--label", "forge.role=build", *job_label(job_id),
        service.image, *service.build,
    ]  # fmt: skip


async def build_release(
    docker: Docker, job_id: str, plan: DeployPlan, release_dir: Path, user: str, data_dir: Path
) -> tuple[ServicePlan, DockerResult] | None:
    """Build every service; the first one that fails, with what it printed (None: all built)."""
    for service in plan.services:
        if not service.build:
            continue
        check_mount(service, release_dir, service.root)  # the build before may have put a link
        result = await run_throwaway(
            docker, job_id, *build_args(plan, service, release_dir, user, data_dir, job_id),
            timeout=BUILD_TIMEOUT_S,
        )  # fmt: skip
        if result.code != 0:
            return service, result
    return None
