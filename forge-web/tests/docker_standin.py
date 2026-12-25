"""Docker for the host worker's tests: it runs nothing, remembers containers and networks and
records every call; plus a release plan, its job and its packed source.

Its networks and addresses are in docker_standin_networks.py. Like the real daemon it keeps a volume
a container mounts, has no logs of a removed container, and refuses a --mount whose source is
missing. `hook`, `block` and `overtime` make single calls fail, hang or take too long."""

import asyncio
import inspect
import io
import json
import tarfile
from collections.abc import Awaitable, Callable
from pathlib import Path
from typing import Any

from docker_standin_networks import DAEMON, DockerNetworks, labels_of, value_of, values_of
from forge_hostworker.docker import DockerResult
from forge_hostworker.runner import HostRunner
from forge_hostworker.wire import PLANNED, DeployPlan, HostJob, ServicePlan

JOB_ID = "a" * 32


RESOLV_CONF = "nameserver 9.9.9.9\noptions timeout:2 attempts:2\n"
Matches = Callable[[list[str]], bool]
Hook = Callable[[list[str]], DockerResult | Awaitable[DockerResult | None] | None]


def never(args: list[str]) -> bool:
    """No call at all."""
    return False


class FakeDocker(DockerNetworks):
    """Docker that runs nothing: it remembers containers, networks and every call."""

    def __init__(self, runtimes: tuple[str, ...] = ("runc", "runsc"), userns: bool = False) -> None:
        super().__init__()
        self.runtimes = runtimes
        self.userns = userns
        self.volumes: set[str] = set()
        self.failing: set[str] = set()  # commands whose `run` fails (failing tests, say)
        self.once_env_files: list[str] = []  # the --env-file of each throwaway (`--rm`) run
        self.calls: list[list[str]] = []
        self.env_files: dict[str, str] = {}  # container -> its --env-file, read at `run`
        self.containers: dict[str, dict[str, Any]] = {}
        self.fail: set[str] = set()  # images whose `run` fails (a broken build)
        self.stats: dict[str, dict[str, str]] = {}  # container -> its `docker stats` columns
        self.volume_sizes: dict[str, str] = {}  # volume -> its size as `system df` prints it
        self.logs: dict[str, str] = {}  # container -> what `docker logs` prints
        self.health: list[str] = []  # the URLs the runner's health check asked
        self.hook: Hook = lambda args: None  # answers a call before the stand-in does
        # A matching `run --rm` or `exec` hangs until its job is cut off; the container stays, as a
        # real one does when only the docker client goes.
        self.block: Matches = never
        self.blocked = asyncio.Event()  # a call hangs now
        # A matching one outlives its own time limit: exit 124 and the container still there.
        self.overtime: Matches = never
        self.throwaways = 0

    async def __call__(
        self, *args: str, timeout: float = 600, out: Path | None = None
    ) -> DockerResult:
        await asyncio.sleep(0)  # a job that was cut off ends here: this docker never ran
        call = list(args)
        self.calls.append(call)
        if out is not None:
            out.write_bytes(b"")  # DockerCli opens the file before docker runs
        answer = self.hook(call)
        if inspect.isawaitable(answer):
            answer = await answer
        if answer is not None:
            return answer
        throwaway = self.throwaway(call)
        if self.overtime(call):
            return DockerResult(124, "", f"docker {args[0]} took longer than {timeout:.0f}s")
        if self.block(call):
            if out is not None:
                out.write_bytes(b"PGDMP half a dump")
            self.blocked.set()
            await asyncio.Event().wait()
        handler = getattr(self, f"do_{args[0]}", None)
        result = handler(call[1:]) if handler else DockerResult(0, "", "")
        self.containers.pop(throwaway, None)
        if out is not None and result.code == 0:
            if "tar" in args and "-cf" in args:  # an app's files, packed
                with tarfile.open(out, "w") as tar:
                    photo = tarfile.TarInfo("./photo.jpg")
                    photo.size = 4
                    tar.addfile(photo, io.BytesIO(b"JPEG"))
            else:
                out.write_bytes(b"PGDMP a dump of " + args[1].encode())
        return result

    def throwaway(self, call: list[str]) -> str:
        """The container of a `run --rm` while it runs; its name ("" for other calls)."""
        if call[0] != "run" or "--rm" not in call or "-d" in call:
            return ""
        self.throwaways += 1
        name = f"rm-{self.throwaways}"
        self.add(name, labels_of(call), network=value_of(call, "--network"),
                 mounts=values_of(call, "-v"))  # fmt: skip
        return name

    def add(self, name: str, labels: dict[str, str], running: bool = True, **more: Any) -> None:
        """A container somebody else made, or one left by a worker that crashed."""
        self.containers[name] = {"labels": labels, "running": running} | more

    def do_exec(self, args: list[str]) -> DockerResult:
        return DockerResult(0, "", "")

    def do_volume(self, args: list[str]) -> DockerResult:
        if args[0] == "inspect":
            found = args[1] in self.volumes
            wrong = "" if found else f"{DAEMON}get {args[1]}: no such volume"
            return DockerResult(0 if found else 1, "", wrong)
        if args[0] == "rm":
            names = {name for name in args[1:] if not name.startswith("-")}
            for user, c in self.containers.items():
                for name in names:
                    if any(m.startswith(f"{name}:") for m in c.get("mounts", [])):
                        wrong = f"{DAEMON}remove {name}: volume is in use - [{user}]"
                        return DockerResult(1, "", wrong)
            self.volumes -= names
        else:
            self.volumes.add(args[-1])
        return DockerResult(0, "", "")

    def do_info(self, args: list[str]) -> DockerResult:
        if "{{json .SecurityOptions}}" in args:
            options = ["name=seccomp,profile=builtin", *(["name=userns"] if self.userns else [])]
            return DockerResult(0, json.dumps(options), "")
        return DockerResult(0, json.dumps({name: {} for name in self.runtimes}), "")

    def do_run(self, args: list[str]) -> DockerResult:
        image = next(a for a in args if a.startswith(("runtime/", "postgres:", "mirror.gcr.io/")))
        if image in self.fail:
            return DockerResult(1, "", "npm ERR! build failed")
        if self.failing & set(args):
            return DockerResult(1, "", "FAILED tests/test_auth.py::test_sign_in - 1 failed")
        labels, wrong = labels_of(args), missing_source(args)
        made = {"labels": labels, "running": True, "network": value_of(args, "--network"),
                "fixed": value_of(args, "--ip"), "mounts": values_of(args, "-v")}  # fmt: skip
        if wrong := wrong or self.join(made):
            return DockerResult(125, "", f"docker: {wrong}")
        if "--rm" in args:
            if "--env-file" in args:
                self.once_env_files.append(Path(args[args.index("--env-file") + 1]).read_text())
            return DockerResult(0, "built", "")
        name = args[args.index("--name") + 1]
        if "--env-file" in args:
            self.env_files[name] = Path(args[args.index("--env-file") + 1]).read_text()
        self.containers[name] = made
        return DockerResult(0, "c0ffee", "")

    def do_rm(self, args: list[str]) -> DockerResult:
        for name in args[1:]:
            self.containers.pop(name, None)
        return DockerResult(0, "", "")

    def do_start(self, args: list[str]) -> DockerResult:
        return self.started(args, True)

    def do_stop(self, args: list[str]) -> DockerResult:
        return self.started(args, False)

    def started(self, names: list[str], running: bool) -> DockerResult:
        """Start or stop containers; one that starts gets its address, a stopped one has none."""
        for name in names:
            found = self.containers.get(name)
            if found is None:
                return DockerResult(1, "", f"{DAEMON}No such container: {name}")
            if running and not found["running"] and (wrong := self.join(found)):
                return DockerResult(1, "", wrong)
            found["running"] = running
        return DockerResult(0, "", "")

    def do_logs(self, args: list[str]) -> DockerResult:
        if args[-1] not in self.containers:  # as the real daemon: after `rm` the log is gone
            return DockerResult(1, "", f"{DAEMON}No such container: {args[-1]}")
        return DockerResult(0, self.logs.get(args[-1], ""), "")

    def do_ps(self, args: list[str]) -> DockerResult:
        wanted = [
            a.removeprefix("label=").partition("=")
            for i, a in enumerate(args)
            if args[i - 1] == "--filter"
        ]
        found = {
            n: c
            for n, c in self.containers.items()
            if all(k in c["labels"] and (not eq or c["labels"][k] == v) for k, eq, v in wanted)
            and ({"-a", "-aq"} & set(args) or c["running"])
        }
        if not any("\t" in a for a in args):
            return DockerResult(0, "\n".join(found), "")
        columns = ("forge.app", "forge.env", "forge.role")
        lines = [
            "\t".join([n, *(c["labels"].get(k, "") for k in columns),
                       "running" if c["running"] else "exited"])
            for n, c in found.items()
        ]  # fmt: skip
        return DockerResult(0, "\n".join(lines), "")

    def do_stats(self, args: list[str]) -> DockerResult:
        lines = [
            json.dumps({"Name": n} | self.stats.get(n, {})) for n in args if n in self.containers
        ]
        return DockerResult(0, "\n".join(lines), "")

    def do_system(self, args: list[str]) -> DockerResult:
        volumes = [
            {"Name": v, "Size": self.volume_sizes.get(v, "0B")} for v in sorted(self.volumes)
        ]
        return DockerResult(0, json.dumps(volumes), "")

    def runs(self) -> list[list[str]]:
        """The `docker run` calls."""
        return [c for c in self.calls if c[0] == "run"]


