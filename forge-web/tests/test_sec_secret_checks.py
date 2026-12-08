"""SEC-W7: recovery codes a stolen database does not give away, and secrets that are checked
without crashing.

Recovery codes were 8 characters (about 40 bits) stored as unsalted SHA-256, and characters
outside their alphabet were dropped silently. Every secret compared with `compare_digest` raised
TypeError for text that is not ASCII (a cookie, header, query or JSON value), so a stray
character was a server error instead of a "no". The vault let a plaintext that is not UTF-8 out
as UnicodeDecodeError, and any hex at all (even `00ff`) passed as the master key.
"""

import base64
import hashlib
import hmac
import math
import re
import time
from collections.abc import Iterator
from pathlib import Path
from typing import Any

import httpx
import pytest
from cryptography.fernet import Fernet
from sqlalchemy import update

from forge_web.auth import oauth, second_factor
from forge_web.auth.oauth_providers import claims_problem
from forge_web.auth.totp import (
    RECOVERY_ALPHABET,
    code_hash,
    new_recovery_codes,
    new_secret,
    secret_bytes,
    totp,
    verify,
)
from forge_web.billing.relay_tokens import payments_of
from forge_web.billing.webhooks import signature_ok
from forge_web.cli import main
from forge_web.db.models import Project, User
from forge_web.gateway.tokens import parse_token, run_token
from forge_web.hosting.mail_relay import relay_token
from forge_web.preview_auth import COOKIE_NAME, Grant, PreviewAccess, Target
from forge_web.vault import KEY_FILE, MasterKeyError, Vault, VaultError, load_master_key, sign
from support import LiveServer, WebClient, person
from test_gateway import call, token, world  # noqa: F401 (a fixture)
from test_oauth import FakeIdP, live_server
from test_oauth import settings as oauth_settings

PASSWORD = "correct horse battery"
VECTORS = Path(__file__).resolve().parent.parent / "contracts" / "vectors"
NOT_ASCII = "é" * 43  # as long as a real signature
ARABIC_DIGITS = "٢٨٧٠٨٢"


def raw(text: str) -> bytes:
    """A header value as a browser may send it: UTF-8 bytes (servers read them as Latin-1)."""
    return text.encode("utf-8")


# Finding 1 and 5: recovery codes --------------------------------------------------------------


def test_new_recovery_codes_have_at_least_80_bits() -> None:
    codes = new_recovery_codes()
    assert len(codes) == len(set(codes)) == 10
    group = f"[{RECOVERY_ALPHABET}]{{4}}"
    for code in codes:
        assert re.fullmatch(f"{group}(-{group}){{4}}", code), code
        letters = len(code.replace("-", ""))
        assert letters * math.log2(len(RECOVERY_ALPHABET)) >= 80


def test_codes_from_before_keep_working() -> None:
    """Old 8-character codes hash as they always did, so nobody is locked out."""
    old = hashlib.sha256(b"k7mqx2pd").hexdigest()
    assert code_hash("k7mq-x2pd") == code_hash("K7MQ X2PD") == code_hash(" k7mqx2pd\n") == old
    new = new_recovery_codes(1)[0]
    assert code_hash(new.upper().replace("-", " ")) == code_hash(new) is not None


def test_any_dash_separates_as_before() -> None:
    """Phones and word processors turn '-' into U+2011 or U+2013; the code is still the code."""
    for dash in ("\u2010", "\u2011", "\u2012", "\u2013", "\u2014"):
        assert code_hash(f"k7mq{dash}x2pd") == code_hash("k7mqx2pd") is not None
    assert code_hash("k7mq\u2212x2pd") is None  # the minus sign is no dash (category Sm)


@pytest.mark.parametrize(
    "typed",
    [
        "ké7mq-x2pd",  # used to equal k7mqx2pd: the é was dropped
        "K7mq-x2pd",  # the Kelvin sign, which lower() turns into "k"
        "İ",  # lower() gives "i" plus a combining dot
        "k0mq-x2pd",  # 0 is not in the alphabet
        "k7mq_x2pd",
        "",
        " - ",
    ],
)
def test_codes_with_other_characters_are_refused(typed: str) -> None:
    assert code_hash(typed) is None


