"""Test vectors for the host's firewall and WireGuard files: the input of `iptables-restore` and
the text of `forge0.conf`, byte for byte as the product writes them (`export_contracts.py`).
"""

import base64
import hashlib
from typing import Any

from export_common import prose

from forge_hostworker import firewall
from forge_hostworker.mesh import node_config
from forge_hostworker.mesh_wire import FORGE_WEB_IP, MeshPeer, MeshRule, MeshView


def key32(seed: str) -> str:
    """A fake base64 key of 32 bytes, the same helper as the tests'."""
    return base64.b64encode(hashlib.sha256(seed.encode()).digest()).decode()


def firewall_vectors() -> dict[str, Any]:
    """firewall.json: the scripts of the apps' chains and of the mesh chain."""
    allows: list[tuple[str, ...]] = [(), ("10.1.2.3",), ("10.1.2.3", "192.168.7.0/24")]
    rules = [
        MeshRule(source="10.90.0.2", protocol="tcp", port_from=5432, port_to=5532),
        MeshRule(source=FORGE_WEB_IP, protocol="tcp", port_from=11434, port_to=11434),
        MeshRule(source="10.90.0.254", protocol="udp", port_from=1, port_to=65535),
    ]
    return {
        "how": prose(
            "restore_script(allow) and mesh_restore_script(rules) are the standard input of",
            "`iptables-restore --noflush`, line by line and in this order.",
        ),
        "restore": [
            {"allow": list(allow), "script": firewall.restore_script(allow)} for allow in allows
        ],
        "mesh": [
            {"rules": [r.model_dump() for r in some], "script": firewall.mesh_restore_script(some)}
            for some in ([], rules[:1], rules)
        ],
    }


def wg_quick_vectors() -> dict[str, Any]:
    """wg_quick.json: a node's forge0.conf for its view."""

    def peer(label: str, address: str, **more: Any) -> MeshPeer:
        return MeshPeer(label=label, public_key=key32(label), allowed_ip=f"{address}/32", **more)

    views = [
        ("no peers", MeshView(address="10.90.0.254")),
        ("Forge Web without an endpoint, a node with one",
         MeshView(address="10.90.0.3", peers=[
             peer("forge-web", FORGE_WEB_IP),
             peer("a1b2", "10.90.0.2", endpoint="198.51.100.4:51820")])),
        ("a host name, an IPv6 endpoint, no keepalive and another one",
         MeshView(address="10.90.0.5", peers=[
             peer("db-1", "10.90.0.6", endpoint="node.example.com:51820", keepalive_s=0),
             peer("db-2", "10.90.0.7", endpoint="[2001:db8::1]:51821", keepalive_s=60)])),
    ]  # fmt: skip
    private = key32("node-private")
    return {
        "how": prose(
            "node_config(view, private_key) is the whole text of /etc/wireguard/forge0.conf.",
            "The private key is fake.",
        ),
        "private_key": private,
        "cases": [
            {"why": why, "view": view.model_dump(), "text": node_config(view, private)}
            for why, view in views
        ],
    }


def documents() -> dict[str, Any]:
    """The host network's files of `contracts/vectors/`."""
    return {
        "vectors/firewall.json": firewall_vectors(),
        "vectors/wg_quick.json": wg_quick_vectors(),
    }
