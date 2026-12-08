# Neuzuschnitt U40–U42 (App-Fabrik ohne Agent-Kern)

Stand: Code-Agent `main` (U10 ist fertig, `ts/packages/{core,local,cli}` enthalten nur Modelle und Gerüst). Forge Web: Branch `claude/elegant-tesla-h2iugo`. Ich habe nur gelesen. Zeilenzahlen stammen aus `wc -l`. Wo ich etwas nicht im Detail geprüft habe, steht „ungeprüft".

## 0. Kurzfassung

- Die Module sind **gemischt**. Der deterministische Teil (Dateien, Manifest, Gates, Dev-Start, Xcode, Store-Eintrag-Modelle) ist klein und gut portierbar. Der agentengetriebene Teil (`app_flow`, `apple_flow`, `release_review`, `apple_review`, `draft_listing`, `blueprint`) ruft `run_agent`, `prompts`, `ask`, `resolve_role` auf und entfällt als Port. Er wird mit Claude Code/Codex SDK neu entworfen, nicht 1:1 portiert.
- Forge Web importiert aus diesen Modulen **fast nur den deterministischen Teil**: `app_manifest`, `app_template`, `apple_template`, `apple_client`, `StoreListing`/`LISTING`, die Antwort-Konstanten (`GO_LIVE`, `APPROVE`, `NOT_YET`, `SEND_BACK`) und `XcodeBuilder`. Die einzigen agentischen Importe stehen in `sandbox/product_flow.py` (`AppCheckpoint`, `AppleCheckpoint`). Diese Datei hängt auch an `forge.agent`, `forge.pipeline` und `forge.modelcall` und muss ohnehin neu geplant werden.
- `app_dev`, `app_checks`, `app_cli`, `release_review`, `apple_review`, `ollama_*` werden in Forge Web **nirgends importiert**.
- Der TS-Server braucht `app_checks` trotzdem: Der Coder ruft heute das Forge-Werkzeug `app_check` auf (`tools.py:1638`, Prompts `app_fix`/`app_feedback`). Mit dem SDK muss das ein MCP-Werkzeug im Produkt-MCP werden.
- Ollama (`ollama_setup`/`ollama_cli`): **entfällt**. Es hat in Forge Web keinen Nutzer (Abschnitt 3).

## 1. Modul für Modul

Legende: **D** = rein deterministisch (portierbar ohne Kern). **A** = agentengetrieben. **M** = gemischt.

