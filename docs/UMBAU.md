# Der Umbau – Forge und Forge Web in TypeScript, Go und Rust

Stand 2026-12-05. Entscheidung: `docs/PRODUKTFABRIK.md`, Abschnitt „Sprachen von Forge selbst“. Dieser Plan sagt,
**in welcher Reihenfolge** umgebaut wird, **wie bewiesen wird, dass nichts verloren geht**, und **welcher Subagent
welche Arbeit macht**. Er ist noch nicht freigegeben: Bis der Nutzer Phase 0 freigibt, gelten `AGENTS.md` und die
laufenden Karten unverändert.

## 1. Ausgangslage (gemessen, nicht geschätzt)

| Teil | Heute | Umfang | Tests | Ziel |
| --- | --- | --- | --- | --- |
| Kern `src/forge` | Python | 116 Dateien, 22.544 Zeilen; 45 Werkzeuge; 104 `.tmpl`-Vorlagen | 108 Dateien, 812 Tests | TypeScript |
| Server `forge_web` | Python, FastAPI | 29.946 Zeilen; 293 Routen, 2 WebSockets; 70 Tabellen, 46 Alembic-Migrationen | 103 Dateien, 694 Tests (alle Forge-Web-Pakete) | TypeScript |
| Sandbox `forge_sandbox` | Python | 5.987 Zeilen; Daemon + ein Worker je Chat, **führt den Kern aus** | (in obigen 694) | TypeScript |
| Mac-Worker | Python | 1.204 Zeilen; nutzt `XcodeBuilder` und `ports` des Kerns | | TypeScript |
| Host-Worker | Python | 4.562 Zeilen; **kein** Kern-Import | | Go |
| Windows-Worker | Python | 1.527 Zeilen; **kein** Kern-Import | | Go |
| Web-UI `frontend` | React + TS | 141 Dateien, ~16.800 Zeilen | 182 Tests | bleibt |
| Erzeugte Produkte | Python/React/Kotlin/Swift/C# | Vorlagen sind Daten | | **bleiben** |

Was den Umbau leichter macht:
- Alle Protokolle zwischen den Teilen sind JSON oder einfache Binärrahmen, nie Python-spezifisch (kein pickle).
  Jede Seite lässt sich einzeln austauschen, solange das Protokoll gleich bleibt.
- Die Vorlagen (`.tmpl`) werden sprachneutral gelesen (`@@name@@`, `@@if@@`-Blöcke) und bleiben unverändert.
- Die Testdaten (`tests/fixtures/*.json`, FakeProvider-Skripte, Provider-Mitschnitte) sind reine Daten.

Was ihn schwer macht:
- `docs/CONTRACTS.md` ist in Python-Signaturen geschrieben, nicht sprachneutral.
- Server, Sandbox und Mac-Worker importieren den Kern als Bibliothek. Der Python-Kern kann erst weg, wenn diese drei
  auch umgebaut sind.
- Byte-genaue Kryptografie muss gleich bleiben: Fernet/MultiFernet, abgeleitete Schlüssel, argon2id, `sign()`,
  versiegelte Geheimnisse (X25519 → HKDF → ChaCha20-Poly1305), Sicherungsformat `FBK1`.
- Landlock wird heute über `ctypes` angesprochen; Node hat dafür keine gepflegte Bindung.
- Der Sandbox-Container braucht Python weiterhin für die erzeugten FastAPI-Produkte. Der Gewinn kommt aus dem
  Agenten-Prozess, nicht aus einem kleineren Image.

## 2. Grundsätze

1. **Würger-Muster statt Urknall.** Python läuft weiter, bis die neue Seite nachweislich dasselbe tut. Jede Phase ist
   für sich auslieferbar und lässt sich zurückdrehen.
2. **Verträge zuerst sprachneutral machen.** Vor der ersten Zeile TypeScript werden JSON-Schemas, goldene
   Abläufe und Krypto-Testvektoren **aus dem Python-Code erzeugt**. Beide Seiten werden gegen dieselben Dateien
   geprüft.
3. **Tests und Code von verschiedenen Agenten.** Wer die Tests portiert, schreibt nicht den Code, und umgekehrt.
   So passen sich die Tests nicht dem Code an.
4. **Gleiche Regeln in neuer Sprache.** Die harten Regeln aus `AGENTS.md` gelten sinngemäß weiter: alle Werkzeuge in
   `tools.ts`, alle Modell-Texte in `prompts.ts`, der Kern spricht nur mit Ports, keine Datei über 500 Zeilen
   (außer diesen beiden), Abhängigkeiten zeigen nach innen.
5. **Änderungsstopp am Python-Kern** von Phase 2 bis Phase 3: nur Sicherheitskorrekturen, und jede bekommt sofort
   eine TS-Karte. Sonst läuft das Ziel davon.
6. **Kein Schema-Wechsel der Forge-Web-Datenbank**, bis der TS-Server umgeschaltet ist und stabil läuft. So bleibt
   der Rückweg zum Python-Image offen.

## 3. Die Subagents

