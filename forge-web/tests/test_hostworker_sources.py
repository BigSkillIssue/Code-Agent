"""Unpacking a release's source (docs/umbau/py-round1.md, N4): how many entries and how long paths
may be, names that are a file and a folder at once, and an unpacking that ends with its job."""

import asyncio
import gzip
import io
import tarfile
from pathlib import Path

import pytest

from docker_standin import FakeDocker, job_of, release_job, runner_for
from hostworker_helpers import Running, release_dir

Entry = tuple[str, bytes | None]  # a name and what is in it (None: a folder)
GLOBAL = tarfile.TarInfo.create_pax_global_header({"comment": "x"})


def packed(path: Path, *entries: Entry, before: bytes = b"") -> Path:
    """A .tar.gz of these entries, in their order, after some headers."""
    body = io.BytesIO()
    with tarfile.open(fileobj=body, mode="w", format=tarfile.GNU_FORMAT) as tar:
        for name, data in entries:
            info = tarfile.TarInfo(name)
            info.type = tarfile.DIRTYPE if data is None else tarfile.REGTYPE
            info.size, info.mode = len(data or b""), 0o755
            tar.addfile(info, io.BytesIO(data or b""))
    with gzip.open(path, "wb", compresslevel=1) as out:
        out.write(before)
        out.write(body.getvalue())
    return path


async def refusal(tmp_path: Path, source: Path) -> str:
    """Why a release's source was refused."""
    docker = FakeDocker()
    result = await runner_for(tmp_path, docker).run(release_job(), source, {})
    assert not result.ok, result
    assert docker.runs() == []
    return result.error


async def test_one_global_header_is_fine(tmp_path: Path) -> None:
    """`git archive` writes one."""
    entries: list[Entry] = [("server/app.py", b"x"), ("web/dist/index.html", b"x")]
    source = packed(tmp_path / "s.tgz", *entries, before=GLOBAL)
    assert (await runner_for(tmp_path, FakeDocker()).run(release_job(), source, {})).ok


async def test_global_headers_count_as_entries(tmp_path: Path) -> None:
    source = packed(tmp_path / "s.tgz", ("a", b"x"), before=GLOBAL * 100_000)
    assert await refusal(tmp_path, source) == (
        "the source was refused: the source has more than 100000 entries"
    )


async def test_too_many_entries_are_refused(tmp_path: Path) -> None:
    folder = tarfile.TarInfo("d")
    folder.type = tarfile.DIRTYPE
    source = packed(tmp_path / "s.tgz", ("a", b"x"), before=folder.tobuf() * 100_000)
    assert await refusal(tmp_path, source) == (
        "the source was refused: the source has more than 100000 entries"
    )


async def test_long_paths_are_refused(tmp_path: Path) -> None:
    long = "d/" * 2048 + "f"  # 4097 bytes
    assert await refusal(tmp_path, packed(tmp_path / "s.tgz", (long, b"x"))) == (
        "the source was refused: the source has a path longer than 4096 bytes"
    )


@pytest.mark.parametrize(
    "entries",
    [
        pytest.param([("a", b"x"), ("a/b", b"y")], id="a file, then one below it"),
        pytest.param([("a", b"x"), ("a", None)], id="a file, then the folder"),
        pytest.param([("a", None), ("a", b"x")], id="the folder, then a file"),
        pytest.param([("a/b", b"y"), ("a", b"x")], id="one below, then the file"),
        pytest.param([("./a", b"x"), ("a/b", b"y")], id="a file as ./a, one below it"),
    ],
)
async def test_a_file_and_a_folder_of_one_name_are_refused(
    tmp_path: Path, entries: list[Entry]
) -> None:
    error = await refusal(tmp_path, packed(tmp_path / "s.tgz", *entries))
    assert error.startswith("the source was refused: a"), error  # it names the entry


@pytest.mark.parametrize("kind", ["release", "check"])
async def test_unpacking_ends_with_its_job(tmp_path: Path, kind: str) -> None:
    """Else a job that is over goes on writing into the folder of the next one."""
    size = 64 * 1024**2
    source = packed(tmp_path / "s.tgz", ("big.bin", bytes(size)), ("after.txt", b"x"))
    runner, job = runner_for(tmp_path, FakeDocker()), Running()
    ended = asyncio.create_task(job.run(runner, job_of(kind), source))
    folder = release_dir(runner, 1) if kind == "release" else runner.data_dir / "checks"
    async with asyncio.timeout(20):
        while not [p for p in folder.rglob("big.bin") if p.stat().st_size]:
            await asyncio.sleep(0)
    job.cut_off()
    assert isinstance(await ended, asyncio.CancelledError)
    written = [p.stat().st_size for p in folder.rglob("big.bin")]
    await asyncio.sleep(1)  # a thread nobody waits for would write the rest meanwhile
    assert [p.stat().st_size for p in folder.rglob("big.bin")] == written
    assert size not in written and not list(folder.rglob("after.txt"))
