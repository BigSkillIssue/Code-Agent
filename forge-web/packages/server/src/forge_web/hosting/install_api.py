"""What a new node downloads while it installs itself (W64). The routes are public: the script
holds nothing secret (the join code comes from the admin's command line), and the workers are
open source.

- `GET /install/node.sh`: the node installer with this server's address.
- `GET /install/forge_hostworker.whl`: the host worker's wheel, built into the server image.
- `GET /install/workers/{name}`: the Go workers, built into the server image too, and their
  `SHA256SUMS` (UW09a).
"""

from pathlib import Path

from fastapi import APIRouter, HTTPException, Request
from fastapi.responses import FileResponse, PlainTextResponse

from forge_web.hosting.install import render_node_script
from forge_web.services import services_of

# Where server.Dockerfile puts the wheel; outside the image the route answers 404.
WHEELS_DIR = Path("/opt/forge-web/wheels")
WHEEL_GLOB = "forge_hostworker-*.whl"
# Where server.Dockerfile puts the Go workers, and the only names served from there.
WORKERS_DIR = Path("/opt/forge-web/workers")
WORKER_FILES = frozenset({
    "forge-host-worker_linux_amd64", "forge-host-worker_linux_arm64",
    "forge-win-worker_windows_amd64.exe", "forge-win-worker_windows_arm64.exe",
})  # fmt: skip
SUMS = "SHA256SUMS"
NO_STORE = {"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff"}


def newest_wheel(folder: Path) -> Path | None:
    """The host worker's newest wheel in `folder`, if there is one."""
    if not folder.is_dir():
        return None
    found = [path for path in folder.glob(WHEEL_GLOB) if path.is_file()]
    return max(found, key=lambda path: path.stat().st_mtime, default=None)


def worker_file(folder: Path, name: str) -> Path:
    """The file `name` of the image's Go workers; 404 when it is missing, a link or a folder."""
    path = folder / name
    if path.is_symlink() or not path.is_file():
        raise HTTPException(404, f"this server has no Go worker {name} (see server.Dockerfile)")
    return path


def _add_worker_routes(router: APIRouter, folder: Path) -> None:
    """The Go workers in `folder` and their checksums."""

    @router.get(f"/workers/{SUMS}")
    async def worker_sums() -> FileResponse:
        return FileResponse(worker_file(folder, SUMS), media_type="text/plain", headers=NO_STORE)

    # `:path` takes slashes too: a name with an encoded one would otherwise reach the web UI, whose
    # page (200) a node's `curl -f` would take for the program.
    @router.get("/workers/{name:path}")
    async def worker(name: str) -> FileResponse:
        if name not in WORKER_FILES:
            raise HTTPException(404, "there is no worker of this name")
        return FileResponse(
            worker_file(folder, name),
            media_type="application/octet-stream", filename=name, headers=NO_STORE,
        )  # fmt: skip


def install_router(wheels_dir: Path = WHEELS_DIR, workers_dir: Path = WORKERS_DIR) -> APIRouter:
    """The node installer and the workers it installs."""
    router = APIRouter(prefix="/install")
    _add_worker_routes(router, workers_dir)

    @router.get("/node.sh")
    async def node_sh(request: Request) -> PlainTextResponse:
        settings = services_of(request).settings
        try:
            hosting = settings.hosting
            script = render_node_script(settings.base_url(), hosting.apps_domain, hosting.worker)
        except ValueError as error:
            raise HTTPException(
                500, "Nodes install themselves only from a plain https:// address: set "
                f"server.public_url to one, e.g. https://forge.example.com ({error})",
            ) from error  # fmt: skip
        return PlainTextResponse(script, media_type="text/x-shellscript", headers=NO_STORE)

    @router.get("/forge_hostworker.whl")
    async def wheel() -> FileResponse:
        path = newest_wheel(wheels_dir)
        if path is None:
            raise HTTPException(404, "this server has no host worker wheel (see server.Dockerfile)")
        return FileResponse(
            path, media_type="application/octet-stream", filename=path.name, headers=NO_STORE
        )

    return router
