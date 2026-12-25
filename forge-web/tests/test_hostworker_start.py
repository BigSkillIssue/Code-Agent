"""The start of `forge-host-worker run` (docs/umbau/py-round1.md, points 2 and 7): it writes the
resolv.conf of the containers, removes what a crashed worker left, then takes jobs. Docker is a
shell script here, and the server ends the worker with a signal at its first poll."""

import os
import signal
import sys
import threading
from collections.abc import Iterator
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

import pytest

from forge_hostworker.cli import main
from hostworker_helpers import docker_script, host_files, write_under

pytestmark = pytest.mark.skipif(
    sys.platform == "win32", reason="signals and shell scripts: the host worker runs on Linux"
)
JOB = "a" * 32


class Server(HTTPServer):
    """A Forge Web that has no job; at the first poll it ends this process's worker."""

    at_poll: list[str]  # the docker calls there were when the worker polled
    log: Path


class Handler(BaseHTTPRequestHandler):
    """Answers every request with nothing to do."""

    server: Server

    def do_POST(self) -> None:
        self.rfile.read(int(self.headers.get("Content-Length", 0)))
        if self.path == "/api/host/poll" and not self.server.at_poll:
            self.server.at_poll.extend([*lines(self.server.log), "polled"])
            os.kill(os.getpid(), signal.SIGTERM)
        body = b'{"job": null}'
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    do_GET = do_POST

    def log_message(self, format: str, *args: object) -> None:
        """Nothing on the terminal."""


def lines(log: Path) -> list[str]:
    """The docker calls so far."""
    return log.read_text(encoding="utf-8").splitlines() if log.exists() else []


