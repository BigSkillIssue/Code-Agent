"""Example cases of the host worker's wire models (plans, jobs, join, usage, downloads), and the
helpers every example section uses; `export_wire_examples.py` turns them into contract files.

Each section maps a model name to `(valid inputs, invalid inputs)`, each a list of `(why, input)`.
The cases of the Python tests that check these models directly are here under the same words
(`test_plans_hold_names_not_values`, `test_keys_and_endpoint_are_validated_before_the_code_is_
spent`, `test_the_poll_answer_names_the_roles_and_an_old_answer_means_apps`).
"""

import base64
import hashlib
from typing import Any

JOB = "a" * 32
PROJECT = "0123456789abcdef" * 2
SHA = "ab" * 32
Case = tuple[str, dict[str, Any]]
Cases = dict[str, tuple[list[Case], list[Case]]]  # model -> (valid, invalid)


def key32(seed: str) -> str:
    """A base64 key of 32 bytes (as `wg pubkey` prints one), the same helper as the tests'."""
    return base64.b64encode(hashlib.sha256(seed.encode()).digest()).decode()


def b64(data: bytes) -> str:
    """Standard base64 with padding."""
    return base64.b64encode(data).decode()


def but(base: dict[str, Any], **changes: Any) -> dict[str, Any]:
    """A copy of `base` with fields changed; the value `...` leaves a field out."""
    merged = base | changes
    return {name: value for name, value in merged.items() if value is not ...}


API = {
    "name": "api",
    "runtime": "python3.12",
    "image": "runtime/python:3.12",
    "root": "server",
    "build": ["uv", "sync", "--locked", "--no-dev"],
    "command": ["uvicorn", "app.main:create_app", "--factory"],
    "output": "dist",
    "port": 8000,
    "health": "/healthz",
    "route": "/api",
    "env": {"LOG_LEVEL": "info"},
    "secrets": ["MAPS_KEY"],
    "check_build": ["uv", "sync", "--locked"],
    "test": ["pytest", "-q"],
    "migrate": ["alembic", "upgrade", "head"],
}
WEB = {"name": "web", "runtime": "static", "image": "runtime/static:1", "port": 8080}
BASE = {
    "name": "api",
    "runtime": "python3.12",
    "image": "runtime/python:3.12",
    "command": ["x"],
    "port": 8000,
}  # test_plans_hold_names_not_values
PLAN = {
    "app": "shop",
    "environment": "staging",
    "release": 1,
    "services": [API, WEB],
    "database": True,
    "storage_gb": 5,
    "limits": {"cpus": 2, "memory_mb": 1024, "pids": 512},
    "build_image_network": "forge-build",
}
BLOB = {"id": "b" * 32, "owner": "p-0123", "size": 4096, "sha256": SHA}
ANDROID = {"image": "forge/android-build:35", "version_code": 7, "version_name": "1.2.0"}
STOP = {"id": JOB, "kind": "stop", "app": "shop", "environment": "staging"}
RELEASE: dict[str, object] = {
    "id": JOB,
    "kind": "release",
    "app": "shop",
    "environment": "staging",
    "plan": PLAN,
    "domains": [],
    "android": None,
    "sql": None,
    "blob": None,
    "timeout_s": 600.5,
}
JOIN = {
    "code": "fjn_" + "c" * 40,
    "public_key": key32("x25519"),
    "wg_public_key": key32("wg"),
    "endpoint": "[2001:db8::1]:51820",
}
DOWNLOAD = {"name": "Shop-win-Setup.exe", "size": 1234, "sha256": "AB" * 32}
USAGE = {
    "app": "shop",
    "environment": "production",
    "containers": 2,
    "running": 2,
    "cpu_percent": 12.5,
    "memory_mb": 300.25,
    "net_rx_mb": 1.5,
    "net_tx_mb": 0.5,
    "disk_mb": 40,
}


