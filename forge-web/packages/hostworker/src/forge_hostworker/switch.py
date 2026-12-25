"""Which release is live: the switch to a healthy one, the way back to the one before, and a
release job for the one that is live already.

A switch comes to its end although its job was cut off: two releases must not stay running, and
what runs must be what the job says."""

import asyncio
from collections.abc import Awaitable
from typing import TYPE_CHECKING

from forge_hostworker import postgres
from forge_hostworker.appstate import AppFolder, AppState
from forge_hostworker.containers import stop_release
from forge_hostworker.finish import attempt, finish, tidy
from forge_hostworker.service import check_mounts, healthy, service_container
from forge_hostworker.wire import MAX_LOG_CHARS, DeployPlan, JobResult, ServiceState

if TYPE_CHECKING:  # the runner imports this module
    from forge_hostworker.runner import HostRunner

SWITCH_S = 120.0  # docker gives each container 10 s to stop


def make_live(folder: AppFolder, release: int, before: AppState) -> None:
    """Remember a healthy release as the live one, before the old one stops: a worker that dies
    in between leaves the app served."""
    replaced = before.live is not None and before.live != release
    previous = before.live if replaced else before.previous
    folder.save(AppState(live=release, previous=previous))


async def settle(
    runner: "HostRunner", app: str, environment: str, release: int, before: AppState
) -> str:
    """After `make_live`: stop the release before and drop the oldest. The new one is live whatever
    goes wrong here, so that is only a note for the log."""
    return await finish(settling(runner, app, environment, release, before))


async def settling(
    runner: "HostRunner", app: str, environment: str, release: int, before: AppState
) -> str:
    """`settle` itself, within its time limit."""
    from forge_hostworker.release import drop_release  # it imports this module

    ends = asyncio.get_running_loop().time() + SWITCH_S
    notes: list[str] = []

    async def step(what: str, work: Awaitable[object]) -> None:
        """One part, in what is left of the time; its trouble is a note."""
        left = max(ends - asyncio.get_running_loop().time(), 0.001)
        if wrong := await attempt(f"{app}-{environment}: {what}", work, left):
            notes.append(f"{what}: {wrong}")

    if before.live is not None and before.live != release:
        await step("the release before was not stopped",
                   stop_release(runner.docker, app, environment, before.live))  # fmt: skip
    oldest = before.previous
    if oldest is not None and oldest not in (release, before.live):
        await step(f"release {oldest} was not removed",
                   drop_release(runner, app, environment, oldest))  # fmt: skip
    return "\n".join(notes)[-MAX_LOG_CHARS:]


async def rollback(runner: "HostRunner", app: str, environment: str) -> JobResult:
    """Start the previous release again; the live one stops only when it is healthy."""
    folder = runner.app_folder(app, environment)
    state = folder.state()
    plan = folder.saved_plan(state.previous)
    if state.live is None or plan is None:
        return JobResult(ok=False, release=state.live or 0, error="there is no previous release")
    check_mounts(plan, folder.release(plan.release))
    try:
        services = await restart(runner, plan)
        well = all(s.healthy for s in services)
        # No other wait from the last health check on, as in `go_live`.
        if well:
            make_live(folder, plan.release, state)
    except BaseException:
        await stop_again(runner, plan)
        raise
    if well:
        note = await settle(runner, app, environment, plan.release, state)
        return JobResult(ok=True, release=plan.release, services=services, rolled_back=True,
                         log_tail=note)  # fmt: skip
    wrong = await stop_again(runner, plan)
    note = f"the previous release was not stopped again: {wrong}" if wrong else ""
    return JobResult(
        ok=False, release=state.live, services=services, log_tail=note,
        error="the previous release did not get healthy; the live one stays",
    )  # fmt: skip


async def stop_again(runner: "HostRunner", plan: DeployPlan) -> str:
    """Stop a previous release that did not become the live one; it is kept for the next try."""
    work = stop_release(runner.docker, plan.app, plan.environment, plan.release)
    return await tidy(f"release {plan.release} of {plan.app} still runs", work, SWITCH_S)


async def restart(runner: "HostRunner", plan: DeployPlan) -> list[ServiceState]:
    """Start a kept release's containers again and check each one's health."""
    states = []
    for service in plan.services:
        name = service_container(plan.app, plan.environment, service.name, plan.release)
        started = (await runner.docker("start", name)).code == 0
        well = started and await healthy(runner, plan, service, name)
        states.append(ServiceState(name=service.name, container=name, healthy=well))
    return states


async def live_again(runner: "HostRunner", asked: DeployPlan) -> JobResult:
    """A release job for what is live already: whatever does not run starts, and the health is
    asked. Nothing is removed, stopped or run anew, since the app may well be serving. The kept
    plan counts: that is how the containers were made."""
    folder = runner.app_folder(asked.app, asked.environment)
    plan = folder.saved_plan(asked.release) or asked
    check_mounts(plan, folder.release(plan.release))
    failing = []
    if plan.database:
        database = postgres.container(plan.app, plan.environment)
        if not await postgres.answers(runner.docker, database):
            failing.append("database")
    services = await restart(runner, plan)
    failing += [s.name for s in services if not s.healthy]
    if failing:
        return JobResult(
            ok=False, release=plan.release, services=services,
            error=f"{', '.join(failing)} did not get healthy; the live release stays as it is",
            hint="deploy again to get a new release number",
        )  # fmt: skip
    return JobResult(ok=True, release=plan.release, services=services)