@pytest.fixture
def server(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Iterator[Server]:
    monkeypatch.setenv("NO_PROXY", "127.0.0.1")
    monkeypatch.setenv("no_proxy", "127.0.0.1")
    made = Server(("127.0.0.1", 0), Handler)
    made.at_poll, made.log = [], tmp_path / "calls"
    thread = threading.Thread(target=made.serve_forever, daemon=True)
    thread.start()
    yield made
    made.shutdown()
    made.server_close()


def ready_data(tmp_path: Path) -> Path:
    """A data folder with a token and a key."""
    data = tmp_path / "data"
    assert main(["keygen", "--data", str(data)]) == 0
    (data / "token").write_text(f"fhw_{JOB}_x\n", encoding="utf-8")
    return data


def run(server: Server, tmp_path: Path, data: Path, docker: Path, *more: str) -> int:
    """The worker from its start to its stop at the first poll; the exit code."""
    return main(["run", "--server", f"http://127.0.0.1:{server.server_port}", "--data", str(data),
                 "--docker", str(docker), "--wg-config", str(tmp_path / "forge0.conf"),
                 *more])  # fmt: skip


def test_the_start_removes_what_cut_off_jobs_left(server: Server, tmp_path: Path) -> None:
    data = ready_data(tmp_path)
    gone = ["tmp/0123456789abcdef.env", "checks/abc123/x.py", f"drills/{JOB}/db.dump",
            f"android/{JOB}/gradlew", f"archives/{JOB}/backup.tar",
            f"outgoing/.{JOB}.fbk.7.part"]  # fmt: skip
    for name in (*gone, f"outgoing/{JOB}.fbk"):
        write_under(data / name, "x")
    listed = (
        "  'ps -aq --filter label=forge.job') echo c0ffee; echo decade ;;\n"
        "  'network ls -q --filter label=forge.job') echo 5eed; echo facade ;;\n"
    )
    assert run(server, tmp_path, data, docker_script(tmp_path, listed)) == 0
    assert [n for n in gone if (data / n).exists()] == []
    assert (data / "outgoing" / f"{JOB}.fbk").exists()  # a finished archive waits for its upload
    calls = server.at_poll  # all of it before the first job
    assert calls[-1] == "polled"
    found = calls.index("ps -aq --filter label=forge.job")
    removed = calls.index("rm -f c0ffee decade")
    assert found < removed < calls.index("network rm 5eed facade")  # an empty network only goes


def test_docker_trouble_at_the_start_does_not_stop_it(server: Server, tmp_path: Path) -> None:
    data = ready_data(tmp_path)
    fails = "  ps*|rm*|network*) echo 'Cannot connect to the Docker daemon' >&2; exit 1 ;;\n"
    write_under(data / "tmp" / "0123456789abcdef.env", "SECRET=x\n")
    assert run(server, tmp_path, data, docker_script(tmp_path, fails)) == 0
    assert server.at_poll[-1] == "polled" and "ps -aq --filter label=forge.job" in server.at_poll
    assert not (data / "tmp").exists()


STUB = "nameserver 127.0.0.53\n"  # systemd-resolved's, which no container reaches
ACTUAL = "nameserver 192.168.1.1\nnameserver 185.12.64.1\nnameserver 185.12.64.2\n"


@pytest.mark.parametrize(
    ("files", "given", "want"),
    [
        pytest.param([ACTUAL, None], ["1.1.1.1", "8.8.8.8", "1.1.1.1"], ["1.1.1.1", "8.8.8.8"],
                     id="--dns"),
        pytest.param([None, None], ["1.1.1.1", "8.8.8.8", "9.9.9.9"],
                     ["1.1.1.1", "8.8.8.8", "9.9.9.9"], id="three --dns"),
        pytest.param([ACTUAL, STUB], [], ["185.12.64.1", "185.12.64.2"], id="the first file"),
        pytest.param([None, ACTUAL], [], ["185.12.64.1", "185.12.64.2"], id="the second file"),
        pytest.param([None, STUB], [], ["9.9.9.9", "149.112.112.112"], id="none a container has"),
    ],
)  # fmt: skip
def test_the_start_writes_the_name_servers(
    server: Server,
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    files: list[str | None],
    given: list[str],
    want: list[str],
) -> None:
    host_files(tmp_path, monkeypatch, *files)
    data = ready_data(tmp_path)
    conf = data / "resolv.conf"
    conf.write_text("nameserver 10.0.0.1\n", encoding="utf-8")  # of an earlier start
    conf.chmod(0o600)
    options = [part for value in given for part in ("--dns", value)]
    assert run(server, tmp_path, data, docker_script(tmp_path), *options) == 0
    text = "".join(f"nameserver {address}\n" for address in want)
    assert conf.read_text(encoding="utf-8") == text + "options timeout:2 attempts:2\n"
    assert conf.stat().st_mode & 0o777 == 0o644  # the containers' user reads it


def test_the_name_servers_are_written_before_the_clean_up(server: Server, tmp_path: Path) -> None:
    """The docker program looks for the file when the clean-up asks it for the containers."""
    data, there = ready_data(tmp_path), tmp_path / "there"
    copies = f"  'ps -aq --filter label=forge.job') cp '{data / 'resolv.conf'}' '{there}' ;;\n"
    assert run(server, tmp_path, data, docker_script(tmp_path, copies), "--dns", "1.1.1.1") == 0
    assert there.read_text() == "nameserver 1.1.1.1\noptions timeout:2 attempts:2\n"


@pytest.mark.parametrize(
    ("given", "why"),
    [
        (["dns.example"], "not an IPv4 address"),
        ([""], "not an IPv4 address"),
        (["2620:fe::fe"], "not an IPv4 address"),
        (["9.9.9.9,1.1.1.1"], "not an IPv4 address"),
        (["127.0.0.53"], "private or reserved"),
        (["9.9.9.9", "192.168.1.1"], "private or reserved"),
        (["1.1.1.1", "8.8.8.8", "9.9.9.9", "1.0.0.1"], "at most 3 name servers"),
    ],
)
def test_a_wrong_name_server_stops_the_start(
    server: Server, tmp_path: Path, capsys: pytest.CaptureFixture[str], given: list[str], why: str
) -> None:
    data = ready_data(tmp_path)
    options = [part for value in given for part in ("--dns", value)]
    assert run(server, tmp_path, data, docker_script(tmp_path), *options) == 2
    said = capsys.readouterr().err
    assert said.startswith("error: ") and "--dns" in said and why in said
    assert server.at_poll == [] and not (data / "resolv.conf").exists()


def test_the_start_needs_the_name_servers_file(
    server: Server, tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    """Without it every build would fail."""
    data = ready_data(tmp_path)
    write_under(data / "resolv.conf" / "x" / "y", "in the way")
    assert run(server, tmp_path, data, docker_script(tmp_path)) == 2
    said = capsys.readouterr().err
    assert said.startswith("error: ") and "resolv.conf" in said and server.at_poll == []