| Modul (Zeilen) | Was es tut | Importe aus dem Kern | Einstufung |
| --- | --- | --- | --- |
| `app_manifest.py` (211) | pydantic-Modell von `forge.app.toml`, Prüfung, `SLUG`, `MANIFEST` | nur pydantic | D (U39) |
| `app_template.py` (216) | schreibt Vollstack-Produkt aus `templates/fullstack` | nur Manifest und Vorlagen | D (U39, unverändert) |
| `app_dev.py` (223) | `forge app dev`: uv/npm vorbereiten, Dienste als Hintergrund-Jobs, Postgres, Health-Wait, `running_product` | `ports` (Command, Executor, SandboxPolicy, JobNotFoundError), `runtime.postgres`, httpx | **D**, braucht aber einen Executor-Port |
| `app_checks.py` (439) | feste Gates: Secrets, Lockfiles, Python-Gates, Migrationen (alembic), OpenAPI, Tests, Web-Gate, Typen; Bericht (`checks.json`) | `ports`, `runtime.nofollow.write_below`, `runtime.postgres`, `runtime.secret_scan` | **D**, gleiche Unterbau-Abhängigkeiten wie `app_dev` |
| `app_cli.py` (109) | `forge app new\|dev\|check` | `LocalExecutor`, `app_template`, `app_checks`, `app_dev` | D, aber nur sinnvoll, wenn es eine `forge`-CLI gibt (U37 entfällt) |
| `apple_template.py` (320) | SwiftUI-Projekt, Icons per `struct`/`zlib`, Plist, Bundle-Prüfung (`bundle_problem`, `name_problem`) | nur `plistlib`, `zlib`, `struct` | D |
| `apple_client.py` (194) | `client_files`: Swift-Paket/Client aus dem Manifest (StoreKit, Observation) | nur `apple_template.app_files` | D |
| `local/xcode_builder.py` (400) | `XcodeBuilder`: xcodebuild/simctl, Schemas, Build-Parser, Screenshots, Archiv | `config.AppleConfig`, `forge_home`, `ports` (AppleBuilder-Typen), `providers.base.ImagePart` (nur als Bildtyp) | **D**; die vier Importe sind kleine Typen, kein Kern |
| `runtime/apple.py` (50) | `is_apple_project`, `build_report` (Text aus Build-Ergebnis) | `ports` | D |
| `apple_listing.py` (171) | Store-Eintrag: **Modelle** `AgeRating`, `PrivacyAnswer`, `ListingDraft`, `StoreListing` mit Validatoren, `LISTING`, `save_listing` (`write_below`) | Modelle: pydantic; Agenten-Teil: `run_agent`, `prompts`, `structured`, `apple_review`, `ReadLedger` | **M**. Modelle und `save_listing` D. `prepare_listing`, `reviewed_listing`, `draft_listing` A. |
| `apple_flow.py` (286) | `AppleCheckpoint`: Anfrage prüfen, Plan prüfen, bauen, Screens, Prüfer, Nutzer-Freigabe (`ask`), Rückgabe an den Coder | `agent.run_agent`, `prompts`, `questions.ask`, `ctx`, `plan`, `tools.keep_screen`, `apple_review`, `apple_listing` | **A**. D sind nur Konstanten (`APPROVE`, `SEND_BACK`, `NOT_YET`, `GO_ON`, `STOP`, `FIX_ROUNDS`, `SEND_BACKS`, `SCREENS`) und kleine Textfunktionen (`blocking`, `fixes`, `problems`, `stop_reason`, `findings_text`, `apple_platforms`, `devices`) |
| `apple_review.py` (146) | Leitlinien-Prüfer: Rolle `apple_reviewer`, Regelwerk, Screens, strukturierte Antwort `GuidelineReview` | `run_agent`, `prompts`, `providers.registry.resolve_role`, `structured`, `ReadLedger` | **A** (nur `plan_text` und `all_areas` sind D) |
| `app_flow.py` (279) | `AppCheckpoint`: Architekt-Blueprint, Release-Prüfer, `check_app`, `app_dev` (laufen lassen), Screens (Desktop/Phone) über `ctx.state.preview_browsers`, Prüfer, Go-live-Frage, Feedback-Runden | `run_agent`, `prompts`, `blueprint`, `ask`, `agent`, `release_review`, `browser`-Port | **A**. D sind Konstanten (`GO_LIVE`, `SEND_BACK`, `NOT_YET`, `GO_ON`, `STOP`, `OUT`, `SIZES`), `save_approval`, `save_screen`, `blocking`, `fixes`, `problems`, `findings_text` |
| `blueprint.py` (219) | Architekt-Agent: Blueprint vor der Planung (von `app_flow` importiert, steht in keiner Karte) | `run_agent`/Modellaufruf | A (ungeprüft im Detail; Manifest-Typen darin D) |
| `release_flow.py` (78) | `Checkpoint`-Protocol (`check_request`/`prepare_plan`/`check_plan`/`finish`), `Outcome`, `Replan`, `CheckpointStopped`; Dispatcher | `ctx`, `plan` (nur Typen) | D, aber **ohne Pipeline sinnlos**: der Dispatcher hat nur `pipeline.py` und `product_flow.py` als Aufrufer. Entfällt als Port. |
| `release_review.py` (200) | Release-Prüfer (Rolle `release_reviewer`): Regelwerke aus `forge_home`, Plan/Produkt/Screens, strukturierte Antwort `ReleaseReview` | `run_agent`, `prompts`, `config`, `resolve_role`, `structured`, `ReadLedger`, `apple_review.plan_text` | **A** (`load_rulebooks`, `rulebooks_text` sind D) |
| `ollama_setup.py` (221) | Hardware erkennen, Modell empfehlen, `pull`, abgeleitetes Modell `forge-<model>` mit `num_ctx`, schreibt Rollen in `forge.toml`, `context_warnings` | `config.DEFAULT_ROLES`, `config_edit`, `providers.catalog.PRESETS` | D im Sinn „kein Agent", aber **sein Zweck ist die Forge-Konfiguration** (Abschnitt 3) |
| `ollama_cli.py` (96) | `forge ollama setup\|status` | `ollama_setup`, `config` | wie oben |

