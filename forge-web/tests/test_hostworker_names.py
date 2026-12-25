"""Doctor's check of names under gVisor (docs/umbau/py-round1.md, point 9): a container with every
flag an app gets, on the build network and with the worker's resolv.conf, looks a public name up.
It is asked only where the checks before it say that such a container can run at all."""

import asyncio
import sys
import tempfile
from collections.abc import Callable
from pathlib import Path

import pytest

from docker_standin import RESOLV_CONF, FakeDocker, value_of
from forge_hostworker.cli import main
from forge_hostworker.docker import DockerResult, hardened
from forge_hostworker.doctor import TEST_IMAGE, Check, doctor, report
from hostworker_helpers import answers, docker_fails, docker_script, host_files, write_under
from test_host_edge import Caddy

on_linux = pytest.mark.skipif(
    sys.platform == "win32", reason="the fake docker is a shell script; the worker runs on Linux"
)
BEFORE = ["gVisor", "user namespaces", "worker user", "sandbox", "build network"]


def looks_up(args: list[str]) -> bool:
    """The container that looks a name up."""
    return (args[0] == "run" and value_of(args, "--network") == "forge-build"
            and "pypi.org" in " ".join(args))  # fmt: skip


async def ready_docker() -> FakeDocker:
    """Docker as on a host that is ready."""
    docker = FakeDocker(userns=True)
    await docker("network", "create", "--subnet", "10.89.0.0/24", "forge-build")
    docker.calls.clear()
    return docker


async def asked(docker: FakeDocker, data: Path) -> list[Check]:
    """Docker's checks of doctor (those before the firewall's)."""
    data.mkdir(exist_ok=True)
    (data / "resolv.conf").write_text(RESOLV_CONF, encoding="utf-8")
    checks = await doctor(docker, data, transport=Caddy().transport(), run=lambda argv, stdin: 0,
                          root=True, min_free_gb=0)  # fmt: skip
    names = [c.name for c in checks]
    return checks[: names.index("firewall")]


async def test_doctor_looks_a_name_up_under_gvisor(tmp_path: Path) -> None:
    docker = await ready_docker()
    checks = await asked(docker, tmp_path / "data")
    assert [c.name for c in checks] == [*BEFORE, "names"] and all(c.ok for c in checks), report(
        checks
    )
    assert checks[-1].detail == "a gVisor container finds pypi.org"
    mount = f"type=bind,source={tmp_path / 'data' / 'resolv.conf'},target=/etc/resolv.conf,readonly"
    want = ["run", "--rm", *hardened("1000:1000"), "--read-only", "--network", "forge-build",
            "--mount", mount, "--pids-limit", "64", "--memory", "64m", TEST_IMAGE]  # fmt: skip
    last = docker.runs()[-1]
    # The command is the image's own; which one is the implementation's choice, with pypi.org in it.
    assert last[: len(want)] == want and len(last) > len(want) and looks_up(last)


LONG = "ß" * 400 + "can't resolve 'pypi.org'"


@pytest.mark.parametrize(
    ("answer", "why"),
    [
        pytest.param(DockerResult(1, "", LONG), "can't resolve 'pypi.org'", id="not found"),
        pytest.param(
            DockerResult(124, "", "docker run took longer than 300s"),
            "docker run took longer than ",
            id="it hangs",
        ),
        pytest.param(docker_fails(), "too many open files", id="no docker any more"),
    ],
)
async def test_doctor_says_what_to_do_without_names(
    tmp_path: Path, answer: DockerResult | OSError, why: str
) -> None:
    docker = await ready_docker()
    docker.hook = answers(looks_up, answer)
    checks = await asked(docker, tmp_path / "data")
    assert [c.name for c in checks] == [*BEFORE, "names"] and all(c.ok for c in checks[:-1])
    names = checks[-1]
    assert not names.ok and names.detail.startswith("a gVisor container does not find pypi.org: ")
    assert why in names.detail and len(names.detail) <= 400
    assert "--dns" in names.fix and "firewall" in names.fix


