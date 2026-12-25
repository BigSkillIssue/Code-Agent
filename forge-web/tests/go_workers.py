"""Runs the Go workers as real programs next to a real server (UW09a).

The fixture `go_programs` (conftest.py) builds both once per run. A `Machine` is one computer: a
folder of its own, the stand-ins of `go_worker_standins/` as the only programs on its PATH (the
tests may run as root, and a worker must never reach this computer's real docker, wg or iptables)
and the workers on it. When a test ends, everything its machines started is stopped.
"""

import contextlib
import json
import os
import re
import secrets
import signal
import subprocess
import sys
from collections.abc import AsyncIterator, Callable, Iterator
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

import httpx
import pytest

from forge_web.hosting import deploy_api, hosts
from forge_web.stores import windows_api
from support import LiveServer
from test_hosting_deploy import settings_for

ADMIN = "/api/admin/hosting"
STANDINS = Path(__file__).with_name("go_worker_standins")
MARK = "FORGE_TEST_MACHINE"  # in the environment of everything a machine starts
VERSION = "9.8.7"  # built into both programs, so the server can show it
POLL_S = 0.5  # how long the server lets a worker wait for a job: a stopped server ends soon
STOP_S = 10  # a worker told to stop is gone within this time
PROGRAMS = {
    "docker": "fake_docker:main",
    "wg": "fake_network:wg",
    "wg-quick": "fake_network:wg_quick",
    "iptables": "fake_network:iptables",
    "iptables-restore": "fake_network:iptables_restore",
    "dotnet": "fake_dotnet:dotnet",
    "vpk": "fake_dotnet:vpk",
}
STANDIN = """#!{python} -IS
import sys
from pathlib import Path
sys.path.insert(0, {folder!r})
from {module} import {function} as main
raise SystemExit(main(sys.argv[1:], Path({state!r})))
"""


@dataclass
class Program:
    """A worker that is running."""

    process: subprocess.Popen[bytes]
    log: Path

    def output(self) -> str:
        """What it printed so far."""
        return self.log.read_text(encoding="utf-8", errors="replace")

    def stop(self) -> int:
        """End it as systemd does (SIGTERM); its exit code."""
        self.process.send_signal(signal.SIGTERM)
        try:
            return self.process.wait(STOP_S)
        except subprocess.TimeoutExpired:
            why = f"still running {STOP_S} s after SIGTERM:\n{self.output()}"
            raise AssertionError(why) from None


@dataclass
class Machine:
    """One computer with stand-ins for docker, WireGuard, the firewall, dotnet and vpk."""

    folder: Path
    programs: Path
    mark: str = field(default_factory=lambda: secrets.token_hex(8))
    running: list[Program] = field(default_factory=list)

    def __post_init__(self) -> None:
        self.state, self.bin = self.folder / "state", self.folder / "bin"
        self.data = self.folder / "data"  # the host worker's data folder; `join` makes it
        for path in (self.state, self.bin, self.folder / "tmp"):
            path.mkdir(parents=True)
        for name, target in PROGRAMS.items():
            module, _, function = target.partition(":")
            script = self.bin / name
            script.write_text(STANDIN.format(python=sys.executable, folder=str(STANDINS),
                              module=module, function=function, state=str(self.state)),
                              encoding="utf-8")  # fmt: skip
            script.chmod(0o755)

    def environment(self, more: dict[str, str] | None = None) -> dict[str, str]:
        """All a program on this machine sees: only the stand-ins on PATH, no proxy, no secrets."""
        return {"PATH": str(self.bin), "HOME": str(self.folder), "LANG": "C.UTF-8",
                "TMPDIR": str(self.folder / "tmp"), MARK: self.mark, **(more or {})}  # fmt: skip

    def start(self, argv: list[str], env: dict[str, str] | None = None) -> Program:
        """Start a worker."""
        log = self.folder / f"worker-{len(self.running)}.log"
        with log.open("wb") as out:
            process = subprocess.Popen(argv, env=self.environment(env), cwd=self.folder,
                                       stdin=subprocess.DEVNULL, stdout=out,
                                       stderr=subprocess.STDOUT)  # fmt: skip
        self.running.append(Program(process, log))
        return self.running[-1]

    def host_worker(self, python: bool = False) -> list[str]:
        """The host worker's command: the Go program, or the Python one it replaces."""
        return ([sys.executable, "-m", "forge_hostworker"] if python
                else [str(self.programs / "forge-hostworker")])  # fmt: skip

    def join(
        self, url: str, code: str, *more: str, data: Path | None = None, python: bool = False
    ) -> subprocess.CompletedProcess[str]:
        """`join` with this code."""
        argv = [*self.host_worker(python), "join", "--server", url, "--code", code,
                "--data", str(data or self.data), *more]  # fmt: skip
        return subprocess.run(argv, env=self.environment(), cwd=self.folder, text=True, timeout=60,
                              capture_output=True, stdin=subprocess.DEVNULL)  # fmt: skip

    @property
    def wg_config(self) -> Path:
        """Where `wg-quick`'s file goes: never this computer's own /etc/wireguard."""
        return self.folder / "wireguard" / "forge0.conf"

    def serve(self, url: str, *more: str, python: bool = False) -> Program:
        """`run`: take jobs from the server."""
        return self.start([*self.host_worker(python), "run", "--server", url, "--data",
                           str(self.data), "--wg-config", str(self.wg_config), *more])  # fmt: skip

    def calls(self, program: str) -> list[dict[str, Any]]:
        """The calls of a stand-in so far, oldest first."""
        path = self.state / "calls.jsonl"
        lines = path.read_text(encoding="utf-8").splitlines() if path.is_file() else []
        return [call for call in map(json.loads, lines) if call["argv"][0] == program]

    def docker(self) -> dict[str, Any]:
        """The stand-in Docker's containers, networks and volumes."""
        path = self.state / "docker.json"
        empty: dict[str, Any] = {"containers": {}, "networks": {}, "volumes": {}}
        return json.loads(path.read_text(encoding="utf-8")) if path.is_file() else empty

    def control(self, **values: list[str]) -> None:
        """Steer the stand-in Docker (`broken` or `crashing` services, `failing` commands)."""
        (self.state / "control.json").write_text(json.dumps(values), encoding="utf-8")

    def processes(self) -> dict[int, str]:
        """Every process this machine started that still runs, but not the stand-in containers:
        those belong to Docker and outlive a worker."""
        containers = {found["pid"] for found in self.docker()["containers"].values()}
        return {pid: name for pid, name in marked(self.mark).items() if pid not in containers}

    def close(self) -> None:
        """Stop everything that this machine started."""
        for program in self.running:
            if program.process.poll() is None:
                program.process.kill()
                program.process.wait()
        for pid in marked(self.mark):
            with contextlib.suppress(ProcessLookupError):
                os.kill(pid, signal.SIGKILL)