Der Umbau wird von **einer Orchestrator-Session** gesteuert, die Karten an Subagents verteilt. Die Rollen werden in
Karte U03 als Dateien unter `.claude/agents/` angelegt (Name, Beschreibung, Werkzeuge, Modell); eingebaute Typen sind
markiert.

| Rolle | Agent-Typ | Modell | Darf | Darf nicht | Aufgabe |
| --- | --- | --- | --- | --- | --- |
| **Orchestrator** | Hauptsession | opus | alles; mergt, führt `PROGRESS.md` | Produkt-Code selbst schreiben (nur Merge-Konflikte lösen) | wählt die nächste Welle, startet Subagents, prüft jedes Ergebnis selbst nach, fragt den Nutzer |
| **Kartograf** | eingebaut `Explore` | sonnet | lesen | schreiben | erstellt vor jeder Karte eine *Port-Notiz*: Python-Funktionen, Sonderfälle, Fehlerwerte, zugehörige Tests, Stolperstellen |
| **Vertragsextraktor** | `.claude/agents/vertragsextraktor.md` | sonnet | Python lesen, nur `contracts/` und `scripts/export_*` schreiben | Produkt-Code ändern | erzeugt JSON-Schemas, goldene Abläufe und Testvektoren aus Python |
| **Testportierer** | `.claude/agents/testportierer.md` | opus | nur Testdateien der Karte schreiben, eigener Worktree | Implementierung schreiben oder ansehen | portiert die pytest-Tests der Karte nach vitest bzw. `go test`, hängt goldene Fälle an; Tests müssen aus dem richtigen Grund rot sein |
| **TS-Porter** | `.claude/agents/ts-porter.md` | opus | nur Dateien aus der *Dateien*-Liste der Karte, eigener Worktree | Tests ändern, neue Pakete hinzufügen | implementiert, bis die Tests grün sind und das Gate passt |
| **Go-Porter** | `.claude/agents/go-porter.md` | opus | wie TS-Porter, für `forge-web/go/` | wie TS-Porter | Host- und Windows-Worker |
| **Rust-Porter** | `.claude/agents/rust-porter.md` | opus | wie TS-Porter, für `rust/` | wie TS-Porter | `forge-jail` und spätere gemessene Engstellen |
| **Paritätsprüfer** | `.claude/agents/paritaetspruefer.md` | sonnet | beide Implementierungen ausführen, Bericht schreiben | Code ändern | lässt Python und TS auf dieselben goldenen Fälle los und meldet jede Abweichung |
| **Prüfer** | eingebaut `general-purpose` mit Skill `code-review` (Stufe high) | opus | lesen, Befunde melden | Code ändern | unabhängige Durchsicht jedes Karten-Diffs |
| **Sicherheitsprüfer** | eingebaut `general-purpose` mit Skill `security-review` | opus | lesen | Code ändern | Pflicht für Karten mit 🔒 (Sandbox, Netz, Krypto, Auth, Geheimnisse, Abrechnung) |
| **Doku-Schreiber** | `.claude/agents/doku-schreiber.md` | sonnet | nur `docs/`, `AGENTS.md` (nach Freigabe) | Code ändern | zieht Dokumente am Ende jeder Phase nach |

### Ablauf einer Karte

```
Orchestrator wählt Karte
  → Kartograf (Explore): Port-Notiz                        ─┐ beide parallel
  → Vertragsextraktor: fehlende Schemas/Goldene ergänzen   ─┘ (nur wenn die Karte es braucht)
  → Testportierer (Worktree A): Tests schreiben, rot zeigen
  → Orchestrator: prüft, dass die Tests aus dem richtigen Grund scheitern
  → TS-/Go-/Rust-Porter (Worktree A, nach den Tests): implementieren bis grün
  → Orchestrator: führt Gate + Verify selbst aus (nie nur dem Bericht glauben)
  → Paritätsprüfer: nur wenn die Karte goldene Fälle hat
  → Prüfer (+ Sicherheitsprüfer bei 🔒)
  → Befunde zurück an den Porter, höchstens 2 Runden; danach Nutzer fragen
  → Orchestrator: mergen, Gate erneut, PROGRESS.md, ein Commit je Karte
```

### Wellen und Parallelität

- Karten einer **Welle** (Tabellen unten, Spalte *Welle*) haben getrennte Dateilisten und laufen parallel, jede in
  eigenem Git-Worktree (`isolation: "worktree"`). Höchstens **4 Porter gleichzeitig**: mehr lässt sich nicht sauber
  prüfen und mergen.
- Gemergt wird in Kartennummer-Reihenfolge, nach jedem Merge läuft das Gate.
- Eine Welle beginnt erst, wenn alle Karten der vorigen Welle gemergt sind.

### Was jeder Subagent als Auftrag bekommt

