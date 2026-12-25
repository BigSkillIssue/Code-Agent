"""Running one host's jobs: which job does what, and what holds for all of them. gVisor is there,
expected failures are results, and the edge hears of every change of what runs.

A release is in `release.py`, the switch to it and back in `switch.py`, what the host keeps of an
app in `appstate.py`."""

import asyncio
import logging
import os
import time
from collections.abc import Awaitable, Callable
from pathlib import Path

from forge_hostworker.agent_sql import run_sql
from forge_hostworker.android import android_job
from forge_hostworker.appstate import AppFolder, AppState
from forge_hostworker.backup import archive_job, drill_job
from forge_hostworker.checks import check_job
from forge_hostworker.docker import Docker, HostError, require_runsc
from forge_hostworker.finish import finish
from forge_hostworker.lifecycle import delete_app, live_logs, set_domains, start_live
from forge_hostworker.metrics import usage
from forge_hostworker.migrate import migrate_release
from forge_hostworker.networks import Networks
from forge_hostworker.postgres import dump_database, ensure_database
from forge_hostworker.release import release
from forge_hostworker.service import Health, http_health
from forge_hostworker.switch import rollback
from forge_hostworker.throwaway import clean_up
from forge_hostworker.unpack import SourceError
from forge_hostworker.wire import (
    PLANNED,
    WITH_SOURCE,
    DeployPlan,
    HostJob,
    HostUsage,
    JobResult,
)

HEALTH_TIMEOUT_S = 120
CHANGE_S = 300.0  # how long the edge may take after a change
CHANGES_WHAT_RUNS = ("release", "rollback", "stop", "start", "delete", "domains")  # edge reloads
ENVIRONMENTS = ("staging-", "production-")
log = logging.getLogger(__name__)


def default_user() -> str:
    """The user containers run as: the worker's own (it owns the release folders)."""
    uid = os.getuid() if hasattr(os, "getuid") else 1000
    gid = os.getgid() if hasattr(os, "getgid") else 1000
    return "1000:1000" if uid == 0 else f"{uid}:{gid}"


