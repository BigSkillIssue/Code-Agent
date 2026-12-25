"""`node.sh` with both host workers (UW09a): which one a node gets, the link the service starts, the
way there and back, and a Go program that takes the old one's place only with the right checksum.

The script runs for real here, on a made-up server (`node_standin.py`)."""

import hashlib
import os
import re
import shutil
import stat
import sys
from pathlib import Path

import pytest

from forge_web.hosting.install import render_node_script
from node_standin import (
    BASE,
    CODE,
    DATA,
    GO_FILES,
    GO_PROGRAM,
    LINK,
    PYTHON_PROGRAM,
    SUMS,
    UNIT,
    NodeHost,
)

pytestmark = pytest.mark.skipif(
    sys.platform != "linux" or shutil.which("bash") is None,
    reason="node.sh is for Linux servers (GNU install, ln and mv)",
)
WEB = Path(__file__).resolve().parents[1]
PROGRAMS = {"python": PYTHON_PROGRAM, "go": GO_PROGRAM}
FIRST = ("--code", CODE, "--roles", "apps")
OLD_UNIT = """[Service]
ExecStartPre=/opt/forge-host/bin/forge-host-worker firewall --apply
ExecStart=/opt/forge-host/bin/forge-host-worker run --server ${FORGE_SERVER}
"""


@pytest.fixture
def node(tmp_path: Path) -> NodeHost:
    """An Ubuntu 24.04 server; Forge Web offers build 1 of both workers."""
    host = NodeHost(tmp_path)
    host.serve("1")
    return host


def joined(host: NodeHost, worker: str) -> dict[str, tuple[int, str]]:
    """The server after its first run with this worker; its files."""
    done = host.run(*FIRST, "--worker", worker)
    assert done.returncode == 0, done.stderr
    return host.tree()


def restarts(host: NodeHost) -> int:
    """How often the last run restarted the worker's service."""
    return host.calls("systemctl").count("systemctl restart forge-host-worker")


def service_calls(host: NodeHost) -> list[str]:
    """What the last run did to the worker's service: enable, restart, stop, …"""
    return [call for call in host.calls("systemctl") if "forge-host-worker" in call]


# -- a new node ------------------------------------------------------------------------------


@pytest.mark.parametrize("system", ["ubuntu:24.04", "debian:12"])
@pytest.mark.parametrize("worker", ["python", "go"])
def test_a_new_node_runs_the_chosen_worker(tmp_path: Path, worker: str, system: str) -> None:
    node = NodeHost(tmp_path, system)
    node.serve("1")
    joined(node, worker)
    assert node.link() == PROGRAMS[worker]
    assert node.path(LINK).read_text().startswith(f"#!/bin/sh\n# {worker} worker, build 1")
    unit = (WEB / "deploy" / "host" / "forge-host-worker.service").read_text(encoding="utf-8")
    assert node.read(UNIT) == unit[unit.index("[Unit]") :]
    # The installer runs the new program by its own path: the link comes last, for the service.
    program = PROGRAMS[worker]
    assert node.calls("python", "go") == [
        f"{worker} {program} join --server {BASE} --code {CODE} --data {DATA}",
        f"{worker} {program} firewall --apply",
        f"{worker} {program} doctor --data {DATA}",
    ]
    steps = node.link_at()
    assert {name: steps[name] for name in ("join", "firewall", "doctor", "restart")} == {
        "join": "", "firewall": "", "doctor": "", "restart": program,
    }  # fmt: skip
    assert restarts(node) == 1
    assert stat.S_IMODE(node.path(DATA).stat().st_mode) == 0o700
    assert list(node.tmp.iterdir()) == []  # nothing is left in /tmp