Der Orchestrator gibt jedem Subagent einen in sich vollständigen Auftrag, denn Subagents starten ohne
Gesprächskontext:
1. die Karte (Ziel, Dateien, Tests, Verify) im Wortlaut,
2. die Port-Notiz des Kartografen,
3. die betroffenen Abschnitte aus `docs/CONTRACTS.md` und die passenden Dateien aus `contracts/`,
4. die geltenden harten Regeln,
5. das Berichtsformat: *gebaut / Testergebnis mit Zahlen / Abweichungen von Python / offene Fragen*, höchstens 15
   Zeilen.

### Wann ein Subagent aufhört und meldet (statt zu raten)

- Ein neues Paket wird gebraucht, das nicht in Abschnitt 5 steht.
- Python-Verhalten und Vertrag widersprechen sich.
- Ein Test scheint falsch: Der Porter ändert ihn nicht, sondern meldet ihn. Der Orchestrator lässt den
  Testportierer nachbessern oder fragt den Nutzer.
- Nach 3 ehrlichen Versuchen ist es noch rot.

### Regeländerungen in `AGENTS.md` (brauchen die Freigabe des Nutzers, Karte U03)

- Regel 7 „ein Schritt pro Session“ wird für den Umbau zu: *ein Schritt pro Subagent; der Orchestrator darf eine
  Welle in einer Session abarbeiten.*
- Regel 9 und die Paket-Tabelle bekommen die Pakete aus Abschnitt 5.
- Regeln 1–5 bekommen die TS-Pfade dazu (z. B. `child_process` nur in `packages/local`, so wie heute `subprocess`).
- Das Gate wird doppelt: das alte Python-Gate **und** `npm run gate` (Biome, `tsc --noEmit`, vitest) bzw.
  `go vet ./... && go test ./...`.

## 4. Phasen und Karten

Kartennamen: `U..` auf `main` (Kern), `UW..` auf dem Forge-Web-Branch. Welle = was parallel laufen darf. 🔒 =
Sicherheitsprüfer ist Pflicht. *Agenten* nennt nur die Porter-Rolle; Kartograf, Testportierer und Prüfer laufen bei
jeder Karte mit (Ablauf oben).

### Phase 0 – Vorbereitung (Python bleibt, nichts wird portiert)

| Karte | Welle | Branch | Agenten | Inhalt | Verify |
| --- | --- | --- | --- | --- | --- |
| U00 | 0a | main | general-purpose | **Basislinie messen**: Spitzen-Speicher und Startzeit von `forge --fake run`, eines Sandbox-Workers mit einem Chat, Dauer der Testsuiten. Bericht `docs/umbau/messung.md` | Bericht mit Zahlen und Messbefehl |
| U01 | 0a | main | Vertragsextraktor | JSON-Schemas aus den pydantic-Modellen: 16 Ereignisse, Nachrichten, Plan-Modelle, Port-Modelle, `ForgeConfig`, App-Manifest, Argument-Schemas aller 45 Werkzeuge → `contracts/schemas/`. Test, der prüft, dass sie aktuell sind | `uv run pytest tests/test_contracts_export.py -q` |
| U02 | 0b | main | Vertragsextraktor | **Goldene Abläufe**: `forge --fake run --json` für alle FakeProvider-Skripte und Eval-Aufgaben; normalisiert (IDs, Zeiten, Pfade) → `contracts/golden/`. Dazu: OpenAI-Chat- und Responses-Mitschnitte als JSON-Dateien (heute nur im Testcode), gerenderte Prompts für feste Eingaben, Vorlagen-Ausgaben für alle Feature-Kombinationen | Exportskript zweimal laufen lassen → keine Änderung |
| U03 | 0a | main | Orchestrator + Doku-Schreiber | Subagent-Dateien unter `.claude/agents/`, Regeländerungen in `AGENTS.md` (nach Freigabe), Kartenformat für TS/Go | Nutzer gibt `AGENTS.md`-Änderung frei |
| U04 | 0b | main | TS-Porter | **TS-Arbeitsbereich** `ts/` (npm workspaces: `packages/core`, `packages/local`, `packages/cli`), `tsconfig` strict, Biome, vitest, CI-Matrix Node 24 und 26 × Linux/macOS/Windows; Probe-Binärdatei per Node SEA **und** `bun build --compile`, Entscheidung mit Begründung festhalten | `npm run gate` in `ts/`; Probe-Binärdatei läuft auf 3 OS |
| UW00 | 0a | forge-web | Vertragsextraktor | Protokolle festschreiben: `docs/PROTOCOL.md` nachziehen (`chat.warm`, `git.init`, `git.snapshot*`, `apple.review` fehlen); JSON-Schemas aller Wire-Modelle (Sandbox, Mac, Host, Windows, Geräte) → `forge-web/contracts/`; **Krypto-Testvektoren** aus Python (Fernet/MultiFernet, Zweck-Schlüssel, `sign()`, argon2id, Lauf-Token, versiegelte Geheimnisse, `FBK1`) → `forge-web/contracts/vectors/` 🔒 | Vektoren lassen sich in Python zurück prüfen |
| UW01 | 0b | forge-web | Testportierer | **Black-Box-Suite** `forge-web/blackbox/` (vitest): startet einen Server per Befehl und spricht nur HTTP/WebSocket. Erst Bereich Auth; läuft in CI **gegen den Python-Server**. Wird in Phase 4 je Bereich erweitert | Suite grün gegen Python-Server |

