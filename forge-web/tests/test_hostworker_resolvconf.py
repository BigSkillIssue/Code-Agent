"""The name servers of gVisor's containers (docs/umbau/py-round1.md, points 6, 7). Docker's own at
127.0.0.11 does not exist inside runsc, and the firewall closes private networks, so the worker
chooses public ones and writes a resolv.conf that the containers which reach the internet mount.

The new module is imported inside the tests: without it each one fails, not the whole file."""

import re
import sys
from collections.abc import Callable
from pathlib import Path
from types import ModuleType

import pytest

from docker_standin import RESOLV_CONF, FakeDocker, release_job, runner_for, value_of, values_of
from hostworker_helpers import (
    SHOP_NET,
    every_job,
    ok,
    released,
    source_of,
    write_under,
)

FALLBACK = ["9.9.9.9", "149.112.112.112"]


def resolvconf() -> ModuleType:
    """forge_hostworker.resolvconf: name_servers, resolv_conf and write_resolv_conf."""
    from forge_hostworker import resolvconf as module

    return module


@pytest.fixture
def host_file(tmp_path: Path) -> Callable[[str], Path]:
    """Writes one of the host's resolv.conf files; its path."""
    made: list[Path] = []

    def write(text: str) -> Path:
        path = tmp_path / f"host-{len(made)}.conf"
        path.write_bytes(text.encode("latin-1"))
        made.append(path)
        return path

    return write


@pytest.mark.parametrize(
    ("files", "want"),
    [
        pytest.param(["nameserver 1.1.1.1\n", "nameserver 8.8.8.8\n"], ["1.1.1.1"], id="first"),
        pytest.param([None, "nameserver 8.8.8.8\n"], ["8.8.8.8"], id="no systemd"),
        pytest.param(
            [None, "nameserver 127.0.0.53\noptions edns0 trust-ad\nsearch lan\n"],
            FALLBACK,
            id="only the stub",
        ),
        pytest.param(
            ["nameserver 192.168.178.1\n", "nameserver 127.0.0.53\n"], FALLBACK, id="only a router"
        ),
        pytest.param(
            ["nameserver 192.168.178.1\n", "nameserver 8.8.4.4\n"],
            ["8.8.4.4"],
            id="a router, then a public one below",
        ),
        pytest.param(
            [
                "nameserver 10.0.0.1\nnameserver 9.9.9.10\nnameserver 172.16.3.4\n"
                "nameserver 100.100.100.100\nnameserver 169.254.169.253\nnameserver 0.0.0.0\n"
                "nameserver 224.0.0.251\nnameserver 1.0.0.1\n"
            ],
            ["9.9.9.10", "1.0.0.1"],
            id="private ones between",
        ),
        pytest.param(
            [
                "nameserver 2620:fe::fe\nnameserver fe80::1%eth0\nnameserver ::1\n"
                "nameserver ::ffff:1.1.1.1\nnameserver 1.1.1.1\n"
            ],
            ["1.1.1.1"],
            id="IPv6",
        ),
        pytest.param(["nameserver 2620:fe::fe\n"], FALLBACK, id="only IPv6"),
        pytest.param(
            ["nameserver 1.1.1.1\nnameserver 1.1.1.1\nnameserver 8.8.8.8\n"],
            ["1.1.1.1", "8.8.8.8"],
            id="twice",
        ),
        pytest.param(
            ["nameserver 1.1.1.1\nnameserver 1.0.0.1\nnameserver 8.8.8.8\nnameserver 8.8.4.4\n"],
            ["1.1.1.1", "1.0.0.1", "8.8.8.8"],
            id="four",
        ),
        pytest.param(
            [
                "nameserver 10.0.0.1\nnameserver 1.1.1.1\nnameserver 1.1.1.1\n"
                "nameserver 1.0.0.1\nnameserver 8.8.8.8\n"
            ],
            ["1.1.1.1", "1.0.0.1", "8.8.8.8"],
            id="a private one does not count to the three",
        ),
        pytest.param(
            [
                "# nameserver 8.8.8.8\n; nameserver 8.8.4.4\r\n  nameserver\t1.1.1.1  \r\n"
                "nameserver 1.0.0.1 # second\nnameserver"
            ],
            ["1.1.1.1", "1.0.0.1"],
            id="written by hand",
        ),
        pytest.param(
            [
                "nameserver\nnameserver dns.example\nnameserver 1.1.1\nnameserver 01.1.1.1\n"
                "nameservers 8.8.8.8\noptions nameserver 8.8.8.8\nnameserver 1.1.1.1:53\n\x00\xff"
            ],
            FALLBACK,
            id="nonsense",
        ),
        pytest.param(["", ""], FALLBACK, id="empty"),
        pytest.param([None, None], FALLBACK, id="no file"),
        pytest.param([], FALLBACK, id="no file asked"),
    ],
)
def test_the_hosts_name_servers_are_taken_where_public(
    tmp_path: Path, host_file: Callable[[str], Path], files: list[str | None], want: list[str]
) -> None:
    paths = [tmp_path / "missing" if text is None else host_file(text) for text in files]
    assert resolvconf().name_servers((), paths) == want


