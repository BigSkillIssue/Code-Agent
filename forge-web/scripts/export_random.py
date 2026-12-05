"""Fixed randomness and time for the exporters, so a vector comes out byte for byte the same.

The product code asks `os.urandom` and `time.time` for its random bytes and its clock; the
exporters replace both for a moment and hand out the values they chose.
"""

import contextlib
import os
import time
from collections.abc import Iterator
from unittest import mock


@contextlib.contextmanager
def scripted(randoms: list[bytes], now: float | None = None) -> Iterator[None]:
    """`os.urandom(n)` returns the next scripted value (its length must be n); `time.time()`
    returns `now` when given. Anything left over or missing is an error."""
    queue = list(randoms)

    def urandom(size: int) -> bytes:
        if not queue or len(queue[0]) != size:
            raise AssertionError(f"unscripted os.urandom({size})")
        return queue.pop(0)

    with contextlib.ExitStack() as stack:
        stack.enter_context(mock.patch.object(os, "urandom", urandom))
        if now is not None:
            stack.enter_context(mock.patch.object(time, "time", lambda: now))
        yield
    if queue:
        raise AssertionError(f"{len(queue)} scripted random values were not used")
