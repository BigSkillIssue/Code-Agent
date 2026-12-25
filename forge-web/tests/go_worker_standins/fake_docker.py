"""A stand-in for `docker` that starts no containers.

It keeps containers, networks and volumes in docker.json. A detached service (one whose image runs
an app, with PORT in its --env-file) becomes a small HTTP server on a loopback address of its own,
so a health check over HTTP is a real one; `stop` ends that process and `start` makes a new one.
`control.json` steers it: {"broken": ["api"]} makes `docker run -d` of those services fail,
{"crashing": ["api"]} makes them end right after their start, and {"failing": ["pytest"]} makes
throwaway containers with that word in their command fail.
"""

import json
import os
import signal
import sys
import time
from pathlib import Path
from typing import Any

from common import load, locked, record, save

STATE = "docker.json"
RUNTIMES = {"runc": {}, "runsc": {}}
SECURITY = ["name=seccomp,profile=builtin", "name=cgroupns"]
STATS = {"CPUPerc": "12.50%", "MemUsage": "64MiB / 512MiB", "NetIO": "2MB / 3MB"}
VOLUME_SIZE = "5MB"
CRASH = "Traceback (most recent call last):\nKeyError: 'MAPS_KEY'\n"


class Refused(Exception):
    """Docker's own failure: printed to stderr, exit 1."""


def main(argv: list[str], folder: Path) -> int:
    """Answer one docker call."""
    record(folder, "docker", argv)
    handler = COMMANDS.get(argv[0] if argv else "")
    if handler is None:
        print(f"docker stand-in: unknown command {argv}", file=sys.stderr)
        return 64
    try:
        with locked(folder):
            state = load(folder, STATE) or new_state()
            out = handler(state, argv[1:], folder)
            save(folder, STATE, state)
    except Refused as error:
        print(error, file=sys.stderr)
        return 1
    sys.stdout.buffer.write(out if isinstance(out, bytes) else f"{out}\n".encode())
    return 0


def new_state() -> dict[str, Any]:
    """An empty Docker with a loopback network of its own."""
    first, second = os.urandom(2)
    prefix = f"127.{64 + first % 180}.{second}"
    return {"prefix": prefix, "next": 1, "containers": {}, "networks": {}, "volumes": {}}


def options(args: list[str], name: str) -> list[str]:
    """The values of a repeated option."""
    return [args[i + 1] for i, arg in enumerate(args[:-1]) if arg == name]


def pairs(items: list[str]) -> dict[str, str]:
    return dict(item.partition("=")[::2] for item in items)


def info(state: dict[str, Any], args: list[str], folder: Path) -> str:
    asked = options(args, "--format")
    if asked == ["{{json .Runtimes}}"]:
        return json.dumps(RUNTIMES)
    if asked == ["{{json .SecurityOptions}}"]:
        return json.dumps(SECURITY)
    raise Refused(f"docker stand-in: info {args}")


def network(state: dict[str, Any], args: list[str], folder: Path) -> str:
    known, name = state["networks"], args[-1]
    if args[0] == "ls":  # the names are the ids
        label = [text.removeprefix("label=") for text in options(args, "--filter")]
        return "\n".join(one for one in known if all(x in known[one]["labels"] for x in label))
    if args[0] == "create":
        if name in known:
            raise Refused(f"network with name {name} already exists")
        subnet = (options(args, "--subnet") or [f"172.20.{len(known)}.0/24"])[0]
        if any(subnet == made["subnet"] for made in known.values()):
            raise Refused("invalid pool request: Pool overlaps with other one")
        known[name] = {"labels": pairs(options(args, "--label")), "subnet": subnet}
        return name
    template = (options(args, "-f") or [""])[0]
    names = args[1 + 2 * bool(template) :] if args[1:2] == ["-f"] else args[1:2]
    for one in names:
        if one not in known:
            raise Refused(f"network {one} not found")
        if args[0] == "rm":
            del known[one]
    if "IPAM" in template:
        return "\n".join(known[one]["subnet"] for one in names)
    if template == '{{index .Labels "forge.database"}}':
        return str(known[name]["labels"].get("forge.database", ""))
    return "\n".join(names)


