"""Golden files of the host worker's edge: Caddy's JSON for a list of live apps, and the host name
of an app per environment.

    uv run python scripts/export_caddy_golden.py            # write the two files
    uv run python scripts/export_caddy_golden.py --check    # fail if they are stale

Made by the product's own `caddy_config` and `app_host`; `export_contracts.py` writes them too.
"""

import sys
from dataclasses import asdict
from typing import Any

from export_common import CONTRACTS, files_of, prose

from forge_hostworker.edge import ASK_PORT, LiveApp, Upstream, caddy_config
from forge_hostworker.wire import app_host

LEGAL = "https://forge.example.com/legal"
DOWNLOADS = "/var/lib/caddy/forge-downloads"
API, WEB = Upstream("/api", "10.88.1.2:8000"), Upstream("/", "10.88.1.3:8080")


def app(
    name: str,
    environment: str = "production",
    *upstreams: Upstream,
    domains: tuple[str, ...] = (),
    downloads: bool = False,
) -> LiveApp:
    """A live app under apps.example (an API and a static web client unless said otherwise)."""
    return LiveApp(
        name,
        environment,
        app_host(name, environment, "apps.example"),
        upstreams or (API, WEB),
        domains,
        f"{DOWNLOADS}/{name}/windows" if downloads else "",
    )


def case(why: str, *apps: LiveApp, legal: str = LEGAL, port: int = ASK_PORT) -> dict[str, Any]:
    """One situation and the configuration the product makes of it."""
    return {
        "why": why,
        "apps": [asdict(a) for a in apps],
        "legal_base": legal,
        "ask_port": port,
        "config": caddy_config(list(apps), legal, port),
    }


def cases() -> list[dict[str, Any]]:
    """The situations: apps, environments, domains, routes, downloads and legal bases."""
    static = app("site", "production", Upstream("/", "10.88.2.2:8080"))
    proxy = app("api-only", "staging", Upstream("/", "10.88.3.2:8000"))
    routes = app("shop", "production", Upstream("/api/admin", "10.88.1.4:9000"),
                 Upstream("/api/", "10.88.1.2:8000"), Upstream("/ws_x", "10.88.1.5:8001"),
                 Upstream("/", "10.88.1.3:8080"))  # fmt: skip
    return [
        case("no app is live"),
        case("one app with an API and a web client", app("shop")),
        case("one app in staging and in production", app("shop"), app("shop", "staging")),
        case("several apps: static only, one service at /, both", static, proxy, app("shop")),
        case("no route at /: the rest of the host has no handler", app("hooks", "production", API)),
        case("four routes, the longest first, one written with a final slash", routes),
        case(
            "the customer's own domains, after the app's host",
            app("shop", domains=("shop.example.org", "www.shop.example.org")),
            app("blog", domains=("xn--bcher-kva.example",)),
        ),
        case("Windows downloads of one app only", app("shop", downloads=True), app("blog")),
        case("legal pages over plain http", app("shop"), legal="http://forge.internal/legal"),
        case("a legal base with a port", app("shop"), legal="https://forge.example.com:8443/legal"),
        case("http with a port", app("shop"), legal="http://10.90.0.1:8080/legal"),
        case("a legal base with a final slash", app("shop"), legal=LEGAL + "/"),
        case("a legal base without a path", app("shop"), legal="https://forge.example.com"),
        case("a legal base in a deeper folder", app("shop"), legal="https://example.com/a/b/legal"),
        case("another port for Caddy's TLS question", app("shop"), port=40001),
    ]


def product_bug(why: str, legal: str, right: str | None) -> dict[str, Any]:
    """A legal base the product takes but gives Caddy the wrong address for."""
    config = caddy_config([app("shop")], legal)
    [route] = config["apps"]["http"]["servers"]["apps"]["routes"]
    [upstream] = route["handle"][1]["routes"][0]["handle"][0]["upstreams"]
    return {"product_bug": why, "legal_base": legal, "dial": upstream["dial"], "right": right}


def caddy_vectors() -> dict[str, Any]:
    """caddy.json: the whole configuration per situation."""
    return {
        "how": prose(
            "caddy_config(apps, legal_base, ask_port) is what the host worker POSTs to",
            "http://127.0.0.1:2019/load. Compare as JSON, not as text: the order of the keys",
            "means nothing, the order of the lists does. The upstreams of an app come in already",
            "with the longest route first. `product_bugs` are legal bases whose `dial` a port must",
            "not copy: `right` is the address to use, null means refuse the base.",
        ),
        "cases": cases(),
        "product_bugs": [
            product_bug("an IPv6 host without a port gets none",
                        "https://[2001:db8::1]/legal", "[2001:db8::1]:443"),
            product_bug("a user name and password end up in the address",
                        "https://user:pass@forge.example.com/legal", None),
        ],
    }  # fmt: skip


def app_host_vectors() -> dict[str, Any]:
    """app_host.json: an app's host name in an environment."""
    asked = [
        ("shop", "production", "Apps.Example."),
        ("shop", "production", "apps.example"),
        ("shop", "staging", "apps.example"),
        ("shop", "staging", ".APPS.example.."),
        ("my-app-2", "production", "a.b.example.org"),
        ("my-app-2", "staging", "a.b.example.org"),
        ("shop", "production", "test"),
    ]
    return {
        "how": prose(
            "app_host(app, environment, apps_domain): <app>.<domain> in production, else",
            "<app>.staging.<domain>; the domain loses the dots at both ends and is written in",
            "lower case.",
        ),
        "cases": [
            {"app": a, "environment": e, "apps_domain": d, "host": app_host(a, e, d)}
            for a, e, d in asked
        ],
    }


def documents() -> dict[str, Any]:
    """The edge's files of `contracts/vectors/`."""
    return {"vectors/caddy.json": caddy_vectors(), "vectors/app_host.json": app_host_vectors()}


def main(argv: list[str]) -> int:
    """Write the files, or with --check only compare them."""
    changed = [
        name
        for name, text in sorted(files_of(documents()).items())
        if not (CONTRACTS / name).is_file()
        or (CONTRACTS / name).read_bytes() != text.encode("utf-8")
    ]
    if "--check" in argv:
        for name in changed:
            print(f"stale: {name}")
        return 1 if changed else 0
    for name in changed:
        (CONTRACTS / name).write_bytes(files_of(documents())[name].encode("utf-8"))
    print(f"2 files, {len(changed)} changed")
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