def host_plans() -> Cases:
    """Limits, ServicePlan, DeployPlan, AndroidBuild, SqlQuery."""
    return {
        "Limits": (
            [("all fields", {"cpus": 2.5, "memory_mb": 1024, "pids": 512}), ("defaults", {})],
            [
                ("cpus 0", {"cpus": 0}),
                ("cpus over 16", {"cpus": 16.5}),
                ("memory under 64", {"memory_mb": 63}),
                ("pids over 4096", {"pids": 4097}),
            ],
        ),
        "ServicePlan": (
            [
                ("all fields", API),
                ("static without command", WEB),
                ("check_build empty, not None", but(BASE, check_build=[])),
            ],
            [
                ("secrets hold values", but(BASE, secrets=["sk_live_123"])),
                ("env sets PORT", but(BASE, env={"PORT": "1"})),
                ("root ../x", but(BASE, root="../x")),
                ("root /etc", but(BASE, root="/etc")),
                ("bad image", but(BASE, image="Bad Image")),
                ("python without command", but(BASE, command=[])),
                ("runtime ruby", but(BASE, runtime="ruby")),
                ("health without slash", but(BASE, health="healthz")),
                ("root with a drive", but(BASE, root="C:/x")),
                ("root with backslashes", but(BASE, root="a\\..\\b")),
                ("output absolute", but(BASE, output="\\dist")),
                ("env name lower case", but(BASE, env={"log_level": "info"})),
                ("secret named HOME", but(BASE, secrets=["HOME"])),
                ("route without slash", but(BASE, route="api")),
                ("port under 1024", but(BASE, port=1023)),
                ("name upper case", but(BASE, name="Api")),
                ("build is null", but(BASE, build=None)),
                # null inside a list or a dict: Python refuses it, Go must not read it as ""
                ("a null command word", but(BASE, command=[None])),
                ("a null build word", but(BASE, build=[None])),
                ("a null setting", but(BASE, env={"A": None})),
                ("a null secret name", but(BASE, secrets=[None])),
                ("a null check_build word", but(BASE, check_build=["uv", None])),
                ("a null test word", but(BASE, test=[None])),
                ("a null migrate word", but(BASE, migrate=[None])),
                ("health is null", but(BASE, health=None)),
                ("env with 65 names", but(BASE, env={f"K{i}": "v" for i in range(65)})),
            ],
        ),
        "DeployPlan": (
            [
                ("all fields", PLAN),
                (
                    "defaults",
                    {"app": "shop", "environment": "production", "release": 3, "services": [WEB]},
                ),
            ],
            [
                ("the same service twice", but(PLAN, services=[API, API])),
                ("two services on one port", but(PLAN, services=[API, but(WEB, port=8000)])),
                ("app staging is reserved", but(PLAN, app="staging")),
                ("app www is reserved", but(PLAN, app="www")),
                ("no services", but(PLAN, services=[])),
                ("release 0", but(PLAN, release=0)),
                ("environment dev", but(PLAN, environment="dev")),
                ("storage over 100", but(PLAN, storage_gb=101)),
                ("limits cpus 0", but(PLAN, limits={"cpus": 0})),
                ("network upper case", but(PLAN, build_image_network="Forge")),
            ],
        ),
        "AndroidBuild": (
            [("all fields", ANDROID)],
            [
                ("version_code 0", but(ANDROID, version_code=0)),
                ("version_code too high", but(ANDROID, version_code=2_100_000_001)),
                ("version_name starts with a dot", but(ANDROID, version_name=".1")),
                ("bad image", but(ANDROID, image="Bad")),
            ],
        ),
        "SqlQuery": (
            [
                ("all fields", {"query": "UPDATE t SET x = 1", "write": True, "timeout_s": 120}),
                ("defaults", {"query": "SELECT 1"}),
            ],
            [
                ("empty query", {"query": ""}),
                ("timeout 0", {"query": "x", "timeout_s": 0}),
                ("timeout over 120", {"query": "x", "timeout_s": 121}),
            ],
        ),
    }


