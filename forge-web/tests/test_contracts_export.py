"""contracts/: the exported schemas and vectors are current, and every vector reads back with the
product code (not with the exporter): decrypt, verify, parse."""

import asyncio
import base64
import json
import re
import sys
from pathlib import Path
from types import SimpleNamespace
from typing import Any, cast

import pytest
from cryptography.exceptions import InvalidTag
from cryptography.hazmat.primitives.asymmetric.x25519 import X25519PrivateKey

from forge_hostworker import wire as host_wire
from forge_sandbox import frames, mux, protocol
from forge_sandbox.frames import Frame, FrameType, ProtocolError

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "scripts"))

import export_common  # noqa: E402
import export_contracts  # noqa: E402
import export_frames  # noqa: E402
import export_sealed  # noqa: E402

from forge_web.apple.workers import secret_hash as apple_secret_hash  # noqa: E402
from forge_web.auth import oauth, passwords, second_factor, totp  # noqa: E402
from forge_web.auth.sessions import token_id  # noqa: E402
from forge_web.gateway.tokens import parse_token  # noqa: E402
from forge_web.hosting import domains, hosts, join, mesh  # noqa: E402
from forge_web.preview_auth import PreviewAccess, Target  # noqa: E402
from forge_web.services import Services  # noqa: E402
from forge_web.vault import MasterKeyError, Vault, VaultError, load_master_key, sign  # noqa: E402

CONTRACTS = ROOT / "contracts"
PROTOCOL_MD = ROOT / "docs" / "PROTOCOL.md"
SANDBOX_SRC = ROOT / "packages" / "sandbox" / "src" / "forge_sandbox"
ERRORS = {"InvalidTag": InvalidTag, "ValueError": ValueError, "TypeError": TypeError,
          "UnicodeDecodeError": UnicodeDecodeError, "IndexError": IndexError,
          "MasterKeyError": MasterKeyError}  # fmt: skip


def load(name: str) -> Any:
    """A contract file's JSON."""
    return json.loads((CONTRACTS / name).read_text(encoding="utf-8"))


def key(hex_text: str) -> bytes:
    """Bytes of a hex string."""
    return bytes.fromhex(hex_text)


def test_files_are_current() -> None:
    """Building every file in memory gives exactly what is on disk (and nothing else is there)."""
    assert export_contracts.stale(export_contracts.build()) == []


def test_write_all_removes_orphans(tmp_path: Path) -> None:
    """A generated file that is no longer produced is deleted, a changed one is rewritten."""
    (tmp_path / "old").mkdir()
    (tmp_path / "old" / "gone.json").write_text("{}\n")
    assert export_common.write_all({"a/b.json": "1\n"}, tmp_path) == [
        "a/b.json",
        "old/gone.json (deleted)",
    ]
    assert not (tmp_path / "old" / "gone.json").exists()
    assert export_common.write_all({"a/b.json": "1\n"}, tmp_path) == []


def test_files_are_plain_utf8_lf() -> None:
    """Sorted keys, two-space indent, one final LF, no CR, no machine-specific paths."""
    for path in sorted(CONTRACTS.rglob("*.json")):
        text = path.read_bytes().decode("utf-8")
        assert "\r" not in text and text.endswith("\n"), path
        expected = json.dumps(json.loads(text), indent=2, sort_keys=True, ensure_ascii=False)
        assert text == expected + "\n", path
        assert not re.search(r"/home/|/tmp/|[A-Za-z]:\\\\", text), path


# -- schemas and the method table --------------------------------------------------------------


def test_schema_index_lists_every_file() -> None:
    """index.json names each schema file once, with its source, per group."""
    index = load("schemas/index.json")
    files = {p.relative_to(CONTRACTS).as_posix() for p in (CONTRACTS / "schemas").rglob("*.json")}
    assert {entry["file"] for entry in index["schemas"]} == files - {"schemas/index.json"}
    assert index["count"] == len(index["schemas"])
    assert set(index["per_group"]) == {"sandbox", "mac", "host", "windows", "devices"}
    assert all(re.fullmatch(r"[a-z_.]+:[A-Za-z]+", entry["source"]) for entry in index["schemas"])
    assert all(n > 0 for n in index["per_group"].values())