def missing_source(args: list[str]) -> str:
    """What docker says of a --mount whose file is not there (-v would make a folder of it)."""
    for mount in values_of(args, "--mount"):
        parts = dict(part.partition("=")[::2] for part in mount.split(","))
        if parts.get("type") == "bind" and not Path(parts["source"]).exists():
            return (f'{DAEMON}invalid mount config for type "bind": bind source path does not '
                    f"exist: {parts['source']}")  # fmt: skip
    return ""


def plan(release: int = 1, **changes: Any) -> DeployPlan:
    api = ServicePlan(
        name="api",
        runtime="python3.12",
        image="runtime/python:3.12",
        root="server",
        build=["uv", "sync", "--locked", "--no-dev"],
        command=["uvicorn", "app.main:create_app", "--factory"],
        port=8000,
        health="/healthz",
        route="/api",
        env={"LOG_LEVEL": "info"},
        secrets=["MAPS_KEY"],
        check_build=["uv", "sync", "--locked"],
        test=["pytest", "-q"],
        migrate=["alembic", "upgrade", "head"],
    )
    web = ServicePlan(
        name="web",
        runtime="static",
        image="runtime/static:1",
        root="web",
        build=["sh", "-c", "npm ci && npm run build"],
        port=8080,
        health="/",
        route="/",
        test=["npm", "test"],
    )
    fields: dict[str, Any] = {
        "app": "shop",
        "environment": "staging",
        "release": release,
        "services": [api, web],
        "database": True,
    } | changes
    return DeployPlan(**fields)