def test_the_go_worker_needs_no_python(tmp_path: Path) -> None:
    for system in ("ubuntu:24.04", "debian:12"):
        node = NodeHost(tmp_path / system.partition(":")[0], system)
        node.serve("1")
        joined(node, "go")
        assert node.calls("python3", "uv", "pip") == []
        asked = "\n".join(node.calls("dpkg", "apt-get", "curl"))
        assert "python3" not in asked and "astral" not in asked and ".whl" not in asked
        assert not node.path("/opt/forge-host/bin").exists()
        assert not node.path("/opt/forge-host-tools").exists()


def test_the_python_worker_downloads_no_go_program(node: NodeHost) -> None:
    joined(node, "python")
    downloads = " ".join(node.calls("curl"))
    assert f"{BASE}/install/forge_hostworker.whl" in downloads
    assert "/install/workers/" not in downloads
    assert not node.path("/opt/forge-host/go").exists()


# -- which worker ----------------------------------------------------------------------------


def test_without_the_switch_the_servers_setting_counts_and_without_that_python(
    tmp_path: Path,
) -> None:
    domain = "apps.example.net"
    cases = [
        (render_node_script(BASE, apps_domain=domain), (), "python"),
        (render_node_script(BASE, apps_domain=domain, worker="python"), (), "python"),
        (render_node_script(BASE, apps_domain=domain, worker="go"), (), "go"),
        (render_node_script(BASE, apps_domain=domain, worker="go"), ("--worker", "python"),
         "python"),
        (render_node_script(BASE, apps_domain=domain, worker="python"), ("--worker", "go"), "go"),
    ]  # fmt: skip
    for number, (script, switch, expected) in enumerate(cases):
        node = NodeHost(tmp_path / str(number))
        node.serve("1")
        done = node.run(*FIRST, *switch, script=script)
        assert done.returncode == 0, (number, done.stderr)
        assert node.link() == PROGRAMS[expected], number


@pytest.mark.parametrize("worker", ["Go", "rust", "python,go", "go;reboot", "$(id)", "go ", "--"])
def test_another_worker_is_refused_before_anything_changes(node: NodeHost, worker: str) -> None:
    before = node.tree()
    done = node.run(*FIRST, "--worker", worker)
    assert done.returncode != 0
    assert "forge node: the worker is python or go" in done.stderr
    assert node.calls() == [] and node.tree() == before


def test_the_switch_needs_a_value_and_the_help_names_it(node: NodeHost) -> None:
    for args in (("--worker",), ("--worker", ""), ("--sha256",)):
        done = node.run(*FIRST, *args)
        assert done.returncode != 0 and f"{args[0]} needs a value" in done.stderr, args
    shown = node.run("--help")
    assert shown.returncode == 0
    assert "--worker python|go" in shown.stdout and "--sha256 HEX" in shown.stdout


def test_a_setting_that_is_no_worker_never_becomes_a_command(node: NodeHost) -> None:
    with pytest.raises(ValueError, match="python or go"):
        render_node_script(BASE, worker="go; reboot")
    line = "WORKER_DEFAULT=go\n"
    script = render_node_script(BASE, apps_domain="apps.example.net", worker="go")
    assert line in script
    done = node.run(*FIRST, script=script.replace(line, "WORKER_DEFAULT=rust\n"))
    assert done.returncode != 0 and "the worker is python or go" in done.stderr
    assert node.calls() == []


# -- a node that is there already ------------------------------------------------------------


def set_up_before_uw09a(node: NodeHost) -> None:
    """A node of an older Forge Web: the service starts the program in the venv, without a link."""
    node.write(UNIT, OLD_UNIT)
    node.write(PYTHON_PROGRAM, node.worker("python", "0"), 0o755)
    node.write("/opt/forge-host/bin/python", "#!/bin/sh\n", 0o755)
    shutil.copy(node.bin / "pip-standin", node.path("/opt/forge-host/bin/pip"))
    node.write(f"{DATA}/token", "fhw_0123456789abcdef_old\n", 0o600)