def test_device_wires_of_host_and_windows_are_the_same() -> None:
    """The two device_wire modules are one protocol: the index lists both sources."""
    entries = [e for e in load("schemas/index.json")["schemas"] if e["group"] == "devices"]
    assert entries and all(len(e.get("also", [])) == 1 for e in entries)


def registrations_in_source() -> dict[str, str]:
    """Method name -> handler text of every handler-table line, found by a plain text search that
    does not share code with the exporter."""
    pattern = re.compile(r'^\s*(?:return \{)?"([a-z]+\.[a-z_]+)": (method\([^\n]*|self\.\w+)', re.M)
    found: dict[str, str] = {}
    for path in SANDBOX_SRC.rglob("*.py"):
        if path.name != "methods.py":
            found.update(pattern.findall(path.read_text(encoding="utf-8")))
    return found


def test_method_table_matches_the_code_and_the_protocol_doc() -> None:
    """Every registration is in methods.json with its handler, model schema and PROTOCOL.md row."""
    table = load("methods.json")
    source = registrations_in_source()
    assert set(table["methods"]) == set(source)
    assert table["count"] == len(table["methods"]) == len(source) == 47
    doc = PROTOCOL_MD.read_text(encoding="utf-8")
    sandbox = {p.stem for p in (CONTRACTS / "schemas" / "sandbox").glob("*.json")}
    for name, info in table["methods"].items():
        assert info["handler"], name
        assert info["module"].startswith("forge_sandbox") and "/" not in info["module"], name
        assert (info["params"] is None) == (info["kind"] == "raw"), name
        assert info["params"] is None or info["params"] in sandbox, name
        assert info["params"] is None or f"{info['params']}," in source[name], name
        assert info["handler"] in source[name] or info["kind"] == "raw", name
        assert f"`{name}`" in doc, name
    for kind, info in table["channels"].items():
        assert f"`{kind}`" in doc and info["args"] in sandbox, kind
    for name in table["notifications"]:
        assert name in doc


def test_documented_methods_are_exactly_the_registered_ones() -> None:
    """PROTOCOL.md's method table names every registered method, and no other."""
    doc = PROTOCOL_MD.read_text(encoding="utf-8")
    section = doc.split("## Daemon methods", 1)[1].split("## Channel kinds", 1)[0]
    first_cells = re.findall(r"^\| (`[^|]+) \| ", section, re.M)
    documented = {n for cell in first_cells for n in re.findall(r"`([a-z]+\.[a-z_]+)`", cell)}
    assert documented == set(load("methods.json")["methods"])


# -- Fernet, MultiFernet, purpose keys, sign, run tokens, cookies ---------------------------------


def test_fernet_vectors_open_with_the_vault() -> None:
    """Vault.decrypt returns every plaintext; each broken token fails the way the vector says."""
    data = load("vectors/fernet.json")
    master = Vault(key(data["master_hex"]))
    assert data["fernet_key_b64"] == Vault._fernet_key(master.master).decode()
    raw = base64.urlsafe_b64decode(data["fernet_key_b64"])
    assert raw.hex() == data["signing_key_hex"] + data["encryption_key_hex"]
    for case in data["generate"]:
        assert master.decrypt(case["token"]) == case["plaintext"]
    for case in data["open_only"]:
        assert Vault(key(case["master_hex"])).decrypt(case["token"]) == case["plaintext"]
        assert case["iv_hex"] and case["time"]
    for case in data["reject"]:
        error = VaultError if case["error"] == "VaultError" else ERRORS[case["error"]]
        with pytest.raises(error):
            Vault(key(case["master_hex"])).decrypt(case["token"])
    assert {c["why"].split(",")[0] for c in data["reject"]} >= {
        "version byte 0x81", "ciphertext of 15 bytes (not a multiple of 16)"}  # fmt: skip