class HostRunner:
    """Runs the jobs of one host."""

    def __init__(
        self,
        docker: Docker,
        data_dir: Path,
        *,
        user: str | None = None,
        health: Health = http_health,
        health_timeout_s: float = HEALTH_TIMEOUT_S,
        on_change: Callable[[], Awaitable[None]] | None = None,
        owner: tuple[int, int] | None = None,
    ) -> None:
        self.docker = docker
        self.data_dir = data_dir
        self.user = user or default_user()
        self.owner = owner  # the host uid:gid of `user` (None: the worker's own, nothing to do)
        self.health = health
        self.health_timeout_s = health_timeout_s
        self.on_change = on_change  # the edge reloads after every change of what runs
        self.networks = Networks(docker)

    def folder(self, app: str, environment: str) -> Path:
        """An app's folder on the host."""
        return self.data_dir / "apps" / f"{app}-{environment}"

    def app_folder(self, app: str, environment: str) -> AppFolder:
        """What the host keeps in that folder."""
        return AppFolder(self.folder(app, environment))

    def state(self, app: str, environment: str) -> AppState:
        """Which releases are live and kept."""
        return self.app_folder(app, environment).state()

    def saved_plan(self, app: str, environment: str, release: int | None) -> DeployPlan | None:
        """The plan a release was started with (kept for rollbacks)."""
        return self.app_folder(app, environment).saved_plan(release)

    async def clean_up(self) -> None:
        """Remove what jobs left that a crash cut off; for the start, before the first job."""
        await clean_up(self.docker, self.data_dir)

    async def run(
        self, job: HostJob, source: Path | None, secret_values: dict[str, str]
    ) -> JobResult:
        """Run one job; expected failures are results, not exceptions."""
        started = time.monotonic()
        try:
            await require_runsc(self.docker)
            check_names(job)
            result = await self.dispatch(job, source, secret_values)
        except HostError as error:
            result = JobResult(ok=False, error=str(error), hint=error.hint)
        except SourceError as error:
            result = JobResult(ok=False, error=f"the source was refused: {error}")
        if result.ok and job.kind in CHANGES_WHAT_RUNS and self.on_change is not None:
            await finish(tell(self.on_change))  # what runs has changed, though the job was cut off
        return result.model_copy(update={"seconds": round(time.monotonic() - started, 1)})

    async def dispatch(
        self, job: HostJob, source: Path | None, secret_values: dict[str, str]
    ) -> JobResult:
        """The job's own work."""
        plan = job.plan
        if (job.kind in PLANNED and plan is None) or (job.kind in WITH_SOURCE and source is None):
            return JobResult(ok=False, error=f"the {job.kind} job came without its plan or source")
        if source is not None and job.kind == "android":
            return await android_job(self, job, source)
        if source is not None and job.kind == "restore_drill":
            return await drill_job(self, job, source, secret_values)
        if plan is not None and source is not None:
            if job.kind == "check":
                return await check_job(self, job.id, plan, source)
            if job.kind == "migrate":
                return await migrate_release(self, job.id, plan, source)
            return await release(self, job.id, plan, source, secret_values)
        return await self.kept(job, secret_values)

    async def kept(self, job: HostJob, secret_values: dict[str, str]) -> JobResult:
        """The work of a job on what the host has already."""
        app, environment = job.app, job.environment
        if job.kind == "archive":
            return await archive_job(self, job, secret_values)
        if job.kind == "backup":
            return await self.backup(app, environment)
        if job.kind == "rollback":
            return await rollback(self, app, environment)
        if job.kind == "start":
            return await start_live(self, app, environment)
        if job.kind == "logs":
            return await live_logs(self, app, environment)
        if job.kind == "sql" and job.sql is not None:
            sql = job.sql
            ok, text = await run_sql(
                self.docker, app, environment, sql.query, sql.write, sql.timeout_s
            )
            return JobResult(ok=ok, log_tail=text, error="" if ok else "the query failed")
        if job.kind == "delete":
            return await delete_app(self, app, environment)
        if job.kind == "domains":
            return await set_domains(self, app, environment, job.domains)
        return await self.stop(app, environment)

    async def usage(self) -> HostUsage:
        """What the apps on this host use now (reported to Forge Web every few minutes)."""
        return await usage(self.docker, self.data_dir)

    async def database_url(self, plan: DeployPlan) -> str:
        """The app's network made and its database started; the database's URL ("" without)."""
        net = await self.networks.of_app(plan.app, plan.environment)
        if not plan.database:
            return ""
        folder = self.folder(plan.app, plan.environment)
        return await ensure_database(self.docker, plan, net, folder, self.data_dir)

    async def backup(self, app: str, environment: str) -> JobResult:
        """The app's database dumped on the host before a migration."""
        live = self.state(app, environment).live or 0
        await dump_database(self.docker, app, environment, self.folder(app, environment),
                            f"r{live}")  # fmt: skip
        return JobResult(ok=True, release=live)

    async def stop(self, app: str, environment: str) -> JobResult:
        """Stop every container of the app (it stays on the host; a release starts it again)."""
        listed = await self.docker("ps", "-q", "--filter", f"label=forge.app={app}",
                                   "--filter", f"label=forge.env={environment}")  # fmt: skip
        if ids := listed.out.split():
            await self.docker("stop", *ids)
        return JobResult(ok=True, release=self.state(app, environment).live or 0)


def check_names(job: HostJob) -> None:
    """Refuse a service name that would give its container the name of another app's:
    forge-<app>-staging-<service> is one of the app <app>-staging, too."""
    if job.plan is None or job.kind not in PLANNED:
        return
    for service in job.plan.services:
        if service.name.startswith(ENVIRONMENTS):
            raise HostError(
                f"the service name {service.name} is reserved",
                hint="a service name must not start with staging- or production-",
            )


async def tell(on_change: Callable[[], Awaitable[None]]) -> None:
    """Let the edge know. Its trouble is not the job's: what the job did is done, and the edge
    looks again by itself every few minutes."""
    try:
        async with asyncio.timeout(CHANGE_S):
            await on_change()
    except Exception:
        log.exception("the edge did not take over what runs now")
