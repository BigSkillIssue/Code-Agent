"""The networks and addresses of the stand-in Docker (docker_standin.py), as the real daemon's.

Every network has a subnet of its own (one that overlaps is refused; without --subnet it gets the
next /24 of deploy/host/daemon.json's pool), labels, and its running containers have addresses of
it: the one of --ip, or the lowest free one of its --ip-range. A stopped container gives its
address back and gets one anew when it starts, so without --ip it may be another."""

import json
from collections.abc import Mapping
from dataclasses import dataclass, field
from ipaddress import IPv4Address, IPv4Network, IPv6Network, ip_network
from itertools import pairwise
from typing import Any

from docker_templates import StringMap, TemplateError, render
from forge_hostworker.docker import DockerResult

POOL = IPv4Network("10.88.0.0/16")  # default-address-pools of deploy/host/daemon.json
DAEMON = "Error response from daemon: "
# to a --subnet of which another network has a part
POOL_SAYS_NO = f"{DAEMON}invalid pool request: Pool overlaps with other one on this address space"
Subnet = IPv4Network | IPv6Network


@dataclass
class Network:
    """One network; `pooled`: Docker chose the subnet, and such a network takes no --ip."""

    name: str
    subnets: list[Subnet] = field(default_factory=list)  # none for host and none
    ip_range: Subnet | None = None  # --ip-range, else the subnet
    labels: dict[str, str] = field(default_factory=dict)
    internal: bool = False
    pooled: bool = False

    @property
    def id(self) -> str:
        return f"net-{self.name}"

    def gateway(self) -> str:
        """What the network keeps for the host: the subnet's .1, or the range's first."""
        if not self.subnets or self.ip_range is None:
            return ""
        first = self.ip_range.network_address
        return str(first + 1 if self.ip_range == self.subnets[0] else first)

    def view(self) -> dict[str, Any]:
        """What `docker network inspect` shows."""
        ranged = self.ip_range if self.ip_range not in self.subnets else None
        config = [
            {"Subnet": str(s), "IPRange": str(ranged or ""), "Gateway": self.gateway()}
            for s in self.subnets
        ]
        return {"Name": self.name, "Id": self.id, "ID": self.id, "Driver": "bridge",
                "Internal": self.internal, "IPAM": {"Driver": "default", "Config": config},
                "Labels": StringMap(self.labels)}  # fmt: skip


def built_in() -> dict[str, Network]:
    """The networks every Docker has; bridge has the subnet of daemon.json's bip."""
    bridge = ip_network("10.87.0.0/24")
    return {"bridge": Network("bridge", [bridge], bridge, pooled=True),
            "host": Network("host"), "none": Network("none")}  # fmt: skip


def value_of(args: list[str], flag: str) -> str:
    """The argument after a flag ("" without the flag)."""
    return args[args.index(flag) + 1] if flag in args else ""


def values_of(args: list[str], flag: str) -> list[str]:
    """The arguments after each use of a flag."""
    return [a for before, a in pairwise(args) if before == flag]


def labels_of(args: list[str]) -> dict[str, str]:
    """The --label values of a call."""
    pairs = (label.partition("=") for label in values_of(args, "--label"))
    return {key: value for key, _, value in pairs}


def operands(args: list[str]) -> tuple[list[str], str]:
    """The names among an inspect's or rm's arguments, and the value of -f or --format."""
    names, template, rest = [], "", list(args)
    while rest:
        arg = rest.pop(0)
        if arg in ("-f", "--format") and rest and ("{{" in rest[0] or rest[0] == "json"):
            template = rest.pop(0)
        elif arg.startswith("--format="):
            template = arg.removeprefix("--format=")
        elif not arg.startswith("-"):
            names.append(arg)
    return names, "{{json .}}" if template == "json" else template


