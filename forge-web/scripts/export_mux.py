"""Connection-level vectors: byte streams a mux receives and whether the connection survives.

The streams are fed to the product's own `Mux` (as the server, the daemon's peer being the
scripted side), so `outcome` is what the product does, not what the exporter believes.
"""

import asyncio
from typing import Any

from export_common import hexed

from forge_sandbox import mux, protocol
from forge_sandbox.frames import Frame, FrameType

SMALL_WINDOW = 100  # production is 1 MiB; a small one keeps the vectors small
HELLO = protocol.Hello(role="daemon", version="0.1.0")
BAD_HELLO = protocol.Hello(role="daemon", version="0.1.0", protocol=2)


class _Sink:
    """A writer that keeps what the mux writes and discards it."""

    def write(self, data: bytes) -> None:
        """Accept bytes."""

    async def drain(self) -> None:
        """Nothing to wait for."""

    def close(self) -> None:
        """Nothing to close."""


def message(channel: int, body: protocol.Hello | protocol.Request) -> Frame:
    """A MESSAGE frame carrying a control message."""
    return Frame(channel, FrameType.MESSAGE, protocol.to_json(body))


def opening(channel: int) -> Frame:
    """The daemon opens a channel (even ids are the daemon's)."""
    return Frame(channel, FrameType.OPEN, protocol.to_json(protocol.OpenRequest(kind="connect")))


async def outcome_of(data: bytes, window: int) -> str | None:
    """Feed `data` to a server-side mux; the name of the error that ended it, None if it ended
    cleanly (the stream just ended)."""
    reader = asyncio.StreamReader()
    reader.feed_data(data)
    reader.feed_eof()
    holder: dict[str, mux.Mux] = {}

    async def accept(channel: mux.Channel) -> None:
        await channel.accept()
        await holder["mux"].wait_closed()

    server = mux.Mux(reader, _Sink(), role="server", on_open=accept, window=window)
    holder["mux"] = server
    try:
        await server.start(timeout=2)
    except Exception as err:
        return type(err).__name__
    await asyncio.wait_for(server.wait_closed(), 5)
    return type(server.error).__name__ if server.error else None


def session_cases() -> list[tuple[str, list[Frame], str]]:
    """(why, frames after the daemon's hello, what a reader should say)."""
    ok = FrameType.DATA
    return [
        ("a clean end of the stream", [], "the connection ends without error"),
        ("frames for a channel nobody opened are ignored", [Frame(8, ok, b"x")], "ignored"),
        ("data within the granted window", [opening(2), Frame(2, ok, b"a" * SMALL_WINDOW)], "ok"),
        (
            "one byte more than the window grants",
            [opening(2), Frame(2, ok, b"a" * (SMALL_WINDOW + 1))],
            "protocol error: the peer sent more than it was granted",
        ),
        ("the daemon opens an odd channel id", [opening(3)], "protocol error: wrong parity"),
        ("the daemon opens channel 0", [opening(0)], "protocol error: wrong parity"),
        ("the same channel opened twice", [opening(2), opening(2)], "protocol error: reopened"),
        (
            "CREDIT with a 3-byte payload",
            [Frame(0, FrameType.CREDIT, b"abc")],
            "protocol error: malformed CREDIT",
        ),
        (
            "CREDIT with a 5-byte payload",
            [Frame(0, FrameType.CREDIT, b"abcde")],
            "protocol error: malformed CREDIT",
        ),
        (
            "an OPEN whose payload is not JSON",
            [Frame(2, FrameType.OPEN, b"nope")],
            "protocol error: invalid JSON",
        ),
        (
            "a message that is not a JSON object",
            [Frame(0, FrameType.MESSAGE, b"[1]")],
            "protocol error: not an object",
        ),
        (
            "data after the peer's CLOSE is ignored",
            [opening(2), Frame(2, FrameType.CLOSE), Frame(2, ok, b"late")],
            "ok",
        ),
    ]


def sessions() -> dict[str, Any]:
    """The `sessions` section of frames.json."""
    cases = []
    for why, frames, expected in session_cases():
        data = b"".join(f.encode() for f in [message(0, HELLO), *frames])
        cases.append(
            {
                "why": why,
                "window": SMALL_WINDOW,
                "role": "server",
                "stream_hex": hexed(data),
                "say": expected,
                "outcome": asyncio.run(outcome_of(data, SMALL_WINDOW)),
            }
        )
    start = b"".join(f.encode() for f in [message(0, BAD_HELLO)])
    cases.append(
        {
            "why": "the peer's hello names protocol 2",
            "window": SMALL_WINDOW,
            "role": "server",
            "stream_hex": hexed(start),
            "say": "handshake fails: mismatch",
            "outcome": asyncio.run(outcome_of(start, SMALL_WINDOW)),
        }
    )
    first = message(0, protocol.Request(id=1, method="a.b"))
    data = first.encode()
    cases.append(
        {
            "why": "the first message is not a hello",
            "window": SMALL_WINDOW,
            "role": "server",
            "stream_hex": hexed(data),
            "say": "handshake fails",
            "outcome": asyncio.run(outcome_of(data, SMALL_WINDOW)),
        }
    )
    return {
        "cases": cases,
        "max_message_bytes": mux.WINDOW,
        "note": "outcome is the exception the product's Mux ended with (null: none)",
    }
