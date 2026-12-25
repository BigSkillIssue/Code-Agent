"""A Linux server for `node.sh` without touching this one: a folder that takes the place of `/`,
and stand-ins for every program that would change the system or reach the network.

The script's absolute paths (`/opt/…`, `/etc/…`, `/var/…`, `/usr/…`) are rewritten into the folder,
so the script itself needs no switch for tests: it runs as root on real servers, where such a switch
would be a way in. What the stand-ins were called with is in `calls()`, in order.
"""

import hashlib
import os
import re
import shlex
import stat
import subprocess
import sys
from collections.abc import Iterator
from pathlib import Path

from forge_web.hosting.install import render_node_script

BASE = "https://forge.example.com"
CODE = "fjn_abcdefghijklmnop"
LINK = "/usr/local/bin/forge-host-worker"
PYTHON_PROGRAM = "/opt/forge-host/bin/forge-host-worker"
GO_PROGRAM = "/opt/forge-host/go/forge-host-worker"
UNIT = "/etc/systemd/system/forge-host-worker.service"
DATA = "/var/lib/forge-host"
GO_FILES = {"x86_64": "forge-host-worker_linux_amd64", "aarch64": "forge-host-worker_linux_arm64"}
SUMS = "install/workers/SHA256SUMS"

SYSTEM_PATH = re.compile(r"(?<![\w}./])/(opt|etc|var|usr|srv|root|home|run)\b")

# Forge Web and the rest of the internet: a URL's path is a file in WEB. `<file>.cut` next to it
# breaks the connection half-way, as curl reports it (exit 18, with half a file left behind).
CURL = r"""
import os, sys
from pathlib import Path
from urllib.parse import urlsplit
WEB, LOG = Path(@@WEB@@), @@LOG@@
WITH_VALUE = {"--output", "--proto", "--proto-redir", "--retry", "--connect-timeout", "--max-time",
              "--max-filesize", "--output-dir", "--retry-delay", "--write-out"}
with open(LOG, "a") as log:
    log.write("curl " + " ".join(sys.argv[1:]) + "\n")
flags, output, folder, url = "", None, ".", ""
args = iter(sys.argv[1:])
for arg in args:
    if arg in WITH_VALUE:
        value = next(args)
        if arg == "--output":
            output = value
        elif arg == "--output-dir":
            folder = value
    elif arg == "--fail":
        flags += "f"
    elif arg.startswith("--"):
        pass
    elif arg.startswith("-"):
        flags += arg[1:]
        if arg.endswith("o"):
            output = next(args)
    else:
        url = arg
if not url.startswith("https://"):
    sys.exit("curl: (1) only https here: " + url)
host = urlsplit(url).netloc
place = WEB / urlsplit(url).path.lstrip("/") if host == "forge.example.com" else WEB / host
failed = 0
if place.is_file():
    body = place.read_bytes()
    if place.with_name(place.name + ".cut").exists():
        body, failed = body[: len(body) // 2], 18
elif "f" in flags:
    sys.stderr.write("curl: (22) The requested URL returned error: 404\n")
    sys.exit(22)
else:
    body = b'{"detail":"Not Found"}'
if "O" in flags:
    output = "forge_hostworker-0.1.0-py3-none-any.whl" if place.suffix == ".whl" else place.name
if output is None or output == "-":
    sys.stdout.buffer.write(body)
else:
    (Path(folder) / output).write_bytes(body)
sys.exit(failed)
"""

# Both host workers: what they were called with, the files `join` leaves, and exit codes on demand.
WORKER = """#!/bin/sh
# {variant} worker, build {build}
echo "{variant} $0 $*" >> {log}
echo "$1 $(readlink {link})" >> {seen}
[ "$1" = firewall ] && exit "${{FAKE_FIREWALL_EXIT:-0}}"
[ "$1" = doctor ] && exit "${{FAKE_DOCTOR_EXIT:-0}}"
[ "$1" = join ] || exit 0
[ "${{FAKE_JOIN_EXIT:-0}}" = 0 ] || exit "$FAKE_JOIN_EXIT"
while [ "$#" -gt 0 ]; do [ "$1" = --data ] && data="$2"; shift; done
umask 077
mkdir -p "$data"
for name in token host.key wg.key; do echo "$name of {variant}" > "$data/$name"; done
"""