**Freigabe-Punkt 1:** Der Nutzer sieht die Messung (U00) und gibt Phase 1 und 2 frei.

### Phase 1 – Host- und Windows-Worker in Go (Forge-Web-Branch)

Diese Phase hängt nicht am Kern und kann **parallel zu Phase 2** laufen.

| Karte | Welle | Agenten | Inhalt | Verify |
| --- | --- | --- | --- | --- |
| UW02 | 1a | Go-Porter | Go-Modul `forge-web/go/` (Go 1.27), `gofmt`, `go vet`, Cross-Build für 3 OS in CI | `go vet ./... && go test ./...` |
| UW03 | 1b | Go-Porter | Gemeinsame Wire-Typen: Host, Windows und **ein** gemeinsames `devicewire`-Paket (heute doppelt); gegen die Schemas aus UW00 geprüft | `go test ./wire/...` |
| UW04 | 1b | Go-Porter | Krypto: versiegelte Geheimnisse und `FBK1`, byte-genau gegen die Vektoren (`golang.org/x/crypto`) 🔒 | `go test ./crypto/...` |
| UW05 | 1c | Go-Porter | Host-Worker I: Beitritt, Anmeldung, Long-Poll, Blobs, Metriken, Downloads, CLI | `go test ./hostworker/...` |
| UW06 | 1d | Go-Porter | Host-Worker II: Runner mit gVisor für alle 17 Auftragsarten, Postgres, Sicherung 🔒 | dito |
| UW07 | 1d | Go-Porter | Host-Worker III: Caddy-Edge, WireGuard-Mesh, Firewall, Android-Gerät 🔒 | dito |
| UW08 | 1c | Go-Porter | Windows-Worker: Bauen, Velopack packen und signieren, Windows Sandbox, Gerätesitzungen, eingebettetes PowerShell-Skript, Windows-Dienst (`x/sys/windows/svc`) | `go test ./winworker/...` (Windows-CI) |
| UW09 | 1e | Go-Porter + Doku-Schreiber | **Umschalten**: Der Server liefert Go-Binärdateien statt Wheels aus, `node.sh.tmpl` und Windows-Anleitung angepasst; Python-Server-Tests laufen gegen die Go-Worker (Interop). Python-Worker bleiben eine Version lang als Rückweg; ihre `wire.py` wandert in den Server, bis dieser umgebaut ist | Interop-Tests grün; Installation auf einem Testrechner |

### Phase 2 – Der Kern in TypeScript (main)

> **Umfang geändert (Nutzer, 2026-12-08):** Forge Web nutzt als Coding-Agent künftig das Claude-Code- und das
> Codex-SDK. Der Agent-Kern wird deshalb **nicht** nach TypeScript portiert: U11–U38 und U43 entfallen. Aus Phase 2
> bleiben U10 (Modelle, fertig) und die App-Fabrik U39–U42, die der TS-Server von Forge Web braucht. Phase 3 und die
> Phase-4-Karten, die `@forge/core` als Agent einbinden (UW13, UW15, UW22), werden neu geplant, bevor sie beginnen.
> U40–U42 sind neu zugeschnitten (U40a/b, U41a/b/c): nur der deterministische Teil wird portiert; `app_flow`,
> `apple_flow`, `release_flow`, `release_review`, `apple_review`, `blueprint`, `app_cli` und Ollama entfallen und bleiben
> nur als Spezifikation für die Neuplanung. Begründung und Nutzung in Forge Web: `docs/umbau/app-fabrik-zuschnitt.md`.

Pakete: `ts/packages/core` (alles außer lokalen Implementierungen und UI), `ts/packages/local` (Store, Executor,
Browser, Renderer, TUI), `ts/packages/cli` (`forge`). Die Vorlagen werden während des Umbaus aus `src/forge/templates`
gelesen und erst beim Entfernen von Python verschoben.