def host_jobs() -> Cases:
    """BlobRef, HostJob, PollRequest, PollAnswer and the job's results."""
    blob_job = {
        "id": JOB,
        "kind": "blob_put",
        "app": "blobs",
        "environment": "production",
        "blob": BLOB,
    }
    return {
        "BlobRef": (
            [("all fields", BLOB)],
            [
                ("an unknown field", but(BLOB, extra=1)),
                ("sha256 upper case", but(BLOB, sha256="AB" * 32)),
                ("size over 50 GiB", but(BLOB, size=50 * 1024**3 + 1)),
                ("owner starts with a dash", but(BLOB, owner="-x")),
                ("short id", but(BLOB, id="b" * 31)),
            ],
        ),
        "HostJob": (
            [
                ("all fields", RELEASE),
                ("a stop job", STOP),
                (
                    "a domains job",
                    but(
                        STOP,
                        kind="domains",
                        domains=["shop.example.com", "xn--bcher-kva.example", "a.io"],
                    ),
                ),
                ("an android job", but(STOP, kind="android", android=ANDROID)),
                ("a sql job", but(STOP, kind="sql", sql={"query": "SELECT 1"})),
                ("a blob job", blob_job),
            ],
            [
                ("the plan of another app", but(RELEASE, app="other")),
                ("the plan of another environment", but(RELEASE, environment="production")),
                ("a stop job with a plan", but(RELEASE, kind="stop")),
                ("a release job without a plan", but(STOP, kind="release")),
                ("an android job without a build", but(STOP, kind="android")),
                ("a stop job with an android build", but(STOP, android=ANDROID)),
                ("a blob job without a blob", but(blob_job, blob=None)),
                ("a stop job with a blob", but(STOP, blob=BLOB)),
                ("app www is reserved", but(STOP, app="www")),
                ("a domain with an underscore", but(STOP, kind="domains", domains=["bad_x.com"])),
                ("a domain in upper case", but(STOP, kind="domains", domains=["Example.com"])),
                ("a null domain", but(STOP, kind="domains", domains=[None])),
                ("timeout 0", but(STOP, timeout_s=0)),
                ("timeout over 6 h", but(STOP, timeout_s=21601)),
                ("kind explode", but(STOP, kind="explode")),
                ("id upper case", but(STOP, id="A" * 32)),
                ("a blob with an unknown field", but(blob_job, blob=but(BLOB, extra=1))),
            ],
        ),
        "PollRequest": (
            [
                ("all fields", {"free_slots": 2, "version": "1.4.0", "running": [JOB]}),
                ("defaults: running None", {"free_slots": 1}),
                ("nothing running", {"free_slots": 8, "running": []}),
            ],
            [
                ("no free slot", {"free_slots": 0}),
                ("9 free slots", {"free_slots": 9}),
                ("version over 40", {"free_slots": 1, "version": "v" * 41}),
                ("17 running", {"free_slots": 1, "running": [JOB] * 17}),
                ("running is text", {"free_slots": 1, "running": JOB}),
                ("a null running job", {"free_slots": 1, "running": [None]}),
                ("version is null", {"free_slots": 1, "version": None}),
            ],
        ),
        "PollAnswer": (
            [
                ("all fields", {"job": STOP, "roles": ["apps", "storage"], "mesh_revision": 7}),
                ("defaults", {}),
                ("an older server", {"job": None}),
                ("an unknown role is left out", {"job": None, "roles": ["storage", "future"]}),
                ("no roles", {"roles": []}),
                ("a null role is left out", {"roles": ["db", None]}),
            ],
            [
                ("mesh_revision negative", {"mesh_revision": -1}),
                ("five roles", {"roles": ["apps", "db", "ai", "storage", "apps"]}),
                ("roles is text", {"roles": "apps"}),
                ("a job without id", {"job": but(STOP, id=...)}),
            ],
        ),
        "ServiceState": (
            [("all fields", {"name": "api", "container": "shop-api-1", "healthy": True})],
            [("bad name", {"name": "1api", "container": "c", "healthy": True})],
        ),
        "CheckState": (
            [
                ("all fields", {"name": "api: tests", "ok": False, "detail": "1 failed"}),
                ("defaults", {"name": "api: tests", "ok": True}),
            ],
            [("name over 80", {"name": "n" * 81, "ok": True})],
        ),
        "JobResult": (
            [
                (
                    "all fields",
                    {
                        "ok": False,
                        "release": 2,
                        "rolled_back": True,
                        "error": "unhealthy",
                        "hint": "see the log",
                        "log_tail": "boom\n",
                        "seconds": 12.5,
                        "services": [{"name": "api", "container": "c1", "healthy": False}],
                        "checks": [{"name": "api: tests", "ok": True, "detail": ""}],
                    },
                ),
                ("defaults", {"ok": True}),
            ],
            [
                ("release negative", {"ok": True, "release": -1}),
                ("seconds negative", {"ok": True, "seconds": -0.5}),
                ("ok is null", {"ok": None}),
            ],
        ),
    }


