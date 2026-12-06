"""Test vectors for the binary frames and the JSON control messages on top of them.

Frames are encoded by the product's `Frame.encode` and the control messages by `to_json`; the
test reads every vector back with the product's own parser (`read_frame`, `parse_control`).
"""

import asyncio
import contextlib
import hashlib
from typing import Any

import export_mux
from export_common import hexed, prose

from forge_sandbox import frames, mux, protocol
from forge_sandbox.frames import Frame, FrameType, credit_frame

CHAT_OPEN = protocol.OpenRequest(kind="chat", args={"chat_id": "chat-0001", "after_seq": 12})
HELLO = protocol.Hello(role="daemon", version="0.1.0", info={"workspace": "/workspace"})
REQUEST = protocol.Request(id=7, method="fs.read", params={"path": "src/app.py", "limit": 1000})
OK = protocol.Response(id=7, ok=True, result={"path": "src/app.py", "size": 3, "text": "hi\n"})
FAILED = protocol.Response(
    id=8, ok=False, error=protocol.ErrorInfo(code="not_found", message="no such file")
)
NOTIFY = protocol.Notify(method="procs.exited", params={"id": "p1", "exit_code": 0})


def frame_entry(name: str, frame: Frame) -> dict[str, Any]:
    """One example frame: its fields and its bytes on the wire."""
    entry: dict[str, Any] = {
        "name": name,
        "channel": frame.channel,
        "type": frame.type.name,
        "type_code": int(frame.type),
        "length": len(frame.payload),
        "payload_hex": hexed(frame.payload),
        "hex": hexed(frame.encode()),
    }
    with contextlib.suppress(UnicodeDecodeError):  # binary payloads have only the hex form
        entry["payload_utf8"] = frame.payload.decode("utf-8")
    return entry


