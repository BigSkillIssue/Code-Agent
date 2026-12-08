"""Examples of the worker wire models (host, Windows, devices), made with the Python models.

    uv run python scripts/export_wire_examples.py           # = export_contracts.py (writes all)
    uv run python scripts/export_wire_examples.py --check   # fail if contracts/ is stale

`contracts/examples/<group>/<Model>.json` holds, per model, `valid` examples (`input` as a worker
or the server may send it, `dump` = what Python makes of it, `model_dump(mode="json")`, defaults
filled in) and `invalid` ones (`input` that Python refuses, with `why`). The first valid example
names every field; the Go port (forge-web/go/wire) reads these files, so the Go types are checked
against Python's own output and Python's own refusals, not against hand-written expectations.
"""

import json
import sys
from collections.abc import Callable
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).resolve().parent))

from export_schemas import models_of
from export_wire_host import (
    JOB,
    PROJECT,
    Case,
    Cases,
    b64,
    but,
    host_jobs,
    host_others,
    host_plans,
    key32,
)
from pydantic import BaseModel, ValidationError

PEER = {
    "label": "a1b2",
    "public_key": key32("a1b2"),
    "allowed_ip": "10.90.0.2/32",
    "endpoint": "198.51.100.4:51820",
    "keepalive_s": 0,
}
RULE = {"source": "10.90.0.2", "protocol": "tcp", "port_from": 1, "port_to": 65535}
GROUPS: dict[str, str] = {  # group -> the module whose models the examples are checked with
    "host": "forge_hostworker.wire forge_hostworker.mesh_wire forge_hostworker.blob_wire",
    "windows": "forge_winworker.wire",
    "devices": "forge_hostworker.device_wire",
}


def host_mesh() -> Cases:
    """MeshPeer, MeshRule, MeshView (test_mesh.py)."""
    forge_web = {
        "label": "forge-web",
        "public_key": key32("forge-web"),
        "allowed_ip": "10.90.0.1/32",
    }
    view = {
        "revision": 3,
        "address": "10.90.0.3",
        "peers": [forge_web, PEER],
        "rules": [
            RULE,
            {"source": "10.90.0.1", "protocol": "udp", "port_from": 5432, "port_to": 5432},
        ],
    }
    return {
        "MeshPeer": (
            [("all fields", PEER), ("defaults", forge_web)],
            [
                ("label with a line break", but(PEER, label="x\nPostUp = rm -rf /")),
                ("label Forge Web", but(PEER, label="Forge Web")),
                ("short key", but(PEER, public_key="short")),
                ("key with a line break", but(PEER, public_key=key32("a1b2") + "\n")),
                ("outside the network", but(PEER, allowed_ip="10.91.0.2/32")),
                ("a whole network", but(PEER, allowed_ip="10.90.0.0/24")),
                ("the network address", but(PEER, allowed_ip="10.90.0.0/32")),
                ("the broadcast address", but(PEER, allowed_ip="10.90.0.255/32")),
                ("a leading zero", but(PEER, allowed_ip="10.90.0.07/32")),
                ("endpoint with a line break", but(PEER, endpoint="evil.example.com\n:51820")),
                ("endpoint without port", but(PEER, endpoint="203.0.113.4")),
                ("keepalive over 3600", but(PEER, keepalive_s=3601)),
                ("an unknown field", but(PEER, x=1)),
            ],
        ),
        "MeshRule": (
            [
                ("all fields", RULE),
                ("from Forge Web", but(RULE, source="10.90.0.1", port_from=443, port_to=443)),
            ],
            [
                ("from after to", but(RULE, port_from=6000, port_to=5000)),
                ("a source outside", but(RULE, source="192.168.1.2")),
                ("protocol icmp", but(RULE, protocol="icmp")),
                ("port 0", but(RULE, port_from=0)),
                ("port 65536", but(RULE, port_to=65536)),
                ("an unknown field", but(RULE, x=1)),
            ],
        ),
        "MeshView": (
            [("all fields", view), ("defaults: not in the network", {})],
            [
                (f"address {a}", {"address": a})
                for a in ("10.89.0.2", "10.90.0.1", "10.90.0.0", "300.1.1.1", "10.90.0.2/24")
            ]
            + [
                ("an unknown field", {"x": 1}),
                ("revision negative", {"revision": -1}),
                ("a peer with an unknown field", {"peers": [but(PEER, x=1)]}),
                ("a rule with an unknown field", {"rules": [but(RULE, x=1)]}),
            ],
        ),
    }


