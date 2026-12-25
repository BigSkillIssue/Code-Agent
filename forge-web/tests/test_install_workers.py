"""The Go workers on their way to the nodes (UW09a): the setting, the routes that hand them out, and
the image and release that bring them. `node.sh` itself: test_node_worker.py."""

import os
import re
import shlex
import shutil
import subprocess
from collections.abc import MutableMapping
from pathlib import Path
from types import SimpleNamespace
from typing import Any
from urllib.parse import unquote

import httpx
import pytest
from fastapi import FastAPI

from forge_web import __version__
from forge_web.app import create_app
from forge_web.hosting.install import render_node_script
from forge_web.hosting.install_api import install_router
from forge_web.settings import SettingsError, WebSettings, load_settings

ROOT = Path(__file__).resolve().parents[1]
BASE = "https://forge.example.com"
FILES = (
    "forge-host-worker_linux_amd64",
    "forge-host-worker_linux_arm64",
    "forge-win-worker_windows_amd64.exe",
    "forge-win-worker_windows_arm64.exe",
)
# What else could be asked for; the paths are as they arrive: a proxy may leave %2F as it is.
OTHER_NAMES = [
    "", "sha256sums", "SHA256SUMS.txt", "secret.txt", ".hidden",
    "forge-host-worker", "forge-host-worker_linux_386", "forge-host-worker_darwin_arm64",
    "forge-host-worker_linux_amd64.exe", "forge-host-worker_linux_amd64%00", "%2e",
    "FORGE-HOST-WORKER_LINUX_AMD64", "forge-win-worker_windows_amd64",
    "..", "%2e%2e", "../secret.txt", "..%2fsecret.txt", "%2e%2e%2fsecret.txt",
    "..%5csecret.txt", "sub/forge-host-worker_linux_amd64", "sub%2fforge-host-worker_linux_amd64",
    "sub/../forge-host-worker_linux_amd64", ".%2fforge-host-worker_linux_amd64",
    "%2fetc%2fpasswd", "/etc/passwd", "forge-host-worker_linux_amd64%2f",
]  # fmt: skip


# -- the setting -----------------------------------------------------------------------------


def configured(tmp_path: Path, text: str = "", **environ: str) -> WebSettings:
    """The settings of a server with this forge-web.toml and these variables."""
    file = tmp_path / "forge-web.toml"
    file.write_text(text, encoding="utf-8")
    return load_settings(file, environ={"FORGE_WEB_DATA_DIR": str(tmp_path), **environ})


def test_nodes_get_the_python_worker_until_the_admin_says_go(tmp_path: Path) -> None:
    assert configured(tmp_path).hosting.worker == "python"
    for worker in ("python", "go"):
        assert configured(tmp_path, f'[hosting]\nworker = "{worker}"\n').hosting.worker == worker
    assert configured(tmp_path, FORGE_WEB_HOSTING__WORKER="go").hosting.worker == "go"


@pytest.mark.parametrize("worker", ["", "Go", "rust", "go ", "python; reboot", "$(id)"])
def test_another_worker_is_a_configuration_error(tmp_path: Path, worker: str) -> None:
    said = r"hosting\.worker\s+Input should be 'python' or 'go'"
    with pytest.raises(SettingsError, match=said):
        configured(tmp_path, f'[hosting]\nworker = "{worker}"\n')
    with pytest.raises(SettingsError, match=said):
        configured(tmp_path, FORGE_WEB_HOSTING__WORKER=worker)


def test_the_script_carries_the_worker() -> None:
    assert "\nWORKER_DEFAULT=python\n" in render_node_script(BASE)
    for worker in ("python", "go"):
        script = render_node_script(BASE, apps_domain="apps.example.net", worker=worker)
        assert f"\nWORKER_DEFAULT={worker}\n" in script and "@@" not in script
    for worker in ("", "Go", "rust", "go\nreboot", "go\n", "'; reboot; '"):
        with pytest.raises(ValueError, match="python or go"):
            render_node_script(BASE, worker=worker)


