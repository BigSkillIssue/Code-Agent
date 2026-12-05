"""contracts/: the exported schemas and vectors are current, and every vector reads back with the
product code (not with the exporter): decrypt, verify, parse."""

import asyncio
import base64
import json
import re
import sys
from collections.abc import Callable
from pathlib import Path
from types import SimpleNamespace
from typing import Any, cast
from unittest import mock

import pytest
from cryptography.hazmat.primitives.asymmetric.x25519 import X25519PrivateKey

from forge_hostworker import wire as host_wire
from forge_sandbox import frames, protocol
from forge_sandbox.frames import FrameType, ProtocolError

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "scripts"))

import export_contracts  # noqa: E402
import export_frames  # noqa: E402

from forge_web.apple.workers import secret_hash as apple_secret_hash  # noqa: E402
from forge_web.auth import oauth, passwords, second_factor, totp  # noqa: E402
from forge_web.auth.sessions import token_id  # noqa: E402
from forge_web.gateway.tokens import parse_token  # noqa: E402
from forge_web.hosting import domains, hosts, mesh  # noqa: E402
from forge_web.preview_auth import PreviewAccess, Target  # noqa: E402
from forge_web.services import Services  # noqa: E402
from forge_web.vault import Vault, VaultError, load_master_key, sign  # noqa: E402

CONTRACTS = ROOT / "contracts"
PROTOCOL_MD = ROOT / "docs" / "PROTOCOL.md"


def load(name: str) -> Any:
    """A contract file's JSON."""
    return json.loads((CONTRACTS / name).read_text(encoding="utf-8"))


def key(hex_text: str) -> bytes:
    """Bytes of a hex string."""
    return bytes.fromhex(hex_text)


def test_files_are_current() -> None:
    """Building every file in memory gives exactly what is on disk (and nothing else is there)."""
    assert export_contracts.stale(export_contracts.build()) == []


def test_files_are_plain_utf8_lf() -> None:
    """Sorted keys, two-space indent, one final LF, no CR, no machine-specific paths."""
    for path in sorted(CONTRACTS.rglob("*.json")):
        raw = path.read_bytes()
        assert b"\r" not in raw and raw.endswith(b"\n"), path
        value = json.loads(raw.decode("utf-8"))
        assert (
            raw.decode("utf-8")
            == json.dumps(value, indent=2, sort_keys=True, ensure_ascii=False) + "\n"
        ), path
        assert not re.search(r"/home/|/tmp/|[A-Za-z]:\\\\", raw.decode("utf-8")), path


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
    entries = {
        e["name"]: e for e in load("schemas/index.json")["schemas"] if e["group"] == "devices"
    }
    assert entries
    assert all(len(e.get("also", [])) == 1 for e in entries.values())


def test_method_table_matches_the_code_and_the_protocol_doc() -> None:
    """Every registered method is in methods.json, has a parameter schema and is in PROTOCOL.md."""
    table = load("methods.json")
    assert table["count"] == len(table["methods"]) == 47
    doc = PROTOCOL_MD.read_text(encoding="utf-8")
    sandbox = {p.stem for p in (CONTRACTS / "schemas" / "sandbox").glob("*.json")}
    for name, info in table["methods"].items():
        assert f"`{name}`" in doc, name
        assert info["params"] is None or info["params"] in sandbox, name
    for kind, info in table["channels"].items():
        assert f"`{kind}`" in doc and info["args"] in sandbox, kind
    for name in table["notifications"]:
        assert name in doc


def test_documented_methods_are_exactly_the_registered_ones() -> None:
    """PROTOCOL.md's method table names every registered method, and no other."""
    doc = PROTOCOL_MD.read_text(encoding="utf-8")
    section = doc.split("## Daemon methods", 1)[1].split("## Channel kinds", 1)[0]
    first_cells = re.findall(r"^\| (`[^|]+) \| ", section, re.M)
    documented = {name for cell in first_cells for name in re.findall(r"`([a-z]+\.[a-z_]+)`", cell)}
    assert documented == set(load("methods.json")["methods"])


# -- Fernet, MultiFernet, purpose keys, sign, run tokens, cookies ---------------------------------


def test_fernet_vectors_open_with_the_vault() -> None:
    """Vault.decrypt returns every plaintext; broken tokens raise VaultError."""
    data = load("vectors/fernet.json")
    master = Vault(key(data["master_hex"]))
    assert [master.decrypt(c["token"]) for c in data["generate"]] == [
        c["plaintext"] for c in data["generate"]
    ]
    for case in data["open_only"]:
        assert Vault(key(case["master_hex"])).decrypt(case["token"]) == case["plaintext"]
    for case in data["reject"]:
        with pytest.raises(VaultError):
            Vault(key(case["master_hex"])).decrypt(case["token"])
    raw = base64.urlsafe_b64decode(data["fernet_key_b64"])
    assert raw.hex() == data["signing_key_hex"] + data["encryption_key_hex"]