def test_multifernet_vectors_open_with_a_rotated_vault() -> None:
    """A vault with previous keys opens tokens made by any of them; a stranger's is refused."""
    data = load("vectors/multifernet.json")
    master, previous = key(data["master_hex"]), [key(k) for k in data["previous_hex"]]
    vault = Vault(master, previous)
    for case in data["decrypt"]:
        assert vault.decrypt(case["token"]) == case["plaintext"]
    for case in data["reject"]:
        with pytest.raises(VaultError):
            vault.decrypt(case["token"])
    new = data["encrypt_uses_first_key"]
    assert Vault(master).decrypt(new["token"]) == new["plaintext"]  # the master alone opens it
    with pytest.raises(VaultError):
        Vault(previous[0]).decrypt(new["token"])  # an old key alone does not
    assert vault.decrypt(data["decrypt"][2]["token"]) == "by the oldest key"
    with pytest.raises(VaultError):
        Vault(master).decrypt(data["decrypt"][1]["token"])  # without `previous` it is lost


def test_purpose_keys_and_the_key_file(tmp_path: Path) -> None:
    """derive() gives each purpose key; load_master_key reads the key file's format."""
    data = load("vectors/purpose_keys.json")
    vault = Vault(key(data["master_hex"]))
    for purpose, expected in data["purposes"].items():
        assert vault.derive(purpose).hex() == expected
    assert (
        data["purposes"]["fernet"]
        == base64.urlsafe_b64decode(Vault._fernet_key(vault.master)).hex()
    )
    name = data["master_key_file"]["name"]
    (tmp_path / name).write_text(data["master_key_file"]["content"], encoding="ascii")
    assert load_master_key(tmp_path).hex() == data["master_hex"]
    private, public = mesh.forge_web_keys(vault)
    assert (private, public) == (data["wireguard"]["private_b64"], data["wireguard"]["public_b64"])
    for case in data["reject"]:
        (tmp_path / name).write_text(case["content"], encoding="ascii")
        if "raises" in case:
            with pytest.raises(ERRORS[case["raises"]]):
                load_master_key(tmp_path)
        else:
            assert load_master_key(tmp_path).hex() == case["loads"]


def check_cookie(case: dict[str, Any], services: Services) -> object:
    """What the product's own reader makes of a cookie vector (None: refused)."""
    vault = services.vault
    kind = case["cookie"]
    if kind == "oauth_flow":
        return oauth.unseal(oauth.flow_key(services), case["value"])
    if kind == "pending_second_factor":
        return second_factor.pending_user(services, case["value"])
    spec = case["target"]
    target = Target(spec["project_id"], spec["port"], "https://preview.example.test")
    return PreviewAccess(vault.derive("preview")).read_cookie(case["value"], target, case["now"])


def test_sign_vectors_and_cookies() -> None:
    """sign() matches; every cookie format is accepted by the product's own reader."""
    data = load("vectors/sign.json")
    for case in data["cases"]:
        assert sign(key(case["key_hex"]), case["message"]) == case["signature"]
        assert len(case["signature"]) == 43
    vault = Vault(key(load("vectors/purpose_keys.json")["master_hex"]))
    services = cast(Services, SimpleNamespace(vault=vault))
    cookies = data["cookies"]
    flow = oauth.unseal(oauth.flow_key(services), cookies["oauth_flow"]["value"])
    assert flow is not None and flow.state == cookies["oauth_flow"]["flow"]["state"]
    grant = cookies["preview"]["grant"]
    target = Target(grant["project_id"], grant["port"], "https://preview.example.test")
    read = PreviewAccess(vault.derive("preview")).read_cookie(
        cookies["preview"]["value"], target, now=grant["expires"] - 1
    )
    assert read is not None and read.session_id == grant["session_id"]
    pending = cookies["pending_second_factor"]
    assert second_factor.pending_user(services, pending["value"]) == pending["user_id"]
    verify = data["domain_verify"]
    assert domains.domain_token(services, verify["project_id"], verify["domain"]) == verify["token"]