def test_the_hosts_files_are_systemds_and_etcs() -> None:
    assert [str(p) for p in resolvconf().HOST_FILES] == [
        "/run/systemd/resolve/resolv.conf",
        "/etc/resolv.conf",
    ]


@pytest.mark.skipif(sys.platform == "win32", reason="links need rights on Windows")
def test_the_hosts_file_may_be_a_link(tmp_path: Path, host_file: Callable[[str], Path]) -> None:
    """/etc/resolv.conf is one on most hosts. What cannot be read is passed over."""
    names = resolvconf().name_servers
    link, dangling, loop = (tmp_path / name for name in ("link", "dangling", "loop"))
    link.symlink_to(host_file("nameserver 1.1.1.1\n"))
    dangling.symlink_to(tmp_path / "nowhere")
    loop.symlink_to(loop)
    assert names((), [link]) == ["1.1.1.1"]
    after = host_file("nameserver 8.8.8.8\n")
    assert names((), [dangling, loop, tmp_path, after]) == ["8.8.8.8"]


def test_given_name_servers_win(host_file: Callable[[str], Path]) -> None:
    file = host_file("nameserver 1.1.1.1\n")
    for given, want in (
        (["9.9.9.10"], ["9.9.9.10"]),
        (["8.8.8.8", "8.8.4.4", "1.0.0.1"], ["8.8.8.8", "8.8.4.4", "1.0.0.1"]),
        (["8.8.8.8", "8.8.8.8"], ["8.8.8.8"]),
    ):
        assert resolvconf().name_servers(given, [file]) == want


NO_IPV4 = "not an IPv4 address"
CLOSED = "in a private or reserved network, which the firewall closes to the containers"


@pytest.mark.parametrize(
    ("value", "why"),
    [
        *((v, NO_IPV4) for v in (
            "", "dns.example", "9.9.9.9:53", "9.9.9.9/32", " 9.9.9.9", "9.9.9",
            "9.9.9.9\noptions attempts:9", "9.9.9.9 8.8.8.8", "09.9.9.9", "2620:fe::fe",
            "::ffff:9.9.9.9")),
        *((v, CLOSED) for v in (
            "10.0.0.1", "172.31.255.255", "192.168.178.1", "100.64.0.1", "127.0.0.53",
            "169.254.169.254", "224.0.0.251", "0.0.0.0")),
    ],
)  # fmt: skip
def test_a_wrong_name_server_is_refused_with_a_reason(
    host_file: Callable[[str], Path], value: str, why: str
) -> None:
    names, file = resolvconf().name_servers, host_file("nameserver 1.1.1.1\n")
    for given in ([value], ["9.9.9.9", value]):
        with pytest.raises(ValueError, match=re.escape(why)) as refused:
            names(given, [file])
        assert "--dns" in str(refused.value) and "\n" not in str(refused.value)


def test_more_than_three_name_servers_are_refused() -> None:
    names = resolvconf().name_servers
    with pytest.raises(ValueError, match=r"^--dns: at most 3 name servers$"):
        names(["1.1.1.1", "1.0.0.1", "8.8.8.8", "8.8.4.4"], [])