def volume(state: dict[str, Any], args: list[str], folder: Path) -> str:
    name = args[-1]
    if args[0] == "create":
        state["volumes"][name] = pairs(options(args, "--label"))
    elif args[0] == "rm":
        for one in args[1:]:
            state["volumes"].pop(one, None)
    elif name not in state["volumes"]:
        raise Refused(f"get {name}: no such volume")
    return name


def run(state: dict[str, Any], args: list[str], folder: Path) -> str:
    env = pairs([v for path in options(args, "--env-file")
                 for v in Path(path).read_text(encoding="utf-8").splitlines()])  # fmt: skip
    env |= pairs(options(args, "-e"))
    for name in options(args, "--network"):
        if name not in (*state["networks"], "none", "host"):
            raise Refused(f"network {name} not found")
    if "-d" not in args:
        return throwaway(args, folder)
    name = options(args, "--name")[0]
    if name in state["containers"]:
        raise Refused(f'Conflict. The container name "/{name}" is already in use')
    labels = pairs(options(args, "--label"))
    if labels.get("forge.service") in load(folder, "control.json").get("broken", []):
        raise Refused("OCI runtime create failed: the service does not start")
    for mounted in options(args, "-v"):
        source = mounted.split(":")[0]
        if not source.startswith("/"):
            state["volumes"].setdefault(source, {})
    # A service answers at a loopback address. Nobody connects to a database here, but workers
    # refuse a loopback address for one, as it would make the app talk to itself.
    prefix = state["prefix"] if "forge.service" in labels else "172.21.0"
    state["containers"][name] = {
        "labels": labels, "env": env, "running": False, "pid": 0,
        "ip": (options(args, "--ip") or [f"{prefix}.{state['next']}"])[0],
        "networks": options(args, "--network"),
    }  # fmt: skip
    state["next"] += 1
    launch(state, name, folder)
    return name


def throwaway(args: list[str], folder: Path) -> str:
    """A build, a test run or a migration: it only succeeds or fails."""
    if any(word in args for word in load(folder, "control.json").get("failing", [])):
        raise Refused("FAILED tests/test_auth.py::test_sign_in - 1 failed")
    return "done"


def launch(state: dict[str, Any], name: str, folder: Path) -> None:
    """The container runs; a service with a port answers HTTP at its address."""
    found = state["containers"][name]
    found["running"] = True
    if "forge.service" not in found["labels"]:
        return  # a database: `pg_isready` and `pg_dump` are all anybody asks of it
    labels, address = found["labels"], (found["ip"], int(found["env"]["PORT"]))
    if labels["forge.service"] in load(folder, "control.json").get("crashing", []):
        (folder / f"{name}.log").write_text(CRASH, encoding="utf-8")
        found["running"] = False
        return
    from fake_service import listen  # slow to import, and most calls start nothing

    about = json.dumps({"container": name, "release": labels["forge.release"]}).encode()
    server = listen(address, about)  # it listens before `docker run` returns
    found["pid"] = os.fork()
    if found["pid"]:
        server.server_close()
        return
    os.setsid()  # the daemon's child, not the caller's
    out = os.open(folder / f"{name}.log", os.O_WRONLY | os.O_CREAT | os.O_APPEND, 0o600)
    for stream in (1, 2):
        os.dup2(out, stream)
    os.dup2(os.open(os.devnull, os.O_RDONLY), 0)
    os.write(1, f"{name} answers on port {address[1]}\n".encode())
    server.serve_forever()


def halt(found: dict[str, Any]) -> None:
    """End a container's process and wait until its port is free."""
    pid, found["running"], found["pid"] = found["pid"], False, 0
    if pid:
        try:
            os.kill(pid, signal.SIGKILL)
        except ProcessLookupError:
            return
        while alive(pid):
            time.sleep(0.005)