def test_multifernet_vectors_open_with_a_rotated_vault() -> None:
    """A vault with previous keys opens tokens made by any of them; a stranger's is refused."""
    data = load("vectors/multifernet.json")
    vault = Vault(key(data["master_hex"]), [key(k) for k in data["previous_hex"]])
    for case in data["decrypt"]:
        assert vault.decrypt(case["token"]) == case["plaintext"]
    for case in data["reject"]:
        with pytest.raises(VaultError):
            vault.decrypt(case["token"])
    new = data["encrypt_uses_first_key"]
    assert Vault(key(data["master_hex"])).decrypt(new["token"]) == new["plaintext"]
    assert data["decrypt"][0]["token"] == new["token"] or data["decrypt"][0]["made_with_index"] == 0


def test_purpose_keys_and_the_key_file(tmp_path: Path) -> None:
    """derive() gives each purpose key; load_master_key reads the key file's format."""
    data = load("vectors/purpose_keys.json")
    vault = Vault(key(data["master_hex"]))
    for purpose, expected in data["purposes"].items():
        assert vault.derive(purpose).hex() == expected
    (tmp_path / data["master_key_file"]["name"]).write_text(
        data["master_key_file"]["content"], encoding="ascii"
    )
    assert load_master_key(tmp_path).hex() == data["master_hex"]
    private, public = mesh.forge_web_keys(vault)
    assert (private, public) == (data["wireguard"]["private_b64"], data["wireguard"]["public_b64"])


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
    with mock.patch("forge_web.preview_auth.matches", return_value=True):
        read = PreviewAccess(vault.derive("preview")).read_cookie(
            cookies["preview"]["value"], target, now=grant["expires"] - 60
        )
    assert read is not None and read.session_id == grant["session_id"]
    pending = cookies["pending_second_factor"]
    assert second_factor.pending_user(services, pending["value"]) == pending["user_id"]
    verify = data["domain_verify"]
    assert domains.domain_token(services, verify["project_id"], verify["domain"]) == verify["token"]


def test_run_token_vectors() -> None:
    """parse_token reads each token back to its chat and generation, and refuses the bad ones."""
    data = load("vectors/run_token.json")
    gateway_key = key(data["key_hex"])
    assert gateway_key == Vault(key(data["master_hex"])).derive("gateway-token")
    for case in data["cases"]:
        assert parse_token(gateway_key, case["token"]) == (case["chat_id"], case["generation"])
    for case in data["reject"]:
        assert parse_token(gateway_key, case["token"]) is None, case["why"]


def test_argon2id_vectors() -> None:
    """verify_password agrees with every stored hash, wrong passwords and garbage included."""
    data = load("vectors/argon2id.json")
    for case in data["verify"]:
        assert (
            asyncio.run(passwords.verify_password(case["hash"], case["password"]))
            is case["matches"]
        )
    for case in data["generate"]:
        assert case["hash"].startswith("$argon2id$v=19$")
        assert not passwords._hasher.check_needs_rehash(case["hash"])
    for case in data["policy"]:
        assert passwords.password_problem(case["password"]) == case["problem"]


def test_token_hash_and_totp_vectors() -> None:
    """The stored form of access tokens, and the second factor's codes."""
    hashes = load("vectors/token_hash.json")
    for case in hashes["cases"]:
        assert (
            hosts.secret_hash(case["secret"])
            == apple_secret_hash(case["secret"])
            == case["sha256_hex"]
        )
    for case in hashes["session_token_id"]:
        assert token_id(case["token"]) == case["id"]
    data = load("vectors/totp.json")
    raw = base64.b32decode(data["secret_base32"])
    for case in data["codes"]:
        assert totp.totp(raw, case["time"]) == case["code"]
    for case in data["verify"]:
        got = totp.verify(data["secret_base32"], case["code"], case["now"], case["last_step"])
        assert got == case["step"]


# -- sealed secrets, backup files, frames ------------------------------------------------------


def test_sealed_vectors_open_with_the_host_key() -> None:
    """open_sealed with the host's private key gives the plaintext; a changed box raises."""
    data = load("vectors/sealed.json")
    private = X25519PrivateKey.from_private_bytes(key(data["recipient_private_hex"]))
    for case in data["generate"]:
        box = host_wire.SealedSecrets.model_validate(case["box"])
        assert host_wire.open_sealed(private, box).decode("utf-8") == case["plaintext_utf8"]
    for case in data["reject"]:
        with pytest.raises(Exception, match=r".*"):
            host_wire.open_sealed(private, host_wire.SealedSecrets.model_validate(case["box"]))