VENV = """#!/bin/sh
# `python3 -m venv DIR` and `uv venv ... DIR`: DIR/bin/python and a pip that installs our wheel.
echo "$(basename "$0") $*" >> {log}
for dir in "$@"; do :; done
mkdir -p "$dir/bin"
printf '#!/bin/sh\\n' > "$dir/bin/python"
cp {bin}/pip-standin "$dir/bin/pip"
chmod 755 "$dir/bin/python" "$dir/bin/pip"
"""

PIP = """#!/bin/sh
# The wheel's content is the program it installs.
echo "pip $*" >> {log}
for wheel in "$@"; do :; done
cp "$wheel" "$(dirname "$0")/forge-host-worker"
chmod 755 "$(dirname "$0")/forge-host-worker"
"""

# `install` and `chown` as a test without root can run them; what was asked for is in the log.
INSTALL = """#!/bin/bash
echo "install $*" >> {log}
args=()
while [ "$#" -gt 0 ]; do
  case "$1" in -o | -g | --owner | --group) shift 2 ;; --owner=* | --group=*) shift ;;
    *) args+=("$1"); shift ;; esac
done
exec /usr/bin/install "${{args[@]}}"
"""


class NodeHost:
    """One made-up server: its file system in `root`, Forge Web's files in `web`."""

    def __init__(self, folder: Path, system: str = "ubuntu:24.04", machine: str = "x86_64") -> None:
        self.root, self.web = folder / "root", folder / "web"
        self.bin, self.tmp, self.log = folder / "bin", folder / "tmp", folder / "calls.txt"
        for made in (self.root, self.web, self.bin, self.tmp):
            made.mkdir(parents=True)
        self.seen = folder / "seen.txt"  # where the link pointed at each step
        self.log.write_text("")
        name, version = system.split(":")
        self.write("/etc/os-release", f"ID={name}\nVERSION_ID={version}\n")
        self.write("/usr/local/bin/runsc", "#!/bin/sh\n", 0o755)  # gVisor is there already
        self._programs(machine)

    def _programs(self, machine: str) -> None:
        log, note = shlex.quote(str(self.log)), 'echo "$(basename "$0") $*" >> '
        self.tool("curl", f"#!{sys.executable} -IS\n" + CURL.replace("@@WEB@@", repr(str(self.web)))
                  .replace("@@LOG@@", repr(str(self.log))))  # fmt: skip
        self.tool("id", "#!/bin/sh\necho 0\n")
        self.tool("uname", f"#!/bin/sh\necho {machine}\n")
        for name in ("apt-get", "docker", "gpg", "tar", "dpkg", "chown", "wg"):
            self.tool(name, f"#!/bin/sh\n{note}{log}\n")
        seen = f'echo "$1 $(readlink {self._quoted(LINK)})" >> {shlex.quote(str(self.seen))}'
        self.tool("systemctl", f"#!/bin/sh\n{note}{log}\n{seen}\n")
        self.tool("ufw", "#!/bin/sh\necho 'Status: inactive'\n")
        self.tool("mv", f'#!/bin/sh\n{note}{log}\nexec /usr/bin/mv "$@"\n')
        self.tool("install", INSTALL.format(log=log))
        self.tool("pip-standin", PIP.format(log=log))
        for name in ("python3", "uv-standin"):
            self.tool(name, VENV.format(log=log, bin=shlex.quote(str(self.bin))))
        uv = f'mkdir -p "$UV_INSTALL_DIR" && cp {shlex.quote(str(self.bin / "uv-standin"))}'
        (self.web / "astral.sh").write_text(f'{uv} "$UV_INSTALL_DIR/uv"\n')

    def _quoted(self, name: str) -> str:
        return shlex.quote(str(self.path(name)))

    def tool(self, name: str, text: str) -> None:
        """A program first in the script's PATH."""
        (self.bin / name).write_text(text)
        (self.bin / name).chmod(0o755)

    # -- the server's files, named as on a real one -----------------------------------------

    def path(self, name: str) -> Path:
        """Where `/…` of this server really is."""
        return self.root / name.lstrip("/")

    def write(self, name: str, text: str, mode: int = 0o644) -> None:
        """A file of this server."""
        self.path(name).parent.mkdir(parents=True, exist_ok=True)
        self.path(name).write_text(text)
        self.path(name).chmod(mode)

    def read(self, name: str) -> str:
        """A file of this server, with its paths as the server sees them."""
        return self.path(name).read_text().replace(str(self.root), "")

    def link(self) -> str | None:
        """Where the service's program points to; None without a link."""
        found = self.path(LINK)
        return os.readlink(found).removeprefix(str(self.root)) if found.is_symlink() else None

    def tree(self) -> dict[str, tuple[int, str]]:
        """Every file, folder and link of the server: mode and content (or a link's target)."""
        return {str(path.relative_to(self.root)): seen for path, seen in self._walk()}

    def _walk(self) -> Iterator[tuple[Path, tuple[int, str]]]:
        for path in sorted(self.root.rglob("*")):
            info = path.lstat()
            if stat.S_ISLNK(info.st_mode):
                yield path, (0, "-> " + os.readlink(path))
            else:
                yield path, (info.st_mode, path.read_text() if path.is_file() else "")

    # -- what Forge Web serves --------------------------------------------------------------

    def worker(self, variant: str, build: str) -> str:
        """The program of one build of a worker."""
        log, seen = shlex.quote(str(self.log)), shlex.quote(str(self.seen))
        return WORKER.format(
            variant=variant, build=build, log=log, seen=seen, link=self._quoted(LINK)
        )

    def serve(self, build: str = "1") -> None:
        """Forge Web offers this build of both workers, with the right checksums."""
        workers = self.web / "install" / "workers"
        workers.mkdir(parents=True, exist_ok=True)
        (self.web / "install" / "forge_hostworker.whl").write_text(self.worker("python", build))
        sums = ""
        for name in GO_FILES.values():
            (workers / name).write_text(self.worker("go", f"{build} {name}"))
            sums += f"{hashlib.sha256((workers / name).read_bytes()).hexdigest()}  {name}\n"
        (self.web / SUMS).write_text(sums)

    def go_file(self, machine: str = "x86_64") -> Path:
        """The Go program Forge Web offers for this kind of machine."""
        return self.web / "install" / "workers" / GO_FILES[machine]

    # -- running the script -----------------------------------------------------------------

    def run(
        self, *args: str, script: str | None = None, umask: str = "022", **env: str
    ) -> subprocess.CompletedProcess[str]:
        """`curl … | sudo bash -s -- ARGS`, with `script` instead of the default one."""
        self.log.write_text("")
        self.seen.write_text("")
        text = script or render_node_script(BASE, apps_domain="apps.example.net")
        text = SYSTEM_PATH.sub(lambda found: f"{self.root}{found.group()}", text)
        wanted = {"PATH": f"{self.bin}:/usr/bin:/bin", "HOME": str(self.tmp.parent),
                  "TMPDIR": str(self.tmp), "LC_ALL": "C", **env}  # fmt: skip
        return subprocess.run(
            ["bash", "-c", f'umask {umask}; exec bash -s -- "$@"', "node.sh", *args],
            input=text, env=wanted, capture_output=True, text=True, timeout=60, check=False,
            cwd=self.tmp.parent,
        )  # fmt: skip

    def calls(self, *programs: str) -> list[str]:
        """What the last run called, in order: all, or only these programs."""
        lines = self.log.read_text().replace(str(self.root), "").splitlines()
        return [line for line in lines if not programs or line.split()[0] in programs]

    def link_at(self) -> dict[str, str]:
        """Where the link pointed ("" without one) at each step of the last run: the worker's
        `join`, `firewall` and `doctor`, and systemctl's `restart`."""
        lines = self.seen.read_text().replace(str(self.root), "").splitlines()
        return dict(line.split(" ", 1) for line in lines)