# -- the routes ------------------------------------------------------------------------------


@pytest.fixture
def workers(tmp_path: Path) -> Path:
    """The folder of the image's Go workers, with things around it that nobody may fetch."""
    folder = tmp_path / "image" / "workers"
    (folder / "sub").mkdir(parents=True)
    for name in FILES:
        (folder / name).write_bytes(b"\x7fELF " + name.encode())
        (folder / "sub" / name).write_bytes(b"secret")
    (folder / "SHA256SUMS").write_text("".join(f"{'0' * 64}  {name}\n" for name in FILES))
    for secret in (folder / "secret.txt", folder.parent / "secret.txt", folder / ".hidden"):
        secret.write_bytes(b"secret")
    return folder


def app_for(settings: WebSettings, workers: Path, wheels: Path | None = None) -> FastAPI:
    """The install routes alone, with these folders."""
    app = FastAPI()
    server = settings.server.model_copy(update={"public_url": BASE})
    app.state.services = SimpleNamespace(settings=settings.model_copy(update={"server": server}))
    app.include_router(install_router(wheels_dir=wheels or workers, workers_dir=workers))
    return app


async def get(app: FastAPI, path: str) -> httpx.Response:
    """GET `path` as uvicorn hands it on, decoded once; httpx would tidy `..` away first."""
    seen: list[dict[str, Any]] = []

    async def receive() -> dict[str, Any]:
        return {"type": "http.request", "body": b"", "more_body": False}

    async def send(message: MutableMapping[str, Any]) -> None:
        seen.append(dict(message))

    scope = {
        "type": "http", "asgi": {"version": "3.0"}, "http_version": "1.1", "method": "GET",
        "scheme": "http", "path": unquote(path), "raw_path": path.encode(), "query_string": b"",
        "root_path": "", "headers": [(b"host", b"test")], "client": ("127.0.0.1", 1),
        "server": ("test", 80),
    }  # fmt: skip
    await app(scope, receive, send)
    body = b"".join(message.get("body", b"") for message in seen[1:])
    return httpx.Response(seen[0]["status"], headers=seen[0]["headers"], content=body)


async def test_the_route_renders_the_servers_worker(settings: WebSettings, workers: Path) -> None:
    for worker in ("python", "go"):
        hosting = settings.hosting.model_copy(update={"worker": worker})
        app = app_for(settings.model_copy(update={"hosting": hosting}), workers)
        assert f"\nWORKER_DEFAULT={worker}\n" in (await get(app, "/install/node.sh")).text


async def test_the_workers_and_their_checksums_are_served(
    settings: WebSettings, workers: Path
) -> None:
    app = app_for(settings, workers)
    for name in FILES:
        response = await get(app, f"/install/workers/{name}")
        assert response.status_code == 200, name
        assert response.content == (workers / name).read_bytes()
        assert response.headers["content-type"] == "application/octet-stream"
        assert f'filename="{name}"' in response.headers["content-disposition"]
        assert response.headers["cache-control"] == "no-store"
        assert response.headers["x-content-type-options"] == "nosniff"
    sums = await get(app, "/install/workers/SHA256SUMS")
    assert sums.status_code == 200 and sums.text == (workers / "SHA256SUMS").read_text()
    assert sums.headers["content-type"].startswith("text/plain")
    assert sums.headers["cache-control"] == "no-store"
    assert sums.headers["x-content-type-options"] == "nosniff"


@pytest.mark.parametrize("name", OTHER_NAMES)
async def test_every_other_name_is_404(settings: WebSettings, workers: Path, name: str) -> None:
    """In the whole app too: there the web UI answers every path that no route takes, and a node's
    `curl -f` would take that page (200) for the program."""
    for app in (app_for(settings, workers), create_app(settings)):
        response = await get(app, f"/install/workers/{name}")
        assert response.status_code == 404, response.text
        assert "secret" not in response.text and "root:" not in response.text
        assert "worker" in response.json()["detail"]


