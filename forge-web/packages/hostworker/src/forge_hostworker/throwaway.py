"""What no job outlives: its throwaway containers, its network and its work folder.

Every such container and network carries the job's id in the label `forge.job`, and nothing else
does. Neither the end of the docker client nor `--rm` removes a container whose job was cut off, so
the job does; what a worker that crashed left goes at the next start (`clean_up`)."""

import contextlib
import logging
from collections.abc import AsyncIterator, Callable
from pathlib import Path

from forge_hostworker.containers import remove_containers
from forge_hostworker.docker import Docker, DockerResult, docker_error
from forge_hostworker.files import fresh_folder, remove_tree
from forge_hostworker.finish import attempt, in_thread, tidy

JOB_LABEL = "forge.job"
WORK_FOLDERS = ("tmp", "checks", "drills", "android", "archives", "devices")
log = logging.getLogger(__name__)


def job_label(job_id: str) -> list[str]:
    """The `docker run` arguments that say which job a container belongs to."""
    return ["--label", f"{JOB_LABEL}={job_id}"]


async def remove_throwaways(docker: Docker, job_id: str, role: str = "") -> None:
    """Remove the containers of a job, or only those with this `forge.role`."""
    narrower = ["--filter", f"label=forge.role={role}"] if role else []
    listed = await docker("ps", "-aq", "--filter", f"label={JOB_LABEL}={job_id}", *narrower)
    if listed.code != 0:
        raise docker_error("the job's containers could not be listed", listed)
    await remove_containers(docker, listed.out.split())


async def run_throwaway(docker: Docker, job_id: str, *args: str, timeout: float = 600,
                        out: Path | None = None, role: str = "") -> DockerResult:  # fmt: skip
    """`docker run` of one throwaway container. When it fails or is cut off, the job's containers
    (those of `role`) go: one that outlived its time still runs."""
    code = -1
    try:
        done = await docker(*args, timeout=timeout, out=out)
        code = done.code
        return done
    finally:
        if code != 0:
            await tidy("a job's containers stay", remove_throwaways(docker, job_id, role))


@contextlib.asynccontextmanager
async def work_folder(
    docker: Docker, job_id: str, folder: Path, network: str = ""
) -> AsyncIterator[Path]:
    """A job's empty work folder; at the job's end, however it comes, it goes, and the job's
    `network` with the database `<network>-db` on it."""
    cut_off = True
    try:
        await in_thread(fresh_folder, folder)
        yield folder
        cut_off = False
    finally:
        await tidy("a job's work stays",
                   clear_work(docker, job_id, folder, network, cut_off), limit_s=None)  # fmt: skip


async def clear_work(
    docker: Docker, job_id: str, folder: Path, network: str, cut_off: bool
) -> None:
    """Containers first, since they write the folder and Docker keeps a network one is on."""
    if cut_off:
        await attempt("a job's containers stay", remove_throwaways(docker, job_id))
    if network:
        database = remove_containers(docker, [f"{network}-db"])
        await attempt("a job's database stays", database)
        await attempt("a job's network stays", docker("network", "rm", network))
    await attempt("a job's folder stays", in_thread(remove_tree, folder), limit_s=None)


async def clean_up(docker: Docker, data_dir: Path) -> None:
    """Remove what the jobs of a worker that ended suddenly left, before the first job. Trouble
    goes to the log: a part that fails keeps neither the others nor the worker back."""
    await attempt("cleaning up", in_thread(clear_files, data_dir), limit_s=None)
    label = f"label={JOB_LABEL}"
    await attempt("cleaning up", remove_listed(
        docker, "containers", ["ps", "-aq", "--filter", label], ["rm", "-f"]))  # fmt: skip
    await attempt("cleaning up", remove_listed(
        docker, "networks", ["network", "ls", "-q", "--filter", label], ["network", "rm"],
    ))  # fmt: skip


async def remove_listed(docker: Docker, what: str, ls: list[str], remove: list[str]) -> None:
    """Hand what one docker command lists to another one that removes it."""
    listed = await docker(*ls)
    if listed.code != 0:
        raise docker_error(f"the {what} of cut-off jobs could not be listed", listed)
    if not (ids := listed.out.split()):
        return
    removed = await docker(*remove, *ids)
    if removed.code != 0:
        raise docker_error(f"the {what} of cut-off jobs could not be removed", removed)


def clear_files(data_dir: Path) -> None:
    """The jobs' work folders, and files that were never finished."""
    for name in WORK_FOLDERS:
        logged(remove_tree, data_dir / name)
    for part in (data_dir / "outgoing").glob(".*.part"):
        logged(remove_part, part)
    for backups in (data_dir / "apps").glob("*/backups"):
        clear_dumps(backups)


def clear_dumps(backups: Path) -> None:
    """The app's dumps that were never finished."""
    for part in backups.glob(".dump-*.part"):
        logged(remove_part, part)


def remove_part(path: Path) -> None:
    """Remove a file; a folder of such a name is not the worker's."""
    if path.is_symlink() or path.is_file():
        path.unlink(missing_ok=True)


def logged(remove: Callable[[Path], None], path: Path) -> None:
    """Remove one thing; trouble goes to the log."""
    try:
        remove(path)
    except OSError as error:
        log.warning("%s could not be removed: %s", path, error)
