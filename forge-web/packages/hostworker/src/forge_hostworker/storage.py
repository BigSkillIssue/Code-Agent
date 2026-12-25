"""An app's own files (`[storage]` in its manifest): one Docker volume per app and environment,
mounted at `/data` in its services (not in static ones) and given to the user they run as."""

from forge_hostworker.docker import Docker, docker_error
from forge_hostworker.finish import tidy
from forge_hostworker.throwaway import job_label, run_throwaway
from forge_hostworker.wire import DeployPlan

NOT_SET_UP = "the app's files could not be set up"


def files_volume(app: str, environment: str) -> str:
    """The volume of an app's files."""
    return f"forge-{app}-{environment}-files"


def files_mount(plan: DeployPlan, runtime: str) -> list[str]:
    """The `docker run` arguments that mount the app's files (none without storage)."""
    if not plan.storage_gb or runtime == "static":
        return []
    return ["-v", f"{files_volume(plan.app, plan.environment)}:/data"]


async def ensure_files(docker: Docker, job_id: str, plan: DeployPlan, user: str) -> None:
    """Make the volume once and hand it to the containers' user (a volume starts as root's). One
    that was there is never touched: `volume create` succeeds on it too, so it may only follow an
    inspect that found none, or a failure afterwards would remove the app's files."""
    if not plan.storage_gb:
        return
    name = files_volume(plan.app, plan.environment)
    found = await docker("volume", "inspect", name)
    if found.code == 0:
        return
    if "no such volume" not in found.tail().lower():
        raise docker_error(NOT_SET_UP, found)
    try:
        await make_files(docker, job_id, plan, name, user)
    except BaseException:  # half made it would be taken for the app's at the next release
        await tidy("a half-made volume stays", docker("volume", "rm", name))
        raise


async def make_files(docker: Docker, job_id: str, plan: DeployPlan, name: str, user: str) -> None:
    """Make the volume and hand it over."""
    made = await docker("volume", "create", "--label", f"forge.app={plan.app}", name)
    if made.code != 0:
        raise docker_error(NOT_SET_UP, made)
    given = await run_throwaway(
        docker, job_id, "run", "--rm", "--runtime=runsc", "--cap-drop", "ALL",
        "--cap-add", "CHOWN", "--security-opt", "no-new-privileges", "--network", "none",
        "--user", "0:0", "-v", f"{name}:/data", *job_label(job_id),
        plan.services[0].image, "chown", user, "/data",
    )  # fmt: skip
    if given.code != 0:
        raise docker_error(NOT_SET_UP, given)
