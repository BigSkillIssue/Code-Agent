"""Record what `forge app new` and `forge apple new` write, for every feature combination.

Per combination one manifest lists each file by POSIX path, size, sha256 of the bytes as written
(so CRLF batch files hash as CRLF) and executable bit. Full text files are kept only for a few
standard combinations under `sample/`. The port to TypeScript (U39) must write the same bytes.
"""

import argparse
import hashlib
import itertools
import json
import struct
import sys
import tempfile
import zlib
from collections.abc import Sequence
from pathlib import Path
from typing import Any

from forge import app_cli, app_template, apple_template

ROOT = Path(__file__).resolve().parent.parent
OUT_DIR = ROOT / "contracts" / "golden" / "templates"
KEPT = {"README.md"}  # hand-written, not generated
PNG_MAGIC = b"\x89PNG\r\n\x1a\n"
SAMPLE_SUFFIX = ".golden"  # keeps a sample's .gitignore or .gitattributes from acting in this repo
NAME = "tally-notes"  # the fixed product name; the title follows from it ("Tally Notes")
APPLE_NAME = "Tally"
APPLE_BUNDLE = "com.example.tally"
VARIANTS: dict[str, dict[str, Any]] = {
    "digit-name-all": {"name": "9-lives", "title": "Nine Lives 2", "features": "all"},
    "one-letter-all": {"name": "a", "title": "A", "features": "all"},
    "own-domain-all": {"name": NAME, "apps_domain": "apps.test", "features": "all"},
    "dashes-android-windows": {
        "name": "my-app-2-go",
        "title": "My App - 2 Go",
        "features": ["android", "windows"],
    },
}
APPLE_CASES = {
    "standalone": (APPLE_NAME, APPLE_BUNDLE),
    "with-digits": ("Tally2", "com.example.tally-2"),
}


def dump(data: object) -> str:
    """Deterministic JSON text: sorted keys, two-space indent, one trailing newline."""
    return json.dumps(data, indent=2, sort_keys=True, ensure_ascii=False) + "\n"


def combos() -> list[tuple[str, ...]]:
    """Every subset of the optional features, in the engine's own feature order."""
    features = app_template.FEATURES
    return [tuple(c) for n in range(len(features) + 1) for c in itertools.combinations(features, n)]


def cli_features(asked: tuple[str, ...]) -> list[str]:
    """The features `forge app new` ends up with for the flags asked (app_cli's own function)."""
    flags = {f: f in asked for f in app_template.FEATURES}
    args = argparse.Namespace(**{**flags, "digital_goods": "digital_goods" in asked})
    return list(app_cli.features_of(args))


def combo_id(features: Sequence[str]) -> str:
    """File stem of a combination: `none` or the feature names joined by `+`."""
    return "+".join(features) or "none"


def png_content_hash(data: bytes) -> str:
    """sha256 over a PNG's chunks with the IDAT data decompressed (zlib builds differ in bytes)."""
    digest = hashlib.sha256()
    idat = b""
    pos = 8
    while pos < len(data):
        (length,) = struct.unpack(">I", data[pos : pos + 4])
        kind, body = data[pos + 4 : pos + 8], data[pos + 8 : pos + 8 + length]
        pos += 12 + length  # length, kind, data, crc (the crc covers compressed bytes too)
        if kind == b"IDAT":
            idat += body
            continue
        if idat:
            digest.update(b"IDAT" + zlib.decompress(idat))
            idat = b""
        digest.update(kind + body)
    return digest.hexdigest()


def ico_content_hash(data: bytes) -> str:
    """sha256 over an ICO's header, entry shapes (not sizes or offsets) and image contents."""
    digest = hashlib.sha256(data[:6])
    count = struct.unpack("<H", data[4:6])[0]
    for n in range(count):
        row = data[6 + 16 * n : 22 + 16 * n]
        size, offset = struct.unpack("<II", row[8:16])
        image = data[offset : offset + size]
        digest.update(row[:8])
        digest.update(png_content_hash(image).encode() if image[:8] == PNG_MAGIC else image)
    return digest.hexdigest()


def content_hash(path: str, data: bytes) -> str | None:
    """The hash an image port must match, or None for files compared by their bytes."""
    if data[:8] == PNG_MAGIC:
        return png_content_hash(data)
    if path.endswith(".ico"):
        return ico_content_hash(data)
    return None


def executable(path: Path, data: bytes, chmods: bool) -> bool:
    """The executable bit the engine gave the file; `chmods` says whether it ever chmods."""
    if not chmods:
        return False
    if sys.platform == "win32":  # the mode is not kept there; use the engine's own rule
        return data.startswith(b"#!")
    return bool(path.stat().st_mode & 0o111)