def windows() -> Cases:
    """The Windows worker's models (params_fit has no Python test of its own)."""
    build = {"version": "1.2.3", "platform": "arm64", "title": "Shop", "pack": False}
    pack = {"version": "1.2.3", "platform": "x64", "title": "Shop", "pack_id": "ShopApp"}
    offer = {
        "id": JOB,
        "kind": "build",
        "project": PROJECT,
        "build": build,
        "pack": None,
        "timeout_s": 3600,
    }
    result = {
        "ok": True,
        "error": "",
        "hint": "",
        "tests_passed": 12,
        "tests_failed": 0,
        "pack_id": "ShopApp",
        "signed": True,
        "size": 10_000_000,
        "log_tail": "ok\n",
        "seconds": 98.5,
    }
    return {
        "BuildParams": (
            [("all fields", build), ("defaults", {"version": "0.1.0", "title": "Shop’s app"})],
            [
                ("version 1.2", but(build, version="1.2")),
                ("version part over 5 digits", but(build, version="123456.1.1")),
                ("title with a quote", but(build, title='a "b"')),
                ("empty title", but(build, title="")),
                ("title with a tab", but(build, title="a\tb")),
                ("title over 100", but(build, title="t" * 101)),
                ("platform x86", but(build, platform="x86")),
                ("pack is null", but(build, pack=None)),
            ],
        ),
        "PackParams": (
            [("all fields", pack), ("defaults", but(pack, platform=...))],
            [
                ("pack_id starts with a digit", but(pack, pack_id="1App")),
                ("pack_id with a dash", but(pack, pack_id="a-b")),
            ],
        ),
        "JobOffer": (
            [
                ("all fields", offer),
                ("a build job, pack left out", but(offer, pack=...)),
                ("a pack job", but(offer, kind="pack", build=..., pack=pack)),
            ],
            [
                ("a build job without build parameters", but(offer, build=None)),
                ("a build job with pack parameters", but(offer, pack=pack)),
                ("a pack job with build parameters", but(offer, kind="pack", pack=pack)),
                ("a pack job without pack parameters", but(offer, kind="pack", build=None)),
                ("project too short", but(offer, project="abc")),
                ("timeout 0", but(offer, timeout_s=0)),
                ("timeout over 6 h", but(offer, timeout_s=21601)),
                ("kind sign", but(offer, kind="sign")),
            ],
        ),
        "PollRequest": (
            [
                ("all fields", {"free_slots": 2, "version": "0.9.1"}),
                ("defaults", {"free_slots": 1}),
            ],
            [
                ("no free slot", {"free_slots": 0}),
                ("9 free slots", {"free_slots": 9}),
                ("version is null", {"free_slots": 1, "version": None}),
            ],
        ),
        "PollAnswer": (
            [("all fields", {"job": offer}), ("defaults", {})],
            [("a job without parameters", {"job": but(offer, build=None)})],
        ),
        "JobResult": (
            [("all fields", result), ("defaults", {"ok": False})],
            [
                ("pack_id starts with a digit", but(result, pack_id="1App")),
                ("tests_failed negative", but(result, tests_failed=-1)),
                ("size negative", but(result, size=-1)),
                ("error is null", but(result, error=None)),
            ],
        ),
    }