async def test_a_link_or_a_folder_is_not_a_worker(settings: WebSettings, workers: Path) -> None:
    linked, folder = FILES[0], FILES[1]
    try:
        for name in (linked, "SHA256SUMS"):
            (workers / name).unlink()
            (workers / name).symlink_to(workers.parent / "secret.txt")
    except OSError:
        pytest.skip("this system lets nobody but admins make links")
    (workers / folder).unlink()
    (workers / folder).mkdir()
    app = app_for(settings, workers)
    for name in (linked, "SHA256SUMS", folder):
        response = await get(app, f"/install/workers/{name}")
        assert response.status_code == 404 and "secret" not in response.text, name
    assert (await get(app, f"/install/workers/{FILES[2]}")).status_code == 200


async def test_a_server_without_go_workers_says_so(settings: WebSettings, tmp_path: Path) -> None:
    empty = tmp_path / "empty"
    empty.mkdir()
    # The third is the real app, whose folder exists only in the server's image.
    for app in (app_for(settings, tmp_path / "missing"), app_for(settings, empty),
                create_app(settings)):  # fmt: skip
        for name in (FILES[0], "SHA256SUMS"):
            response = await get(app, f"/install/workers/{name}")
            assert response.status_code == 404
            assert "server.Dockerfile" in response.json()["detail"]


async def test_the_wheel_stays_next_to_the_go_workers(
    settings: WebSettings, workers: Path, tmp_path: Path
) -> None:
    """The way back: the Python worker is served for as long as nodes can ask for it."""
    wheels = tmp_path / "wheels"
    wheels.mkdir()
    (wheels / "forge_hostworker-0.1.0-py3-none-any.whl").write_bytes(b"PK a wheel")
    response = await get(app_for(settings, workers, wheels), "/install/forge_hostworker.whl")
    assert response.status_code == 200 and response.content == b"PK a wheel"


# -- the service, the image and the release ----------------------------------------------------


def text_of(path: str) -> str:
    """A file of the repository, by its path from forge-web/."""
    return (ROOT / path).read_text(encoding="utf-8")


def go_stage() -> str:
    """The server image's stage that builds the Go workers, its lines joined."""
    stages = re.split(r"^FROM ", text_of("docker/server.Dockerfile"), flags=re.M)
    found = [stage for stage in stages if stage.startswith("${GO_IMAGE} AS go-workers\n")]
    assert len(found) == 1, "server.Dockerfile has no stage go-workers from ${GO_IMAGE}"
    return re.sub(r"\s*\\\n\s*", " ", found[0])


def test_the_service_starts_the_link() -> None:
    unit = text_of("deploy/host/forge-host-worker.service")
    link = "/usr/local/bin/forge-host-worker"
    assert re.findall(r"^Exec\w+=(\S+) (\w+)", unit, re.M) == [(link, "firewall"), (link, "run")]


def test_the_guide_for_setup_by_hand_makes_the_link_the_service_starts() -> None:
    """The guide copies deploy/host/forge-host-worker.service: without the link it cannot start."""
    by_hand = text_of("docs/EINRICHTUNG.md").split("### A.3 ", 1)[1]
    link = "ln -sfn /opt/forge-host/bin/forge-host-worker /usr/local/bin/forge-host-worker"
    assert by_hand.index(link) < by_hand.index("cp deploy/host/forge-host-worker.service")


def test_the_guide_checks_the_worker_that_runs() -> None:
    """11.6 is for both workers: the program in the venv is the old one on a node with Go."""
    guide = text_of("docs/EINRICHTUNG.md")
    check = guide.split("### 11.6 ", 1)[1].split("\n### ", 1)[0]
    called = re.findall(r"^(\S+) doctor --data /var/lib/forge-host$", check, re.M)
    assert called == ["/usr/local/bin/forge-host-worker"]
    assert "/opt/forge-host/" not in check