def read_backup(file: bytes, chunk: int, tmp_path: Path, key_hex: str) -> bytes:
    """A backup file read by the product's reader (with the chunk size the vector used)."""
    path = tmp_path / "backup.fbk"
    path.write_bytes(file)
    with mock.patch.object(host_wire, "CHUNK", chunk):
        return b"".join(host_wire.decrypt_chunks(key(key_hex), path))


def test_fbk1_vectors_open_with_the_backup_reader(tmp_path: Path) -> None:
    """decrypt_chunks reads each backup file; broken ones raise BackupError."""
    data = load("vectors/fbk1.json")
    assert data["magic"].encode() == host_wire.MAGIC
    for case in data["small"]:
        file = key(case["file_hex"])
        assert file.startswith(host_wire.MAGIC)
        got = read_backup(file, case["chunk_size"], tmp_path, data["key_hex"])
        assert got.hex() == case["plaintext_hex"], case["name"]
    for case in data["reject"]:
        with pytest.raises(host_wire.BackupError):
            read_backup(key(case["file_hex"]), case["chunk_size"], tmp_path, data["key_hex"])


def test_fbk1_large_vector_matches_its_digests(tmp_path: Path) -> None:
    """A file of the production chunk size: made again it has the recorded size and SHA-256."""
    import hashlib

    import export_sealed

    data = load("vectors/fbk1.json")["large"]
    plain = export_sealed.pattern(data["plaintext_size"])
    assert hashlib.sha256(plain).hexdigest() == data["plaintext_sha256"]
    file = export_sealed.backup_bytes(plain, key(data["nonce_prefix_hex"]), data["chunk_size"])
    assert (len(file), hashlib.sha256(file).hexdigest()) == (data["file_size"], data["file_sha256"])
    got = read_backup(file, data["chunk_size"], tmp_path, load("vectors/fbk1.json")["key_hex"])
    assert hashlib.sha256(got).hexdigest() == data["plaintext_sha256"]


def test_frame_vectors_parse_with_the_product_reader() -> None:
    """read_frame returns the frames of every example, in order, and the split message whole."""
    data = load("vectors/frames.json")
    parsed = export_frames.parse_stream(key(data["stream_hex"]))
    assert len(parsed) == len(data["frames"])
    for frame, entry in zip(parsed, data["frames"], strict=True):
        assert (frame.channel, frame.type.name, int(frame.type)) == (
            entry["channel"],
            entry["type"],
            entry["type_code"],
        )
        assert frame.payload.hex() == entry["payload_hex"] and len(frame.payload) == entry["length"]
        assert frame.encode().hex() == entry["hex"]
    credit = export_frames.parse_stream(key(data["credit"]["hex"]))[0]
    assert (credit.channel, frames.credit_amount(credit)) == (
        data["credit"]["channel"],
        data["credit"]["amount"],
    )
    consts = data["constants"]
    assert (consts["header_size"], consts["max_payload"]) == (
        frames.HEADER.size,
        frames.MAX_PAYLOAD,
    )
    assert consts["frame_types"] == {t.name: int(t) for t in FrameType}


def test_frame_vectors_split_and_bad_streams() -> None:
    """A long message arrives as MESSAGE_MORE parts plus a MESSAGE; broken streams are refused."""
    data = load("vectors/frames.json")
    split = data["split_message"]
    filler = "a" * 131_172
    raw = protocol.to_json({"type": "notify", "method": "x.big", "params": {"data": filler}})
    pieces = frames.split_payload(raw)
    assert [len(p) for p in pieces] == [f["length"] for f in split["frames"]]
    wire = b"".join(
        frames.Frame(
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


def test_control_message_vectors_parse_with_the_product_parser() -> None:
    """parse_control accepts the valid messages (same text back) and refuses the rest."""
    control = load("vectors/frames.json")["control"]
    for case in control["valid"]:
        message = protocol.parse_control(protocol.from_json(case["json"].encode()))
        assert message.model_dump(mode="json") == case["parsed"]
        assert protocol.to_json(message).decode() == case["json"]
    refused: list[Callable[[], object]] = []
    for case in control["invalid"]:
        refused.append(
            lambda text=case["json"]: protocol.parse_control(protocol.from_json(text.encode()))
        )
    for attempt in refused:
        with pytest.raises(ProtocolError):
            attempt()
    opened = protocol.parse_open(control["open"]["json"].encode())
    assert opened.model_dump() == control["open"]["parsed"]
    fallback = protocol.parse_error(control["open_fail_fallback"]["payload"].encode())
    assert fallback.model_dump() == control["open_fail_fallback"]["parsed"]
