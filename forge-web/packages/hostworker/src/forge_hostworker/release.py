"""A release job: build it, start every service on the app's network, wait until each is healthy,
then switch. Whatever ends that before removes the release's containers again (they would restart
for ever, and nobody would look for them); the release before keeps running."""

from pathlib import Path
from typing import TYPE_CHECKING

from forge_hostworker.build import build_release, file_digest
from forge_hostworker.containers import release_containers, remove_containers
from forge_hostworker.docker import Docker, HostError
from forge_hostworker.files import env_file, remove_tree
from forge_hostworker.finish import in_thread, tidy
from forge_hostworker.service import (
    check_mounts,
    container_names,
    healthy,
    run_args,
    service_container,
    service_env,
)
from forge_hostworker.storage import ensure_files
from forge_hostworker.switch import live_again, make_live, settle
from forge_hostworker.unpack import unpack_for
from forge_hostworker.wire import MAX_LOG_CHARS, DeployPlan, JobResult, ServiceState

if TYPE_CHECKING:  # the runner imports this module
    from forge_hostworker.runner import HostRunner

TAKE_BACK_S = 120.0  # docker gives each container 10 s to stop
NEW_NUMBER = "deploy again to get a new release number"


async def release(
    runner: "HostRunner", job_id: str, plan: DeployPlan, source: Path, secret_values: dict[str, str]
) -> JobResult:
    """Build and start a release; switch to it only when every service is healthy."""
    folder = runner.app_folder(plan.app, plan.environment)
    if folder.state().live == plan.release:
        digest = await in_thread(file_digest, source)
        if folder.built_from(plan.release) == digest:
            return await live_again(runner, plan)
    release_dir, failed = await prepare(runner, job_id, plan, source)
    if failed is not None:
        return failed
    check_mounts(plan, release_dir)
    url = await runner.database_url(plan)
    await ensure_files(runner.docker, job_id, plan, runner.user)
    return await go_live(runner, plan, release_dir, url, secret_values)


async def go_live(
    runner: "HostRunner", plan: DeployPlan, release_dir: Path, url: str,
    secret_values: dict[str, str],
) -> JobResult:  # fmt: skip
    """Start a prepared release and make it the live one, or take it back."""
    folder = runner.app_folder(plan.app, plan.environment)
    state = folder.state()
    try:
        started = await start_release(runner, plan, release_dir, url, secret_values)
        unhealthy = [s.name for s in started if not s.healthy]
        # No other wait from the last health check on: a job cut off now has a healthy release.
        if not unhealthy:
            folder.keep_plan(plan)
            make_live(folder, plan.release, state)
        tail = await failed_logs(runner.docker, started) if unhealthy else ""
    except BaseException:
        await take_back(runner.docker, plan)
        raise
    if not unhealthy:
        note = await settle(runner, plan.app, plan.environment, plan.release, state)
        return JobResult(ok=True, release=plan.release, services=started, log_tail=note)
    if wrong := await take_back(runner.docker, plan):
        tail = f"{tail}\n--- its containers were not removed\n{wrong}"[-MAX_LOG_CHARS:]
    return JobResult(ok=False, release=state.live or 0, rolled_back=state.live is not None,
                     error=f"{', '.join(unhealthy)} did not get healthy; the release was removed",
                     log_tail=tail)  # fmt: skip


async def take_back(docker: Docker, plan: DeployPlan) -> str:
    """Remove every container the release may have, by name: one whose `docker run` was cut off
    is among them. What went wrong ("": nothing)."""
    work = remove_containers(docker, container_names(plan))
    return await tidy(f"release {plan.release} of {plan.app} stays", work, TAKE_BACK_S)


async def prepare(
    runner: "HostRunner", job_id: str, plan: DeployPlan, source: Path
) -> tuple[Path, JobResult | None]:
    """The release unpacked and built, once per release and source (a migrate job builds it, the
    release job after it uses that build); a failed build is the second value."""
    folder = runner.app_folder(plan.app, plan.environment)
    release_dir, state = folder.release(plan.release), folder.state()
    digest = await in_thread(file_digest, source)
    if folder.built_from(plan.release) == digest:
        return release_dir, None
    if plan.release in (state.live, state.previous):  # its containers would lose their files
        raise HostError(
            f"release {plan.release} is in use and was built from another source", hint=NEW_NUMBER
        )
    await drop_release(runner, plan.app, plan.environment, plan.release)  # an earlier try's
    await unpack_for(source, release_dir, runner.owner)
    await runner.networks.for_builds()
    failed = await build_release(
        runner.docker, job_id, plan, release_dir, runner.user, runner.data_dir
    )
    if failed is not None:
        service, output = failed
        return release_dir, JobResult(ok=False, release=state.live or 0, log_tail=output.tail(),
                                      error=f"the build of {service.name} failed")  # fmt: skip
    folder.mark_built(plan.release, digest)
    return release_dir, None


async def start_release(
    runner: "HostRunner", plan: DeployPlan, release_dir: Path, url: str,
    secret_values: dict[str, str],
) -> list[ServiceState]:  # fmt: skip
    """Start every service of the release and check its health."""
    states: list[ServiceState] = []
    for service in plan.services:
        name = service_container(plan.app, plan.environment, service.name, plan.release)
        await runner.docker("rm", "-f", name)
        with env_file(runner.data_dir, service_env(service, url, secret_values)) as env:
            args = run_args(plan, service, release_dir, name, env, runner.user, runner.data_dir)
            started = (await runner.docker(*args)).code == 0
        well = started and await healthy(runner, plan, service, name)
        states.append(ServiceState(name=service.name, container=name, healthy=well))
    return states


async def failed_logs(docker: Docker, started: list[ServiceState]) -> str:
    """The end of the logs of the services that did not get healthy."""
    parts = []
    for service in started:
        if not service.healthy:
            found = await docker("logs", "--tail", "100", service.container)
            parts.append(f"--- {service.name}\n{found.tail()[-4000:]}")
    return "\n".join(parts)[-MAX_LOG_CHARS:]


async def drop_release(runner: "HostRunner", app: str, environment: str, release: int) -> None:
    """Remove a release's containers, its build and its plan. The containers go first, since they
    mount the folder, and the marker before the folder: a half-removed folder must not pass for a
    complete build."""
    names = await release_containers(runner.docker, app, environment, release)
    await remove_containers(runner.docker, names)
    folder = runner.app_folder(app, environment)
    folder.marker(release).unlink(missing_ok=True)
    await in_thread(remove_tree, folder.release(release))
    folder.plan(release).unlink(missing_ok=True)
