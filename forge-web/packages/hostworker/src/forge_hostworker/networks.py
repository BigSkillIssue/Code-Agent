"""The networks: one per app and environment, the one that builds run on, and those of checks and
drills, which reach nothing.

Inside gVisor nobody answers for the containers' names, so an app gets its database's address. The
app's network keeps that one free: other containers get theirs from the network's upper half."""

import asyncio
from ipaddress import AddressValueError, IPv4Address, IPv4Network

from forge_hostworker.docker import Docker, DockerResult, HostError, docker_error
from forge_hostworker.firewall import APP_POOL, BUILD_NETWORK, BUILD_SUBNET
from forge_hostworker.throwaway import job_label

DATABASE_LABEL = "forge.database"  # on an app's network: its database's address
SUBNET_TRIES = 5  # when Docker says a subnet overlaps with one the worker cannot see
NOT_MADE = "the app's network could not be made"
SUBNETS = "{{range .IPAM.Config}}{{.Subnet}} {{end}}"


def network(app: str, environment: str) -> str:
    """The app's own network: its services and its database, nothing else."""
    return f"forge-{app}-{environment}"


class Networks:
    """Makes the host's networks, one at a time: two apps must not choose the same subnet."""

    def __init__(self, docker: Docker) -> None:
        self.docker = docker
        self.of_apps = asyncio.Lock()
        self.of_builds = asyncio.Lock()

    async def of_app(self, app: str, environment: str) -> str:
        """The app's network, made once; one that is there stays as it is, also one without
        a database's address."""
        name = network(app, environment)
        if (await self.docker("network", "inspect", name)).code != 0:
            async with self.of_apps:
                await self.make(app, name)
        return name

    async def make(self, app: str, name: str) -> None:
        """Make an app's network in the first free /24 of the apps' pool."""
        free = free_subnets(await self.taken())
        if not free:
            raise HostError(
                f"{NOT_MADE}: no /24 of {APP_POOL} is free",
                hint="remove networks nobody needs: `docker network ls`, `docker network rm`",
            )
        for subnet in free[:SUBNET_TRIES]:
            made = await self.docker(*create_args(subnet, app, name))
            if made.code == 0:
                return
            if "overlap" not in made.tail().lower():
                break
        raise docker_error(NOT_MADE, made)

    async def taken(self) -> list[IPv4Network]:
        """The subnets of Docker's networks. A network that is just gone makes the inspect fail,
        which prints the others all the same."""
        listed = await self.docker("network", "ls", "-q")
        if listed.code != 0:
            raise docker_error(NOT_MADE, listed)
        if not (ids := listed.out.split()):
            return []
        found = await self.docker("network", "inspect", "-f", SUBNETS, *ids)
        if found.code == 124:  # it took too long, and printed nothing
            raise docker_error(NOT_MADE, found)
        return [subnet for text in found.out.split() if (subnet := ipv4_subnet(text))]

    async def for_builds(self) -> None:
        """The network builds run on, in the subnet the firewall knows."""
        async with self.of_builds:
            if (await self.docker("network", "inspect", BUILD_NETWORK)).code == 0:
                return
            made = await self.docker(
                "network", "create", "--driver", "bridge", "--subnet", BUILD_SUBNET, BUILD_NETWORK
            )
            if made.code != 0:
                raise docker_error("the build network could not be made", made)


def ipv4_subnet(text: str) -> IPv4Network | None:
    """The IPv4 network a text is (None: an IPv6 one, say)."""
    try:
        return IPv4Network(text, strict=False)
    except ValueError:
        return None


def free_subnets(taken: list[IPv4Network]) -> list[IPv4Network]:
    """The /24s of the apps' pool that overlap none of these, in order."""
    return [
        subnet
        for subnet in IPv4Network(APP_POOL).subnets(new_prefix=24)
        if not any(subnet.overlaps(other) for other in taken)
    ]


def create_args(subnet: IPv4Network, app: str, name: str) -> list[str]:
    """`docker network create` of an app's network: .1 is the gateway, .2 the database."""
    return [
        "network", "create", "--driver", "bridge", "--subnet", str(subnet),
        "--ip-range", f"{subnet[128]}/25", "--label", f"forge.app={app}",
        "--label", f"{DATABASE_LABEL}={subnet[2]}", name,
    ]  # fmt: skip


async def internal_network(docker: Docker, job_id: str, app: str, name: str) -> None:
    """A check's or drill's network, which reaches nothing outside it."""
    made = await docker(
        "network", "create", "--internal", "--label", f"forge.app={app}", *job_label(job_id), name
    )
    if made.code != 0:
        raise docker_error("the check's network could not be made", made)


async def database_ip(docker: Docker, net: str) -> str:
    """The address the network keeps for its app's database ("": it is an older one)."""
    found = await docker(
        "network", "inspect", "-f", f'{{{{index .Labels "{DATABASE_LABEL}"}}}}', net
    )
    if found.code == 0 and not found.out.strip():
        return ""
    return usable_address(found, net)


async def running_ip(docker: Docker, net: str, container: str) -> str:
    """The address a running database has on the network."""
    return usable_address(await ask_address(docker, net, container), net)


async def ask_address(docker: Docker, net: str, container: str) -> DockerResult:
    """Ask Docker for a container's address on the network."""
    template = f'{{{{(index .NetworkSettings.Networks "{net}").IPAddress}}}}'
    return await docker("inspect", "-f", template, container)


def usable_address(answer: DockerResult, net: str) -> str:
    """The address docker answered with. Anything else is an error: with a URL without a host the
    app would talk to itself."""
    try:
        address = IPv4Address(answer.out.strip())
    except AddressValueError:
        address = IPv4Address(0)
    if answer.code != 0 or address.is_unspecified or address.is_loopback:
        raise HostError(f"the database has no usable address on the network {net}",
                        hint=f"see `docker network inspect {net}`")  # fmt: skip
    return str(address)
