# U00: Basislinie (Python) vor dem Umbau nach TypeScript

Gemessen am 2026-12-05 mit `scripts/measure_baseline.py` (Umgebung, Kern, Testsuiten, CLI) und
`scripts/measure_sandbox.py` (Sandbox über /proc, wird vom Unterbefehl `sandbox` geladen).
Gegen diese Zahlen vergleicht UW14.
Zeiten: Median und Minimum aus mehreren Läufen. Speicher: Spitzen-RSS (Resident Set Size) in MiB.
RSS zählt geteilte Seiten (Interpreter, Bibliotheken) bei jedem Prozess voll mit; PSS teilt sie
auf die Prozesse auf, die sie gemeinsam nutzen, und ist darum der ehrlichere Wert für die Summe
mehrerer Prozesse.

## Umgebung

| | |
| --- | --- |
| Maschine | Linux 6.18.44 x86_64, Ubuntu 24.04.5, 4 CPUs (`nproc`), 15,7 GiB RAM |
| Python | Kern-venv 3.12.3, Forge-Web-venv 3.13.18 (beide von `uv sync` gewählt) |
| Werkzeuge | uv 0.11.32, Node v22.23.5, npm 10.9.9 |
| Kern | `main`-Stand 97c419dd08369514e0b4f6537b9639ec81a37441 (2026-11-26) |
| Forge Web | `claude/elegant-tesla-h2iugo` 4bd60d97ba8692dd04d33137f3c8aaaeffc883ac (2026-11-27) |
| Last | Andere Agenten liefen gleichzeitig. Load (1 min) vor Kern 1,53, vor Sandbox 2,90, vor den Testsuiten 3,45 / 2,37 / 0,96 |

## 1. Kern: Start und ein ganzer Fake-Lauf (5 Läufe)

Spitze = `ru_maxrss` aus `wait4` (größter Prozess des Baums; bei `fix_buggy` ist das Forge, nicht
das von ihm gestartete pytest). Jeder Fake-Lauf bekommt einen frischen Arbeitsordner und ein
frisches `FORGE_HOME`.

| Messung | Zeit Median | Zeit Min | Spitzen-RSS Median | Min |
| --- | --- | --- | --- | --- |
| `python -c pass` (nackter Interpreter) | 0,012 s | 0,012 s | 16,9 | 16,9 |
| `python -c "import forge.cli"` (Importzeit) | 2,90 s | 2,39 s | 151,0 | 150,8 |
| `forge --version` | 2,31 s | 2,27 s | 151,6 | 151,0 |
| `uv run forge --version` | 2,45 s | 2,43 s | 151,0 | 150,8 |
| `forge run --json --yes --fake hello.json "Say hello"` | 2,75 s | 2,50 s | 154,3 | 154,2 |
| `forge run --json --yes --fake fix_buggy.json "Make the tests pass"` (Kopie von `examples/buggy`) | 3,83 s | 3,49 s | 154,5 | 154,4 |

`forge --version` lädt schon den ganzen Kern: Start und Speicher sind fast nur Importe.
`python -X importtime` über einen ganzen `hello.json`-Lauf (3 Läufe, Minimum je Paket):
Importe gesamt 1,93–2,00 s, davon `forge.cli` kumulativ 1,91 s. Teuerste Pakete (kumulativ, also
mit allem, was sie als Erste nachladen):

| Paket | ms | Paket | ms |
| --- | --- | --- | --- |
| anthropic | 672 | httpx | 51 |
| mcp | 468 | asyncio | 27 |
| sqlalchemy | 89 | httpcore | 23 |
| mcp_types | 86 | pydantic | 15 |
| aiohttp | 74 | sse_starlette | 13 |

(`pydantic` wirkt billig, weil `anthropic` es zuerst lädt und die Kosten trägt.)

## 2. Sandbox-Worker mit einem Chat (Forge Web, 5 Läufe)

Ohne Docker, so wie Forge Webs `LocalDriver` es tut: `python -I -m forge_sandbox daemon --stdio`,
verbunden über `SandboxClient`; ein Chat im Modus `auto` mit FakeProvider (Verfeinerung, ein
`write_file`-Aufruf, eine Antwort). RSS aus `/proc/<pid>/status` (alle 20 ms abgetastet, Spitze =
`VmHWM`), PSS aus `/proc/<pid>/smaps_rollup`. Nach `chat.open` startet der Daemon sofort einen
zweiten Worker als Reserve („spare“: Forge importiert, noch kein Chat), und der Chat-Worker startet
den MCP-Server `forge_sandbox.product_mcp`. Eine Sandbox mit einem Chat sind also 4 Prozesse.