# Finding 2: secrets that are not ASCII answer "no" -------------------------------------------


def test_totp_takes_ascii_digits_only() -> None:
    secret, now = new_secret(), 1_700_000_000.0
    right = totp(secret_bytes(secret), now)
    fullwidth = "".join(chr(ord(d) + 0xFEE0) for d in right)  # the same code, fullwidth
    for typed in (ARABIC_DIGITS, fullwidth, "１２３４５６", "12345é"):
        assert verify(secret, typed, now, last_step=0) is None
    assert verify(secret, right, now, last_step=0) == int(now // 30)


def test_signed_values_with_a_non_ascii_signature_are_refused() -> None:
    vault = Vault(bytes(range(32)))
    key = vault.derive("gateway-token")
    good = run_token(key, "chat-1", 1)
    assert parse_token(key, good) == ("chat-1", 1)
    assert parse_token(key, good.rpartition(".")[0] + "." + NOT_ASCII) is None
    assert parse_token(key, "fwg.chat-1.1.\ud800") is None  # a lone surrogate from JSON
    assert parse_token(key, f"fwg.chat-1.².{sign(key, 'chat-1.²')}") is None  # signed, not ASCII
    preview = PreviewAccess(vault.derive("preview"))
    grant = Grant("u", "s", "p", 5173, time.time() + 60)
    target = Target("p", 5173, "http://p5173-p.localhost")
    cookie = preview.cookie_value(grant)
    assert preview.read_cookie(cookie, target) is not None
    assert preview.read_cookie(cookie.rpartition(".")[0] + "." + NOT_ASCII, target) is None
    services: Any = type("S", (), {"vault": vault})()
    pending = f"user-1.{int(time.time()) + 60}"
    assert second_factor.pending_user(services, f"{pending}.{NOT_ASCII}") is None
    flow = oauth.Flow("github", "state", "verifier", "nonce", "login", "/", "", "", 9e9)
    sealed = oauth.seal(oauth.flow_key(services), flow)
    assert oauth.unseal(oauth.flow_key(services), sealed) == flow
    assert oauth.unseal(oauth.flow_key(services), sealed.rpartition(".")[0] + ".é") is None


def test_other_secrets_compared_as_bytes() -> None:
    """The same mistake elsewhere: Stripe's signature header and an ID token's nonce."""
    now, payload = time.time(), b"{}"
    mac = hmac.new(b"whsec", f"{int(now)}.".encode() + payload, hashlib.sha256).hexdigest()
    assert signature_ok(payload, f"t={int(now)},v1={mac}", "whsec", now)
    assert not signature_ok(payload, f"t={int(now)},v1=é{mac[1:]}", "whsec", now)
    assert not signature_ok(payload, f"t=²,v1={mac}", "whsec", now)  # int("²") would raise
    issuers = ("https://accounts.google.com",)
    claims = {"iss": issuers[0], "aud": "app", "exp": now + 60, "nonce": "nönce", "sub": "1"}
    assert claims_problem(claims, issuers, "app", "nonce", now)
    assert claims_problem(claims, issuers, "app", "nönce", now) is None


async def test_run_tokens_with_non_ascii_text_are_401(world: dict[str, Any]) -> None:  # noqa: F811
    world["working"].add("c1")
    good = token(world)
    forged = good.rpartition(".")[0] + "." + NOT_ASCII
    headers = {"x-api-key": raw(forged)}
    body = {"model": "claude-sonnet-5-5", "max_tokens": 10, "messages": []}
    by_header = await world["client"].post("/anthropic/v1/messages", json=body, headers=headers)
    assert by_header.status_code == 401
    by_query = await world["client"].post(
        "/google/v1beta/models/gemini-3-pro:generateContent", params={"key": forged}, json={}
    )
    assert by_query.status_code == 401
    assert (await call(world, good)).status_code == 403  # past the token: only no key here


# Over HTTP: a server with password sign-in, two-factor, OAuth and previews ---------------------


@pytest.fixture
def server(tmp_path: Path) -> Iterator[LiveServer]:
    with live_server(oauth_settings(tmp_path / "data"), FakeIdP()) as live:
        live.services.settings.preview.port = int(live.url.rsplit(":", 1)[1])
        yield live


async def admin_with_two_factor(server: LiveServer, browser: WebClient) -> tuple[str, list[str]]:
    """The first admin, signed up with a password and with two-factor on; its secret and codes."""
    body = {"token": server.services.setup_token, "email": "ada@example.com", "name": "Ada",
            "password": PASSWORD}  # fmt: skip
    assert (await browser.post("/api/auth/setup", body)).status_code == 200
    secret = (await browser.post("/api/me/totp/setup")).json()["secret"]
    code = totp(secret_bytes(secret), time.time())
    enabled = await browser.post("/api/me/totp/enable", {"code": code})
    assert enabled.status_code == 200, enabled.text
    await browser.post("/api/auth/logout")
    return secret, list(enabled.json()["recovery_codes"])


async def pending_sign_in(browser: WebClient) -> None:
    """The password step, which leaves the pending cookie for the code."""
    first = await browser.post(
        "/api/auth/login", {"email": "ada@example.com", "password": PASSWORD}
    )
    assert first.json() == {"totp_required": True}


async def test_codes_over_http(server: LiveServer) -> None:
    async with httpx.AsyncClient(base_url=server.url) as raw_client:
        wrong_setup = await raw_client.post(
            "/api/auth/setup",
            content=raw('{"token": "é", "email": "x@example.com", "name": "X", "password": "p"}'),
            headers={"content-type": "application/json"},
        )
        assert wrong_setup.status_code == 403  # the setup token is compared without crashing
        made_up = raw(f"forge_2fa=user-1.{int(time.time()) + 60}.{NOT_ASCII}")
        cookie = await raw_client.post(
            "/api/auth/totp/verify", json={"code": "123456"}, headers={"cookie": made_up}
        )
        assert cookie.status_code == 400  # "sign in first", not a server error
    async with WebClient(server) as browser:
        _secret, recovery = await admin_with_two_factor(server, browser)
        assert all(len(code) == 24 for code in recovery)
        await pending_sign_in(browser)
        digits = await browser.post("/api/auth/totp/verify", {"code": ARABIC_DIGITS})
        assert digits.status_code == 401
        spiked = recovery[0][:1] + "é" + recovery[0][1:]
        assert (await browser.post("/api/auth/totp/verify", {"code": spiked})).status_code == 401
        good = await browser.post("/api/auth/totp/verify", {"code": recovery[0]})
        assert good.status_code == 200  # the code was not used up by the spiked one
        await browser.post("/api/auth/logout")

        old_codes = f"{code_hash('k7mq-x2pd')}\n{code_hash('a2b3-c4d5')}"  # as stored before
        async with server.services.db.session() as session, session.begin():
            await session.execute(update(User).values(recovery_codes=old_codes))
        await pending_sign_in(browser)
        old = await browser.post("/api/auth/totp/verify", {"code": "K7MQ X2PD"})
        assert old.status_code == 200  # a short code from before still signs in


async def test_cookies_headers_and_state_over_http(server: LiveServer) -> None:
    admin = await person(server, "admin", role="admin")
    csrf = await admin.web.client.post("/api/projects", json={"name": "A"},
                                       headers={"x-csrf-token": raw(NOT_ASCII)})  # fmt: skip
    assert csrf.status_code == 403
    services, project_id, now = server.services, "proj-sec-w7", time.time()
    async with services.db.session() as session, session.begin():
        session.add(Project(id=project_id, name="A", owner_id=admin.id, created_at=now,
                            updated_at=now))  # fmt: skip
    mail_token = await relay_token(services.db, services.vault, project_id, "production", 10)
    assert await payments_of(services.db, services.vault, "Bearer fpr_x_y_é") is None
    port = server.url.rsplit(":", 1)[1]
    async with httpx.AsyncClient(base_url=server.url) as raw_client:
        relay = await raw_client.post(
            "/api/relay/mail",
            json={"to": "a@example.com", "subject": "Hi", "text": "Hello"},
            headers={"authorization": raw(f"Bearer {mail_token[:-1]}é")},
        )
        assert relay.status_code == 401
        preview = await raw_client.get(
            "/",
            headers={
                "host": f"p5173-{project_id}.localhost:{port}",
                "cookie": raw(f"{COOKIE_NAME}=u.s.{project_id}.5173.9999999999.{NOT_ASCII}"),
            },
        )
        assert preview.status_code == 401
        flow_cookie = raw(f"forge_oauth=eyJ9.{NOT_ASCII}")
        back = await raw_client.get(
            "/api/auth/oauth/github/callback?code=c&state=s", headers={"cookie": flow_cookie}
        )
        assert back.status_code == 302 and "auth_error" in back.headers["location"]
        flow = oauth.Flow("github", "state-1", "v", "n", "login", "/", "", "", time.time() + 60)
        sealed = oauth.seal(oauth.flow_key(services), flow)
        state = await raw_client.get(
            "/api/auth/oauth/github/callback",
            params={"code": "c", "state": "stäte"},
            headers={"cookie": f"forge_oauth={sealed}"},
        )
        assert state.status_code == 302 and "auth_error" in state.headers["location"]


# Findings 3 and 4: the vault and its key file -------------------------------------------------


def test_a_plaintext_that_is_not_text_is_a_vault_error() -> None:
    vault = Vault(bytes(range(32)))
    odd = Fernet(Vault._fernet_key(vault.master)).encrypt(b"\xff\xfe").decode()
    with pytest.raises(VaultError):
        vault.decrypt(odd)
    with pytest.raises(VaultError):
        vault.decrypt("gAAAAé")  # not even ASCII
    assert vault.decrypt(vault.encrypt("fine")) == "fine"


@pytest.mark.parametrize(
    "content",
    ["00ff\n", "", "zz\n", "ab" * 31 + "\n", "ab" * 33 + "\n", "ab" * 31 + "a\n", "é" * 64],
)
def test_the_key_file_must_hold_32_bytes(tmp_path: Path, content: str) -> None:
    (tmp_path / KEY_FILE).write_text(content, encoding="utf-8")
    with pytest.raises(MasterKeyError, match="64 hex characters"):
        load_master_key(tmp_path)


def test_key_files_the_server_wrote_still_load(tmp_path: Path) -> None:
    made = load_master_key(tmp_path)
    assert len(made) == 32 and load_master_key(tmp_path) == made
    (tmp_path / KEY_FILE).write_text(made.hex().upper() + "\n", encoding="ascii")
    assert load_master_key(tmp_path) == made


def test_serve_stops_with_a_clear_message(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    (tmp_path / KEY_FILE).write_text("00ff\n", encoding="ascii")
    for command in (["serve"], ["mesh", "config"]):  # every command that reads the key file
        assert main(["--data-dir", str(tmp_path), *command]) == 1
        err = capsys.readouterr().err
        assert err.startswith("error: ") and "does not hold a master key" in err
        assert (tmp_path / KEY_FILE).read_text(encoding="ascii") == "00ff\n"  # left as it was


def test_sign_is_unchanged() -> None:
    """The helpers compare differently, the signature itself stays what ports expect."""
    digest = hmac.new(b"k", b"m", hashlib.sha256).digest()
    assert sign(b"k", "m") == base64.urlsafe_b64encode(digest).decode().rstrip("=")


# The vectors for ports ----------------------------------------------------------------------


def test_the_product_bugs_fixed_by_sec_w7_are_gone() -> None:
    """Non-ASCII secrets, non-UTF-8 plaintexts and short master keys are refused now (SEC-W7)."""
    for name in ("totp", "sign", "run_token", "fernet", "purpose_keys"):
        text = (VECTORS / f"{name}.json").read_text(encoding="utf-8")
        assert "product_bug" not in text and '"raises": "TypeError"' not in text, name