def test_the_resolv_conf_is_written_whole(tmp_path: Path) -> None:
    module = resolvconf()
    path = tmp_path / "resolv.conf"
    assert module.resolv_conf(tmp_path) == path
    for servers in (FALLBACK, ["9.9.9.9"]):  # the second write replaces the first
        module.write_resolv_conf(tmp_path, servers)
        lines = "".join(f"nameserver {server}\n" for server in servers)
        assert path.read_bytes() == f"{lines}options timeout:2 attempts:2\n".encode()
        if sys.platform != "win32":  # the containers' user is another one
            assert path.stat().st_mode & 0o777 == 0o644
    assert list(tmp_path.iterdir()) == [path]


@pytest.mark.skipif(sys.platform == "win32", reason="links need rights on Windows")
def test_the_resolv_conf_replaces_what_is_there(tmp_path: Path) -> None:
    write = resolvconf().write_resolv_conf
    data, victim = tmp_path / "data", tmp_path / "victim"
    data.mkdir()
    victim.write_text("keep", encoding="utf-8")
    path = data / "resolv.conf"
    path.symlink_to(victim)
    write(data, ["9.9.9.9"])
    assert path.is_file() and not path.is_symlink()  # a file instead of the link, not through it
    assert path.read_text(encoding="utf-8") == RESOLV_CONF
    assert victim.read_text(encoding="utf-8") == "keep"

    blocked = tmp_path / "blocked"
    write_under(blocked / "resolv.conf" / "x", "in the way")
    with pytest.raises(OSError):
        write(blocked, ["9.9.9.9"])
    assert [p.name for p in blocked.iterdir()] == ["resolv.conf"]
    with pytest.raises(OSError):
        write(tmp_path / "none", ["9.9.9.9"])
    assert not (tmp_path / "none").exists()


async def test_only_containers_that_reach_the_internet_get_name_servers(tmp_path: Path) -> None:
    """Every job of an app: gVisor's containers on the build network or the app's own have the
    mount, right after their network, and no others; the database asks for no names."""
    docker = FakeDocker()
    runner = runner_for(tmp_path, docker)
    results = await every_job(tmp_path, runner)
    assert [k for k, r in results.items() if not ok(r)] == ["android"], results
    path = runner.data_dir / "resolv.conf"
    want = f"type=bind,source={path},target=/etc/resolv.conf,readonly"
    seen = {"open": 0, "closed": 0, "database": 0}
    for run in docker.runs():
        net = value_of(run, "--network")
        database = "forge.role=database" in run
        reaches = net in ("forge-build", SHOP_NET) and not database
        assert values_of(run, "--mount") == ([want] if reaches else []), run
        if reaches:
            at = run.index("--network")
            assert run[at + 2] == "--mount", run
        assert not [a for a in run if a.startswith("--dns")], run  # only changes 127.0.0.11's
        closed = net == "none" or net.startswith(("forge-check-", "forge-drill-"))
        seen["closed" if closed else "open" if reaches else "database"] += 1
    # 2 builds twice (check, migrate), a migration, 2 services and Android's build; 3 steps, 2
    # databases, chown and tar without the internet; the app's database.
    assert seen["open"] == 8 and seen["closed"] >= 7 and seen["database"] == 1, seen


async def test_a_missing_resolv_conf_stops_the_build(tmp_path: Path) -> None:
    """`--mount` says so, where `-v` would make a folder of it and the build would find no name."""
    docker = FakeDocker()
    runner = runner_for(tmp_path, docker)
    (runner.data_dir / "resolv.conf").unlink()
    result = await runner.run(release_job(), source_of(tmp_path, "1"), {})
    assert not result.ok and result.error == "the build of api failed"
    assert "bind source path does not exist" in result.log_tail


async def test_the_clean_up_keeps_the_resolv_conf(tmp_path: Path) -> None:
    runner, _ = await released(tmp_path, 1)
    await runner.clean_up()
    assert (runner.data_dir / "resolv.conf").read_text(encoding="utf-8") == RESOLV_CONF