def host_others() -> Cases:
    """Join, usage, sealed secrets and downloads."""
    return {
        "JoinRequest": (
            [
                ("all fields", JOIN),
                ("defaults", but(JOIN, endpoint=...)),
                ("an IPv4 endpoint", but(JOIN, endpoint="198.51.100.4:51820")),
                ("a named endpoint", but(JOIN, endpoint="node.example.com:51820")),
            ],
            [
                ("wg key not base64", but(JOIN, wg_public_key="not base64!")),
                ("wg key of 31 bytes", but(JOIN, wg_public_key=b64(b"x" * 31))),
                ("key of 33 bytes", but(JOIN, public_key=b64(b"x" * 33))),
                ("key without padding", but(JOIN, public_key=key32("p").rstrip("="))),
                (
                    "key with a line break",
                    but(JOIN, wg_public_key=key32("p")[:20] + "\n" + key32("p")[20:]),
                ),
                ("endpoint without port", but(JOIN, endpoint="203.0.113.7")),
                ("endpoint port 0", but(JOIN, endpoint="203.0.113.7:0")),
                ("endpoint port 70000", but(JOIN, endpoint="203.0.113.7:70000")),
                ("endpoint [not-an-ip]", but(JOIN, endpoint="[not-an-ip]:51820")),
                ("endpoint with a space", but(JOIN, endpoint="bad host:51820")),
                ("endpoint with a line break", but(JOIN, endpoint="evil.example.com\n:51820")),
                ("IPv4 in brackets", but(JOIN, endpoint="[198.51.100.4]:51820")),
                ("IPv6 without brackets", but(JOIN, endpoint="2001:db8::1:51820")),
                ("code over 200", but(JOIN, code="c" * 201)),
                ("an unknown field", but(JOIN, name="x")),
            ],
        ),
        "JoinAnswer": (
            [
                (
                    "all fields",
                    {
                        "host_id": "0123456789abcdef",
                        "name": "db-1",
                        "roles": ["db", "ai"],
                        "token": "fhw_" + "t" * 40,
                    },
                )
            ],
            [
                (
                    "no roles",
                    {"host_id": "0123456789abcdef", "name": "n", "roles": [], "token": "t"},
                ),
                (
                    "role gpu",
                    {"host_id": "0123456789abcdef", "name": "n", "roles": ["gpu"], "token": "t"},
                ),
                (
                    "a null role",
                    {
                        "host_id": "0123456789abcdef",
                        "name": "n",
                        "roles": ["db", None],
                        "token": "t",
                    },
                ),
                ("short host_id", {"host_id": "0123", "name": "n", "roles": ["db"], "token": "t"}),
            ],
        ),
        "AppUsage": (
            [("all fields", USAGE), ("defaults", {"app": "shop", "environment": "staging"})],
            [
                ("cpu negative", but(USAGE, cpu_percent=-1)),
                ("environment dev", but(USAGE, environment="dev")),
            ],
        ),
        "HostUsage": (
            [("all fields", {"apps": [USAGE], "disk_free_gb": 12.75}), ("defaults", {})],
            [
                ("disk negative", {"disk_free_gb": -1}),
                ("a bad app", {"apps": [but(USAGE, app="X")]}),
            ],
        ),
        "SealedSecrets": (
            [
                (
                    "all fields",
                    {"ephemeral": key32("e"), "nonce": b64(b"n" * 12), "sealed": b64(b"s" * 40)},
                )
            ],
            [("nonce over 40", {"ephemeral": key32("e"), "nonce": "n" * 41, "sealed": "s"})],
        ),
        "DownloadFile": (
            [("all fields", DOWNLOAD)],
            [
                ("sha256 lower case", but(DOWNLOAD, sha256=SHA)),
                ("hidden name", but(DOWNLOAD, name=".x")),
                ("size negative", but(DOWNLOAD, size=-1)),
            ],
        ),
        "AppDownloads": (
            [
                ("all fields", {"app": "shop", "files": [DOWNLOAD]}),
                ("no files", {"app": "shop", "files": []}),
            ],
            [
                ("11 files", {"app": "shop", "files": [DOWNLOAD] * 11}),
                ("files missing", {"app": "shop"}),
            ],
        ),
        "DownloadsList": (
            [("all fields", {"apps": [{"app": "shop", "files": [DOWNLOAD]}]}), ("defaults", {})],
            [("a bad app", {"apps": [{"app": "Bad", "files": []}]})],
        ),
    }