Unterbau, den die D-Module brauchen, dessen Karten aber entfallen: `ports` (U12), `LocalExecutor` (U21), `nofollow.write_below` (U19), `secret_scan` (U26), `runtime/postgres.py` (151), `runtime/shell.new_process_group`, `config.AppleConfig`/`forge_home` (U11). Jede neue Karte muss ihre kleine Scheibe selbst mitbringen. Sonst blockiert U40/U41.

## 2. Nutzung in Forge Web heute

Sandbox (`packages/sandbox/src/forge_sandbox`)
- `product_flow.py`: importiert `release_flow`, `AppCheckpoint`, `AppleCheckpoint`, `load_manifest` und zusätzlich `agent`, `pipeline`, `modelcall`, `structured`, `tools.close_browser`, `ReadLedger`. Es baut aus Forge-Funktionen eine eigene Pipeline: Produktentscheidung (`decide`, Modellaufruf, Rolle `product`), `slug`, `place` (ruft `products.place`), `checkpoints_for_product`, `required_agents` (UI-Agent, Tester, Security-Agent, Fix-Runden). **Komplett agentisch, wird neu geplant.** Die Modellaufruf-Teile (`decide`) werden ein SDK-Aufruf mit strukturierter Ausgabe. `slug`, `place`, `required_agents`-Logik sind D.
- `product_mcp.py`: `load_manifest`. Werkzeuge sind deterministische Proxies: `product_create`, `product_add`, `product_look` (Playwright), `deploy`, `deploy_status`, `app_logs`, `app_fetch`, `app_sql`, `store_guidelines`, `store_review_submit`, `store_publish` und weitere. **Das ist die Stelle, an der ein `app_check`-MCP-Werkzeug fehlt**, sobald `tools.app_check` wegfällt.
- `products/place.py`: `load_manifest`. `products/render.py`: `SLUG`, `apple_client.client_files`.
- `apple_remote.py`: `RemoteAppleBuilder` implementiert den `AppleBuilder`-Port über den Mac des Servers. Der Port war für `AppleCheckpoint` nötig. Ohne den Checkpoint wird er zu einem MCP-Werkzeug (`apple_build`, `apple_screens`) für den SDK-Agenten.
- `worker.py`: Optionen `apple_review`, Rollen `apple_reviewer`/`release_reviewer` (reine Konfiguration des Forge-Kerns, fällt mit ihm weg oder wird neu).
- `procs.py`, `chats.py`, `containers/local.py`: `local_executor.stop_tree`, `runtime.shell.new_process_group` (gehört zu U21, nicht zu diesen Karten, aber der TS-Server braucht es).

Server (`packages/server/src/forge_web`)
- `product_api.py`: `parse_manifest`. `preview.py`: `MANIFEST`. `hosting/plan.py`: `MANIFEST`, `AppManifest`, `Service`, `parse_manifest`. D, U39.
- `apps/template.py`: `app_files`, `parse_manifest`. `apple/template.py`: `apple_template.app_files`, `bundle_problem`, `name_problem`. D.
- `apple/listing.py`, `submission.py`, `submit.py`, `submit_api.py`: `StoreListing`, `LISTING`. D (die Modelle samt Validatoren).
- `apple/questions.py`, `apple/approvals.py`, `hosting/questions.py`, `hosting/golive.py`: nur die Konstanten `APPROVE`, `NOT_YET`, `SEND_BACK`, `GO_LIVE`. Die Server-Seite verarbeitet die **Antworttexte der Frage** des Agenten an den Nutzer. Wenn der SDK-Agent diese Frage nicht mehr stellt, muss das Protokoll („Ready to go live?" / „Ready for Apple") neu entworfen werden (Frage, Antwort, Ereignis).
- `gateway/upstreams.py`, `hosting/mesh.py`: erwähnen Ollama (Abschnitt 3), importieren aber nichts aus `forge.ollama*`.

