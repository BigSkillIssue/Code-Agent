"""Sandbox measurement for card U00: a Forge Web sandbox daemon and one chat, memory via /proc.

Used by `uv run python scripts/measure_baseline.py sandbox --forge-web DIR`; Linux only.
"""

from __future__ import annotations

import json
import subprocess
import tempfile
import threading
import time
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from measure_baseline import load, summary

# Runs inside the Forge Web environment: starts a daemon exactly as Forge Web's LocalDriver does
# (`python -I -m forge_sandbox daemon --stdio`), then drives one chat through it. It reports
# each phase on stdout and waits for a line on stdin before the next one, so the measuring
# process can read memory between phases.
DRIVER = r"""
import asyncio, json, sys, time
from pathlib import Path
from forge_web.containers.local import LocalDriver
from forge_web.sandbox_client import SandboxClient

SPEC = json.dumps({"goal": "answer the user", "context": "", "requirements": [],
    "constraints": [], "acceptance_criteria": ["the user has an answer"], "assumptions": [],
    "open_questions": [], "size": "trivial"})
SCRIPT = {"roles": {"refiner": [{"text": SPEC}]}, "turns": [
    {"text": "", "tool_calls": [{"name": "write_file",
        "arguments": {"path": "hello.txt", "content": "hi\n"}}]},
    {"text": "Wrote hello.txt."}]}

def say(**fields):
    print(json.dumps(fields), flush=True)

async def proceed():
    await asyncio.to_thread(sys.stdin.readline)

async def until(channel, kind):
    while True:
        message = await channel.recv_message()
        if message.get("type") == "item" and message["item"].get("type") == kind:
            return message["item"]

async def chat(client, chat_id):
    started = time.perf_counter()
    options = {"fake_script": SCRIPT, "mode": "auto"}
    await client.call("chat.open", {"chat_id": chat_id, "options": options})
    channel = await client.open("chat", {"chat_id": chat_id})
    await until(channel, "ready")
    return channel, time.perf_counter() - started

async def main(data_dir):
    driver = LocalDriver(Path(data_dir))
    started = time.perf_counter()
    link = await driver.connect("p1")
    client = SandboxClient(link)
    await client.start()
    (daemon,) = driver._running["p1"]
    say(phase="daemon", pid=daemon.pid, seconds=time.perf_counter() - started)
    await proceed()
    channel, seconds = await chat(client, "c1")
    say(phase="ready", seconds=seconds)
    await proceed()
    started = time.perf_counter()
    await client.call("chat.send", {"chat_id": "c1", "text": "Create hello.txt"})
    turn = await until(channel, "turn")
    say(phase="turn", ok=bool(turn.get("ok")), seconds=time.perf_counter() - started)
    await proceed()
    _channel, seconds = await chat(client, "c2")
    say(phase="second_ready", seconds=seconds)
    await proceed()
    await client.close()
    say(phase="closed")

asyncio.run(main(sys.argv[1]))
"""


@dataclass
class Proc:
    """What the sampler knows about one process of the sandbox tree."""

    pid: int
    cmdline: str
    started: int  # clock ticks since boot (/proc/<pid>/stat field 22)
    hwm_kib: int = 0
    rss_kib: int = 0


@dataclass
class Sampler:
    """Polls /proc for every descendant of a process and keeps its peak resident memory."""

    root: int
    interval: float = 0.02
    procs: dict[int, Proc] = field(default_factory=dict)
    _stop: threading.Event = field(default_factory=threading.Event)
    _lock: threading.Lock = field(default_factory=threading.Lock)

    def start(self) -> None:
        """Sample in a background thread until stop()."""
        threading.Thread(target=self._loop, daemon=True).start()

    def stop(self) -> None:
        """End sampling."""
        self._stop.set()

    def snapshot(self) -> dict[int, Proc]:
        """Sample once now and return a copy of what is known."""
        self.sample()
        with self._lock:
            return {pid: Proc(**vars(p)) for pid, p in self.procs.items()}

    def _loop(self) -> None:
        while not self._stop.wait(self.interval):
            self.sample()

    def sample(self) -> None:
        """Read VmHWM and VmRSS of every live descendant (ended ones keep their peak only)."""
        live = descendants(self.root)
        with self._lock:
            for gone in self.procs.keys() - set(live):
                self.procs[gone].rss_kib = 0
        for pid in live:
            status = read_status(pid)
            if status is None:
                continue
            with self._lock:
                proc = self.procs.get(pid)
                if proc is None:
                    proc = self.procs[pid] = Proc(pid, read_cmdline(pid), read_start(pid))
                proc.hwm_kib = max(proc.hwm_kib, status.get("VmHWM", 0))
                proc.rss_kib = status.get("VmRSS", 0)


def descendants(root: int) -> list[int]:
    """Every process below root (from /proc/*/stat parent ids)."""
    children: dict[int, list[int]] = {}
    for entry in Path("/proc").iterdir():
        if not entry.name.isdigit():
            continue
        try:
            stat = (entry / "stat").read_text()
        except OSError:
            continue
        ppid = int(stat.rsplit(")", 1)[1].split()[1])
        children.setdefault(ppid, []).append(int(entry.name))
    found: list[int] = []
    todo = list(children.get(root, []))
    while todo:
        pid = todo.pop()
        found.append(pid)
        todo.extend(children.get(pid, []))
    return found


def read_status(pid: int) -> dict[str, int] | None:
    """The kB fields of /proc/<pid>/status, or None when the process is gone."""
    try:
        text = Path(f"/proc/{pid}/status").read_text()
    except OSError:
        return None
    fields: dict[str, int] = {}
    for line in text.splitlines():
        name, _, value = line.partition(":")
        if value.strip().endswith("kB"):
            fields[name] = int(value.split()[0])
    return fields


