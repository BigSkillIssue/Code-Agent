"""Backups that leave the host (W29a): the app's database (`pg_dump -Fc`) and its files, packed
and encrypted on the host before they go to Forge Web, and the restore drill that proves a
backup can be read back.

The key is the app's own (32 bytes), made and kept by Forge Web and sealed to this host for each
job. The file format (`encrypt_file`, `decrypt_chunks`) is in `wire`, since Forge Web reads it too.
"""

import base64
import binascii
import secrets
import tarfile
from pathlib import Path
from typing import TYPE_CHECKING

from forge_hostworker.docker import Docker, HostError, docker_error
from forge_hostworker.files import left_whole
from forge_hostworker.finish import in_thread
from forge_hostworker.networks import internal_network
from forge_hostworker.postgres import (
    DUMP_TIMEOUT_S,
    container,
    pg_dump,
    throwaway_database,
    wait_ready,
)
from forge_hostworker.storage import files_volume
from forge_hostworker.throwaway import job_label, run_throwaway, work_folder
from forge_hostworker.wire import (
    BackupError,
    CheckState,
    HostJob,
    JobResult,
    decrypt_file,
    encrypt_file,
)

if TYPE_CHECKING:  # the runner imports this module
    from forge_hostworker.runner import HostRunner

KEY_SECRET = "BACKUP_KEY"  # the app's backup key (base64), sealed to the host like a secret


async def make_archive(docker: Docker, job: HostJob, work: Path, image: str,
                       key: bytes) -> Path:  # fmt: skip
    """The app's database and files packed and encrypted in `work`; the encrypted file."""
    name = container(job.app, job.environment)
    state = await docker("container", "inspect", "-f", "{{.State.Running}}", name)
    if state.code != 0:
        raise HostError("the app has no database on this host", hint="nothing to back up")
    await wait_ready(docker, name)
    dump, files = work / "db.dump", work / "files.tar"
    await pg_dump(docker, name, dump)
    await pack_files(docker, job, image, files)
    sealed = work / "backup.fbk"
    await in_thread(seal, key, (dump, files), sealed)
    return sealed


def seal(key: bytes, parts: tuple[Path, ...], sealed: Path) -> None:
    """Pack the parts and encrypt them; nothing readable stays behind."""
    packed = sealed.with_name("backup.tar")
    with tarfile.open(packed, "w") as tar:
        for part in parts:
            tar.add(part, part.name)
    encrypt_file(key, packed, sealed)
    for plain in (*parts, packed):
        plain.unlink(missing_ok=True)


async def pack_files(docker: Docker, job: HostJob, image: str, target: Path) -> None:
    """The app's files volume as a tar (an empty tar when the app keeps no files)."""
    volume = files_volume(job.app, job.environment)
    if (await docker("volume", "inspect", volume)).code != 0:
        with tarfile.open(target, "w"):
            return
    packed = await run_throwaway(
        docker, job.id, "run", "--rm", "--runtime=runsc", "--cap-drop", "ALL", "--network", "none",
        "--security-opt", "no-new-privileges", "-v", f"{volume}:/data:ro", *job_label(job.id),
        image, "tar", "-C", "/data", "-cf", "-", ".", timeout=DUMP_TIMEOUT_S, out=target,
    )  # fmt: skip
    if packed.code != 0:
        raise docker_error("the app's files could not be packed", packed)


def take_dump(key: bytes, source: Path, work: Path) -> int:
    """Open the backup and write its database's dump into `work`; how many files it holds."""
    plain = work / "backup.tar"
    try:
        decrypt_file(key, source, plain)
    except BackupError as error:
        raise HostError(str(error)) from error
    try:
        with tarfile.open(plain) as tar:
            names = set(tar.getnames())
            if "db.dump" not in names:
                raise HostError("the backup holds no database")
            tar.extract("db.dump", work, filter="data")
            kept = count_files(tar) if "files.tar" in names else 0
    except tarfile.TarError as error:
        raise HostError("the backup cannot be read as an archive") from error
    # Under userns-remap the database's root is another user than the worker; the folder around
    # it (0700) keeps everybody else out.
    (work / "db.dump").chmod(0o644)
    return kept