def test_cookie_rejects_are_refused() -> None:
    """Expired, changed, wrongly signed and misdirected cookies fail; a non-ASCII signature
    makes the product raise (recorded as a product bug, not as the contract)."""
    data = load("vectors/sign.json")
    vault = Vault(key(load("vectors/purpose_keys.json")["master_hex"]))
    services = cast(Services, SimpleNamespace(vault=vault))
    kinds = set()
    for case in data["reject"]:
        kinds.add(case["cookie"])
        if "raises" in case:
            assert case["product_bug"]
            with pytest.raises(ERRORS[case["raises"]]):
                check_cookie(case, services)
        else:
            assert check_cookie(case, services) is None, case["why"]
    assert kinds == {"oauth_flow", "preview", "pending_second_factor"}
    boundary = next(c for c in data["reject"] if c["why"].startswith("expires == now"))
    accepted = {**boundary, "now": boundary["now"] - 1}
    assert check_cookie(accepted, services) is not None  # one second earlier it is fine


def test_run_token_vectors() -> None:
    """parse_token reads each token back to its chat and generation, and refuses the bad ones."""
    data = load("vectors/run_token.json")
    gateway_key = key(data["key_hex"])
    assert gateway_key == Vault(key(data["master_hex"])).derive("gateway-token")
    for case in data["cases"]:
        assert parse_token(gateway_key, case["token"]) == (case["chat_id"], case["generation"])
    for case in data["reject"]:
        if "raises" in case:
            with pytest.raises(ERRORS[case["raises"]]):
                parse_token(gateway_key, case["token"])
        else:
            assert parse_token(gateway_key, case["token"]) is None, case["why"]


def test_argon2id_vectors() -> None:
    """verify_password agrees with every stored hash, and the length rules count code points."""
    data = load("vectors/argon2id.json")
    for case in data["verify"]:
        got = asyncio.run(passwords.verify_password(case["hash"], case["password"]))
        assert got is case["matches"], case
    for case in data["generate"]:
        assert case["hash"].startswith("$argon2id$v=19$")
        assert not passwords._hasher.check_needs_rehash(case["hash"])
    assert any(c["hash"] and c["hash"].startswith("$argon2i$") for c in data["verify"])
    assert any(c["hash"] and c["hash"].startswith("$argon2d$") for c in data["verify"])
    assert any(c["hash"] is None for c in data["verify"])
    assert data["limits"]["max_length"] == passwords.MAX_LENGTH
    for case in data["policy"]:
        assert passwords.password_problem(case["password"]) == case["problem"]
        assert len(case["password"]) == case["code_points"]
    assert any(
        c["utf8_bytes"] > passwords.MAX_LENGTH and c["problem"] is None for c in data["policy"]
    )


def test_token_hash_recovery_and_totp_vectors() -> None:
    """The stored form of access tokens and recovery codes, and the second factor's codes."""
    hashes = load("vectors/token_hash.json")
    for case in hashes["cases"]:
        assert hosts.secret_hash(case["secret"]) == apple_secret_hash(case["secret"])
        assert hosts.secret_hash(case["secret"]) == case["sha256_hex"]
    for case in hashes["session_token_id"]:
        assert token_id(case["token"]) == case["id"]
    for case in hashes["join_code_parse"]:
        parsed = join.parse_code(case["code"])
        assert (list(parsed) if parsed else None) == case["parsed"], case["code"]
    for case in hashes["recovery_codes"]:
        assert totp.code_hash(case["input"]) == case["hash"]
    by_input = {c["input"]: c["hash"] for c in hashes["recovery_codes"]}
    assert by_input["k7mqx2pd"] == by_input["K7MQ X2PD"] is not None  # old codes stay valid
    assert by_input["ké7mq-x2pd"] is None and by_input["İ"] is None  # SEC-W7: refused
    assert len(totp.new_recovery_codes()[0].replace("-", "")) == 4 * hashes["recovery_groups"]
    assert hashes["alphabet"] == totp.RECOVERY_ALPHABET
    data = load("vectors/totp.json")
    raw = base64.b32decode(data["secret_base32"])
    for case in data["codes"]:
        assert totp.totp(raw, case["time"]) == case["code"]
    for case in data["verify"]:
        args = (case["secret"], case["code"], case["now"], case["last_step"])
        if "raises" in case:
            assert case["product_bug"]
            with pytest.raises(ERRORS[case["raises"]]):
                totp.verify(*args)
        else:
            assert totp.verify(*args) == case["step"], case["why"]


