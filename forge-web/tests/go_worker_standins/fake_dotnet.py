"""Stand-ins for `dotnet` and `vpk`: they write the files the real ones would.

Files in the state folder steer them while a worker runs: `hold` makes `dotnet test` wait until it
is gone, `failing` makes the tests fail, `unsigned` makes a signing command sign nothing.
"""

import hashlib
import json
import os
import sys
import time
from pathlib import Path

from common import record

HOLD_S = 60  # a forgotten `hold` never keeps a process for longer
TRX = (
    '<TestRun xmlns="http://microsoft.com/schemas/VisualStudio/TeamTest/2010"><ResultSummary>'
    '<Counters total="3" passed="{passed}" failed="{failed}" /></ResultSummary></TestRun>'
)


def program(signed: bool) -> bytes:
    """A Windows program's headers (PE32+), with or without an Authenticode signature."""
    head = bytearray(1024)
    head[0:2], pe = b"MZ", 0x80
    head[0x3C:0x40] = pe.to_bytes(4, "little")
    head[pe : pe + 4] = b"PE\0\0"
    optional = pe + 24
    head[optional : optional + 2] = (0x20B).to_bytes(2, "little")
    head[optional + 108 : optional + 112] = (16).to_bytes(4, "little")  # data directories
    security = optional + 112 + 8 * 4
    head[security + 4 : security + 8] = (2048 if signed else 0).to_bytes(4, "little")
    return bytes(head)


def dotnet(argv: list[str], folder: Path) -> int:
    """`dotnet test` and `dotnet publish`."""
    record(folder, "dotnet", argv, env=sorted(os.environ), cwd=str(Path.cwd()))
    if argv[0] == "test":
        return test(Path(argv[argv.index("--results-directory") + 1]), argv, folder)
    if argv[0] == "publish":
        out = Path(argv[argv.index("-o") + 1])
        out.mkdir(parents=True, exist_ok=True)
        (out / "Shop.exe").write_bytes(program(False))
        (out / "Shop.dll").write_bytes(b"the app")
        print("Build succeeded.")
        return 0
    print(f"dotnet stand-in: {argv}", file=sys.stderr)
    return 64


def test(results: Path, argv: list[str], folder: Path) -> int:
    """The test run: a TRX file with three tests."""
    end = time.monotonic() + HOLD_S
    while (folder / "hold").exists() and time.monotonic() < end:
        time.sleep(0.02)
    record(folder, "dotnet", ["test-ended", *argv[1:]], cwd=str(Path.cwd()))
    failed = 1 if (folder / "failing").exists() else 0
    results.mkdir(parents=True, exist_ok=True)
    text = TRX.format(passed=3 - failed, failed=failed)
    (results / "run.trx").write_text(text, encoding="utf-8")
    print("Failed AccountTests.SignIn" if failed else "Passed!")
    return failed


def vpk(argv: list[str], folder: Path) -> int:
    """`vpk pack`: the installer, the portable ZIP, the full package and the update list."""
    record(folder, "vpk", argv, env=sorted(os.environ), cwd=str(Path.cwd()))

    def value(name: str) -> str:
        return argv[argv.index(name) + 1]

    pack_id, version, out = value("--packId"), value("--packVersion"), Path(value("--outputDir"))
    if not (Path(value("--packDir")) / value("--mainExe")).is_file():
        print("the main program is not in --packDir", file=sys.stderr)
        return 1
    signed = "--signTemplate" in argv and not (folder / "unsigned").exists()
    out.mkdir(parents=True, exist_ok=True)
    (out / f"{pack_id}-win-Setup.exe").write_bytes(program(signed) + b"setup")
    (out / f"{pack_id}-win-Portable.zip").write_bytes(b"PK\x05\x06" + b"\0" * 18)
    package = out / f"{pack_id}-{version}-full.nupkg"
    package.write_bytes(b"PK the full package " + version.encode())
    asset = {"PackageId": pack_id, "Version": version, "Type": "Full", "FileName": package.name,
             "Size": package.stat().st_size,
             "SHA256": hashlib.sha256(package.read_bytes()).hexdigest().upper()}  # fmt: skip
    (out / "releases.win.json").write_text(json.dumps({"Assets": [asset]}), encoding="utf-8")
    print(f"vpk packed {pack_id}")
    return 0