def count_files(tar: tarfile.TarFile) -> int:
    """How many entries the backup's files archive holds (read as a stream)."""
    files = tar.extractfile("files.tar")
    if files is None:
        return 0
    with tarfile.open(fileobj=files, mode="r|") as inner:
        return sum(1 for _ in inner)


async def restored(docker: Docker, job: HostJob, data_dir: Path, work: Path, network: str,
                   kept: int) -> JobResult:  # fmt: skip
    """pg_restore into a throwaway database, then count what came back."""
    await internal_network(docker, job.id, job.app, network)
    await throwaway_database(docker, data_dir, job.id, network, job.app,
                             mounts=(f"{work / 'db.dump'}:/restore/db.dump:ro",))  # fmt: skip
    database = f"{network}-db"
    done = await docker("exec", database, "pg_restore", "--no-owner", "-U", "app", "-d", "app",
                        "/restore/db.dump", timeout=DUMP_TIMEOUT_S)  # fmt: skip
    if done.code != 0:
        return JobResult(ok=False, error="pg_restore failed", log_tail=done.tail())
    counted = await docker("exec", database, "psql", "-U", "app", "-d", "app", "-tAc",
                           "select count(*) from information_schema.tables "
                           "where table_schema = 'public'")  # fmt: skip
    tables = counted.out.strip() or "0"
    check = CheckState(name="restore", ok=counted.code == 0,
                       detail=f"{tables} tables, {kept} entries of files")  # fmt: skip
    return JobResult(ok=check.ok, checks=[check], log_tail=done.tail())


def outgoing(data_dir: Path, job_id: str) -> Path:
    """Where an archive job leaves its encrypted backup for the client to upload."""
    return data_dir / "outgoing" / f"{job_id}.fbk"


def backup_key(values: dict[str, str]) -> bytes:
    """The app's backup key from the job's sealed values."""
    try:
        key = base64.b64decode(values.get(KEY_SECRET, ""), validate=True)
    except (binascii.Error, ValueError):
        key = b""
    if len(key) != 32:
        raise HostError("the job came without the app's backup key", hint="ask Forge Web again")
    return key


async def archive_job(runner: "HostRunner", job: HostJob, values: dict[str, str]) -> JobResult:
    """The app's backup, encrypted and left in `outgoing` for the client to upload."""
    live = runner.state(job.app, job.environment).live
    plan = runner.saved_plan(job.app, job.environment, live)
    if plan is None:
        return JobResult(ok=False, error="the app has no live release on this host")
    key = backup_key(values)
    target = outgoing(runner.data_dir, job.id)
    with left_whole(target):
        async with work_folder(
            runner.docker, job.id, runner.data_dir / "archives" / job.id
        ) as work:
            sealed = await make_archive(runner.docker, job, work, plan.services[0].image, key)
            sealed.replace(target)
    packed = CheckState(name="archive", ok=True, detail=f"{target.stat().st_size} bytes")
    return JobResult(ok=True, release=live or 0, checks=[packed])


async def drill_job(
    runner: "HostRunner", job: HostJob, source: Path, values: dict[str, str]
) -> JobResult:
    """Restore the backup (the job's source) into a throwaway database: it can be read back."""
    key, network = backup_key(values), f"forge-drill-{secrets.token_hex(6)}"
    folder = runner.data_dir / "drills" / job.id
    async with work_folder(runner.docker, job.id, folder, network) as work:
        # Whatever is wrong with the backup itself is found before a container starts.
        kept = await in_thread(take_dump, key, source, work)
        return await restored(runner.docker, job, runner.data_dir, work, network, kept)