# -- sealed secrets, backup files, frames --------------------------------------------------


def test_sealed_vectors_open_with_the_host_key() -> None:
    """open_sealed gives the plaintext; broken boxes fail as recorded."""
    data = load("vectors/sealed.json")
    private = X25519PrivateKey.from_private_bytes(key(data["recipient_private_hex"]))
    for case in data["generate"]:
        box = host_wire.SealedSecrets.model_validate(case["box"])
        assert host_wire.open_sealed(private, box).decode("utf-8") == case["plaintext_utf8"]
    assert {c["error"] for c in data["reject"]} == {"InvalidTag", "ValueError"}
    for case in data["reject"]:
        box = host_wire.SealedSecrets.model_validate(case["box"])
        with pytest.raises(ERRORS[case["error"]]):
            host_wire.open_sealed(private, box)


def test_fbk1_vectors_open_with_the_backup_reader(tmp_path: Path) -> None:
    """decrypt_chunks reads each backup file; broken ones raise BackupError."""
    data = load("vectors/fbk1.json")
    assert data["magic"].encode() == host_wire.MAGIC
    for case in data["small"]:
        file = key(case["file_hex"])
        assert file.startswith(host_wire.MAGIC)
        got = export_sealed.read_backup(file, case["chunk_size"], key(data["key_hex"]), tmp_path)
        assert got.hex() == case["plaintext_hex"], case["name"]
    assert len(data["reject"]) >= 11
    for case in data["reject"]:
        assert case["error"] == "BackupError"
        with pytest.raises(host_wire.BackupError):
            export_sealed.read_backup(
                key(case["file_hex"]), case["chunk_size"], key(case["key_hex"]), tmp_path
            )


def test_fbk1_large_vector_matches_its_digests(tmp_path: Path) -> None:
    """A file of the production chunk size: made again it has the recorded size and SHA-256."""
    import hashlib

    whole = load("vectors/fbk1.json")
    data = whole["large"]
    plain = export_sealed.pattern(data["plaintext_size"])
    assert hashlib.sha256(plain).hexdigest() == data["plaintext_sha256"]
    path = tmp_path / "large.fbk"
    source = tmp_path / "plain"
    source.write_bytes(plain)
    from export_random import scripted

    with scripted([key(data["nonce_prefix_hex"])]):
        host_wire.encrypt_file(key(whole["key_hex"]), source, path)
    file = path.read_bytes()
    assert (len(file), hashlib.sha256(file).hexdigest()) == (data["file_size"], data["file_sha256"])
    got = b"".join(host_wire.decrypt_chunks(key(whole["key_hex"]), path))
    assert hashlib.sha256(got).hexdigest() == data["plaintext_sha256"]


def test_frame_vectors_parse_with_the_product_reader() -> None:
    """read_frame returns the frames of every example, in order, and the credit frame."""
    data = load("vectors/frames.json")
    parsed = export_frames.parse_stream(key(data["stream_hex"]))
    assert len(parsed) == len(data["frames"])
    for frame, entry in zip(parsed, data["frames"], strict=True):
        assert (frame.channel, frame.type.name, int(frame.type)) == (
            entry["channel"], entry["type"], entry["type_code"])  # fmt: skip
        assert frame.payload.hex() == entry["payload_hex"] and len(frame.payload) == entry["length"]
        assert frame.encode().hex() == entry["hex"]
    credit = export_frames.parse_stream(key(data["credit"]["hex"]))[0]
    assert (credit.channel, frames.credit_amount(credit)) == (3, data["credit"]["amount"])
    consts = data["constants"]
    assert (consts["header_size"], consts["max_payload"]) == (
        frames.HEADER.size,
        frames.MAX_PAYLOAD,
    )
    assert consts["frame_types"] == {t.name: int(t) for t in FrameType}
    assert consts["max_message_bytes"] == consts["window_bytes"] == mux.WINDOW