def entry(root: Path, path: Path, chmods: bool) -> dict[str, Any]:
    """Manifest line of one written file."""
    data = path.read_bytes()
    rel = path.relative_to(root).as_posix()
    try:
        data.decode("utf-8")
        binary = b"\0" in data
    except UnicodeDecodeError:
        binary = True
    line: dict[str, Any] = {
        "path": rel,
        "executable": executable(path, data, chmods),
        "binary": binary,
        "crlf": b"\r\n" in data,
    }
    image = content_hash(rel, data)
    if image is None:
        return line | {"size": len(data), "sha256": hashlib.sha256(data).hexdigest()}
    # Compressed bytes depend on the zlib build: they are informational, only content counts.
    byte_hash = hashlib.sha256(data).hexdigest()
    return line | {"content_sha256": image, "bytes_size": len(data), "bytes_sha256": byte_hash}


def strip_volatile(text: str) -> str:
    """A manifest without the zlib-dependent byte facts of images, for comparing."""
    data = json.loads(text)
    if isinstance(data, dict) and "files" in data and isinstance(data["files"], list):
        for line in data["files"]:
            if isinstance(line, dict):
                line.pop("bytes_size", None)
                line.pop("bytes_sha256", None)
    return dump(data)


def manifest(
    inputs: dict[str, Any], written: list[Path], root: Path, chmods: bool
) -> dict[str, Any]:
    """The manifest of one generated product."""
    files = sorted((entry(root, p, chmods) for p in written), key=lambda e: e["path"])
    total = sum(f.get("size", 0) for f in files)  # images (no "size") are not summed
    return {
        "inputs": inputs,
        "files": files,
        "totals": {"files": len(files), "bytes_without_images": total},
    }


def generate(name: str, title: str | None, features: list[str], domain: str | None) -> Any:
    """Run `write_app` into a temporary folder; return (folder holder, manifest, root, files)."""
    kwargs: dict[str, Any] = {"features": features}
    if domain:
        kwargs["apps_domain"] = domain
    holder = tempfile.TemporaryDirectory()
    root = Path(holder.name) / "product"
    written = app_template.write_app(root, name, title, **kwargs)
    inputs = {
        "name": name,
        "title": title or app_template.title_of(name),
        "features": features,
        "apps_domain": domain or app_template.APPS_DOMAIN,
    }
    return holder, manifest(inputs, written, root, True), root, written


def sample_files(prefix: str, root: Path, written: list[Path]) -> dict[str, str]:
    """Text copies of a product's files; binaries and CRLF files are left to the manifest."""
    files: dict[str, str] = {}
    for path in written:
        data = path.read_bytes()
        if b"\0" in data or b"\r" in data:
            continue
        try:
            text = data.decode("utf-8")
        except UnicodeDecodeError:
            continue
        files[f"sample/{prefix}/{path.relative_to(root).as_posix()}{SAMPLE_SUFFIX}"] = text
    return files


def fullstack_files(wanted: set[str] | None) -> dict[str, str]:
    """Manifests (and samples) of every full-stack combination and variant."""
    out: dict[str, str] = {}
    jobs: list[tuple[str, str, list[str], dict[str, Any]]] = []
    for features in combos():
        inputs = {"name": NAME, "title": None, "domain": None}
        jobs.append((f"fullstack/{combo_id(features)}", NAME, list(features), inputs))
    for label, v in VARIANTS.items():
        feats = list(app_template.FEATURES) if v["features"] == "all" else list(v["features"])
        inputs = {"name": v["name"], "title": v.get("title"), "domain": v.get("apps_domain")}
        jobs.append((f"fullstack-variants/{label}", v["name"], feats, inputs))
    for ident, name, features, inputs in jobs:
        if wanted is not None and ident not in wanted:
            continue
        holder, data, root, written = generate(name, inputs["title"], features, inputs["domain"])
        with holder:
            data["reachable_from_cli_flags"] = cli_features(tuple(features)) == features
            out[f"manifests/{ident}.json"] = dump(data)
            if ident == "fullstack/none":
                out |= sample_files("fullstack", root, written)
            if ident == f"fullstack/{combo_id(app_template.FEATURES)}":
                out |= sample_files("fullstack-all", root, written)
    return out


def apple_files(wanted: set[str] | None) -> dict[str, str]:
    """Manifests (and the sample) of the standalone Apple app (`forge apple new`)."""
    out: dict[str, str] = {}
    for label, (name, bundle) in APPLE_CASES.items():
        ident = f"apple/{label}"
        if wanted is not None and ident not in wanted:
            continue
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder) / "app"
            written = apple_template.write_app(root, name, bundle)
            inputs = {"name": name, "bundle_id": bundle}
            out[f"manifests/{ident}.json"] = dump(manifest(inputs, written, root, False))
            if ident == "apple/standalone":
                out |= sample_files("apple", root, written)
    return out


def problem(call: Any, *args: Any) -> dict[str, Any]:
    """What a validator answers: its text, or None when the input is fine."""
    return {"input": list(args), "problem": call(*args) or None}