@pytest.mark.parametrize("worker", ["python", "go"])
def test_an_older_service_is_rewritten_to_start_the_link(node: NodeHost, worker: str) -> None:
    set_up_before_uw09a(node)
    done = node.run("--roles", "apps", "--worker", worker)
    assert done.returncode == 0, done.stderr
    started = re.findall(r"^Exec\w+=(\S+)", node.read(UNIT), re.M)
    assert started == [LINK, LINK]
    assert node.link() == PROGRAMS[worker]
    calls = node.calls("systemctl")
    assert calls.index("systemctl daemon-reload") < calls.index(
        "systemctl restart forge-host-worker"
    )
    assert node.read(f"{DATA}/token") == "fhw_0123456789abcdef_old\n"


def test_python_to_go_and_back_changes_only_the_link(node: NodeHost) -> None:
    python = joined(node, "python")
    node.write(f"{DATA}/apps/shop-production/state.json", '{"live": 3}\n', 0o600)
    with_app = node.tree()
    assert "var/lib/forge-host/token" in python

    def changed(before: dict[str, tuple[int, str]]) -> set[str]:
        after = node.tree()
        return {name for name in before | after if before.get(name) != after.get(name)}

    assert node.run("--roles", "apps", "--worker", "go").returncode == 0
    assert node.link() == GO_PROGRAM
    go_files = {"opt/forge-host/go", GO_PROGRAM.lstrip("/")}
    assert changed(with_app) == {LINK.lstrip("/"), *go_files}
    assert not [call for call in node.calls("go", "python") if " join " in call]
    # Back again, with the join command from the admin page: the node keeps its keys and token.
    assert node.run(*FIRST, "--worker", "python").returncode == 0
    assert node.link() == PYTHON_PROGRAM
    assert changed(with_app) == go_files
    assert not [call for call in node.calls("go", "python") if " join " in call]
    assert restarts(node) == 1


@pytest.mark.parametrize("worker", ["python", "go"])
def test_the_same_run_twice_changes_nothing(node: NodeHost, worker: str) -> None:
    first = joined(node, worker)
    again = node.run(*FIRST, "--worker", worker)
    assert again.returncode == 0, again.stderr
    assert node.tree() == first
    assert "systemctl restart docker" not in node.calls("systemctl")


@pytest.mark.parametrize("worker", ["python", "go"])
def test_running_it_again_brings_the_newest_program(node: NodeHost, worker: str) -> None:
    joined(node, worker)
    node.serve("2")
    assert node.run("--worker", worker).returncode == 0
    assert f"# {worker} worker, build 2" in node.path(LINK).read_text()
    assert restarts(node) == 1


# -- the Go program --------------------------------------------------------------------------


@pytest.mark.parametrize("machine", ["x86_64", "aarch64"])
def test_the_program_for_this_machine_is_downloaded_over_https(
    tmp_path: Path, machine: str
) -> None:
    node = NodeHost(tmp_path, machine=machine)
    node.serve("1")
    joined(node, "go")
    name = GO_FILES[machine]
    assert node.path(GO_PROGRAM).read_bytes() == node.go_file(machine).read_bytes()
    downloads = [call for call in node.calls("curl") if "/install/workers/" in call]
    assert sorted(call.rsplit("/", 1)[1].split()[0] for call in downloads) == ["SHA256SUMS", name]
    for call in downloads:  # a redirect to http:// is refused too
        assert "--proto =https" in call, call


@pytest.mark.parametrize("worker", ["python", "go"])
@pytest.mark.parametrize("machine", ["i686", "armv7l", "riscv64"])
def test_other_machines_are_refused_before_anything_changes(
    tmp_path: Path, machine: str, worker: str
) -> None:
    node = NodeHost(tmp_path, machine=machine)
    node.serve("1")
    before = node.tree()
    done = node.run(*FIRST, "--worker", worker)
    assert done.returncode != 0
    assert f"only x86-64 and ARM64 are supported, this is {machine}" in done.stderr
    assert node.calls() == [] and node.tree() == before


