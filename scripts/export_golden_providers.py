"""Record golden OpenAI Chat and Responses exchanges by running the Python provider offline.

Each case file holds the input request, every HTTP request the provider sent, the scripted HTTP
responses, the waits before retries (recorded, never slept) and the StreamItems or error the
provider produced. The port to TypeScript (U14) must reproduce all of it.
"""

import asyncio
import json
import os
import sys
from pathlib import Path
from typing import Any

import httpx

from forge.config import ProviderConfig
from forge.providers.base import ProviderError
from forge.providers.openai_compat import OpenAICompatProvider

sys.path.insert(0, str(Path(__file__).resolve().parent))  # the cases module sits next to us
from golden_provider_cases import Spec, chat_cases, responses_cases

ROOT = Path(__file__).resolve().parent.parent
OUT_DIR = ROOT / "contracts" / "golden" / "providers"
FOLDERS = ("openai_chat", "openai_responses")
KEY_ENV = "TEST_LLM_KEY"
# What httpx adds by itself; it says nothing about the provider's behaviour.
TRANSPORT_HEADERS = {"host", "content-length", "user-agent", "accept-encoding", "connection"}


def dump(data: object) -> str:
    """Deterministic JSON text: sorted keys, two-space indent, one trailing newline."""
    return json.dumps(data, indent=2, sort_keys=True, ensure_ascii=False) + "\n"


# ---- Recording -------------------------------------------------------------------------------


def make_provider(
    spec: Spec, wire: str, transport: httpx.AsyncBaseTransport, sleeps: list[float]
) -> OpenAICompatProvider:
    """The real Python provider, talking to the scripted transport; waits are only recorded."""

    async def record_sleep(seconds: float) -> None:
        sleeps.append(seconds)

    config = ProviderConfig(
        base_url=spec["base_url"],
        api_key_env=KEY_ENV,
        headers=spec["headers"],
        wire="responses" if wire == "responses" else "chat",
    )
    return OpenAICompatProvider(
        "test", config, retry_delays=spec["delays"], sleep=record_sleep, transport=transport
    )


def recorded_request(request: httpx.Request) -> dict[str, Any]:
    """An HTTP request as data: method, URL, provider-relevant headers and the JSON body."""
    headers = {k: v for k, v in request.headers.items() if k not in TRANSPORT_HEADERS}
    body = json.loads(request.content)
    return {"method": request.method, "url": str(request.url), "headers": headers, "body": body}


def recorded_response(scripted: Spec) -> Spec:
    """A scripted response as data; the body becomes its raw lines."""
    if "body" not in scripted:
        return scripted
    rest = {k: v for k, v in scripted.items() if k != "body"}
    return {**rest, "body_lines": scripted["body"].split("\n")}


async def run(name: str, spec: Spec, wire: str) -> Spec:
    """Run one case against the real provider and return the golden file's content."""
    exchanges: list[Spec] = []
    sleeps: list[float] = []

    def handler(request: httpx.Request) -> httpx.Response:
        scripted = spec["responses"][min(len(exchanges), len(spec["responses"]) - 1)]
        exchanges.append(
            {"request": recorded_request(request), "response": recorded_response(scripted)}
        )
        if "network_error" in scripted:
            raise httpx.ConnectError("refused", request=request)
        body = scripted["body"].encode()
        return httpx.Response(scripted["status"], headers=scripted["headers"], content=body)

    provider = make_provider(spec, wire, httpx.MockTransport(handler), sleeps)
    items: list[Spec] = []
    error: Spec | None = None
    try:
        async for item in provider.stream(spec["request"]):
            items.append(item.model_dump(mode="json"))
    except ProviderError as exc:
        error = {"kind": exc.kind, "message": str(exc), "retry_after_s": exc.retry_after_s}
    settings = {
        "base_url": spec["base_url"],
        "headers": spec["headers"],
        "wire": wire,
        "api_key_env": KEY_ENV,
        "api_key_value": spec["key"],
        "retry_delays": list(spec["delays"]),
    }
    return {
        "api": "openai_responses" if wire == "responses" else "openai_chat",
        "case": name,
        "description": spec["description"],
        "provider": settings,
        "chat_request": spec["request"].model_dump(mode="json"),
        "exchanges": exchanges,
        "sleeps": sleeps,
        "expected": {"items": items, "error": error},
    }


def build_files() -> dict[str, str]:
    """Every golden provider file as relative path -> text, including index.json."""
    saved = os.environ.get(KEY_ENV)
    files: dict[str, str] = {}
    try:
        for wire, folder, cases in (
            ("chat", FOLDERS[0], chat_cases()),
            ("responses", FOLDERS[1], responses_cases()),
        ):
            for name, spec in cases.items():
                os.environ.pop(KEY_ENV, None)
                if spec["key"]:
                    os.environ[KEY_ENV] = spec["key"]
                files[f"{folder}/{name}.json"] = dump(asyncio.run(run(name, spec, wire)))
    finally:
        if saved is None:
            os.environ.pop(KEY_ENV, None)
        else:
            os.environ[KEY_ENV] = saved
    files["index.json"] = dump({"files": sorted(files)})
    return files


def orphans(files: dict[str, str], out_dir: Path = OUT_DIR) -> list[str]:
    """Case files on disk that the export no longer produces."""
    found = [f"{f}/{p.name}" for f in FOLDERS for p in sorted((out_dir / f).glob("*.json"))]
    return [rel for rel in found if rel not in files]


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
    for rel in orphans(files, out_dir):
        (out_dir / rel).unlink()
        changed.append(rel)
    return changed


def out_of_date(files: dict[str, str], out_dir: Path = OUT_DIR) -> list[str]:
    """Relative paths that are missing, differ from the export, or are orphans."""
    bad = []
    for rel, text in files.items():
        target = out_dir / rel
        on_disk = (
            target.read_bytes().decode("utf-8").replace("\r\n", "\n") if target.is_file() else None
        )
        if on_disk != text:
            bad.append(rel)
    return bad + orphans(files, out_dir)


def main(argv: list[str]) -> int:
    """Regenerate contracts/golden/providers, or with --check only compare."""
    files = build_files()
    if "--check" in argv:
        bad = out_of_date(files)
        print(f"{len(files)} provider files, {len(bad)} out of date")
        for rel in bad:
            print(f"  {rel}")
        return 1 if bad else 0
    changed = write_files(files)
    print(f"{len(files)} provider files, {len(changed)} changed")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