def test_the_image_builds_the_workers_with_the_modules_go_version() -> None:
    wanted = re.search(r"^go (\d+\.\d+)", text_of("go/go.mod"), re.M)
    head = text_of("docker/server.Dockerfile").split("\nFROM ", 1)[0]  # a mirror can replace it
    image = re.search(r"^ARG GO_IMAGE=golang:(\d+\.\d+)(\.\d+)?-bookworm$", head, re.M)
    assert wanted is not None and image is not None
    assert image.group(1) == wanted.group(1)


def test_the_image_builds_four_static_programs_and_their_checksums() -> None:
    stage = go_stage()
    assert re.search(r"--mount=type=secret,id=ca,required=false.*?go mod download", stage)
    for switch in ("CGO_ENABLED=0", "-trimpath", "-buildvcs=false", "-s -w -X main.version="):
        assert switch in stage, switch
    for name in FILES:  # written out, so that a search for a name finds where it is made
        assert name in stage, name
    assert "./cmd/forge-hostworker" in stage and "./cmd/forge-winworker" in stage
    assert "sha256sum" in stage and "SHA256SUMS" in stage
    # The version is the server's own, not one to pass in: update.sh's build line stays.
    assert "COPY forge-web/packages/server/src/forge_web/__init__.py " in stage
    assert "__version__" in stage and "ARG" not in stage
    last = text_of("docker/server.Dockerfile").rsplit("\nFROM ", 1)[1]
    assert "COPY --from=go-workers /workers /opt/forge-web/workers\n" in last
    ignored = text_of("docker/server.Dockerfile.dockerignore").splitlines()
    assert "!forge-web/go/**" in ignored


def test_a_server_builds_the_workers_only_inside_the_image() -> None:
    """`update.sh` needs Docker and git, no Go; its build line is fixed in test_deploy.py."""
    for script in ("deploy/update.sh", "deploy/install.sh"):
        assert not re.search(r"\bgo (build|mod|run)\b", text_of(script)), script


def test_the_release_attaches_the_images_own_workers() -> None:
    """A second build could differ in a byte, and then the release's checksum would refuse what the
    server hands out: the release takes the files out of the image it has just built."""
    release = text_of("../.github/workflows/forge-web-release.yml")
    images, publish = release.split("\n  images:\n", 1)[1].split("\n  release:\n", 1)
    assert images.index("file: forge-web/docker/server.Dockerfile") < images.index("docker cp ")
    assert re.search(r"docker cp \S*:/opt/forge-web/workers\S* \S*workers", images)
    assert "sha256sum -c SHA256SUMS" in images
    assert re.search(r"name: forge-web-workers\n\s+path: workers/", images)
    assert "name: forge-web-workers\n" in publish
    files = publish.split("files:", 1)[1].split("body:", 1)[0]
    assert "dist/*.whl" in files and "workers/*" in files
    assert not re.search(r"\bgo build\b", release)


@pytest.mark.docker  # downloads the Go image and the two modules
def test_the_go_stage_really_builds() -> None:
    """DOCKER_BUILD_ARGS as for update.sh, e.g. `--secret id=ca,src=ca.crt` behind a proxy."""
    docker = shutil.which("docker") or pytest.skip("needs docker")
    tag = "forge-web-go-workers:test"
    extra = shlex.split(os.environ.get("DOCKER_BUILD_ARGS", ""))
    subprocess.run(
        [docker, "build", *extra, "--target", "go-workers", "-t", tag,
         "-f", str(ROOT / "docker" / "server.Dockerfile"), str(ROOT.parent)],
        check=True, timeout=1_200,
    )  # fmt: skip
    look = "cd /workers && ls && sha256sum -c SHA256SUMS >&2 && ./forge-host-worker_linux_amd64 "
    done = subprocess.run(
        [docker, "run", "--rm", "--platform", "linux/amd64", tag, "sh", "-c", look + "--version"],
        capture_output=True, text=True, timeout=120, check=False,
    )  # fmt: skip
    assert done.returncode == 0, done.stderr
    lines = done.stdout.splitlines()
    assert sorted(lines[:-1]) == sorted(("SHA256SUMS", *FILES))
    assert lines[-1] == f"forge-host-worker {__version__}"
    assert done.stderr.count(": OK") == len(FILES)