def break_download(node: NodeHost, how: str) -> None:
    """Forge Web's next build of the Go worker (build 2), which must not be installed."""
    node.serve("2")
    program, sums = node.go_file(), node.web / SUMS
    name, right = program.name, hashlib.sha256(program.read_bytes()).hexdigest()
    if how == "wrong checksum":
        sums.write_text(f"{'0' * 64}  {name}\n")
    elif how == "no checksums":
        sums.unlink()
    elif how == "empty checksums":
        sums.write_text("")
    elif how == "checksum of another file only":
        sums.write_text(f"{right}  {name}.old\n{right}  old-{name}\n")
    elif how == "checksums are a page":
        sums.write_text("<!doctype html><title>Forge</title>\n")
    elif how == "no program":  # also what Forge Web answers when the file is a link
        program.unlink()
    elif how == "the connection breaks":
        program.with_name(name + ".cut").touch()
    elif how == "cut off without an error":
        program.write_bytes(program.read_bytes()[:-20])
    else:
        assert how == "the checksums break off"
        sums.with_name(sums.name + ".cut").touch()


BROKEN = [
    "wrong checksum", "no checksums", "empty checksums", "checksum of another file only",
    "checksums are a page", "no program", "the connection breaks", "cut off without an error",
    "the checksums break off",
]  # fmt: skip


@pytest.mark.parametrize("before", ["python", "go"])
@pytest.mark.parametrize("how", BROKEN)
def test_a_broken_download_leaves_the_old_worker_running(
    node: NodeHost, how: str, before: str
) -> None:
    old = joined(node, before)
    break_download(node, how)
    done = node.run("--worker", "go")
    assert done.returncode != 0
    assert "forge node:" in done.stderr
    tree = node.tree()
    tree.pop("opt/forge-host/go") if before == "python" and "opt/forge-host/go" in tree else None
    assert tree == old  # the program, the link and the service, and no half file next to them
    assert node.calls("go", "python") == [] and restarts(node) == 0
    assert list(node.tmp.iterdir()) == []


def test_a_new_node_keeps_its_join_code_when_the_download_fails(node: NodeHost) -> None:
    break_download(node, "wrong checksum")
    done = node.run(*FIRST, "--worker", "go")
    assert done.returncode != 0
    assert "checksum" in done.stderr and node.go_file().name in done.stderr
    assert node.link() is None and not node.path(GO_PROGRAM).exists()
    assert not node.path(f"{DATA}/token").exists() and not node.path(UNIT).exists()
    assert node.calls("go") == []


@pytest.mark.parametrize("linked", [GO_PROGRAM, "/opt/forge-host/go"])
def test_a_link_in_the_programs_place_is_refused(node: NodeHost, linked: str) -> None:
    """Writing through a link would replace a file somewhere else, as root."""
    joined(node, "go")
    elsewhere = node.path("/srv/elsewhere")
    elsewhere.parent.mkdir()
    node.path(linked).rename(elsewhere)
    node.path(linked).symlink_to(elsewhere)
    before = node.tree()
    node.serve("2")
    done = node.run("--worker", "go")
    assert done.returncode != 0
    assert "is a link" in done.stderr
    assert node.tree() == before and restarts(node) == 0


def test_an_own_checksum_goes_before_the_servers(node: NodeHost) -> None:
    joined(node, "python")
    right = hashlib.sha256(node.go_file().read_bytes()).hexdigest()
    before = node.tree()
    wrong = node.run("--worker", "go", "--sha256", "0" * 64)  # the server's own would be right
    assert wrong.returncode != 0 and "checksum" in wrong.stderr
    assert node.link() == PYTHON_PROGRAM and restarts(node) == 0
    assert not node.path(GO_PROGRAM).exists()
    assert node.read(UNIT) == before[UNIT.lstrip("/")][1].replace(str(node.root), "")
    (node.web / SUMS).write_text(f"{'0' * 64}  {node.go_file().name}\n")
    # PowerShell and some release pages write the digits in capitals.
    for value in (right, right.upper()):
        done = node.run("--worker", "go", "--sha256", value)
        assert done.returncode == 0, done.stderr
        assert node.link() == GO_PROGRAM
    (node.web / SUMS).unlink()
    assert node.run("--worker", "go", "--sha256", right).returncode == 0