def test_frame_vectors_split_and_bad_streams() -> None:
    """A long message arrives as MESSAGE_MORE parts plus a MESSAGE; broken streams are refused."""
    data = load("vectors/frames.json")
    split = data["split_message"]
    raw = protocol.to_json({"type": "notify", "method": "x.big", "params": {"data": "a" * 131_172}})
    pieces = frames.split_payload(raw)
    assert [len(p) for p in pieces] == [f["length"] for f in split["frames"]]
    wire = b"".join(
        Frame(
            split["channel"],
            FrameType.MESSAGE if i == len(pieces) - 1 else FrameType.MESSAGE_MORE,
            p,
        ).encode()
        for i, p in enumerate(pieces)
    )
    got = export_frames.parse_stream(wire)
    assert [f.type.name for f in got] == [f["type"] for f in split["frames"]]
    assert b"".join(f.payload for f in got) == raw and len(raw) == split["message_bytes"]
    for case in data["bad_streams"]:
        with pytest.raises(ProtocolError):
            export_frames.parse_stream(key(case["hex"]))
    assert export_frames.parse_stream(b"") == []


class Sink:
    """A writer that discards what the mux writes."""

    def write(self, data: bytes) -> None:
        """Accept bytes."""

    async def drain(self) -> None:
        """Nothing to wait for."""

    def close(self) -> None:
        """Nothing to close."""


async def run_server_mux(data: bytes, window: int) -> str | None:
    """Feed a byte stream to a server-side product Mux; the name of the error it ended with."""
    reader = asyncio.StreamReader()
    reader.feed_data(data)
    reader.feed_eof()
    holder: list[mux.Mux] = []

    async def accept(channel: mux.Channel) -> None:
        await channel.accept()
        await holder[0].wait_closed()

    server = mux.Mux(reader, Sink(), role="server", on_open=accept, window=window)
    holder.append(server)
    try:
        await server.start(timeout=2)
    except Exception as err:
        return type(err).__name__
    await asyncio.wait_for(server.wait_closed(), 5)
    return type(server.error).__name__ if server.error else None


def test_session_vectors_end_as_the_product_mux_ends_them() -> None:
    """Each connection-level vector (credit overrun, wrong parity, bad CREDIT, ...) ends the way
    the product's Mux ends it, and every rule the vector's `how` names has a case."""
    cases = load("vectors/frames.json")["sessions"]["cases"]
    assert len(cases) >= 12
    for case in cases:
        got = asyncio.run(run_server_mux(key(case["stream_hex"]), case["window"]))
        assert got == case["outcome"], case["why"]
    outcomes = {c["why"]: c["outcome"] for c in cases}
    assert outcomes["one byte more than the window grants"] == "ProtocolError"
    assert outcomes["CREDIT with a 3-byte payload"] == "ProtocolError"
    assert outcomes["the daemon opens an odd channel id"] == "ProtocolError"
    assert outcomes["data within the granted window"] is None


def test_control_message_vectors_parse_with_the_product_parser() -> None:
    """parse_control accepts the valid messages (same text back) and refuses the rest."""
    control = load("vectors/frames.json")["control"]
    for case in control["valid"]:
        message = protocol.parse_control(protocol.from_json(case["json"].encode()))
        assert message.model_dump(mode="json") == case["parsed"]
        assert protocol.to_json(message).decode() == case["json"]
    for case in control["invalid"]:
        with pytest.raises(ProtocolError):
            protocol.parse_control(protocol.from_json(case["json"].encode()))
    opened = protocol.parse_open(control["open"]["json"].encode())
    assert opened.model_dump() == control["open"]["parsed"]
    fallback = protocol.parse_error(control["open_fail_fallback"]["payload"].encode())
    assert fallback.model_dump() == control["open_fail_fallback"]["parsed"]
