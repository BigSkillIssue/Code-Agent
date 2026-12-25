"""What the host keeps of an app's releases: which is live, and the plan and build of each.

On the host, per app and environment:
    <data>/apps/<app>-<environment>/releases/<n>/    the unpacked, built release
    <data>/apps/<app>-<environment>/plans/<n>.json   the plan it was started with
    <data>/apps/<app>-<environment>/plans/<n>.built  the SHA-256 of the source it was built from
    <data>/apps/<app>-<environment>/state.json       {"live": n, "previous": m}
    <data>/apps/<app>-<environment>/db.json          the database password (only the worker)
"""

from pathlib import Path

from pydantic import BaseModel

from forge_hostworker.files import write_whole
from forge_hostworker.wire import DeployPlan


class AppState(BaseModel):
    """Which releases of an app are live and kept."""

    live: int | None = None
    previous: int | None = None


class AppFolder:
    """An app's folder on the host."""

    def __init__(self, path: Path) -> None:
        self.path = path

    def release(self, release: int) -> Path:
        """A release's folder, which its containers mount."""
        return self.path / "releases" / str(release)

    def marker(self, release: int) -> Path:
        """The file that says which source a release was built from (only a complete build)."""
        return self.path / "plans" / f"{release}.built"

    def plan(self, release: int) -> Path:
        """The file with the plan of a release."""
        return self.path / "plans" / f"{release}.json"

    def state(self) -> AppState:
        """Which releases are live and kept."""
        path = self.path / "state.json"
        if not path.is_file():
            return AppState()
        return AppState.model_validate_json(path.read_text(encoding="utf-8"))

    def save(self, state: AppState) -> None:
        """Remember which releases are live and kept."""
        self.path.mkdir(parents=True, exist_ok=True)
        write_whole(self.path / "state.json", state.model_dump_json())

    def saved_plan(self, release: int | None) -> DeployPlan | None:
        """The plan a release was started with (kept for rollbacks)."""
        if release is None or not (path := self.plan(release)).is_file():
            return None
        return DeployPlan.model_validate_json(path.read_text(encoding="utf-8"))

    def keep_plan(self, plan: DeployPlan) -> None:
        """Keep a release's plan next to it."""
        path = self.plan(plan.release)
        path.parent.mkdir(parents=True, exist_ok=True)
        write_whole(path, plan.model_dump_json())

    def built_from(self, release: int) -> str:
        """The digest of the source a complete build is from ("" without one)."""
        try:
            return self.marker(release).read_text(encoding="utf-8")
        except (OSError, ValueError):
            return ""

    def mark_built(self, release: int, digest: str) -> None:
        """Remember that the release's build is complete."""
        path = self.marker(release)
        path.parent.mkdir(parents=True, exist_ok=True)
        write_whole(path, digest)