def test_an_own_checksum_that_cannot_count_is_refused_first(node: NodeHost) -> None:
    before = node.tree()
    for value in ("abc", "0" * 63, "0" * 65, "g" * 64, "0" * 63 + "*", f"{'0' * 64}  x"):
        done = node.run(*FIRST, "--worker", "go", "--sha256", value)
        assert done.returncode != 0 and "--sha256 is 64 hex digits" in done.stderr, value
    for switch in (("--worker", "python"), ()):  # the wheel has no checksum to compare
        done = node.run(*FIRST, *switch, "--sha256", "0" * 64)
        assert done.returncode != 0 and "--sha256 is for --worker go" in done.stderr
    assert node.calls() == [] and node.tree() == before


def test_the_program_is_replaced_in_one_step(node: NodeHost, tmp_path: Path) -> None:
    joined(node, "go")
    old = tmp_path / "old-program"
    os.link(node.path(GO_PROGRAM), old)  # the file a running worker still has open
    node.serve("2")
    assert node.run("--worker", "go").returncode == 0
    assert "# go worker, build 1" in old.read_text()  # never written into
    assert not old.samefile(node.path(GO_PROGRAM))
    assert "# go worker, build 2" in node.path(GO_PROGRAM).read_text()
    moves = [call.split() for call in node.calls("mv") if call.endswith(" " + GO_PROGRAM)]
    # From the same file system: a move from /tmp could be a copy, cut off half-way.
    assert len(moves) == 1 and moves[0][-2].startswith("/opt/forge-host/"), node.calls("mv")


@pytest.mark.parametrize("umask", ["000", "022", "077"])
def test_the_program_belongs_to_root_and_only_root_writes_it(node: NodeHost, umask: str) -> None:
    done = node.run(*FIRST, "--worker", "go", umask=umask)
    assert done.returncode == 0, done.stderr
    program, folder = node.path(GO_PROGRAM).stat(), node.path("/opt/forge-host/go").stat()
    assert stat.S_IMODE(program.st_mode) == stat.S_IMODE(folder.st_mode) == 0o755
    assert (program.st_uid, folder.st_uid) == (os.geteuid(), os.geteuid())


# -- a step fails after the download: the link moves last ---------------------------------------


@pytest.mark.parametrize(("before", "after"), [("python", "go"), ("go", "python")])
def test_when_the_firewall_fails_the_old_worker_stays(
    node: NodeHost, before: str, after: str
) -> None:
    joined(node, before)
    unit = node.read(UNIT)
    failed = node.run("--worker", after, FAKE_FIREWALL_EXIT="2")
    assert failed.returncode != 0
    assert f"{after} {PROGRAMS[after]} firewall --apply" in node.calls(after)  # it got that far
    assert node.link() == PROGRAMS[before] and node.read(UNIT) == unit
    assert service_calls(node) == []
    # The same command again, once the cause is gone.
    assert node.run("--worker", after).returncode == 0
    assert node.link() == PROGRAMS[after] and restarts(node) == 1
    steps = node.link_at()
    assert steps["firewall"] == steps["doctor"] == PROGRAMS[before]
    assert steps["restart"] == PROGRAMS[after]


@pytest.mark.parametrize("worker", ["python", "go"])
def test_when_the_firewall_fails_an_older_service_still_starts(node: NodeHost, worker: str) -> None:
    """There is no link yet: a service rewritten too early would not start after a reboot."""
    set_up_before_uw09a(node)
    failed = node.run("--roles", "apps", "--worker", worker, FAKE_FIREWALL_EXIT="2")
    assert failed.returncode != 0
    assert f"{worker} {PROGRAMS[worker]} firewall --apply" in node.calls(worker)
    assert node.path(UNIT).read_text() == OLD_UNIT and node.link() is None
    assert node.path(PYTHON_PROGRAM).is_file()
    assert service_calls(node) == []


