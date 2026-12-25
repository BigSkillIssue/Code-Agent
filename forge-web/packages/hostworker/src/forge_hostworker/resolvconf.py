"""The name servers of the containers. Inside gVisor nobody answers at 127.0.0.11, where Docker's
own networks point: every container that reaches the internet gets the worker's `resolv.conf`,
with servers the firewall lets it ask."""

from collections.abc import Sequence
from ipaddress import AddressValueError, IPv4Address, IPv4Network
from pathlib import Path

from forge_hostworker.files import write_whole
from forge_hostworker.firewall import PRIVATE

# systemd-resolved's list of the real servers comes first: /etc/resolv.conf names only itself then.
HOST_FILES = (Path("/run/systemd/resolve/resolv.conf"), Path("/etc/resolv.conf"))
MAX_SERVERS = 3  # a resolver reads no more
PUBLIC = ("9.9.9.9", "149.112.112.112")  # Quad9: the host names none a container can reach
CLOSED = [IPv4Network(network) for network in PRIVATE]


def name_servers(given: Sequence[str] = (), files: Sequence[Path] | None = None) -> list[str]:
    """The servers for the containers: those given (`--dns`; a wrong one is a ValueError), else
    the usable ones of the host's first file that has any, else public ones."""
    if given:
        return checked(given)
    for path in HOST_FILES if files is None else files:
        try:
            text = path.read_bytes().decode("utf-8", errors="replace")
        except (OSError, ValueError):
            continue  # not every host has systemd-resolved
        if found := usable(text):
            return found
    return list(PUBLIC)


def checked(given: Sequence[str]) -> list[str]:
    """The addresses of `--dns`, each once."""
    servers: list[str] = []
    for text in given:
        address = ipv4(text)
        if address is None:
            raise ValueError(f"--dns: {text!r} is not an IPv4 address")
        if closed(address):
            raise ValueError(
                f"--dns: {text!r} is in a private or reserved network, which the firewall closes "
                "to the containers"
            )
        if str(address) not in servers:
            servers.append(str(address))
    if len(servers) > MAX_SERVERS:
        raise ValueError(f"--dns: at most {MAX_SERVERS} name servers")
    return servers


def usable(text: str) -> list[str]:
    """The first servers of a resolv.conf that a container can ask; the others (IPv6, systemd's
    127.0.0.53, a router at home) are passed over."""
    servers: list[str] = []
    for line in text.split("\n"):
        words = line.split()
        if len(words) < 2 or words[0] != "nameserver":
            continue
        address = ipv4(words[1])
        if address is not None and not closed(address) and str(address) not in servers:
            servers.append(str(address))
    return servers[:MAX_SERVERS]


def ipv4(text: str) -> IPv4Address | None:
    """The IPv4 address a text is, if it is one."""
    try:
        return IPv4Address(text)
    except AddressValueError:
        return None


def closed(address: IPv4Address) -> bool:
    """Whether the firewall keeps containers from this address."""
    return any(address in network for network in CLOSED)


def resolv_conf(data: Path) -> Path:
    """The file that the containers mount as their /etc/resolv.conf."""
    return data / "resolv.conf"


def write_resolv_conf(data: Path, servers: Sequence[str]) -> None:
    """Write the containers' resolv.conf; every container's user reads it (0644)."""
    lines = [f"nameserver {server}\n" for server in servers]
    lines.append("options timeout:2 attempts:2\n")  # the resolver's 5 s outlast many a request
    write_whole(resolv_conf(data), "".join(lines), mode=0o644)


def resolv_mount(conf: Path) -> list[str]:
    """The `docker run` arguments that give a container this resolv.conf. Unlike `-v`, `--mount`
    fails when the file is missing; `-v` would make a folder of it."""
    return ["--mount", f"type=bind,source={conf},target=/etc/resolv.conf,readonly"]