| Messung | Median | Min |
| --- | --- | --- |
| Daemon: Start bis Protokoll-Handshake | 0,17 s | 0,16 s |
| Daemon im Leerlauf (3 s nach Start), RSS / PSS | 37,2 / 23,5 MiB | 37,2 / 22,8 MiB |
| Daemon mit laufendem Chat, RSS / Spitze | 37,4 / 37,5 MiB | 37,4 / 37,4 MiB |
| `chat.open` bis `ready`, kalt (Worker startet neu) | 2,58 s | 2,24 s |
| `chat.open` bis `ready`, warm (zweiter Chat nimmt die Reserve) | 0,65 s | 0,58 s |
| Chat-Worker nach `ready` (warm), RSS / PSS | 165,7 / 140,4 MiB | 165,5 / 138,3 MiB |
| Chat-Worker Spitze während des Fake-Chats (`VmHWM`) | 166,0 MiB | 166,0 MiB |
| Chat-Worker nach dem Turn, PSS | 140,6 MiB | 138,4 MiB |
| Reserve-Worker (ohne Chat), RSS / PSS | 162,9 / 138,3 MiB | 162,7 / 136,4 MiB |
| `product_mcp` des Chats, RSS / PSS | 75,3 / 54,6 MiB | 75,3 / 53,0 MiB |
| Ein Fake-Turn (`chat.send` bis `turn`) | 0,04 s | 0,03 s |
| **Sandbox gesamt** nach dem Turn (4 Prozesse), RSS-Summe / PSS-Summe | **441,7 / 356,8 MiB** | 441,7 / 350,5 MiB |

Die Sandbox-Summe ist, was eine Sandbox mit einem Chat kostet: Daemon, Chat-Worker,
Reserve-Worker und `product_mcp` zählen alle mit.

## 3. Testsuiten (je einmal, unter Last gemessen)

| Suite | Befehl | Wanduhr | Ergebnis | Load vorher → nachher |
| --- | --- | --- | --- | --- |
| Kern | `uv run pytest -q` (Repo-Wurzel) | 100,4 s | 1152 passed, 6 skipped, 57 deselected | 3,45 → 2,37 |
| Forge Web Python | `uv run pytest -q` in `forge-web/` | 851,2 s | 772 passed, 1 skipped, 19 deselected | 2,37 → 0,96 |
| Forge Web Frontend | `npm test` (vitest) in `forge-web/frontend` nach `npm ci` (5 s) | 11,5 s | 198 passed | 0,96 → 1,43 |

## Messbefehle zum Wiederholen

```bash
# Kern (Repo-Wurzel, nach uv sync)
uv run python scripts/measure_baseline.py env --forge-web <fw>/forge-web
uv run python scripts/measure_baseline.py core --runs 5 --json core.json
# Forge Web in einem eigenen Worktree (der Unterbefehl sandbox lädt scripts/measure_sandbox.py)
git fetch origin claude/elegant-tesla-h2iugo
git worktree add --detach <fw> origin/claude/elegant-tesla-h2iugo
(cd <fw>/forge-web && uv sync && cd frontend && npm ci)
uv run python scripts/measure_baseline.py sandbox --forge-web <fw>/forge-web --runs 5 --json sandbox.json
uv run python scripts/measure_baseline.py suites --forge-web <fw>/forge-web --json suites.json
git worktree remove --force <fw>
```

Vor jeder Zeitmessung `nproc` und `uptime` notieren (das Skript schreibt die Load in jedes
Ergebnis); bei Load > 1 sind Zeiten nur als Obergrenze brauchbar.

## Nicht gemessen

- **Sandbox im Container** (`docker stats --no-stream`): Der Docker-Client ist installiert, aber
  kein Docker-Daemon läuft (`/var/run/docker.sock` fehlt); das Sandbox-Image wurde daher nicht
  gebaut. Die Prozess-Zahlen oben entsprechen dem, was im Container läuft, ohne den
  Container-Overhead.
- **Zeiten ohne Last**: Die Maschine war von anderen Agenten belegt (Load 1–3,5); die Minima sind
  die belastbarsten Zeitwerte, die Testsuiten-Dauern (je ein Lauf) sind nur grob.
- Die beiden venvs nutzen verschiedene Python-Versionen (3.12.3 / 3.13.18); die Kern-Zahlen und die
  Sandbox-Zahlen sind darum nicht exakt vergleichbar. UW14 vergleicht die Kern-Zahlen mit dem
  Kern-Stand (3.12) und die Sandbox-Zahlen mit dem Forge-Web-Stand (3.13).

## Zielwerte für UW14

Dieselben Messgrößen in der TypeScript-Fassung: Startzeit `forge --version` und Fake-Lauf
(`hello.json`, `fix_buggy.json`) mit Spitzen-RSS; Daemon-RSS/PSS im Leerlauf; Chat-Worker-RSS/PSS
nach `ready` und als Spitze im Fake-Chat; Reserve-Worker und MCP-Prozess; Sandbox-Summe (RSS/PSS,
alle 4 Prozesse, gegen den Forge-Web-Stand mit Python 3.13);
`chat.open` kalt und warm; Dauer und Testzahl der drei Suiten.