def failure(label: str, *args: Any, **kwargs: Any) -> dict[str, Any]:
    """What `write_app` raises for a bad request; folders in messages are made generic."""
    with tempfile.TemporaryDirectory() as folder:
        root = Path(folder) / "product"
        if label == "folder_not_empty":
            root.mkdir()
            (root / "x.txt").write_text("x")
        try:
            app_template.write_app(root, *args, **kwargs)
        except (ValueError, FileExistsError, FileNotFoundError) as exc:
            message = str(exc).replace(str(root), "<folder>")
            return {"case": label, "error": type(exc).__name__, "message": message}
    return {"case": label, "error": None, "message": ""}


def rejections() -> str:
    """Names, titles, bundle ids and requests the code refuses, with its exact messages."""
    names = ["Bad_Name", "", "a" * 41, "1abc", "-x", "tally notes", "UPPER", "ok-name", "a" * 40]
    titles = ["", "a" * 61, "-Lead", "Bad_Title", "Tally & Co", "Ok Title", "A" * 60]
    apple_names = ["Tally", "1Tally", "Tal-ly", "A" * 31, "A" * 30]
    bundles = ["com.example.tally", "tally", "com..x", "com.exa mple.x", "com.example.t-1"]
    data = {
        "app_names": [problem(app_template.name_problem, n) for n in names],
        "app_titles": [problem(app_template.title_problem, t) for t in titles],
        "apple_names": [problem(apple_template.name_problem, n) for n in apple_names],
        "apple_bundle_ids": [problem(apple_template.bundle_problem, b) for b in bundles],
        "write_app": [
            failure("unknown_feature", NAME, None, ["nope"]),
            failure("unknown_features_sorted", NAME, None, ["zzz", "aaa"]),
            failure("folder_not_empty", NAME, None, []),
        ],
    }
    return dump(data)


def icon_colours() -> str:
    """Top and bottom colour of the Apple placeholder icon for every hue byte (0 to 255)."""
    rows = []
    for byte in range(256):
        top = apple_template.rgb(byte / 255, 0.45, 0.95)
        rows.append([*top, *apple_template.rgb(byte / 255, 0.8, 0.55)])
    return "[\n" + ",\n".join(f"  {json.dumps(row)}" for row in rows) + "\n]\n"


def build_files(wanted: set[str] | None = None) -> dict[str, str]:
    """Every golden template file as relative path -> text; `wanted` limits manifest ids."""
    files = fullstack_files(wanted) | apple_files(wanted)
    if wanted is None:
        files["rejections.json"] = rejections()
        files["icon-colours.json"] = icon_colours()
        files["index.json"] = dump({"files": sorted(files)})
    return files


def on_disk(out_dir: Path = OUT_DIR) -> list[str]:
    """Every generated file below the folder (all but the hand-written ones), relative."""
    found = [p.relative_to(out_dir).as_posix() for p in sorted(out_dir.rglob("*")) if p.is_file()]
    return [rel for rel in found if rel not in KEPT]


def write_files(files: dict[str, str], out_dir: Path = OUT_DIR) -> list[str]:
    """Write all files and delete orphans; returns the relative paths that changed."""
    changed: list[str] = []
    for rel, text in files.items():
        target = out_dir / rel
        if target.is_file() and target.read_bytes() == text.encode("utf-8"):
            continue
        target.parent.mkdir(parents=True, exist_ok=True)
        with target.open("w", encoding="utf-8", newline="\n") as handle:
            handle.write(text)
        changed.append(rel)
    for rel in on_disk(out_dir):
        if rel not in files:
            (out_dir / rel).unlink()
            changed.append(rel)
    for folder in sorted(out_dir.rglob("*"), reverse=True):
        if folder.is_dir() and not any(folder.iterdir()):
            folder.rmdir()
    return changed


def out_of_date(files: dict[str, str], out_dir: Path = OUT_DIR, orphans: bool = True) -> list[str]:
    """Relative paths that are missing or differ, plus orphans on disk."""
    bad = []
    for rel, text in files.items():
        target = out_dir / rel
        found = (
            target.read_bytes().decode("utf-8").replace("\r\n", "\n") if target.is_file() else None
        )
        if found is not None and rel.startswith("manifests/"):
            found, text = strip_volatile(found), strip_volatile(text)
        if found != text:
            bad.append(rel)
    return bad + ([r for r in on_disk(out_dir) if r not in files] if orphans else [])


def main(argv: list[str]) -> int:
    """Regenerate contracts/golden/templates, or with --check only compare."""
    files = build_files()
    if "--check" in argv:
        bad = out_of_date(files)
        print(f"{len(files)} template files, {len(bad)} out of date")
        for rel in bad:
            print(f"  {rel}")
        return 1 if bad else 0
    changed = write_files(files)
    print(f"{len(files)} template files, {len(changed)} changed")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