def read_cmdline(pid: int) -> str:
    """The process's command line."""
    try:
        return Path(f"/proc/{pid}/cmdline").read_bytes().replace(b"\0", b" ").decode().strip()
    except OSError:
        return ""


def read_start(pid: int) -> int:
    """Start time in clock ticks since boot."""
    try:
        return int(Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()[19])
    except (OSError, IndexError, ValueError):
        return 0


def read_pss(pid: int) -> int:
    """Proportional set size in KiB (shared pages split between sharers), 0 when unreadable."""
    try:
        for line in Path(f"/proc/{pid}/smaps_rollup").read_text().splitlines():
            if line.startswith("Pss:"):
                return int(line.split()[1])
    except OSError:
        pass
    return 0


def workers(procs: dict[int, Proc]) -> list[Proc]:
    """Chat worker processes, oldest first."""
    found = [p for p in procs.values() if "forge_sandbox worker" in p.cmdline]
    return sorted(found, key=lambda p: (p.started, p.pid))


def settle(sampler: Sampler, count: int, quiet: float = 1.5, timeout: float = 60) -> None:
    """Wait until `count` workers exist and no worker's RSS grew for `quiet` seconds."""
    deadline = time.monotonic() + timeout
    last: dict[int, int] = {}
    stable_since = time.monotonic()
    while time.monotonic() < deadline:
        now = {p.pid: p.rss_kib for p in workers(sampler.snapshot())}
        if now != last or len(now) < count:
            last, stable_since = now, time.monotonic()
        elif time.monotonic() - stable_since >= quiet:
            return
        time.sleep(0.1)
    raise SystemExit("the sandbox workers did not settle")


def sandbox_once(python: Path, idle: float) -> dict[str, float]:
    """One daemon, one chat with a tool call and a reply, then a second chat on the spare."""
    with tempfile.TemporaryDirectory(prefix="fw-measure-") as data_dir:
        driver = subprocess.Popen(
            [str(python), "-c", DRIVER, data_dir],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            text=True,
        )
        assert driver.stdin is not None and driver.stdout is not None
        sampler = Sampler(driver.pid)
        sampler.start()

        def phase(expected: str) -> dict[str, Any]:
            line = driver.stdout.readline() if driver.stdout else ""
            report: dict[str, Any] = json.loads(line) if line else {}
            if report.get("phase") != expected:
                raise SystemExit(f"sandbox driver: expected {expected}, got {line!r}")
            return report

        def proceed() -> None:
            assert driver.stdin is not None
            driver.stdin.write("go\n")
            driver.stdin.flush()

        out: dict[str, float] = {}
        started = phase("daemon")
        daemon = int(started["pid"])
        out["daemon_start_s"] = float(started["seconds"])  # spawn to protocol handshake
        time.sleep(idle)  # let the daemon reach its idle state
        procs = sampler.snapshot()
        out["daemon_idle_rss"] = procs[daemon].rss_kib / 1024
        out["daemon_idle_pss"] = read_pss(daemon) / 1024
        proceed()
        out["chat_open_cold_s"] = float(phase("ready")["seconds"])
        settle(sampler, count=2)  # the chat's worker and the spare the daemon starts next
        procs = sampler.snapshot()
        chat, spare = workers(procs)[:2]
        out["worker_ready_rss"] = chat.rss_kib / 1024
        out["worker_ready_pss"] = read_pss(chat.pid) / 1024
        out["spare_rss"] = spare.rss_kib / 1024
        out["spare_pss"] = read_pss(spare.pid) / 1024
        out["daemon_with_chat_rss"] = procs[daemon].rss_kib / 1024
        proceed()
        turn = phase("turn")
        if not turn.get("ok"):
            raise SystemExit("the fake chat turn failed")
        out["turn_s"] = float(turn["seconds"])
        procs = sampler.snapshot()
        out["worker_peak_hwm"] = procs[chat.pid].hwm_kib / 1024
        out["worker_after_turn_rss"] = procs[chat.pid].rss_kib / 1024
        out["worker_after_turn_pss"] = read_pss(chat.pid) / 1024
        out["daemon_peak_hwm"] = procs[daemon].hwm_kib / 1024
        live = [p for p in procs.values() if p.rss_kib]  # daemon, chat worker, spare, MCP
        mcp = [p for p in live if "forge_sandbox.product_mcp" in p.cmdline]  # the chat's own
        out["product_mcp_rss"] = sum(p.rss_kib for p in mcp) / 1024
        out["product_mcp_pss"] = sum(read_pss(p.pid) for p in mcp) / 1024
        out["sandbox_processes_after_turn"] = float(len(live))
        out["sandbox_rss_after_turn"] = sum(p.rss_kib for p in live) / 1024
        out["sandbox_pss_after_turn"] = sum(read_pss(p.pid) for p in live) / 1024
        proceed()
        out["chat_open_warm_s"] = float(phase("second_ready")["seconds"])
        proceed()
        phase("closed")
        sampler.stop()
        driver.wait(timeout=60)
        return out


def measure_sandbox(forge_web: Path, runs: int, idle: float) -> dict[str, Any]:
    """Daemon idle, a chat worker warm and at its peak, over several runs."""
    python = forge_web / ".venv" / "bin" / "python"
    if not python.exists():
        raise SystemExit(f"{python} is missing: run `uv sync` in {forge_web} first")
    result: dict[str, Any] = {"load_before": load()}
    samples = [sandbox_once(python, idle) for _ in range(runs)]
    for key in samples[0]:
        result[key] = summary([s[key] for s in samples])
    return result
