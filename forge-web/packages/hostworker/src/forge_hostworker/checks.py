"""The host's own checks of a release (W26b): results from the sandbox are not trusted, so before
anyone is asked to approve, the host builds the commit itself (with its dev dependencies, on
the build network) and runs every service's migrations and tests against a throwaway
PostgreSQL, on a throwaway network that reaches nothing else. Nothing of it stays."""

import secrets
from pathlib import Path
from typing import TYPE_CHECKING

from forge_hostworker.build import build_release
from forge_hostworker.docker import hardened
from forge_hostworker.networks import internal_network
from forge_hostworker.postgres import throwaway_database
from forge_hostworker.service import check_mount
from forge_hostworker.throwaway import job_label, run_throwaway, work_folder
from forge_hostworker.unpack import unpack_for
from forge_hostworker.wire import (
    MAX_LOG_CHARS,
    CheckState,
    DeployPlan,
    JobResult,
    ServicePlan,
)

if TYPE_CHECKING:  # the runner imports this module
    from forge_hostworker.runner import HostRunner

PATH = ":".join(("/app/.venv/bin", "/app/node_modules/.bin", "/usr/local/sbin", "/usr/local/bin",
                 "/usr/sbin", "/usr/bin", "/sbin", "/bin"))  # fmt: skip
STEP_TIMEOUT_S = 1800
DETAIL_CHARS = 1500
ROLE = "check"  # tells a check's steps from its database


def with_dev_builds(plan: DeployPlan) -> DeployPlan:
    """The plan with each service's check build (with dev dependencies) as its build."""
    services = [
        s.model_copy(update={"build": s.check_build}) if s.check_build is not None else s
        for s in plan.services
    ]
    return plan.model_copy(update={"services": services})


def step_args(plan: DeployPlan, service: ServicePlan, folder: Path, network: str, url: str,
              user: str, job_id: str) -> list[str]:  # fmt: skip
    """`docker run` for one migration or test run of a check. The settings go in as arguments:
    none is a secret, and the database they name lives as long as the check."""
    env = {**service.env, "PORT": str(service.port), "PATH": PATH, "HOME": "/tmp"}
    env |= {"DATABASE_URL": url, "TEST_DATABASE_URL": url} if url else {}  # as `forge app check`
    return [
        "run", "--rm", *hardened(user), "--read-only", "--tmpfs", "/tmp:rw,exec,size=1024m",
        "--tmpfs", "/data:rw,size=256m", "--network", network, "--memory", "2048m",
        "--cpus", "2", "--pids-limit", "1024", "-v", f"{folder / service.root}:/app", "-w", "/app",
        *[arg for key, value in env.items() for arg in ("-e", f"{key}={value}")],
        "--label", f"forge.app={plan.app}", "--label", f"forge.role={ROLE}", *job_label(job_id),
        service.image,
    ]  # fmt: skip


async def check_job(runner: "HostRunner", job_id: str, plan: DeployPlan, source: Path) -> JobResult:
    """Build the release in a folder of its own, then the migrations and tests of every service."""
    await runner.networks.for_builds()
    token = secrets.token_hex(6)
    network, folder = f"forge-check-{token}", runner.data_dir / "checks" / token
    async with work_folder(runner.docker, job_id, folder, network):
        await unpack_for(source, folder, runner.owner)
        failed = await build_release(
            runner.docker, job_id, with_dev_builds(plan), folder, runner.user, runner.data_dir
        )
        if failed is not None:
            service, output = failed
            state = CheckState(name=f"{service.name}: build", ok=False,
                               detail=output.tail()[-DETAIL_CHARS:])  # fmt: skip
            return JobResult(ok=False, checks=[state], log_tail=output.tail(),
                             error=f"the build of {service.name} failed")  # fmt: skip
        await internal_network(runner.docker, job_id, plan.app, network)
        url = ""
        if plan.database:
            url = await throwaway_database(
                runner.docker, runner.data_dir, job_id, network, plan.app
            )
        return await check_steps(runner, job_id, plan, folder, network, url)


async def check_steps(runner: "HostRunner", job_id: str, plan: DeployPlan, folder: Path,
                      network: str, url: str) -> JobResult:  # fmt: skip
    """Every service's migrations (only with a database) and tests. A failed step does not stop
    the next one: people see everything that is wrong at once."""
    states: list[CheckState] = []
    logs: list[str] = []
    for service in plan.services:
        for label, command in (("migrations", service.migrate), ("tests", service.test)):
            if not command or (label == "migrations" and not url):
                continue
            # Before every step: the one before may write the folder, and put a link there.
            check_mount(service, folder, service.root)
            args = step_args(plan, service, folder, network, url, runner.user, job_id)
            # Only the steps' containers go when one fails; the next step needs the database.
            done = await run_throwaway(runner.docker, job_id, *args, *command,
                                       timeout=STEP_TIMEOUT_S, role=ROLE)  # fmt: skip
            tail = done.tail()
            states.append(CheckState(name=f"{service.name}: {label}", ok=done.code == 0,
                                     detail=tail[-DETAIL_CHARS:]))  # fmt: skip
            logs.append(f"--- {service.name}: {label}\n{tail[-6000:]}")
    failing = [state.name for state in states if not state.ok]
    return JobResult(ok=not failing, checks=states, log_tail="\n".join(logs)[-MAX_LOG_CHARS:],
                     error=f"failed: {', '.join(failing)}" if failing else "")  # fmt: skip