| Karte | Welle | Agenten | Inhalt | Verify (jeweils `npm run gate` plus) |
| --- | --- | --- | --- | --- |
| U10 | 2a | TS-Porter | Datenmodelle mit zod: Ereignisse (Diskriminator `kind`), Nachrichten, Plan-Modelle, Port-Typen; gegen `contracts/schemas` geprüft | `vitest run models` |
| U11 | 2b | TS-Porter | Konfiguration: TOML-Schichten (Standard → `~/.forge` → Projekt → Profil → `FORGE_*` → CLI), strikte Prüfung, `trusted.toml`, `config check/schema`, TOML-Schreiber, `config_edit` 🔒 | gleiche Fehlermeldungen wie Python für `forge.example.toml` und kaputte Dateien |
| U12 | 2b | TS-Porter | Ports und `Ctx`; `MemoryBus`, `MemoryStore`, `JsonStore`; **Konformitätstests** der Ports portiert | `vitest run conformance` |
| U13 | 2b | TS-Porter | Provider-Basis: Fehler, Wiederholung, Token-Zählung, SSE-Parser; `FakeProvider` liest `tests/fixtures/fake/*.json` | `vitest run providers/fake` |
| U14 | 2c | TS-Porter | OpenAI-kompatibel und Responses, wie heute ohne SDK über `fetch`, gegen die Mitschnitte aus U02 | `vitest run providers/openai` |
| U15 | 2c | TS-Porter | Anthropic inkl. Bedrock und Vertex (`@anthropic-ai/sdk`, `-bedrock-sdk`, `-vertex-sdk`), gegen `tests/fixtures/anthropic` | `vitest run providers/anthropic` |
| U16 | 2c | TS-Porter | Google (`@google/genai`), gegen `tests/fixtures/google` inkl. 429 | `vitest run providers/google` |
| U17 | 2c | TS-Porter | Auffang-Provider über Vercel AI SDK (ersetzt LiteLLM); Katalog, Registry, `fallback_tools` | `vitest run providers/catalog` |
| U18 | 2c | TS-Porter | Werkzeug-Rahmen: Definition, zod → JSON Schema gleich `tests/fixtures/schemas/dummy.json`, `ToolResult`, Auslagern langer Ausgaben, Berechtigungen, Regeln, Befehlszeilen-Analyse 🔒 | `vitest run tool-framework permissions` |
| U19 | 2d | TS-Porter | Datei-Werkzeuge: read/write/edit/list, Lese-Ledger, Ignore-Liste, Patch, `nofollow`, Baum, PDF-Leser, Anhänge; CRLF bleibt erhalten 🔒 | `vitest run tools/files` |
| U20 | 2d | TS-Porter | Suche: `grep` (rg mit Rückfall), `glob` | `vitest run tools/search` |
| U21 | 2d | TS-Porter | Shell: dauerhafte bash- und PowerShell-Sitzungen, `LocalExecutor`, Hintergrund-Jobs, Prozessbaum beenden (auch `taskkill`) | `vitest run shell` auf 3 OS + Windows-Shell-Matrix |
| U22 | 2d | TS-Porter + **Rust-Porter** | Sandbox: bwrap und Seatbelt-Profile in TS; **Landlock als Rust-Hilfsprogramm `forge-jail`** (Crate `landlock`), ersetzt `forge __landlock` 🔒 | Sicherheitstests aus `tests/security` portiert und grün |
| U23 | 2d | TS-Porter | Git: Operationen, Worktrees, Checkpoints (versteckte Refs), Rückgängig-Journal | `vitest run git` |
| U24 | 2d | TS-Porter | Web: `web_fetch` mit Sperre privater Adressen (undici-Verbindungshaken statt `httpcore`), HTML → Markdown (turndown), Websuche 🔒 | `vitest run web` (inkl. DNS-Rebinding-Fälle) |
| U25 | 2d | TS-Porter | `repo_map` mit `web-tree-sitter` und **selbst gebauten WASM-Grammatiken** (gleiche Sprachen wie heute); Cache `.forge/cache/repomap.json` bleibt kompatibel | gleiche Karte wie Python für das Testrepo |
| U26 | 2d | TS-Porter | Geheimnisse und Secret-Scan, Hooks und Hook-Runner, Monitore 🔒 | `vitest run hooks secrets` |
| U27 | 2e | TS-Porter | `SqliteStore` mit `node:sqlite`: gleiches Schema inkl. FTS5, **liest bestehende `~/.forge/forge.db`**; BoardStore | Konformitätstests + Lesetest auf einer von Python geschriebenen DB |
| U28 | 2e | TS-Porter | MCP-Client und -Verwaltung (offizielles SDK v2), TS-Test-Server statt `mcp_stub.py` | `vitest run mcp` |
| U29 | 2e | TS-Porter | Browser: Playwright-Fabrik, abgesicherter Proxy, `browser install` 🔒 | Browser-Konformitätstests |
| U30 | 2e | TS-Porter | Agenten-Schleife: `modelcall`, `structured`, `compress`, `conversation`, `context`, `memory`, Todos, Fragen | Paritätsprüfer: goldene Abläufe „einzelner Agent“ |
| U31 | 2e | TS-Porter | `prompts.ts`: alle Modell-Texte 1:1 | gerenderte Prompts **zeichengleich** mit U02 |
| U32 | 2f | TS-Porter | Pipeline: Plan, Blueprint, Prüfungen, Schritte, Ereignis-Strom | Paritätsprüfer: alle goldenen Abläufe der Pipeline |
| U33 | 2f | TS-Porter | Team: `team`, Board, Worktree je Agent | Paritätsprüfer: goldene Team-Abläufe |
| U34 | 2f | TS-Porter | Skills, Agenten-Dateien, Slash-Befehle, Aufgabenansicht | `vitest run skills commands` |
| U35 | 2g | TS-Porter | Renderer: JSON, einfach (ersetzt rich), automatisch | Renderer-Konformitätstests |
| U36 | 2g | TS-Porter | TUI mit Ink (inkl. Aufgaben-Bildschirm) | Ink-Testrenderer: gleiche Abläufe wie `tests/test_tui*.py` |
| U37 | 2g | TS-Porter | CLI: alle Befehle (`run`, `trust`, `sessions`, `resume`, `config`, `mcp`, `ollama`, `browser`, `eval`), Exit-Codes 0/1/2, `--json`; API-Modul (`Forge.open/run/stream`) | `forge --fake run --json` gleich den goldenen Abläufen |
| U38 | 2g | TS-Porter | Evals und SWE-bench | `forge --fake eval` gleiches Ergebnis wie Python |
| U39 | 2h | TS-Porter | App-Fabrik I: Vorlagen-Motor (liest die **unveränderten** `.tmpl`), App-Manifest, Android- und Windows-Vorlage (ICO/PNG) | **byte-gleiche** Ausgabe für alle Feature-Kombinationen aus U02 |
| U40a | 2h | TS-Porter | Unterbau der App-Fabrik: `Executor`-Port, `LocalExecutor` (Prozessbaum beenden inkl. `taskkill`, Prozessgruppen), `write_below` (nofollow), `secret_scan`, `runtime/postgres` (`initdb`/`pg_ctl`) | `vitest run executor nofollow secret-scan postgres`; Executor-Konformität auf 3 OS |
| U40b | 2h | TS-Porter | `app_checks` (alle Gates, `checks.json`) und `app_dev` (uv, alembic, npm, Postgres, Health-Wait) als Funktionen, ohne CLI | `vitest run app-checks app-dev`; `fullstack`-Gate gegen ein U39-Produkt |
| U41a | 2h | TS-Porter | Apple-Vorlage und -Client (`apple_template`, `apple_client`, Icons) | **byte-gleich** zu Python für alle Kombinationen aus U02 |
| U41b | 2h | TS-Porter | `XcodeBuilder`, `build_report`, `AppleConfig` (für den TS-Mac-Worker) | `vitest run xcode-builder`; `apple`-Tests auf macOS-CI |
| U41c | 2h | TS-Porter | Store-Eintrag-Modelle (`StoreListing`, `LISTING`, `save_listing`), Freigabe-Konstanten und Textfunktionen aus `app_flow`/`apple_flow` | `vitest run apple-listing` |
| U43 | 2i | TS-Porter | **Auslieferung**: eine Binärdatei je OS (Weg aus U04), WASM-Grammatiken eingebettet, `forge-jail` unter Linux beigelegt, `release.yml` | Binärdatei startet auf 3 OS und besteht `forge --fake eval` |

