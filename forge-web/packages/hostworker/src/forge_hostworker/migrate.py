"""Migrating a release (W26b): the release is built (and the build kept for its release job),
then each service's migrations run against the app's own database, after the server's backup
job. The release before keeps running meanwhile, so migrations must keep it working (the
template's docs/migrations.md: add first, remove in a later release)."""

from pathlib import Path
from typing import TYPE_CHECKING

from forge_hostworker.docker import hardened
from forge_hostworker.files import env_file
from forge_hostworker.networks import network
from forge_hostworker.release import prepare
from forge_hostworker.resolvconf import resolv_conf, resolv_mount
from forge_hostworker.service import PATH, check_mount
from forge_hostworker.throwaway import job_label, run_throwaway
from forge_hostworker.wire import MAX_LOG_CHARS, DeployPlan, JobResult, ServicePlan

if TYPE_CHECKING:  # the runner imports this module
    from forge_hostworker.runner import HostRunner

MIGRATE_TIMEOUT_S = 1800


def migrate_args(plan: DeployPlan, service: ServicePlan, release_dir: Path, env: Path, user: str,
                 data_dir: Path, job_id: str) -> list[str]:  # fmt: skip
    """`docker run` for one service's migrations: like the service, but once and then gone."""
    limits = plan.limits
    return [
        "run", "--rm", *hardened(user), "--read-only", "--tmpfs", "/tmp:rw,size=256m",
        "--network", network(plan.app, plan.environment), *resolv_mount(resolv_conf(data_dir)),
        "--memory", f"{limits.memory_mb}m", "--cpus", str(limits.cpus),
        "--pids-limit", str(limits.pids), "--env-file", str(env),
        "-v", f"{release_dir / service.root}:/app:ro", "-w", "/app",
        "--label", f"forge.app={plan.app}", "--label", "forge.role=migrate", *job_label(job_id),
        service.image, *service.migrate,
    ]  # fmt: skip


async def migrate_release(
    runner: "HostRunner", job_id: str, plan: DeployPlan, source: Path
) -> JobResult:
    """Build the release, then run its migrations on the app's database."""
    release_dir, failed = await prepare(runner, job_id, plan, source)
    if failed is not None:
        return failed
    url = await runner.database_url(plan)
    logs: list[str] = []
    for service in plan.services:
        if not service.migrate or not url:
            continue
        check_mount(service, release_dir, service.root)
        env = {**service.env, "DATABASE_URL": url, "PATH": PATH, "HOME": "/tmp"}
        with env_file(runner.data_dir, env) as file:
            args = migrate_args(plan, service, release_dir, file, runner.user, runner.data_dir,
                                job_id)  # fmt: skip
            done = await run_throwaway(runner.docker, job_id, *args, timeout=MIGRATE_TIMEOUT_S)
        logs.append(f"--- {service.name}\n{done.tail()[-8000:]}")
        if done.code != 0:
            return JobResult(ok=False, log_tail="\n".join(logs)[-MAX_LOG_CHARS:],
                             error=f"the migrations of {service.name} failed")  # fmt: skip
    return JobResult(ok=True, log_tail="\n".join(logs)[-MAX_LOG_CHARS:])