def alive(pid: int) -> bool:
    """Whether the process runs (an ended one nobody waited for does not)."""
    try:
        stat = Path(f"/proc/{pid}/stat").read_text(encoding="utf-8")
    except OSError:
        return False
    return stat.rpartition(")")[2].split()[0] not in ("Z", "X")


def change(state: dict[str, Any], args: list[str], folder: Path, how: str) -> str:
    names = [arg for arg in args if not arg.startswith("-")]
    for name in names:
        found = state["containers"].get(name)
        if found is None:
            if how == "rm" and "-f" in args:
                continue
            raise Refused(f"No such container: {name}")
        if how == "start":
            if not found["running"]:
                launch(state, name, folder)
            continue
        halt(found)
        if how == "rm":
            del state["containers"][name]
    return "\n".join(names)


def inspect(state: dict[str, Any], args: list[str], folder: Path) -> str:
    words = args[1:] if args[0] == "inspect" else args  # `container inspect` and `inspect`
    template, name = options(words, "-f")[0], words[-1]
    found = state["containers"].get(name)
    if found is None:
        raise Refused(f"No such container: {name}")
    if template == "{{.State.Running}}":
        return "true" if found["running"] else "false"
    nets = [f'{{{{(index .NetworkSettings.Networks "{net}").IPAddress}}}}'
            for net in found["networks"]]  # fmt: skip
    if template not in nets:
        raise Refused(f"docker stand-in: inspect {template}")
    return str(found["ip"]) if found["running"] else ""


def execute(state: dict[str, Any], args: list[str], folder: Path) -> str | bytes:
    found = state["containers"].get(args[0])
    if found is None or not found["running"]:
        raise Refused(f"container {args[0]} is not running")
    if args[1] == "pg_dump":
        return b"PGDMP\x00\xff a dump of " + args[0].encode()
    return "accepting connections"


def ps(state: dict[str, Any], args: list[str], folder: Path) -> str:
    every = any(arg.startswith("-") and not arg.startswith("--") and "a" in arg for arg in args)
    wanted = [text.removeprefix("label=").partition("=") for text in options(args, "--filter")]
    lines = []
    for name, found in state["containers"].items():
        labels = found["labels"]
        if not (every or found["running"]):
            continue
        if not all(key in labels and (not eq or labels[key] == v) for key, eq, v in wanted):
            continue
        shown = [name]
        if any("\t" in text for text in options(args, "--format")):
            shown += [labels.get(f"forge.{key}", "") for key in ("app", "env", "role")]
            shown += ["running" if found["running"] else "exited"]
        lines.append("\t".join(shown))
    return "\n".join(lines)


def logs(state: dict[str, Any], args: list[str], folder: Path) -> str:
    if args[-1] not in state["containers"]:
        raise Refused(f"No such container: {args[-1]}")
    path = folder / f"{args[-1]}.log"
    return path.read_text(encoding="utf-8").strip() if path.is_file() else ""


def stats(state: dict[str, Any], args: list[str], folder: Path) -> str:
    return "\n".join(json.dumps({"Name": name} | STATS) for name in args
                     if name in state["containers"])  # fmt: skip


def system(state: dict[str, Any], args: list[str], folder: Path) -> str:
    return json.dumps([{"Name": name, "Size": VOLUME_SIZE} for name in state["volumes"]])


COMMANDS = {
    "info": info, "network": network, "volume": volume, "run": run, "exec": execute, "ps": ps,
    "logs": logs, "stats": stats, "system": system, "inspect": inspect, "container": inspect,
    "start": lambda state, args, folder: change(state, args, folder, "start"),
    "stop": lambda state, args, folder: change(state, args, folder, "stop"),
    "rm": lambda state, args, folder: change(state, args, folder, "rm"),
}  # fmt: skip
