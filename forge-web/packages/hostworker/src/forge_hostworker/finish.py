"""Work that must come to its end although its job was cancelled (by its time limit or the worker's
end): the switch to a healthy release, the news to the edge, and every clean-up.

A cancelled `await` in an `except` or `finally` would leave the rest undone. Such work runs in a
task of its own, and the job waits for that task's end, also when it is cancelled again."""

import asyncio
import logging
import threading
from collections.abc import Awaitable, Callable, Coroutine
from typing import Any

TIDY_S = 30.0  # how long a clean-up may take
log = logging.getLogger(__name__)


async def awaited(task: "asyncio.Task[Any]") -> bool:
    """Wait for the task's end, whatever cancels the job meanwhile; whether something did."""
    cut_off = False
    while not task.done():
        try:
            await asyncio.wait({task})
        except asyncio.CancelledError:
            cut_off = True
    return cut_off


async def finish[T](work: Coroutine[Any, Any, T]) -> T:
    """The result of work that limits its own time, also when the job was cancelled: what a job has
    done already must not be lost."""
    task = asyncio.create_task(work)
    await awaited(task)
    return task.result()


async def attempt(what: str, work: Awaitable[object], limit_s: float | None = TIDY_S) -> str:
    """Do a part of a clean-up; trouble goes to the log and is the answer ("": none)."""
    try:
        async with asyncio.timeout(limit_s):
            await work
    except Exception as error:
        said = str(error) or (
            f"it took longer than {limit_s:.0f} s"
            if isinstance(error, TimeoutError) and limit_s
            else repr(error)
        )
        log.warning("%s: %s", what, said)
        return said
    return ""


async def tidy(what: str, work: Awaitable[object], limit_s: float | None = TIDY_S) -> str:
    """`attempt`, also when the job was cancelled, which ends the job once the work is done."""
    task = asyncio.create_task(attempt(what, work, limit_s))
    if await awaited(task):
        raise asyncio.CancelledError
    return task.result()


async def in_thread[**P, T](
    work: Callable[P, T],
    *args: P.args,
    **kwargs: P.kwargs,
) -> T:
    """`asyncio.to_thread` that a cancelled job waits for: a thread cannot be cancelled, and one
    nobody waits for goes on writing where the clean-up or the next job is."""
    task = asyncio.create_task(asyncio.to_thread(work, *args, **kwargs))
    if await awaited(task):
        if not task.cancelled():
            task.exception()  # looked at, or asyncio complains that nobody did
        raise asyncio.CancelledError
    return task.result()


async def stoppable[T](work: Callable[[threading.Event], T]) -> T:
    """`in_thread` for long work that looks at the event and stops when it is set."""
    stop = threading.Event()
    task = asyncio.create_task(in_thread(work, stop))
    try:
        return await asyncio.shield(task)
    except asyncio.CancelledError:
        stop.set()
        await awaited(task)
        if not task.cancelled():
            task.exception()
        raise