def marked(mark: str) -> dict[int, str]:
    """The processes with a machine's mark in their environment: pid -> command."""
    found, wanted = {}, f"{MARK}={mark}".encode()
    for folder in Path("/proc").iterdir():
        if folder.name.isdigit():
            with contextlib.suppress(OSError):  # ended meanwhile, or somebody else's
                if wanted in (folder / "environ").read_bytes().split(b"\0"):
                    found[int(folder.name)] = (folder / "comm").read_text().strip()
    return found


MakeMachine = Callable[[str], Machine]


@pytest.fixture
def machine_at(go_programs: Path, tmp_path: Path) -> Iterator[MakeMachine]:
    """Makes machines by name; all of them are stopped when the test ends."""
    made: list[Machine] = []

    def make(name: str) -> Machine:
        made.append(Machine(tmp_path / name, go_programs))
        return made[-1]

    try:
        yield make
    finally:
        for machine in made:
            machine.close()


def short_waits(monkeypatch: pytest.MonkeyPatch) -> None:
    """Short polls, and a job that went to the last poll of a stopped worker comes back soon."""
    monkeypatch.setattr(deploy_api, "POLL_WAIT_S", POLL_S)
    monkeypatch.setattr(windows_api, "POLL_WAIT_S", POLL_S)
    monkeypatch.setattr(hosts, "REOFFER_AFTER_S", 2.0)


@pytest.fixture
def server(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Iterator[LiveServer]:
    """The real server with hosting on."""
    short_waits(monkeypatch)
    with LiveServer(settings_for(tmp_path / "server")) as live:
        yield live


@pytest.fixture
async def admin(server: LiveServer) -> AsyncIterator[httpx.AsyncClient]:
    """The admin's browser."""
    async with httpx.AsyncClient(base_url=server.url, headers=server.headers(), timeout=60) as web:
        yield web


async def join_code(admin: httpx.AsyncClient, roles: list[str], name: str = "node-1") -> str:
    """A one-time join code an admin made."""
    made = await admin.post(f"{ADMIN}/join-codes", json={"name": name, "roles": roles})
    assert made.status_code == 200, made.text
    return str(made.json()["code"])


async def host_seen(admin: httpx.AsyncClient, name: str = "node-1") -> dict[str, Any] | None:
    """The host as the admin page shows it, once it is online."""
    rows = (await admin.get(f"{ADMIN}/hosts")).json()
    row = next(r for r in rows if r["name"] == name)
    return dict(row) if row["online"] else None


async def joined(
    admin: httpx.AsyncClient, machine: Machine, roles: list[str], name: str = "node-1",
    python: bool = False,
) -> str:  # fmt: skip
    """Join the machine to the server; the host's id."""
    url, code = str(admin.base_url).rstrip("/"), await join_code(admin, roles, name)
    done = machine.join(url, code, python=python)
    assert done.returncode == 0, done.stderr
    found = re.search(r"\(([0-9a-f]+)\)", done.stdout)
    assert found is not None, done.stdout
    return found[1]


def stopped(machine: Machine, program: Program) -> None:
    """SIGTERM ends the worker cleanly: exit 0, and nothing it started is left."""
    assert program.stop() == 0, program.output()
    assert machine.processes() == {}