def example_frames() -> list[Frame]:
    """A short conversation, one frame of every type among them."""
    message = FrameType.MESSAGE
    return [
        Frame(0, message, protocol.to_json(HELLO)),
        Frame(0, message, protocol.to_json(REQUEST)),
        Frame(0, message, protocol.to_json(OK)),
        Frame(0, message, protocol.to_json(FAILED)),
        Frame(0, message, protocol.to_json(NOTIFY)),
        Frame(1, FrameType.OPEN, protocol.to_json(CHAT_OPEN)),
        Frame(1, FrameType.OPEN_OK),
        Frame(
            3,
            FrameType.OPEN_FAIL,
            protocol.to_json(
                protocol.ErrorInfo(code="too_many_channels", message="too many open channels")
            ),
        ),
        Frame(5, FrameType.DATA, b"\x00\x01\xfe\xffbinary \xe2\x98\x83"),
        Frame(5, FrameType.CREDIT, frames.CREDIT_FORMAT.pack(mux.WINDOW // 2)),
        Frame(7, FrameType.MESSAGE_MORE, b'{"type": "item", '),
        Frame(7, FrameType.MESSAGE, b'"seq": 1}'),
        Frame(5, FrameType.CLOSE),
    ]


def split_vector() -> dict[str, Any]:
    """A JSON message larger than one frame: MESSAGE_MORE frames and a last MESSAGE."""
    filler = "a" * (frames.MAX_PAYLOAD * 2 + 100)
    raw = protocol.to_json({"type": "notify", "method": "x.big", "params": {"data": filler}})
    pieces = frames.split_payload(raw)
    stream = b"".join(
        Frame(9, FrameType.MESSAGE if i == len(pieces) - 1 else FrameType.MESSAGE_MORE, p).encode()
        for i, p in enumerate(pieces)
    )
    return {
        "channel": 9,
        "message_bytes": len(raw),
        "message_sha256": hashlib.sha256(raw).hexdigest(),
        "message": "compact JSON of a notify with params.data = 131172 times 'a'",
        "frames": [
            {"type": "MESSAGE" if i == len(pieces) - 1 else "MESSAGE_MORE", "length": len(p)}
            for i, p in enumerate(pieces)
        ],
        "stream_sha256": hashlib.sha256(stream).hexdigest(),
        "stream_bytes": len(stream),
    }


def bad_streams() -> list[dict[str, Any]]:
    """Byte streams a reader must refuse (a protocol error closes the connection)."""
    header = frames.HEADER.pack
    cases = [
        ("payload larger than 65536", header(frames.MAX_PAYLOAD + 1, 1, FrameType.DATA)),
        ("unknown frame type 0", header(0, 1, 0)),
        ("unknown frame type 9", header(0, 1, 9)),
        ("stream ends inside a header", header(0, 1, FrameType.CLOSE)[:5]),
        ("stream ends inside a payload", header(10, 1, FrameType.DATA) + b"short"),
    ]
    return [{"why": why, "hex": hexed(data), "error": "protocol_error"} for why, data in cases]


def control_cases() -> dict[str, Any]:
    """Control messages: how the product writes them, and which ones it accepts."""
    valid = [
        {
            "name": name,
            "json": protocol.to_json(message).decode(),
            "parsed": message.model_dump(mode="json"),
        }
        for name, message in [
            ("hello", HELLO),
            ("request", REQUEST),
            ("response ok", OK),
            ("response error", FAILED),
            ("notify", NOTIFY),
        ]
    ]
    invalid = [
        {"why": why, "json": text}
        for why, text in [
            ("unknown type", '{"type":"ping"}'),
            ("request without id", '{"type":"request","method":"a.b"}'),
            ("hello with a bad role", '{"type":"hello","role":"worker","version":"1"}'),
            ("not an object", "[1,2]"),
            ("not JSON", "{oops"),
        ]
    ]
    return {
        "valid": valid,
        "invalid": invalid,
        "open": {"json": protocol.to_json(CHAT_OPEN).decode(), "parsed": CHAT_OPEN.model_dump()},
        "open_fail_fallback": {
            "payload": "not json",
            "parsed": protocol.ErrorInfo(
                code="open_failed", message="the channel could not be opened"
            ).model_dump(),
        },
    }


async def read_all(data: bytes) -> list[Frame]:
    """Every frame of a byte stream, by the product's reader; ProtocolError if it is not valid."""
    reader = asyncio.StreamReader()
    reader.feed_data(data)
    reader.feed_eof()
    found: list[Frame] = []
    while (frame := await frames.read_frame(reader)) is not None:
        found.append(frame)
    return found


def parse_stream(data: bytes) -> list[Frame]:
    """`read_all` for synchronous callers."""
    return asyncio.run(read_all(data))


def documents() -> dict[str, Any]:
    """`vectors/frames.json`."""
    examples = example_frames()
    return {
        "vectors/frames.json": {
            "how": prose(
                "Frame = length u32 | channel u32 | type u8 | payload (length bytes), big",
                "endian, 9-byte header, length <= 65536. Types: 1 DATA, 2 MESSAGE (last or only",
                "part of a JSON object), 3 MESSAGE_MORE, 4 OPEN {kind,args}, 5 OPEN_OK, 6",
                "OPEN_FAIL {code,message}, 7 CLOSE, 8 CREDIT (exactly 4 bytes, u32 big endian:",
                "how many more payload bytes the peer may send). A JSON message longer than",
                "65536 bytes is cut into pieces of 65536: MESSAGE_MORE for each but the last,",
                "MESSAGE for the last. A message may be at most max_message_bytes (1 MiB, the",
                "window) in all; more is a protocol error. Control messages are compact UTF-8",
                "JSON (separators ',' and ':', no ASCII escaping). Reading rejects: length >",
                "65536, unknown type, a stream ending inside a frame. A clean end between frames",
                "is the normal end. Connection rules (`sessions`): each side may send only as",
                "many payload bytes per channel as it was granted (the window, then CREDIT",
                "frames); sending more, an OPEN with the wrong parity (the server opens odd ids,",
                "the daemon even ones, never 0), a second OPEN of an open id, a CREDIT payload",
                "that is not 4 bytes, a first message that is not a hello, or a bad JSON payload",
                "ends the connection; frames for unknown channels, and data after the peer's",
                "CLOSE, are ignored.",
            ),
            "constants": {
                "header_size": frames.HEADER.size,
                "max_payload": frames.MAX_PAYLOAD,
                "window_bytes": mux.WINDOW,
                "max_message_bytes": mux.WINDOW,
                "max_channels": mux.MAX_CHANNELS,
                "control_channel": frames.CONTROL_CHANNEL,
                "protocol_version": protocol.PROTOCOL_VERSION,
                "frame_types": {t.name: int(t) for t in FrameType},
                "management_frames": sorted(t.name for t in frames.MANAGEMENT),
                "server_opens": "odd channel ids",
                "daemon_opens": "even channel ids",
            },
            "frames": [frame_entry(f"example {i}", f) for i, f in enumerate(examples)],
            "stream_hex": hexed(b"".join(f.encode() for f in examples)),
            "credit": {
                "channel": 3,
                "amount": 524288,
                "hex": hexed(credit_frame(3, 524288).encode()),
            },
            "split_message": split_vector(),
            "bad_streams": bad_streams(),
            "sessions": export_mux.sessions(),
            "control": control_cases(),
        }
    }