def job_of(kind: str, release: int = 1, **changes: Any) -> HostJob:
    """A job of this kind for `shop` in staging (with the plan, when the kind carries one)."""
    shown = plan(release, **changes) if kind in PLANNED else None
    return HostJob(id=JOB_ID, kind=kind, app="shop", environment="staging", plan=shown)


def release_job(release: int = 1, **changes: Any) -> HostJob:
    shown = plan(release, **changes)
    return HostJob(id=JOB_ID, kind="release", app="shop", environment="staging", plan=shown)


def tarball(path: Path, extra: dict[str, bytes] | None = None) -> Path:
    """A packed release with a server and a built web client."""
    files = {"server/app/main.py": b"app = 1\n", "web/dist/index.html": b"<html></html>"}
    with tarfile.open(path, "w:gz") as tar:
        for name, data in (files | (extra or {})).items():
            info = tarfile.TarInfo(name)
            info.size = len(data)
            tar.addfile(info, io.BytesIO(data))
    return path


def runner_for(tmp_path: Path, docker: FakeDocker, unhealthy: set[str] | None = None) -> HostRunner:
    """A runner whose data folder holds the resolv.conf the worker writes when it starts."""

    async def health(url: str, timeout_s: float) -> bool:
        docker.health.append(url)
        return not any(port in url for port in unhealthy or set())

    data = tmp_path / "host"
    data.mkdir(parents=True, exist_ok=True)
    (data / "resolv.conf").write_text(RESOLV_CONF, encoding="utf-8")
    return HostRunner(docker, data, user="1500:1500", health=health)