@pytest.mark.parametrize(("before", "after"), [("python", "go"), ("go", "python")])
def test_when_join_fails_the_old_worker_stays(node: NodeHost, before: str, after: str) -> None:
    joined(node, before)
    node.path(f"{DATA}/token").unlink()  # the admin joins this node anew, with another worker
    unit = node.read(UNIT)
    failed = node.run(*FIRST, "--worker", after, FAKE_JOIN_EXIT="2")
    assert failed.returncode != 0
    assert [call.split()[2] for call in node.calls("go", "python")] == ["join"]
    assert node.link() == PROGRAMS[before] and node.read(UNIT) == unit
    assert service_calls(node) == []


@pytest.mark.parametrize("worker", ["python", "go"])
@pytest.mark.parametrize("step", ["join", "firewall"])
def test_a_first_install_that_fails_makes_no_link_and_no_service(
    node: NodeHost, step: str, worker: str
) -> None:
    failed = node.run(*FIRST, "--worker", worker, **{f"FAKE_{step.upper()}_EXIT": "2"})
    assert failed.returncode != 0
    assert node.calls(worker)[-1].split()[1:3] == [PROGRAMS[worker], step]
    assert node.link() is None and not node.path(LINK).exists()
    assert not node.path(UNIT).exists() and service_calls(node) == []
    assert list(node.tmp.iterdir()) == []
    joined(node, worker)  # the same command again finishes the installation
    assert node.link() == PROGRAMS[worker] and restarts(node) == 1


# -- the firewall, doctor and the dry run ------------------------------------------------------


@pytest.mark.parametrize("worker", ["python", "go"])
def test_the_firewall_is_loaded_before_the_service_starts(node: NodeHost, worker: str) -> None:
    joined(node, worker)
    calls = node.calls(worker, "systemctl")
    firewall = calls.index(f"{worker} {PROGRAMS[worker]} firewall --apply")
    assert firewall < calls.index("systemctl restart forge-host-worker")
    failed = node.run("--worker", worker, FAKE_FIREWALL_EXIT="2")
    assert failed.returncode != 0 and restarts(node) == 0  # set -e: no apps without the rules
    warned = node.run("--worker", worker, FAKE_DOCTOR_EXIT="1")
    assert warned.returncode == 0 and "doctor found problems" in warned.stderr
    storage = node.run("--roles", "storage", "--worker", worker)
    assert storage.returncode == 0, storage.stderr
    assert not [call for call in node.calls(worker) if "firewall" in call]


@pytest.mark.parametrize("worker", ["python", "go"])
def test_a_dry_run_prints_the_commands_and_changes_nothing(node: NodeHost, worker: str) -> None:
    before = node.tree()
    done = node.run(*FIRST, "--worker", worker, "--dry-run")
    assert done.returncode == 0, done.stderr
    assert node.tree() == before
    assert [call for call in node.calls() if not call.startswith("dpkg ")] == []
    out = done.stdout.replace(str(node.root), "")
    program = f"{BASE}/install/workers/{GO_FILES['x86_64']}"
    expected = {
        "python": [f"{BASE}/install/forge_hostworker.whl"],
        "go": [program, f"{BASE}/install/workers/SHA256SUMS"],
    }
    for name, texts in expected.items():
        for text in texts:
            assert (text in out) == (name == worker), text
    linked = [line for line in out.splitlines() if line.startswith("+ ") and line.endswith(LINK)]
    assert len(linked) == 1 and f" {PROGRAMS[worker]} " in linked[0], out
    firewall = f"+ {PROGRAMS[worker]} firewall --apply\n"
    assert firewall in out
    restart = "+ systemctl restart forge-host-worker\n"
    assert out.index(firewall) < out.index(linked[0]) < out.index(restart)
    assert f"ExecStart={LINK} run --server" in out