def devices() -> Cases:
    """The device session's models (one text in both workers)."""
    offer = {
        "id": JOB,
        "platform": "android",
        "project": PROJECT,
        "app": "shop",
        "package": "com.example.shop",
        "build_image": "forge/gradle:8",
        "device_image": "forge/emulator:35",
        "start_timeout_s": 7200,
        "max_s": 14400,
    }
    action = {
        "seq": 1,
        "kind": "swipe",
        "x": 0,
        "y": 20000,
        "target": "OK",
        "text": "hi",
        "submit": True,
        "direction": "up",
        "key": "back",
    }
    answer = {
        "seq": 3,
        "ok": True,
        "text": "done",
        "image_b64": b64(b"\xff\xd8 jpeg"),
        "media_type": "image/jpeg",
        "width": 1080,
        "height": 20000,
        "error": "",
        "hint": "",
    }
    return {
        "DeviceOffer": (
            [
                ("all fields", offer),
                ("defaults", {"id": JOB, "platform": "windows", "project": PROJECT}),
            ],
            [
                ("platform ios", but(offer, platform="ios")),
                ("project upper case", but(offer, project=PROJECT.upper())),
                ("package without a dot", but(offer, package="shop")),
                ("app starts with a dash", but(offer, app="-x")),
                ("start timeout 0", but(offer, start_timeout_s=0)),
                ("start timeout over 2 h", but(offer, start_timeout_s=7201)),
                ("session over 4 h", but(offer, max_s=14401)),
            ],
        ),
        "DevicePoll": (
            [("all fields", {"session": offer}), ("defaults", {})],
            [("a session without project", {"session": but(offer, project=...)})],
        ),
        "DeviceAction": (
            [
                ("all fields", action),
                ("defaults", {"seq": 1, "kind": "screenshot"}),
                ("5000 characters", {"seq": 2, "kind": "type", "text": "é" * 5000}),
            ],
            [
                ("seq 0", but(action, seq=0)),
                ("kind drag", but(action, kind="drag")),
                ("x over 20000", but(action, x=20001)),
                ("y negative", but(action, y=-1)),
                ("text over 5000", but(action, text="é" * 5001)),
                ("direction diagonal", but(action, direction="diagonal")),
                ("key power", but(action, key="power")),
                ("target over 500", but(action, target="t" * 501)),
                ("text is null", but(action, text=None)),
            ],
        ),
        "DeviceNext": (
            [
                ("all fields", {"action": action, "ended": False}),
                ("defaults", {}),
                ("ended", {"ended": True}),
            ],
            [("an action without kind", {"action": but(action, kind=...)})],
        ),
        "DeviceAnswer": (
            [("all fields", answer), ("defaults: the app started", {"seq": 0, "ok": True})],
            [
                ("seq negative", but(answer, seq=-1)),
                ("media type gif", but(answer, media_type="image/gif")),
                ("width over 20000", but(answer, width=20001)),
                ("error over 2000", but(answer, error="e" * 2001)),
                ("width is null", but(answer, width=None)),
            ],
        ),
    }


SECTIONS: dict[str, list[Callable[[], Cases]]] = {
    "host": [host_plans, host_jobs, host_others, host_mesh],
    "windows": [windows],
    "devices": [devices],
}


def models(group: str) -> dict[str, type[BaseModel]]:
    """The wire models of a group, by name."""
    found: dict[str, type[BaseModel]] = {}
    for module in GROUPS[group].split():
        found.update(models_of(module))
    return found


def accepted(cls: type[BaseModel], data: dict[str, Any]) -> dict[str, Any] | None:
    """Python's dump of the input read as JSON (as it arrives on the wire), None if refused."""
    try:
        return cls.model_validate_json(json.dumps(data)).model_dump(mode="json")
    except ValidationError:
        return None


def example_file(
    group: str, name: str, cls: type[BaseModel], cases: tuple[list[Case], list[Case]]
) -> dict[str, Any]:
    """One model's examples; stops the export when Python disagrees with a case."""
    valid, invalid = [], []
    for why, data in cases[0]:
        dump = accepted(cls, data)
        if dump is None:
            raise SystemExit(f"{group}/{name}: valid example {why!r} is refused")
        valid.append({"why": why, "input": data, "dump": dump})
    for why, data in cases[1]:
        if accepted(cls, data) is not None:
            raise SystemExit(f"{group}/{name}: invalid example {why!r} is accepted")
        invalid.append({"why": why, "input": data})
    return {"model": name, "source": f"{cls.__module__}:{name}", "valid": valid, "invalid": invalid}


def documents() -> dict[str, Any]:
    """`examples/<group>/<Model>.json` for every wire model of the worker groups."""
    out: dict[str, Any] = {}
    for group, sections in SECTIONS.items():
        known = models(group)
        cases: Cases = {}
        for section in sections:
            cases.update(section())
        if set(cases) != set(known):
            raise SystemExit(f"{group}: examples for {sorted(cases)}, models {sorted(known)}")
        for name, cls in known.items():
            out[f"examples/{group}/{name}.json"] = example_file(group, name, cls, cases[name])
    return out


if __name__ == "__main__":
    import export_contracts  # writes every contract file at once (write_all deletes the others)

    raise SystemExit(export_contracts.main(sys.argv[1:]))