Mac-Worker (`packages/macworker/src/forge_macworker`)
- `job.py`: `XcodeBuilder(root, AppleConfig(), data_dir=data)`, außerdem `AppleBuilder`-Typen. `wire.py`, `store_shots.py`: Port-Typen (`AppleScreen`, `AppleBuildResult`, `ApplePlatform`, `AppleAction`) und `ImagePart`. Das ist **der wichtigste Bedarf an U41**: TS-Mac-Worker (UW15) ruft `XcodeBuilder` direkt auf. D, ohne Agenten.

Tests in Forge Web: nicht geprüft.

Was der künftige TS-Server und die TS-Sandbox wirklich brauchen:

| Bedarf | Quelle | Verbraucher |
| --- | --- | --- |
| Manifest, Vorlagen (alle Plattformen) | `app_manifest`, `app_template`, `android_template`, `windows_template` (U39) | Server, Sandbox |
| Apple-Vorlage, Bundle-Prüfung, Client-Dateien | `apple_template`, `apple_client` | Server (`apple/template.py`), Sandbox (`products/render`) |
| Store-Eintrag-Modelle | `apple_listing` (Modelle, `save_listing`, `LISTING`) | Server (Einreichung) |
| Xcode-Bau, Screens, Archiv | `XcodeBuilder`, `runtime/apple.build_report` | Mac-Worker (UW15) |
| Gates (`check_app`) als MCP-Werkzeug | `app_checks` + Executor + Postgres + secret_scan + nofollow | Sandbox (Produkt-MCP) |
| Dev-Start des Produkts | `app_dev` | Nutzen: Vorschau/Screens in der Sandbox. Heute keine Forge-Web-Nutzung (Hosting läuft über Host-Worker/Container), Bedarf **ungeklärt**, siehe Fragen |
| Antwort-Konstanten, Bericht-Texte | `apple_flow`/`app_flow` (nur die D-Teile) | Server, Sandbox |

## 3. Ollama

- `ollama_setup` hat genau einen Aufrufer: `cli.py` (`forge ollama setup|status`, und `context_warnings(cfg)` beim Start, `cli.py:136`). Forge Web importiert es nicht (grep: kein Treffer in `packages/`).
- Zweck des Moduls: Ollamas kleines Standard-Kontextfenster umgehen, weil Forges System-Prompt und Werkzeug-Schemas mehrere tausend Token brauchen, und Forges Rollen in `forge.toml` schreiben. Beides gehört dem Forge-Kern, der nicht portiert wird.
- Forge Web hat seinen eigenen Ollama-Weg (STEPS W69, `hosting/mesh.py`): KI-Knoten mit festem Image, Jobs `model_pull`/`model_remove`, Port 11434 im Mesh, Gateway-Upstream `openai_compat`. Das ist Server und Go-Host-Worker, nicht `ollama_setup`.
- Mit Claude Code/Codex SDK als Coding-Agent ist `ollama_setup` damit hinfällig. Ob lokale Modelle über das Gateway für den SDK-Agenten gebraucht werden, ist eine Gateway-Frage (UW22), keine Setup-Frage. Claude Code erwartet eine Anthropic-kompatible, Codex eine OpenAI-kompatible Adresse. Das müsste das Gateway liefern (nicht geprüft, SDK-Verhalten).
- **Vorschlag: U42 streicht Ollama ganz.** Falls Forge-CLI-Nutzer es später brauchen, bleibt es beim Python-Stand (`python-final`).

