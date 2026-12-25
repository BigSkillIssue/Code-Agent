"""Listing, stopping and removing containers. Docker's exit codes count: "none" for a list that
failed would let a release's folder be emptied under its running containers."""

from forge_hostworker.docker import Docker, docker_error


async def release_containers(docker: Docker, app: str, environment: str, release: int) -> list[str]:
    """The service containers of one release."""
    listed = await docker(
        "ps", "-a", "--format", "{{.Names}}", "--filter", f"label=forge.app={app}",
        "--filter", f"label=forge.env={environment}", "--filter", f"label=forge.release={release}",
    )  # fmt: skip
    if listed.code != 0:
        raise docker_error("the app's containers could not be listed", listed)
    return listed.out.split()


async def stop_release(docker: Docker, app: str, environment: str, release: int) -> None:
    """Stop a release's containers but keep them (a rollback starts them again)."""
    names = await release_containers(docker, app, environment, release)
    if not names:
        return
    stopped = await docker("stop", *names)
    if stopped.code != 0:
        raise docker_error("the containers could not be stopped", stopped)


async def remove_containers(docker: Docker, names: list[str]) -> None:
    """Remove containers; one that is not there is fine."""
    if not names:
        return
    removed = await docker("rm", "-f", *names)
    if removed.code != 0 and not only_missing(removed.err):
        raise docker_error("the containers could not be removed", removed)


def only_missing(complaints: str) -> bool:
    """Whether docker complained about nothing but containers that are not there."""
    return all("no such container" in line.lower() for line in complaints.strip().split("\n"))
