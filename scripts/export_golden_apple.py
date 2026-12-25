"""Record what the Apple build code (U41b) and the store listing model (U41c) answer.

The files in `contracts/golden/apple/` come from calling the real Python code: the build output
parser, the report text, the scheme and simulator choice, and the command lines `XcodeBuilder`
runs (with a builder whose `run` records the call instead of starting a program, so no Xcode is
needed). The listing cases are in `export_golden_apple_listing.py`. The TypeScript port (U41b,
U41c) must give the same answers. Runs under Linux and macOS (paths are POSIX).
"""

import argparse
import asyncio
import json
import sys
import tempfile
from collections.abc import Callable, Coroutine
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).resolve().parent))

from export_golden_apple_cases import (
    DEVICE_CASES,
    PARSE_CASES,
    REPORT_CASES,
    RUNTIMES,
    SCHEME_CASES,
    SCHEME_LISTS,
    ParseCase,
)
from export_golden_apple_listing import build_listing
from export_golden_common import GOLDEN, Normalizer, dump, read_files, write_files

from forge.config import AppleConfig
from forge.local import xcode_builder
from forge.ports import AppleBuildError, AppleBuildResult
from forge.runtime.apple import build_report

OUT_DIR = GOLDEN / "apple"
KEPT = {"README.md"}  # hand-written, not generated
PLATFORMS: tuple[Any, ...] = ("ios", "ipados", "macos", "watchos")
ACTIONS: tuple[Any, ...] = ("build", "test", "archive")
SIMULATORS = {
    "devices": {
        "com.apple.CoreSimulator.SimRuntime.iOS-17-5": [
            {"name": "iPhone 15", "udid": "OLD1", "state": "Shutdown", "isAvailable": True}
        ],
        "com.apple.CoreSimulator.SimRuntime.iOS-18-2": [
            {"name": "iPhone 16", "udid": "PHONE", "state": "Shutdown", "isAvailable": True},
            {
                "name": "iPad Pro 13-inch (M4)",
                "udid": "TABLET",
                "state": "Shutdown",
                "isAvailable": True,
            },
        ],
        "com.apple.CoreSimulator.SimRuntime.watchOS-11-2": [
            {
                "name": "Apple Watch Series 10 (46mm)",
                "udid": "WATCH",
                "state": "Shutdown",
                "isAvailable": True,
            }
        ],
    }
}
SCHEMES = ["Demo_iOS", "Demo_macOS", "Demo_watchOS"]
BUILD_OUT = "** BUILD SUCCEEDED **\n"
BAD_OUT = "/Users/builder/Demo/Sources/App.swift:3:5: error: cannot find 'x' in scope\n"


@dataclass
class Script:
    """What the fake tools answer: the schemes, simulators and exit codes of one case."""

    list_output: str = ""
    simctl: str = ""
    exits: dict[str, int] = field(default_factory=dict)  # per tool: xcodegen, list, xcodebuild
    outputs: dict[str, str] = field(default_factory=dict)

    def answer(self, argv: list[str], root: Path) -> tuple[int, str]:
        """Exit code and output of one command."""
        tool = "list" if argv[:2] == ["xcodebuild", "-list"] else argv[0]
        code, out = self.exits.get(tool, 0), self.outputs.get(tool, "")
        if tool == "xcodegen" and code == 0:
            (root / "Demo.xcodeproj").mkdir(exist_ok=True)  # what XcodeGen makes
        if tool == "list":
            out = out or self.list_output
        if argv[:3] == ["xcrun", "simctl", "list"]:
            out = self.simctl
        return code, out


class Recorder(xcode_builder.XcodeBuilder):
    """The real builder with `run` replaced: it records each call and answers from a script."""

    def __init__(self, root: Path, data: Path, script: Script, cfg: AppleConfig | None = None):
        super().__init__(root, cfg or AppleConfig(), data_dir=data)
        self.script = script
        self.calls: list[dict[str, Any]] = []

    async def run(self, argv: list[str], timeout: float = 120) -> tuple[int, str]:
        """Record the call; the answer is the script's."""
        self.calls.append({"argv": list(argv), "timeout": timeout})
        return self.script.answer(argv, self.root)