## 4. Vorschlag: neu zugeschnittene Karten

Gemeinsame Regel: Jede Karte bringt die Scheibe des Unterbaus mit, die sie braucht, und nichts darüber hinaus. Welle 2h bleibt. U39 bleibt wie geplant.

### U40a Unterbau für Prozesse und Dateien (neu)
- Inhalt: minimaler `Executor`-Port in TS (`run`, Hintergrund-Jobs `start`/`wait`/`stop`, `JobNotFoundError`), `SandboxPolicy`-Typ, `LocalExecutor` mit Prozessbaum beenden (inkl. `taskkill`), `new_process_group`, `write_below` (nofollow), `secret_scan`, `runtime/postgres` (`initdb`/`pg_ctl`, `free_port`, Bin-Suche).
- Python-Quellen: `src/forge/ports.py` (nur Command, CommandResult, Executor, SandboxPolicy, JobNotFoundError), `local/local_executor.py` (323), `runtime/{nofollow,secret_scan,postgres,shell}.py`.
- Python-Tests: `tests/conformance/test_executor_conformance.py`, `tests/test_nofollow.py`, `tests/test_shell.py`, `tests/test_ports.py` (nur der Teil für diese Typen), Postgres-Teil in `tests/test_app_dev.py` / `test_app_checks.py`.
- Verify: `npm run gate` plus `vitest run executor nofollow secret-scan postgres`.
- Hinweis: Das ist der Teil von U12/U19/U21/U26, den auch der TS-Server und die TS-Sandbox sowieso brauchen (`stop_tree`, `new_process_group`). Daher als erste Karte der Welle.

### U40b `app_checks` und `app_dev` (Werkzeug)
- Inhalt: alle Gates, Bericht (`checks.json`, `report_text`, `save_report`), `run_dev`/`running_product`, Health-Wait, uv/alembic/npm-Aufrufe. Dazu ein Einstieg als Funktion (und, falls gewünscht, kleine Befehlszeile `forge-app check|dev`, siehe Fragen). Der MCP-Wrapper `app_check` gehört zur neu geplanten Forge-Web-Karte, nicht hierher.
- Python-Quellen: `app_checks.py`, `app_dev.py`, `app_cli.py` (nur wenn CLI gewünscht).
- Python-Tests: `tests/test_app_checks.py` (292), `tests/test_app_dev.py` (153), live: `tests/fullstack/test_server_live.py` (Marker `fullstack`).
- Verify: `npm run gate` plus `vitest run app-checks app-dev`; Live: das `fullstack`-Gate gegen ein von U39 erzeugtes Produkt (braucht uv, PyPI, PostgreSQL).

### U41a Apple-Vorlage und -Client
- Inhalt: `apple_template` (`app_files`, `bundle_problem`, `name_problem`, PNG/Icon-Erzeugung), `apple_client` (`client_files`, `with_api_packages`).
- Python-Quellen: `apple_template.py`, `apple_client.py`.
- Python-Tests: `tests/test_apple_template.py` (171, deckt auch `apple_client` ab).
- Verify: **byte-gleiche** Ausgabe wie Python für alle Feature-Kombinationen aus U02 (wie U39), `vitest run apple-template`. Läuft auf Linux, kein macOS nötig. Könnte auch in U39 aufgehen.

### U41b `XcodeBuilder` und Apple-Bericht
- Inhalt: `XcodeBuilder`, Schema-Wahl, Build-Parser, Screenshots (Simulator), Archiv/Export-Anteil, `build_report`, die Port-Typen (`AppleBuilder`, `AppleBuildResult`, `ApplePlatform`, `AppleScreen`, `AppleAction`, `AppleBuildError`; Modelle liegen schon in U10), `AppleConfig`, `forge_home`.
- Python-Quellen: `local/xcode_builder.py`, `runtime/apple.py`, Teile von `ports.py` und `config.py`.
- Python-Tests: `tests/test_xcode_builder.py` (367), live `tests/apple/test_xcode_live.py` (Marker `apple`).
- Verify: `npm run gate` plus `vitest run xcode-builder`; Live-Test auf macOS-CI. Verbraucher: UW15 (TS-Mac-Worker).