### Phase 3 – Gleichstand beweisen und den Kern umschalten (main)

| Karte | Welle | Agenten | Inhalt | Verify |
| --- | --- | --- | --- | --- |
| U50 | 3a | Paritätsprüfer | Großer Paritätslauf: alle goldenen Fälle, beide Evals, alle portierten Testsuiten; dazu eine **Live-Stichprobe** mit echten Modellen (Schlüssel liefert der Nutzer) | Bericht ohne unerklärte Abweichung |
| U51 | 3a | Doku-Schreiber | `CONTRACTS.md` in TS-Signaturen, `TOOLS.md`, `config.md`, `quickstart.md`, `extending.md`, `AGENTS.md` auf den TS-Stack | Nutzer liest gegen |
| U52 | 3b | Orchestrator | **Umschalten**: `forge` ist die TS-Binärdatei. Python-Kern wird eingefroren (Tag `python-final`) und bleibt nur als Bibliothek für Forge Web, bis Phase 5 fertig ist. Die Python-CI läuft nur noch für diese Bibliothek | Release-Workflow liefert die TS-Binärdatei aus |

**Freigabe-Punkt 2:** Der Nutzer arbeitet eine Weile mit dem TS-Kern, bevor Phase 4 beginnt.

### Phase 4 – Forge Web in TypeScript (Forge-Web-Branch)

Sandbox und Mac-Worker kommen zuerst, denn sie sprechen über feste Protokolle mit dem Server und laufen dann auch
mit dem **Python-Server**. Server-Karten erweitern zuerst die Black-Box-Suite (gegen Python grün), dann wird
implementiert (gegen TS grün).