def outcome(call: Callable[[], Coroutine[Any, Any, Any]]) -> dict[str, Any]:
    """The value a builder method returns, or the `AppleBuildError` it raises."""
    try:
        value = asyncio.run(call())
    except AppleBuildError as exc:
        return {"error": str(exc), "hint": exc.hint}
    return {"value": value.model_dump(mode="json") if hasattr(value, "model_dump") else value}


def with_builder(
    script: Script, layout: list[tuple[str, str]] | None = None, cfg: AppleConfig | None = None
) -> Callable[
    [Callable[[Recorder], Coroutine[Any, Any, Any]]], tuple[dict[str, Any], list[dict[str, Any]]]
]:
    """Make a project folder of `layout` (path, "file" or "dir") and run one builder call in it."""

    def go(
        call: Callable[[Recorder], Coroutine[Any, Any, Any]],
    ) -> tuple[dict[str, Any], list[dict[str, Any]]]:
        with tempfile.TemporaryDirectory() as folder:
            base = Path(folder).resolve()
            root, data = base / "project", base / "data"
            root.mkdir()
            for rel, kind in layout if layout is not None else [("project.yml", "file")]:
                if kind == "dir":
                    (root / rel).mkdir()
                else:
                    (root / rel).write_text("x")
            builder = Recorder(root, data, script, cfg)
            result = outcome(lambda: call(builder))
            names = Normalizer({"<data>": data, "<root>": root})
            return names.walk(result), names.walk(builder.calls)

    return go


# -- parse-build.json ---------------------------------------------------------------------


def parse_file() -> str:
    """Every parser case with the result of the real `parse_build`."""
    cases = []
    for case in PARSE_CASES:
        result = xcode_builder.parse_build(
            case.out, case.ok, case.platform, case.action, case.scheme, case.artifact
        )
        cases.append(parse_entry(case, result))
    return dump({"cases": cases})


def parse_entry(case: ParseCase, result: AppleBuildResult) -> dict[str, Any]:
    """One case: the input of `parse_build` and its result."""
    entry: dict[str, Any] = {
        "name": case.name,
        "input": {
            "out": case.out,
            "ok": case.ok,
            "platform": case.platform,
            "action": case.action,
            "scheme": case.scheme,
            "artifact": case.artifact,
        },
        "result": result.model_dump(mode="json"),
    }
    if case.note:
        entry["note"] = case.note
    return entry


# -- build-report.json --------------------------------------------------------------------


def report_file() -> str:
    """Every report case: an `AppleBuildResult`, the project root, and `build_report`'s text."""
    cases = []
    for name, result, root in REPORT_CASES:
        entry = {"name": name, "root": root, "result": result.model_dump(mode="json")}
        cases.append(entry | {"report": build_report(result, Path(root))})
    return dump({"cases": cases})


# -- schemes.json -------------------------------------------------------------------------


def scheme_call(script: Script, platform: Any) -> tuple[dict[str, Any], list[dict[str, Any]]]:
    """`scheme()` against the script's answer of `xcodebuild -list -json`."""

    async def call(builder: Recorder) -> Any:
        return await builder.scheme(["-project", "D"], platform)

    return with_builder(script)(call)


def device_call(
    script: Script, cfg: AppleConfig, platform: Any, wanted: str | None
) -> tuple[dict[str, Any], list[dict[str, Any]]]:
    """`device()` against the script's answer of `simctl list`."""

    async def call(builder: Recorder) -> Any:
        return await builder.device(platform, wanted)

    return with_builder(script, cfg=cfg)(call)