### U41c Store-Eintrag und Antwort-Konstanten (Modelle)
- Inhalt: `AgeRating`, `PrivacyAnswer`, `ListingDraft`, `StoreListing` mit Validatoren, `LISTING`, `save_listing`; Konstanten und Textfunktionen aus `apple_flow`/`app_flow` (`APPROVE`, `GO_LIVE`, `NOT_YET`, `SEND_BACK`, `blocking`, `fixes`, `problems`, `findings_text`, `save_approval`, `save_screen`). `GuidelineReview`/`ReleaseReview` kommen aus U10. Vorschlag: in U41a oder U41b einfalten, wenn zu klein.
- Python-Quellen: `apple_listing.py` (nur Modelle und `save_listing`), D-Teile von `apple_flow.py`, `app_flow.py`.
- Python-Tests: `tests/test_apple_listing.py` (98, nur die Modell-Teile); Textfunktionen sind teils in `test_apple_pipeline.py`/`test_app_pipeline.py` enthalten und müssen herausgelöst werden (ungeprüft, welche).
- Verify: `vitest run apple-listing` gegen dieselben Fälle (gültig/ungültig).

### Entfällt
- `release_flow` (Pipeline-Hook), `app_flow`/`apple_flow` als Abläufe, `release_review`, `apple_review`, `draft_listing`/`prepare_listing`/`reviewed_listing`, `blueprint`, `ollama_setup`, `ollama_cli`, `app_cli` (falls keine CLI), die Python-Tests `test_release_flow.py`, `test_release_review.py`, `test_apple_review.py`, `test_app_pipeline.py`, `test_apple_pipeline.py`, `test_apple_tools.py` (Agenten-Werkzeuge), `test_ollama_setup.py`, `test_release.py` (Versionstest, unabhängig). Verify „`vitest run release ollama`" fällt weg.
- Ihr Verhalten bleibt als **Spezifikation** für die Neuplanung (Prüfregeln, Prompt-Inhalte `app_fix`, `app_feedback`, Regelwerke, Antwortmenü), nicht als Port.

### Bei den Forge-Web-Karten neu zu planen (Phase 4, ohne `@forge/core` als Agent)
- **UW13 (Sandbox-Worker):**
  - `product_flow.py` ersetzen durch SDK-Ablauf:
    - Produktentscheidung (strukturierte Ausgabe)
    - `place`/`slug`
    - Pflichtagenten (UI/Test/Security) als SDK-Subagenten oder Folgeläufe
    - Fix-Runden
  - Der Checkpoint-Ablauf (Anfrage prüfen, Plan prüfen, Produkt prüfen, Freigabefrage) muss als Hooks/Subagenten des SDK oder als Server-Logik neu entstehen.
  - `product_mcp` bekommt `app_check` (auf U40b) und ggf. `apple_build`/`apple_screens` (statt Port `AppleBuilder` über `apple_remote`).
  - Rollen `apple_reviewer`/`release_reviewer`, Option `apple_review` und `worker.py` neu entwerfen.
  - Regelwerke (`load_rulebooks`) und Screens (Desktop 1280x800, Phone 390x844) für die Prüfer-Aufrufe bleiben als Daten.
- **UW15 (Mac-Worker):** nutzt `XcodeBuilder` aus U41b statt `@forge/core`; „VM-Image mit Node statt Python" bleibt.
- **UW24 (Apple-Server):** nutzt `StoreListing`/`LISTING` aus U41c und die Freigabe-Konstanten. Frage-Antwort-Protokoll („Ready for Apple"/„Ready to go live") muss neu definiert werden, wenn das SDK nicht dieselbe `ask`-Frage stellt.
- **UW18 (Chats):** Ereignisse `GuidelineReview`/`ReleaseReview` bleiben in den Event-Schemas. Neu zu entscheiden: Erzeugt die SDK-Schicht diese Ereignisse selbst, oder werden sie ersetzt?
- **UW22 (Gateway):** SDK-Anbindung (Claude Code erwartet Anthropic-API, Codex OpenAI-Responses) über das Gateway mit Lauf-Token; Ollama nur noch als Gateway-Upstream.
- **UW14 (Sandbox-Image):** muss uv, Postgres (`initdb`/`pg_ctl`), Chromium weiter enthalten, wenn U40b dort läuft.