| Karte | Welle | Agenten | Inhalt | Verify |
| --- | --- | --- | --- | --- |
| UW10 | 4a | TS-Porter | TS-Arbeitsbereich `forge-web/ts/` (`server`, `sandbox`, `macworker`), bindet `@forge/core` per Pfad ein; `sync-core.sh` und `forge-web-sync` angepasst | `npm run gate` |
| UW11 | 4b | TS-Porter | Sandbox-Protokoll: Rahmen (u32 Länge, u32 Kanal, u8 Typ), Multiplexer, 1-MiB-Kreditfenster, JSON-Steuerkanal mit allen 49 Methoden | Interop-Test gegen die Python-Gegenseite in beide Richtungen |
| UW12 | 4c | TS-Porter | Sandbox-Daemon: Dateien, Prozesse, PTY (`node-pty`), Git, Ports, Weiterleitung 🔒 | Sandbox-Tests portiert |
| UW13 | 4c | TS-Porter | Sandbox-Worker: Chats, Worker auf `@forge/core`, Pipe-Renderer, Produkt-Ablauf, Produkt-MCP, `apple_remote`, neuer Fingerabdruck (TS-Build); bei Bedarf Protokoll 2, das der Python-Server auch versteht | Python-Server mit TS-Sandbox: alle Sandbox-Tests der Black-Box-Suite grün |
| UW14 | 4d | TS-Porter | Sandbox-Image: Node für Forge, Python und uv bleiben für die Produkte; Postgres, Chromium | **Speichermessung gegen U00** |
| UW15 | 4c | TS-Porter | Mac-Worker in TS: Long-Poll, Tart-Runner, Export, Job mit `XcodeBuilder` aus `@forge/local`, Store-Bildschirmfotos, VM-Image mit Node statt Python | `mac`-Tests; Lauf auf einem echten Mac |
| UW16 | 4d | TS-Porter | Server-Grundgerüst: Fastify, Einstellungen, Start, DB mit Kysely **auf dem bestehenden Schema** (Basis = Alembic-Kopf 0051; SQLite über better-sqlite3, Postgres über `pg`), Migrationslauf ab 0053; Krypto-Modul (eigenes Fernet/MultiFernet, Zweck-Schlüssel, `sign()`, argon2id, Sitzungs-Hash) 🔒 | Vektoren aus UW00 grün; liest eine von Python angelegte DB |
| UW17 | 4e | TS-Porter | Auth: Anmeldung, TOTP, Sitzungen, CSRF, OAuth 🔒 | Black-Box „auth“ gegen beide Server grün |
| UW18 | 4e | TS-Porter | Projekte und Chats, Prüfung der Einträge mit den Ereignis-Schemas aus `@forge/core`, `/api/ws` mit Wiederholung ab `after_seq` | Black-Box „chats“ + aufgezeichnete UI-Fixtures |
| UW19 | 4e | TS-Porter | Datei- und Git-API, Snapshots (`FBK1`), Tresor 🔒 | Black-Box „files git snapshots“ |
| UW20 | 4e | TS-Porter | Container und Sandbox-Anbindung (`docker exec … attach`), Terminal-WebSocket 🔒 | Black-Box „containers terminals“ |
| UW21 | 4f | TS-Porter | Vorschau-Proxy (HTTP + WebSocket), Vorschau-Module, Egress 🔒 | Black-Box „preview egress“ |
| UW22 | 4f | TS-Porter | Modell-Gateway: Lauf-Token, Reservierungen, Katalog aus `@forge/core` 🔒 | Black-Box „gateway“ + Gateway-E2E |
| UW23a/b | 4f | TS-Porter | Hosting (4.154 Zeilen): Pläne, Deploys, Domains, Knoten, Host-Worker-Endpunkte | Black-Box „hosting“ + Interop mit Go-Host-Worker |
| UW24 | 4g | TS-Porter | Apple (3.687 Zeilen): App Store Connect, ES256-JWT, Einreichungen, Mac-Worker-Endpunkte | Black-Box „apple“ + ASC-Stand-in |
| UW25 | 4g | TS-Porter | Android/Play (RS256-JWT, PKCS7), Windows-Endpunkte, Geräte | Black-Box „android windows devices“ |
| UW26 | 4g | TS-Porter | Abrechnung (3.075 Zeilen): Stripe ohne SDK, Webhook-HMAC, Connect, Mahnungen, Testphasen 🔒 | Black-Box „billing“ + Stripe-Stand-in |
| UW27 | 4h | TS-Porter | Mail (nodemailer), Alarme, Verwaltung, die ~17 Hintergrundschleifen | Black-Box vollständig grün gegen **beide** Server |
| UW28 | 4h | TS-Porter | Web-UI: Typen aus den zod-Schemas des Servers statt von Hand; E2E-Tests (Playwright) gegen den TS-Server | `npm test` im Frontend + E2E |

### Phase 5 – Forge Web umschalten

| Karte | Welle | Agenten | Inhalt | Verify |
| --- | --- | --- | --- | --- |
| UW40 | 5a | Paritätsprüfer + Sicherheitsprüfer | Staging: TS-Server auf einer **Kopie** der echten Daten (DB, `secret.key`); Black-Box, E2E, UI-Fixtures; vollständige Sicherheitsprüfung 🔒 | Bericht ohne offene Befunde |
| UW41 | 5b | TS-Porter + Doku-Schreiber | Auslieferung: `server.Dockerfile` auf Node, Compose, Installations- und Update-Skripte, systemd/launchd/WinSW. Rückweg = altes Image, die DB bleibt unverändert | Installation auf frischem Server; Rückweg einmal geprobt |
| UW42 | 5c | Orchestrator | Python-Pakete in `forge-web/packages` entfernen; jede Testdatei ist entweder portiert oder in `docs/umbau/testkarte.md` begründet gestrichen | Gate nur noch TS/Go |
| U53 | 5c | Orchestrator | Python-Kern `src/forge` entfernen, Vorlagen nach `templates/` verschieben, `forge-web-sync` anpassen | Gate auf `main` ohne Python (außer den Produkt-Tests, die `uv` aufrufen) |