def schemes_file() -> str:
    """`pick_scheme` for scheme lists x platforms, and `scheme()` for answers of `-list -json`."""
    picks = [
        {"schemes": names, "picked": {p: xcode_builder.pick_scheme(names, p) for p in PLATFORMS}}
        for names in SCHEME_LISTS
    ]
    listings = []
    for name, output, exit_code, platform in SCHEME_CASES:
        text = output if isinstance(output, str) else json.dumps(output)
        script = Script(list_output=text, exits={"list": exit_code})
        result, calls = scheme_call(script, platform)
        listings.append(
            {
                "name": name,
                "platform": platform,
                "output": output,
                "exit_code": exit_code,
                "result": result,
                "calls": calls,
            }
        )
    return dump({"pick": picks, "listing": listings})


# -- devices.json -------------------------------------------------------------------------


def devices_file() -> str:
    """`device()` for simctl answers x platform x wanted name x configured names; runtimes."""
    cases = []
    for name, simctl, platform, wanted, configured in DEVICE_CASES:
        text = simctl if isinstance(simctl, str) else json.dumps(simctl)
        cfg = AppleConfig() if configured is None else AppleConfig(devices=configured)
        script = Script(simctl=text)
        result, _ = device_call(script, cfg, platform, wanted)
        cases.append(
            {
                "name": name,
                "simctl": simctl,
                "platform": platform,
                "wanted": wanted,
                "configured_devices": configured,
                "result": result.get("value", result),
            }
        )
    versions = [{"runtime": r, "version": list(xcode_builder.runtime_version(r))} for r in RUNTIMES]
    default_names = AppleConfig().devices
    return dump({"cases": cases, "default_devices": default_names, "runtime_version": versions})


# -- argv.json ----------------------------------------------------------------------------


def build_case(
    platform: Any, action: Any, scheme: str | None, script: Script | None = None
) -> dict[str, Any]:
    """The calls `build()` makes for one platform and action, and its result."""
    script = script or Script(list_output=json.dumps({"project": {"schemes": SCHEMES}}))
    script = Script(script.list_output, json.dumps(SIMULATORS), script.exits,
                    {"xcodebuild": BUILD_OUT} | script.outputs)  # fmt: skip
    result, calls = with_builder(script)(lambda b: b.build(platform, action, scheme))
    return {"call": "build", "platform": platform, "action": action, "scheme": scheme,
            "build_number": None, "result": result, "calls": calls}  # fmt: skip


def release_case(
    platform: Any, number: int, scheme: str | None, exit_code: int = 0
) -> dict[str, Any]:
    """The calls `release_archive()` makes, and its result."""
    script = Script(list_output=json.dumps({"project": {"schemes": SCHEMES}}))
    script.exits["xcodebuild"] = exit_code
    script.outputs["xcodebuild"] = BUILD_OUT if exit_code == 0 else BAD_OUT
    result, calls = with_builder(script)(lambda b: b.release_archive(platform, number, scheme))
    return {"call": "release_archive", "platform": platform, "action": "archive", "scheme": scheme,
            "build_number": number, "result": result, "calls": calls}  # fmt: skip


def layout_cases() -> list[dict[str, Any]]:
    """`project()` for folders with an XcodeGen spec, projects, workspaces or a package."""
    files = [("project.yml", "file"), ("Package.swift", "file")]
    layouts: list[tuple[str, list[tuple[str, str]], int]] = [
        ("xcodegen spec", [files[0]], 0),
        ("xcodegen spec fails", [files[0]], 1),
        ("xcodegen spec and a workspace", [files[0], ("Other.xcworkspace", "dir")], 0),
        ("one project", [("Demo.xcodeproj", "dir")], 0),
        ("projects are sorted by code point", [("alpha.xcodeproj", "dir"),
                                               ("Zed.xcodeproj", "dir")], 0),
        ("a workspace wins over a project", [("Demo.xcodeproj", "dir"),
                                             ("Demo.xcworkspace", "dir")], 0),
        ("two workspaces", [("B.xcworkspace", "dir"), ("A.xcworkspace", "dir")], 0),
        ("a hidden project counts", [(".Hidden.xcodeproj", "dir"), ("Demo.xcodeproj", "dir")], 0),
        ("a file named like a project counts", [("File.xcodeproj", "file")], 0),
        ("a package", [files[1]], 0),
        ("a project wins over a package", [files[1], ("Demo.xcodeproj", "dir")], 0),
        ("project.yml is a folder", [("project.yml", "dir")], 0),
        ("Package.swift is a folder", [("Package.swift", "dir")], 0),
        ("nothing", [], 0),
    ]  # fmt: skip
    out = []
    for name, layout, xcodegen_exit in layouts:
        script = Script(exits={"xcodegen": xcodegen_exit}, outputs={"xcodegen": "error: bad spec"})
        result, calls = with_builder(script, layout)(lambda b: b.project())
        out.append({"name": name, "files": [{"path": p, "kind": k} for p, k in layout],
                    "xcodegen_exit": xcodegen_exit, "result": result, "calls": calls})  # fmt: skip
    return out