## 5. Offene Fragen

1. Wer erzwingt künftig die Gates (`app_check`) und die Prüfungen (Release-Review, Apple-Review) vor dem Go-live: ein MCP-Werkzeug, das der SDK-Agent aufruft, ein SDK-Hook (z. B. beim Stopp), oder der Server nach dem Lauf? Davon hängt ab, ob der Server neben `check_app` auch ein eigenes Ergebnis-Schema braucht.
2. Soll es für `app_check`/`app_dev` weiter eine eigenständige CLI geben (`forge-app …`)? Davon hängt ab, ob `app_cli` in U40b bleibt. Mit `forge` als CLI (U37) entfällt auch `forge app new|dev|check`, und dann nutzt nur noch der Agent über MCP diese Funktionen.
3. Braucht Forge Web `app_dev` überhaupt? Heute läuft Hosting über Host-Worker/Container und die Vorschau über den Preview-Proxy. `product_look` nutzt „its dev server", das der Agent selbst startet. Ich habe keinen Forge-Web-Aufruf von `run_dev` gefunden. Wenn der SDK-Agent den Dev-Server selbst startet, kann `app_dev` entfallen oder auf Postgres-Start reduziert werden.
4. Reviewer ohne Forge-Kern: Sollen Release-/Apple-Prüfer als eigene SDK-Läufe mit strukturierter Ausgabe (`ReleaseReview`/`GuidelineReview`) neu gebaut werden (nach Spec aus `release_review.py`, `apple_review.py`, Regelwerke), oder fallen sie in dieser Phase ganz weg? Ihr Entfallen berührt Apple-Einreichung (Leitlinien-Prüfung ist heute Teil des Wegs zu `store_review_submit`).
5. `blueprint` (Architekt vor dem Plan) und die Produktentscheidung (`decide`): bleiben sie als eigener SDK-Vorlauf, oder übernimmt der Coder das?
6. Die Frage des Agenten an den Nutzer („Ready to go live?"/„Ready for Apple?") kommt heute über `ask` und wird vom Server an den Konstanten erkannt. Mit SDK: Soll der Server die Freigabe selbst als UI-Aktion führen (ohne Agenten-Frage)? Das ändert `hosting/golive.py` und `apple/approvals.py`.
7. `XcodeBuilder` und `AppleConfig`: Dürfen `AppleConfig`/`forge_home` als kleine TS-Konfiguration im Mac-Worker leben (ohne U11)? Und wohin mit den Port-Typen (`@forge/core` bleibt als Paket, oder eigenes `@forge/app-factory`)?
8. Paketzuschnitt: Sollen U40a/U40b/U41* in `ts/packages/core` (Name irreführend, wenn dort kein Kern mehr liegt) oder in ein neues Paket (z. B. `ts/packages/appfactory`) gehen? Das ändert die Pfade in UW10 (Arbeitsbereich) und UW15.
9. `ollama`: Bestätigung, dass `forge ollama` endgültig nur im eingefrorenen Python-Kern bleibt (Tag `python-final`, Phase 3 U52) und nicht in TS ankommt.
10. Test-Entflechtung: In `test_apple_pipeline.py`/`test_app_pipeline.py` stecken Tests für D-Funktionen (Konstanten, Textfunktionen, `save_screen`). Dürfen sie für U41c herausgelöst werden, bevor die Pipeline-Tests entfallen? (Ich habe nicht geprüft, welche Tests dort rein deterministisch sind.)