### Phase 6 – Rust gezielt (nur nach Messung)

| Karte | Agenten | Inhalt |
| --- | --- | --- |
| U60 | Paritätsprüfer | Profil auf großen Repos: `repo_map`, Suche, Patch, Kompression. Bericht mit Schwellen |
| U61 | Rust-Porter | Nur wenn U60 eine Engstelle zeigt: napi-rs-Erweiterung für genau diese Funktion, mit TS-Rückfall |

(`forge-jail` aus U22 ist der einzige Rust-Teil, der sicher kommt.)

## 5. Neue Pakete (brauchen die Freigabe des Nutzers, Regel 9)

**Kern (TS):** `zod`, `smol-toml` (TOML lesen und schreiben; noch zu prüfen), `pako` (nur für die Apple-Icons, byte-gleich zu Pythons zlib; Freigabe 2026-12-25), `@anthropic-ai/sdk`,
`@anthropic-ai/bedrock-sdk`, `@anthropic-ai/vertex-sdk`, `@google/genai`, `ai` + `@ai-sdk/*` (statt LiteLLM),
`@modelcontextprotocol/client` (v2), `playwright`, `web-tree-sitter`, `turndown`, `ink` + `react`.
Entwicklung: `typescript`, `vitest`, `@biomejs/biome`, `msw`. OpenAI läuft wie heute ohne SDK.

**Forge Web (TS):** `fastify`, `@fastify/websocket`, `@fastify/multipart`, `kysely`, `better-sqlite3`, `pg`,
`@node-rs/argon2`, `node-pty`, `nodemailer`. Fernet wird selbst geschrieben (~80 Zeilen), weil es kein gepflegtes
Paket gibt, und gegen die Python-Vektoren geprüft.

**Go:** nur `golang.org/x/crypto` und `golang.org/x/sys`. Docker wird wie heute über die CLI aufgerufen.

**Rust:** `landlock`.

**Laufzeit:** Node 24 LTS als Minimum, Builds mit Node 26 LTS; Go 1.27.

Geändert gegenüber der ersten Entscheidung in `PRODUKTFABRIK.md`: **Kysely statt Drizzle**, weil Drizzle 1.0 noch
nicht fertig ist und Kysely als Abfrage-Baukasten auf dem bestehenden Schema arbeitet, statt es selbst besitzen zu
wollen.

## 6. Risiken und Gegenmittel

| Risiko | Gegenmittel |
| --- | --- |
| Node SEA ist noch „in aktiver Entwicklung“ | U04 probt SEA und `bun build --compile`; der Rückweg ist ein Node-Paket über npm |
| `node:sqlite` ist erst „Release Candidate“ | U27 prüft FTS5 und das Lesen alter DBs; sonst better-sqlite3 |
| Keine fertige tree-sitter-Sprachsammlung für Node | U25 baut die Grammatiken selbst zu WASM; Versionen festschreiben |
| Verhalten driftet unbemerkt ab | Goldene Abläufe, Paritätsprüfer, Black-Box-Suite gegen beide Server |
| Der Python-Kern ändert sich während des Umbaus | Änderungsstopp (Grundsatz 5); jede Sicherheitskorrektur bekommt eine TS-Karte |
| Krypto nicht byte-gleich → Daten unlesbar | Testvektoren aus Python (UW00) vor der ersten Zeile Krypto-Code |
| Lange Doppelpflege | Phasen kurz halten; Python-Worker und -Kern nach jeder Umschaltung zügig entfernen |
| Subagents schreiben Tests passend zum Code | Testportierer und Porter sind getrennte Agenten; Porter darf Tests nicht ändern |
| Zu viele parallele Änderungen | Höchstens 4 Porter je Welle, getrennte Dateilisten, Gate nach jedem Merge |

## 7. Umfang

**78 Karten**: Phase 0: 7, Phase 1: 8, Phase 2: 34, Phase 3: 3, Phase 4: 20, Phase 5: 4, Phase 6: 2. Zum
Vergleich: Kern und Forge Web entstanden in 192 erledigten Schritten (94 im Kern, 98 in Forge Web). Der Umbau ist kürzer, weil Verhalten,
Tests und Testdaten schon da sind, aber er bringt keine neue Funktion.

## 8. Offene Fragen an den Nutzer

1. Phase 0 freigeben (sie ändert noch nichts am Verhalten)?
2. Die Regeländerungen in `AGENTS.md` (Abschnitt 3) und die Paketliste (Abschnitt 5) freigeben?
3. Änderungsstopp am Python-Kern während Phase 2–3 akzeptieren?
4. Phase 1 (Go-Worker) parallel zu Phase 2 laufen lassen? Vorschlag: ja.