def printed(found: list[Any], template: str, missing: list[str]) -> DockerResult:
    """The things found, a line each with a template and else as JSON; what is missing goes to
    stderr and makes the exit code 1, but does not keep the others back."""
    if not template:
        lines, code = [json.dumps(found, indent=4)], 0
    else:
        lines, code = [], 0
        for thing in found:
            try:
                lines.append(render(template, thing))
            except TemplateError as error:
                missing, code = [*missing, str(error)], error.code
    out = "".join(f"{line}\n" for line in lines)
    return DockerResult(code or int(bool(missing)), out, "\n".join(missing))


def container_view(name: str, container: dict[str, Any]) -> dict[str, Any]:
    """What `docker inspect` shows of a container."""
    net, running = container.get("network", ""), container["running"]
    address = container.get("address", "") if running else ""
    return {
        "Name": f"/{name}",
        "State": {"Running": running, "Status": "running" if running else "exited"},
        "Config": {"Labels": StringMap(container["labels"])},
        "NetworkSettings": {"Networks": {net: {"IPAddress": address}} if net else {}},
    }


class DockerNetworks:
    """The stand-in's `docker network` and `docker inspect`."""

    containers: dict[str, dict[str, Any]]

    def __init__(self) -> None:
        self.networks: dict[str, Network] = built_in()

    def add_network(
        self, name: str, labels: Mapping[str, str] | None = None, *subnets: str
    ) -> None:
        """A network something else made: it takes an --ip only with the label forge.database
        (without it, it is one the worker made before it chose the subnets itself)."""
        nets = [ip_network(s) for s in subnets]
        self.networks[name] = Network(name, nets, nets[0] if nets else None, dict(labels or {}),
                                      pooled="forge.database" not in (labels or {}))  # fmt: skip

    def address_of(self, name: str) -> str:
        """The container's address on its network ("" when it does not run)."""
        found = self.containers.get(name)
        return found.get("address", "") if found and found["running"] else ""

    def taken(self, network: str, address: str) -> bool:
        """Whether a running container of the network has the address."""
        return any(c["running"] and c.get("network") == network and c.get("address") == address
                   for c in self.containers.values())  # fmt: skip

    def join(self, container: dict[str, Any]) -> str:
        """Give the container its address on its network, or say as the daemon why not."""
        name = container.get("network", "")
        if not name:
            return ""
        net = self.networks.get(name)
        if net is None:
            return f"{DAEMON}network {name} not found"
        if not net.subnets or net.ip_range is None:
            return ""
        if fixed := container.get("fixed", ""):
            wrong = self.refuses(net, fixed)
            container["address"] = "" if wrong else fixed
            return wrong
        address = IPv4Address(net.gateway()) + 1
        while address in net.ip_range:
            if not self.taken(name, str(address)):
                container["address"] = str(address)
                return ""
            address += 1
        return f"{DAEMON}no available IPv4 addresses on this network's address pools: {name}"

    def refuses(self, net: Network, fixed: str) -> str:
        """Why the network does not take this --ip ("" when it does)."""
        settings = f"{DAEMON}invalid config for network {net.name}: invalid endpoint settings:\n"
        try:
            address = IPv4Address(fixed)
        except ValueError:
            return f"invalid IPv4 address: {fixed}"
        if net.pooled:
            return (f"{settings}user specified IP address is supported only when connecting to "
                    "networks with user configured subnets")  # fmt: skip
        if address not in net.subnets[0]:
            return f"{settings}no configured subnet or ip-range contain the IP address {fixed}"
        if self.taken(net.name, fixed):
            return f"{DAEMON}failed to set up container networking: Address already in use"
        return ""

    def find_network(self, name: str) -> Network | None:
        """A network by its name or id."""
        return next((n for n in self.networks.values() if name in (n.name, n.id)), None)

    def do_network(self, args: list[str]) -> DockerResult:
        if args[0] == "create":
            return self.create_network(args)
        if args[0] == "ls":
            return self.list_networks(args)
        names, template = operands(args[1:])
        if args[0] == "rm":
            return self.remove_networks(names)
        found = [(name, self.find_network(name)) for name in names]
        missing = [f"{DAEMON}network {name} not found" for name, net in found if net is None]
        return printed([net.view() for _, net in found if net], template, missing)

    def create_network(self, args: list[str]) -> DockerResult:
        name, asked, ranged = args[-1], value_of(args, "--subnet"), value_of(args, "--ip-range")
        if name in self.networks:  # as the real daemon: names are used once
            return DockerResult(1, "", f"{DAEMON}network with name {name} already exists")
        subnet = ip_network(asked) if asked else self.next_of_pool()
        if subnet is None:
            return DockerResult(1, "", f"{DAEMON}could not find an available, non-overlapping "
                                "IPv4 address pool among the defaults")  # fmt: skip
        if self.overlaps(subnet):
            return DockerResult(1, "", POOL_SAYS_NO)
        ip_range = ip_network(ranged) if ranged else subnet
        if not (isinstance(ip_range, IPv4Network) and isinstance(subnet, IPv4Network)
                and ip_range.subnet_of(subnet)):  # fmt: skip
            return DockerResult(1, "", f"no matching subnet for range {ranged}")
        self.networks[name] = Network(name, [subnet], ip_range, labels_of(args),
                                      "--internal" in args, not asked)  # fmt: skip
        return DockerResult(0, f"net-{name}", "")

    def overlaps(self, subnet: Subnet) -> bool:
        """Whether a network has a part of the subnet."""
        return any(have.version == subnet.version and have.overlaps(subnet)
                   for net in self.networks.values() for have in net.subnets)  # fmt: skip

    def next_of_pool(self) -> IPv4Network | None:
        """The first free /24 of Docker's own pool."""
        return next((s for s in POOL.subnets(new_prefix=24) if not self.overlaps(s)), None)

    def remove_networks(self, names: list[str]) -> DockerResult:
        """Remove every one that can go, as the real `network rm`."""
        wrong = []
        for name in names:
            net = self.find_network(name)
            if net is None:
                wrong.append(f"{DAEMON}network {name} not found")
            elif any(c["running"] and c.get("network") == net.name
                     for c in self.containers.values()):  # fmt: skip
                wrong.append(f"{DAEMON}error while removing network: network {net.name} has "
                             "active endpoints")  # fmt: skip
            else:
                del self.networks[net.name]
        return DockerResult(int(bool(wrong)), "", "\n".join(wrong))

    def list_networks(self, args: list[str]) -> DockerResult:
        found = []
        for name, net in sorted(self.networks.items()):
            wanted = [f.partition("=")[::2] for f in values_of(args, "--filter")]
            if all(self.fits(net, kind, value) for kind, value in wanted):
                found.append(net.view() | {"Name": name, "Label": lambda k, n=net: n.labels.get(
                    k, "")})  # fmt: skip
        template = value_of(args, "--format")
        if "-q" in args or "--quiet" in args:
            template = "{{.ID}}"
        if not template:
            raise AssertionError("the stand-in lists networks only with -q or --format")
        if template in ("json", "{{json .}}"):
            rows = [json.dumps({k: n[k] for k in ("ID", "Name", "Driver")}) for n in found]
            return DockerResult(0, "".join(f"{row}\n" for row in rows), "")
        return printed(found, template, [])

    def fits(self, net: Network, kind: str, value: str) -> bool:
        """Whether the network passes one --filter."""
        if kind == "name":
            return value in net.name
        if kind != "label":
            raise AssertionError(f"the stand-in has no filter {kind}")
        key, eq, wanted = value.partition("=")
        return key in net.labels and (not eq or net.labels[key] == wanted)

    def do_inspect(self, args: list[str]) -> DockerResult:
        names, template = operands(args)
        found = [container_view(n, self.containers[n]) for n in names if n in self.containers]
        missing = [f"{DAEMON}No such container: {n}" for n in names if n not in self.containers]
        return printed(found, template, missing)

    def do_container(self, args: list[str]) -> DockerResult:
        return self.do_inspect(args[1:])  # `container inspect` is the only one asked
