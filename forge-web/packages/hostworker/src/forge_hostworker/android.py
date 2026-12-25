"""Android builds (W37a): an app's Android app built from its packed source with Gradle, in a
throwaway gVisor container like every build: no secrets (the bundle is unsigned; Forge Web signs
it for Google Play), only the build network (Maven, Google, Gradle), a read-only image and limits.
The unit tests run first; the release bundle is left in `outgoing` for the client to upload to
Forge Web, and nothing of the build stays on the host.
"""

import os
import shutil
import stat
from pathlib import Path
from typing import TYPE_CHECKING

from forge_hostworker.docker import hardened
from forge_hostworker.files import left_whole
from forge_hostworker.finish import in_thread
from forge_hostworker.firewall import BUILD_NETWORK
from forge_hostworker.resolvconf import resolv_conf, resolv_mount
from forge_hostworker.throwaway import job_label, run_throwaway, work_folder
from forge_hostworker.unpack import unpack_for
from forge_hostworker.wire import CheckState, HostJob, JobResult

if TYPE_CHECKING:  # the runner calls this module, which only borrows its parts
    from forge_hostworker.runner import HostRunner

ANDROID_TIMEOUT_S = 3600
MEMORY = "6g"  # Gradle and the Kotlin compiler
CPUS = "4"
PIDS = "4096"
FOLDER = "android"  # where a product keeps its Android app (`forge app new --android`)
BUNDLE = Path("app/build/outputs/bundle/release/app-release.aab")


def bundle_path(data_dir: Path, job_id: str) -> Path:
    """Where an android job leaves its bundle for the client to upload."""
    return data_dir / "outgoing" / f"{job_id}.aab"


def android_args(job: HostJob, folder: Path, user: str, data_dir: Path) -> list[str]:
    """`docker run` for the Gradle build: tests, then the release bundle."""
    if job.android is None:
        raise ValueError("an android job says what to build with")
    build = job.android
    return [
        "run", "--rm", *hardened(user), "--read-only",
        "--tmpfs", "/tmp:rw,exec,size=4096m",
        "--network", BUILD_NETWORK, *resolv_mount(resolv_conf(data_dir)),
        "--memory", MEMORY, "--cpus", CPUS, "--pids-limit", PIDS,
        "-v", f"{folder}:/app", "-w", "/app",
        "-e", "HOME=/tmp", "-e", "GRADLE_USER_HOME=/tmp/gradle",
        "--label", f"forge.app={job.app}", "--label", "forge.role=android",
        *job_label(job.id),
        build.image,
        "./gradlew", "--no-daemon", f"-PversionCode={build.version_code}",
        f"-PversionName={build.version_name}", "testReleaseUnitTest", "bundleRelease",
    ]  # fmt: skip


def take_built(folder: Path, built: Path, target: Path) -> bool:
    """Copy what a build made out of its folder, if it is a plain file there. The build's own
    code wrote that folder and this worker runs as root, so a link anywhere on the way (which
    would send a file of the host instead) counts as nothing built."""
    path = folder
    if path.is_symlink():
        return False
    for part in built.parts:
        path = path / part
        if path.is_symlink():
            return False
    try:
        handle = os.open(path, os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0))
    except OSError:
        return False
    with os.fdopen(handle, "rb") as source:
        if not stat.S_ISREG(os.fstat(source.fileno()).st_mode):
            return False
        with target.open("wb") as out:
            shutil.copyfileobj(source, out)
    return True


async def android_job(runner: "HostRunner", job: HostJob, source: Path) -> JobResult:
    """Build the bundle and leave it in `outgoing`; a failed build says why."""
    work = runner.data_dir / "android" / job.id
    target = bundle_path(runner.data_dir, job.id)
    async with work_folder(runner.docker, job.id, work):
        await unpack_for(source, work, runner.owner)
        folder = work / FOLDER
        if not (folder / "gradlew").is_file():
            return JobResult(ok=False, error="the product has no Android app (android/gradlew)",
                             hint="make one with `forge app new --android`")  # fmt: skip
        await runner.networks.for_builds()
        built = await run_throwaway(
            runner.docker, job.id, *android_args(job, folder, runner.user, runner.data_dir),
            timeout=ANDROID_TIMEOUT_S,
        )  # fmt: skip
        if built.code != 0:
            return JobResult(ok=False, error="the Android build or its tests failed",
                             log_tail=built.tail())  # fmt: skip
        with left_whole(target):
            if not await in_thread(take_built, folder, BUNDLE, target):
                return JobResult(ok=False, error="the build made no release bundle",
                                 log_tail=built.tail())  # fmt: skip
    made = CheckState(name="android", ok=True, detail=f"{target.stat().st_size} bytes")
    return JobResult(ok=True, checks=[made])