def argv_file() -> str:
    """The full command list of build, test, archive and release_archive for each platform."""
    builds = [
        build_case(p, a, s)
        for p in PLATFORMS for a in ACTIONS for s in (None, "Custom_Scheme")
    ]  # fmt: skip
    failing = Script(list_output=json.dumps({"project": {"schemes": SCHEMES}}))
    failing.exits["xcodebuild"] = 65
    failing.outputs["xcodebuild"] = BAD_OUT
    failures = [build_case(p, a, "Custom_Scheme", failing)
                for p, a in (("ios", "test"), ("macos", "archive"))]  # fmt: skip
    short = AppleConfig(timeout_s=60)
    with_timeout = with_builder(Script(), cfg=short)(lambda b: b.build("macos", "build", "Demo"))
    custom = {"call": "build", "platform": "macos", "action": "build", "scheme": "Demo",
              "build_number": None, "config_timeout_s": 60.0, "result": with_timeout[0],
              "calls": with_timeout[1]}  # fmt: skip
    releases = [release_case(p, 7, s) for p in PLATFORMS for s in (None, "Custom_Scheme")]
    releases += [release_case("macos", 42, None, 65), release_case("ios", 0, "Custom_Scheme")]
    return dump({"placeholders": {"data": "<data>", "root": "<root>"},
                 "simulators": SIMULATORS, "schemes": SCHEMES,
                 "builds": builds + failures + [custom], "releases": releases,
                 "projects": layout_cases()})  # fmt: skip


# -- all files ----------------------------------------------------------------------------


def build_files() -> dict[str, str]:
    """Every golden Apple file as relative path -> text."""
    return {
        "parse-build.json": parse_file(),
        "build-report.json": report_file(),
        "schemes.json": schemes_file(),
        "devices.json": devices_file(),
        "argv.json": argv_file(),
        "listing.json": build_listing(),
    }


def problems(files: dict[str, str], out_dir: Path = OUT_DIR) -> list[str]:
    """Missing, stale and orphaned files compared with the folder (empty when current)."""
    disk = {k: v for k, v in read_files(out_dir).items() if k not in KEPT}
    found = [f"missing: {rel}" for rel in sorted(set(files) - set(disk))]
    found += [f"orphan: {rel}" for rel in sorted(set(disk) - set(files))]
    found += [f"stale: {rel}" for rel in sorted(set(files) & set(disk)) if files[rel] != disk[rel]]
    return found


def write_all(files: dict[str, str], out_dir: Path = OUT_DIR) -> list[str]:
    """Write the files, keeping the hand-written README; returns the paths that changed."""
    keep = {rel: (out_dir / rel).read_text("utf-8") for rel in KEPT if (out_dir / rel).is_file()}
    return write_files({**files, **keep}, out_dir)


def main(argv: list[str] | None = None) -> int:
    """Regenerate contracts/golden/apple, or with --check only compare."""
    parser = argparse.ArgumentParser(description="Export the golden Apple build and listing data.")
    parser.add_argument("--check", action="store_true", help="change nothing; fail if not current")
    args = parser.parse_args(argv)
    files = build_files()
    if args.check:
        found = problems(files)
        for line in found:
            print(line)
        print(f"{len(files)} apple files, {len(found)} out of date")
        return 1 if found else 0
    changed = write_all(files)
    print(f"{len(files)} apple files, {len(changed)} changed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
