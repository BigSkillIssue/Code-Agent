"""Unpacking a release's source safely: a .tar.gz of plain files and folders, below the limits,
that never leaves its folder. Every entry is checked before the first byte is written, and the
work stops with its job, or it would go on writing where the next job unpacks."""

import contextlib
import gzip
import os
import tarfile
import threading
import zlib
from collections.abc import Iterator
from pathlib import Path
from tarfile import HeaderError
from typing import IO, Any, Self, cast

from forge_hostworker.finish import in_thread, stoppable

MAX_SOURCE_BYTES = 2 * 1024**3
MAX_SOURCE_ENTRIES = 100_000
MAX_SOURCE_PATH = 4096  # bytes
MAX_HEADERS = 4 * 1024**2  # bytes of headers before one entry (long names, pax settings)
STEP = 1024**2  # how much is read at once when something is passed over
UNREADABLE = "the source is no readable .tar.gz"


class SourceError(Exception):
    """The packed source cannot be unpacked safely."""


class Stopped(Exception):
    """The job that wanted the source is over."""


class Forward:
    """What the archive holds, read once from the start to the end, until the job is over."""

    def __init__(self, stream: IO[bytes], stop: threading.Event) -> None:
        self.stream, self.stop = stream, stop
        self.at = 0
        self.held = b""  # read already and given back
        self.budget: int | None = None  # how much may be read of the headers now

    def read(self, size: int) -> bytes:
        """The next `size` bytes, fewer only at the end."""
        if self.stop.is_set():
            raise Stopped
        if self.budget is not None:
            self.budget -= size
            if self.budget < 0:
                raise SourceError(UNREADABLE)
        data, self.held = self.held[:size], self.held[size:]
        if len(data) < size:
            data += self.stream.read(size - len(data))
        self.at += len(data)
        return data

    def give_back(self, data: bytes) -> None:
        """Let the next read start with what was just read."""
        self.held = data + self.held
        self.at -= len(data)

    def tell(self) -> int:
        """How much was read."""
        return self.at

    def seek(self, at: int) -> int:
        """Pass over what comes before `at`."""
        if at < self.at:
            raise tarfile.StreamError("seeking backwards is not allowed")
        while self.at < at and self.read(min(at - self.at, STEP)):
            pass
        return self.at


class Archive(tarfile.TarFile):
    """The source's archive; `passed` counts the global headers."""

    passed = 0


class Entry(tarfile.TarInfo):
    """An entry of the source. A global header is passed over here (its settings change nothing a
    release needs): `tarfile` goes one call deeper for each, until Python gives up."""

    @classmethod
    def fromtarfile(cls, tarfile: tarfile.TarFile) -> Self:
        """The next entry; an archive that breaks off is refused, not taken for a shorter one."""
        source = cast(Forward, tarfile.fileobj)
        source.budget = MAX_HEADERS
        try:
            ends = pass_global_headers(cast(Archive, tarfile), source)
            try:
                return super().fromtarfile(tarfile)
            except HeaderError as error:
                if ends:
                    raise
                raise SourceError(UNREADABLE) from error
        finally:
            source.budget = None


def pass_global_headers(archive: Archive, source: Forward) -> bool:
    """Pass over the global headers before the next entry, each of which counts as one; whether
    the archive ends there."""
    while (block := source.read(tarfile.BLOCKSIZE))[156:157] == tarfile.XGLTYPE:
        size = Entry.frombuf(block, archive.encoding or "utf-8", "surrogateescape").size
        if size < 0:
            raise SourceError(UNREADABLE)
        source.read(-(-size // tarfile.BLOCKSIZE) * tarfile.BLOCKSIZE)
        source.budget = MAX_HEADERS
        archive.passed += 1
        if archive.passed > MAX_SOURCE_ENTRIES:
            raise SourceError("the source has more than 100000 entries")
    source.give_back(block)
    return not block.strip(b"\0")


@contextlib.contextmanager
def opened(path: Path, stop: threading.Event) -> Iterator[Archive]:
    """The archive for one pass through it; what is wrong with it is a SourceError."""
    try:
        with gzip.open(path, "rb") as packed:
            source: Any = Forward(cast(IO[bytes], packed), stop)
            with Archive.open(fileobj=source, mode="r:", tarinfo=Entry, encoding="utf-8") as tar:
                yield tar
    except tarfile.FilterError as error:
        raise SourceError(str(error)) from error
    except (tarfile.TarError, gzip.BadGzipFile, zlib.error, EOFError, RecursionError,
            ValueError) as error:  # fmt: skip
        raise SourceError(UNREADABLE) from error


def unpack(archive: Path, target: Path, stop: threading.Event) -> None:
    """Unpack a release's .tar.gz into `target`, unless something in it is refused."""
    scan(archive, stop)
    target.mkdir(parents=True, exist_ok=True)
    with opened(archive, stop) as tar:
        for member in tar:
            try:
                tar.extract(member, target, filter="data")
            except OSError as error:
                if clashes(member, target):
                    raise SourceError(
                        f"{member.name}: is both a file and a folder in the source"
                    ) from error
                raise


def scan(archive: Path, stop: threading.Event) -> None:
    """Check every entry against the limits and the rules."""
    size = 0
    with opened(archive, stop) as tar:
        for count, member in enumerate(tar, start=1):
            size += member.size
            if count + tar.passed > MAX_SOURCE_ENTRIES:
                raise SourceError("the source has more than 100000 entries")
            if len(os.fsencode(member.name)) > MAX_SOURCE_PATH:
                raise SourceError("the source has a path longer than 4096 bytes")
            if member.size < 0 or size > MAX_SOURCE_BYTES:
                raise SourceError("the source is larger than 2 GB")
            check_entry(member)


def check_entry(member: tarfile.TarInfo) -> None:
    """Refuse what is no plain file or folder, or leaves the release's folder."""
    if member.issym() or member.islnk() or member.isdev():
        raise SourceError(f"{member.name}: links and devices are not unpacked")
    plain = member.type in (tarfile.REGTYPE, tarfile.AREGTYPE, tarfile.DIRTYPE)
    if not plain or member.issparse():
        raise SourceError(f"{member.name}: only files and folders are unpacked")
    if member.name.startswith("/") or "\\" in member.name or ".." in member.name.split("/"):
        raise SourceError(f"{member.name}: leaves the release's folder")


def clashes(member: tarfile.TarInfo, target: Path) -> bool:
    """Whether a file is where the entry needs a folder, or a folder where the file goes: then the
    archive is wrong, not the host."""
    parts = Path(member.name).parts
    for end in range(1, len(parts) + 1):
        path = target.joinpath(*parts[:end])
        if not path.exists():
            return False
        if path.is_dir() == (member.isreg() and end == len(parts)):
            return True
    return False


def hand_over(folder: Path, owner: tuple[int, int]) -> None:
    """Give a release folder to the host user the containers run as, so builds can write it
    (under userns-remap that user is a subordinate id, not the worker's)."""
    if not hasattr(os, "chown"):
        return
    os.chown(folder, *owner)
    for root, folders, files in os.walk(folder):
        for name in [*folders, *files]:
            os.chown(os.path.join(root, name), *owner, follow_symlinks=False)


async def unpack_for(source: Path, folder: Path, owner: tuple[int, int] | None) -> None:
    """Unpack a source and hand it to the containers' user (None: the worker's own)."""
    await stoppable(lambda stop: unpack(source, folder, stop))
    if owner is not None:
        await in_thread(hand_over, folder, owner)