async def test_the_look_up_does_not_take_for_ever(tmp_path: Path) -> None:
    docker, limits = await ready_docker(), []

    class Timed:
        """The stand-in, with the time each look-up has."""

        async def __call__(
            self, *args: str, timeout: float = 600, out: Path | None = None
        ) -> DockerResult:
            limits.extend([timeout] if looks_up(list(args)) else [])
            return await docker(*args, timeout=timeout, out=out)

    await asyncio.wait_for(asked(Timed(), tmp_path / "data"), 30)  # type: ignore[arg-type]
    assert len(limits) == 1 and 0 < limits[0] <= 300


def other_subnet(docker: FakeDocker) -> None:
    """forge-build is there, but where the firewall does not know it."""
    docker.add_network("forge-build", None, "172.18.0.0/16")


@pytest.mark.parametrize(
    "prepare",
    [
        pytest.param(lambda d: setattr(d, "runtimes", ("runc",)), id="no gVisor"),
        pytest.param(lambda d: d.fail.add(TEST_IMAGE), id="the sandbox fails"),
        pytest.param(lambda d: d.networks.pop("forge-build"), id="no build network"),
        pytest.param(other_subnet, id="another build subnet"),
    ],
)
async def test_names_are_asked_only_where_the_rest_works(
    tmp_path: Path, prepare: Callable[[FakeDocker], object]
) -> None:
    ready = await ready_docker()  # the same host asks for names while nothing is wrong
    assert [c.name for c in await asked(ready, tmp_path / "data")][-1] == "names"
    docker = await ready_docker()
    prepare(docker)
    checks = await asked(docker, tmp_path / "data")
    assert "names" not in [c.name for c in checks] and not all(c.ok for c in checks)
    assert not [c for c in docker.runs() if looks_up(c)]


async def test_names_are_asked_without_userns_remap_too(tmp_path: Path) -> None:
    docker = await ready_docker()
    docker.userns = False
    checks = {c.name: c.ok for c in await asked(docker, tmp_path / "data")}
    assert checks.pop("user namespaces") is False
    assert checks == dict.fromkeys(["gVisor", "worker user", "sandbox", "build network"], True) | {
        "names": True
    }


# The command -------------------------------------------------------------------------------


def looking_docker(tmp_path: Path) -> Path:
    """A docker whose look-up copies the resolv.conf it was given to `seen`."""
    look = '  *target=/etc/resolv.conf*) file="${*#*source=}"; '
    return docker_script(tmp_path, look + f"cat \"${{file%%,*}}\" > '{tmp_path / 'seen'}' ;;\n")


@on_linux
def test_the_command_looks_up_with_the_file_of_run(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    data = tmp_path / "data"
    write_under(data / "resolv.conf", RESOLV_CONF)
    main(["doctor", "--data", str(data), "--docker", str(looking_docker(tmp_path))])
    assert "ok   names: a gVisor container finds pypi.org\n" in capsys.readouterr().out
    assert (tmp_path / "seen").read_text() == RESOLV_CONF
    assert f"source={data / 'resolv.conf'}," in (tmp_path / "calls").read_text()


@on_linux
@pytest.mark.parametrize("folder", ["there", "missing"])
def test_the_command_needs_no_run_before_it(
    tmp_path: Path,
    capsys: pytest.CaptureFixture[str],
    monkeypatch: pytest.MonkeyPatch,
    folder: str,
) -> None:
    """node.sh asks doctor before the first `run`: it looks up with what `run` without --dns
    would write, in a file it takes away again (doctor changes nothing)."""
    host_files(tmp_path, monkeypatch, "nameserver 185.12.64.1\n", None)
    data, temp = tmp_path / "data", tmp_path / "temp"
    temp.mkdir()
    monkeypatch.setattr(tempfile, "tempdir", str(temp))
    if folder == "there":
        data.mkdir()
    main(["doctor", "--data", str(data), "--docker", str(looking_docker(tmp_path))])
    assert "ok   names: a gVisor container finds pypi.org\n" in capsys.readouterr().out
    written = "nameserver 185.12.64.1\noptions timeout:2 attempts:2\n"
    assert (tmp_path / "seen").read_text() == written
    assert data.exists() == (folder == "there") and not (data / "resolv.conf").exists()
    assert list(temp.iterdir()) == []
