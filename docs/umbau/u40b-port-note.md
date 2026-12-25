# Port-Notiz U40b: `app_checks` und `app_dev` (nur gelesen)

Quellen: `src/forge/app_checks.py` (439 Zeilen), `src/forge/app_dev.py` (223), `app_manifest`, `runtime/postgres.py`, `runtime/secret_scan.py`, `runtime/nofollow.py`. U40a lese ich aus `/home/user/u40a` (Branch `u40a-work`, Commit `1fd61fe`). Auf main fehlt es noch. Main hat nur U39 (`core/src/factory/*`). In `contracts/schemas` gibt es **kein** Schema für `checks.json` und `GateResult`. Dort liegen nur `app/AppManifest.json` und `app/ManifestProblem.json`. Nicht geprüft: `.github/workflows/ts.yml` (U40a-Notiz sagt, es habe schon eine OS-Matrix).

## 1. Python: Module, API, Aufrufer

**`app_checks.py`**
- Konstanten: `REPORT = .forge/out/app/checks.json`, `INSTALL_TIMEOUT_S = RUN_TIMEOUT_S = 900`, `OUTPUT_TAIL = 3000`, `SNAPSHOT_CHECK` (ein Python-Einzeiler).
- Modelle: `GateResult`, `AppCheckReport`. Dazu die Klasse `Checker` (Felder `root`, `executor`, `policy`, `on_gate`, `gates`) mit `record(...)` und `run(...)`.
- Hilfsfunktionen: `tail`, `failed`, `lockfiles_gate`, `_npm_lock_problems`, `web_services`, `types_match`, `head_commit`.
- Gate-Funktionen (async): `secrets_gate`, `python_gates`, `python_service`, `migrations_gate`, `openapi_gate`, `tests_gate`, `web_gate`.
- Öffentlich: `check_app(root, executor, policy, database_url=None, on_gate=None) -> AppCheckReport`, `save_report(root, report) -> Path`, `report_text(report) -> str`.
- Aufrufer:
  - `app_cli.check`: `LocalExecutor`, `on_gate` druckt `"{status:7} {gate}"`, danach `save_report`. `--json` druckt `model_dump_json(indent=2)`, sonst `report_text` plus Pfad. Exit-Code 0 bei `ok`, sonst 1.
  - `app_flow.run_checks` (`app_flow.py:120`): `check_app` mit `sandbox_policy(ctx)`, dann `save_report`.
  - `tools.py:1638`, Werkzeug `app_check` (`permission="ask"`, `read_only=False`): ruft `check_app`, `save_report` und liefert `ToolResult(ok=report.ok, code=None | "exit_nonzero", text=report_text(report))`.
  - `prompts.py:801,805` verweisen den Coder auf `app_check`.
- Forge Web: importiert `app_checks` nirgends. Der TS-Server braucht aber ein MCP-Werkzeug `app_check` in `product_mcp` (Zuschnitt-Notiz Z. 10, 44, 70, 129). Das Werkzeug gehört laut Zuschnitt zur Forge-Web-Karte, nicht zu U40b.

**`app_dev.py`**
- Konstanten: `POLL_S = 0.3`, `READY_TIMEOUT_S = 120`, `INSTALL_TIMEOUT_S = 900`, `STORAGE = .forge/dev/storage`.
- Typen: `Show = Callable[[str], None]`, `Running(name, job_id, line)`, `Product(manifest, services)`.
- Funktionen: `api_url`, `app_url`, `run_dev`, `running_product` (asynccontextmanager), `wait_healthy`, `start_service`, `program`, `dev_command`, `prepare`, `follow`, `stop_all`.
- Aufrufer:
  - `app_cli.dev`: `run_dev(root, LocalExecutor, LOCAL, print, asyncio.Event(), database_url)`.
  - `app_flow.take_screens` (`app_flow.py:133`): `running_product` plus `wait_healthy`, dann `app_url`, Screenshots.
- Forge Web nutzt `app_dev` nicht (Zuschnitt Frage 3).

## 2. `app_checks` im Detail

**Gemeinsam**
- `Checker.run(argv, cwd, timeout_s=900, env=None)`:
  - Ersetzt `argv[0]` durch `shutil.which(argv[0]) or argv[0]`. Das ist die `.cmd`-Auflösung.
  - Baut `Command(argv, cwd=str(cwd), timeout_s, env=env or {})`. Die Umgebung ist nur das Delta, der Executor mischt sie zur Prozessumgebung.
  - Bei `timed_out and job_id` folgt `executor.job_stop`. Im TS-`LocalExecutor` wird ein Timeout nie zum Job (U40a Entscheidung 1 und 4), dieser Zweig entfällt dort.
- `failed(r)` ist `r.timed_out or r.exit_code != 0`.
- `tail(r)` nimmt `"\n".join(nonleer(stdout.rstrip(), stderr.rstrip()))[-3000:]` (nach Python-Zeichen).
- `record` setzt `seconds = round(monotonic - started, 1)`, sonst 0.0. Es hängt das Ergebnis an `gates` und ruft `on_gate`.

**Reihenfolge und Abbruch (`check_app`)**
1. `load_manifest(root)`:
   - Bei Problemen: genau **ein** Gate `manifest` `failed`.
     - summary: `forge.app.toml has N problem(s)`.
     - fix: `fix forge.app.toml`.
     - output: Zeilen `"{field or 'forge.app.toml'}: {message}"`.
   - Danach nur noch der Git-Schritt (der Test prüft: alle Befehle sind `git`).
   - Sonst `manifest` `passed`: `forge.app.toml is valid`.
2. `secrets`: `scan_secrets(root)`. Kein Befehl.
3. `lockfiles`: reine Dateiprüfung, kein Befehl.
4. `python_gates`, nur für Dienste mit `runtime == "python3.12"`.
   - Ohne solche Dienste: nichts, auch kein `database`-Gate.
   - Datenbank:
     - `manifest.database is None`: `url = ""` (leere Env, kein `database`-Gate).
     - `url` gegeben (`database_url`): wird so benutzt, kein `database`-Gate.
     - Sonst `start_postgres`: Erfolg gibt `database` `passed` ("a throwaway PostgreSQL is running"). `PostgresError` gibt `database` `failed` mit summary `str(error)` und fix `error.hint`. Dann bleibt `url = None`.
   - Pro Dienst `python_service`, im `finally` danach `stop_postgres`.
5. Pro Dienst mit `package.json` im Ordner (`web_services`, **jede** Runtime): `web_gate`.
6. `head_commit`: `git rev-parse HEAD` (Timeout 30, cwd root). Bei Fehler `("", True)`. Sonst `git status --porcelain` (30 s), `dirty = Ausgabe nicht leer`.
7. `ok = alle Gates != "failed"`. `skipped` zählt also als ok.

Ein fehlgeschlagenes Gate bricht **nicht** die späteren Gates ab. Nur innerhalb eines Dienstes gilt: Installationsfehler überspringt die drei Folge-Gates, ebenso eine Fehlermigration. Das ist unten genau beschrieben.

**`secrets`**
- passed: `no secrets in the files`.
- failed: summary `N secret(s) in the files`.
- output: Zeilen `"{path}[:{line}]: {kind}"`, wobei `:line` nur bei `line != 0` steht.
- fix: `remove them (and from git history if committed), rotate them, list their names under \`secrets\` in forge.app.toml and set the values in Forge Web`.

**`lockfiles`**
- Pro Dienst, Ordner `root/service.root`:
  - `pyproject.toml` da und `uv.lock` fehlt: `"{root}/uv.lock is missing (run \`uv lock\` in {root})"`.
  - `package.json` da:
    - `package-lock.json` fehlt: `"{root}/package-lock.json is missing (run \`npm install\` in {root})"`.
    - Sonst werden `dependencies` und `devDependencies` aus `package.json` mit `lock["packages"][""]` verglichen (fehlend gilt als `{}`). Bei Ungleichheit: `"{root}/package-lock.json differs from package.json (run \`npm install\`)"` (höchstens eine Meldung pro Dienst).
- failed: summary `lockfiles are missing or out of date`, fix `make and commit the lockfiles named below`, output = Zeilen.
- passed: `every service is locked`.
- Ein Dienst mit `root = "."` ergibt Pfade wie `./uv.lock`. Das Verhalten 1:1 übernehmen.
- Ungültiges JSON in `package.json` oder `package-lock.json` wirft in Python (`json.loads`) und ist nirgends gefangen. In TS entscheiden (siehe Frage 4).

**`python_service` (Dienst `s`, Ordner `root/s.root`)**
1. `uv sync --locked`, cwd Ordner, Timeout 900, keine Env.
   - Fehler: Gate `server-tests` (!) `failed`, summary `the packages could not be installed`.
   - fix: `run \`uv lock\` in {root} and commit uv.lock, or fix pyproject.toml`.
   - output: `tail`. Danach Ende für diesen Dienst.
2. `url is None` (Datenbank fehlgeschlagen): drei Gates `migrations`, `openapi`, `server-tests` mit `skipped` und `no database (see the database gate)`.
3. Sonst `migrations_gate`, `openapi_gate`, `tests_gate`.

**`migrations`**
- Ohne `alembic.ini` im Dienstordner: `skipped` mit `no alembic.ini`.
- `env = {"DATABASE_URL": url}` (bei `url == ""` leer).
- `uv run --locked alembic upgrade head` (900 s). Fehler: summary `a migration does not apply`, fix `fix the failing migration in {root}/migrations/versions (error below)`, output `tail`. Ende.
- `uv run --locked alembic check` (900 s, gleiche Env). Fehler: summary `the models changed without a migration`, fix `add a migration: \`uv run alembic revision --autogenerate -m "..."\` in {root}, read it, and follow docs/migrations.md`.
- passed: `migrations apply and match the models`.

**`openapi`**
- Ohne `app/openapi_snapshot.py`: `skipped`, `no app/openapi_snapshot.py`.
- argv: `uv run --locked python -c SNAPSHOT_CHECK`. Der Text ist ein Python-Einzeiler: `import sys\nfrom app.openapi_snapshot import SNAPSHOT, current, render\nsys.exit(0 if SNAPSHOT.read_text(encoding='utf-8') == render(current()) else 1)`. Er muss **byte-genau** übernommen werden.
- Keine Env.
- Fehler: summary `openapi.json differs from the API`, fix `run \`uv run python -m app.openapi_snapshot\` in {root}, then \`npm run api:types\` in the web client, and commit both`.
- passed: `openapi.json matches the API`.

**`server-tests`**
- Ohne Ordner `tests`: `failed`, summary `the service has no tests`, fix `add tests in {root}/tests`, `started` nicht gesetzt (seconds 0.0).
- argv `uv run --locked pytest -q`, Env `{"TEST_DATABASE_URL": url}` (leer bei `url == ""`).
- `last` ist die letzte Zeile von `stdout.strip()` (nur stdout, leer ergibt `""`).
- Fehler: summary `last or "the tests failed"`, fix `make the tests in {root}/tests pass (output below)`, output `tail`.
- passed: `last or "the tests passed"`.

**`web` (`web_gate`, ein Gate pro Dienst)**
- `scripts` kommt aus `package.json`. Schritte, in dieser Reihenfolge:
  1. `npm ci --no-audit --no-fund` (900 s). fix: `run \`npm install\` in {root} and commit package-lock.json`.
  2. Falls `api:types` in `scripts`: direkt nach Schritt 1 (nur nach dem ersten) läuft `types_match`.
  3. Falls `test` in `scripts`: `npm test`, fix `make the tests in {root} pass (output below)`.
  4. Falls `build` in `scripts`: `npm run build`, fix `fix the build of {root} (errors below)`.
- Alle Schritte laufen im Dienstordner, Timeout 900, **keine** Env.
- Fehler: summary `` `{argv joined by spaces}` failed `` (Beispiel: `` `npm ci --no-audit --no-fund` failed ``), output `tail`, Abbruch.
- `types_match`:
  - Das Skript `api:types` wird per `.split()` zerlegt und das Wort nach `--output` ist das Ziel. Fehlt `--output` oder ein Wert, ist das Ergebnis `True` (Gate unwirksam).
  - Ziel = `folder / Wort`. `before` ist der Inhalt oder `b""`.
  - `npm run api:types` läuft (900 s). `after` wird gelesen. **Danach wird immer `target.write_bytes(before)` geschrieben**, auch wenn die Datei vorher fehlte (dann entsteht eine leere Datei).
  - Ergebnis: `not failed(result) and before == after`.
  - Abweichung: summary `the API types differ from openapi.json`, fix `run \`npm run api:types\` in {root} and commit the generated types`, **kein** output.
- passed: `installed, tested and built`.

**`database`**: Postgres-Fehlertexte stehen in Abschnitt 3.

**Fehlertexte von `report_text`**
- Kopfzeile: `app check: passed` oder `app check: failed (N gate(s))`.
- Pro Gate: `f"{STATUS.upper():7} {gate}[ ({service})]: {summary}"`, also `PASSED ` / `FAILED ` / `SKIPPED` auf 7 Zeichen aufgefüllt.
- Bei `failed`: Zeile `        fix: {fix}`, danach die letzten 40 Zeilen von `output` als `        | {zeile}`.
- Zeilen werden mit `\n` verbunden, ohne abschließenden Umbruch.

**`checks.json`**
- Pfad `<root>/.forge/out/app/checks.json`. Geschrieben mit `write_below(root, path, bytes)`: atomar, folgt keinem Symlink, legt Ordner an, UTF-8, `model_dump_json(indent=2) + "\n"`.
- Felder in dieser Reihenfolge:
  - `ok` (bool)
  - `commit` ("" oder 40 Zeichen Hash)
  - `dirty` (bool)
  - `checked_at` (float, `time.time()`)
  - `gates` (Array von Objekten)
- Gate-Objekt (alle Felder immer da): `gate`, `service` (`""` ohne Dienst), `status` (`passed|failed|skipped`), `summary`, `fix`, `output`, `seconds` (float, 1 Nachkomma).
- Gate-Namen: `manifest`, `secrets`, `lockfiles`, `database`, `migrations`, `openapi`, `server-tests`, `web`.
- Stolperstein: Pydantic schreibt `0.0` und `3.0`, `JSON.stringify` schreibt `0` und `3`. Wenn die Datei Byte-gleich zu Python sein soll, braucht es einen eigenen Float-Schreiber (Frage 2).
- Es gibt kein Schema in `contracts/`. Hosting bindet den Bericht an `commit`.

## 3. `app_dev` im Detail

**`running_product(root, executor, policy, show, database_url=None)`**
- Ablauf: Manifest laden. Bei Problemen für jedes `show("forge.app.toml: {field or 'file'}: {message}")`, `yield None`, Ende.
- Datenbank: Wenn `manifest.database` gesetzt und `database_url is None`, dann `start_postgres` und `show("database: a throwaway PostgreSQL ({url})")`.
- Dienste: Für jeden Dienst **in Manifest-Reihenfolge** `start_service`. Bei `None` Abbruch der Schleife (`break`). Ist nicht jeder Dienst gestartet, ist das Ergebnis `None`.
- Fehler: `PostgresError` gibt `show("error: {e}\nhint: {hint}")` und `yield None`.
- Aufräumen im `finally`: `stop_all` (alle gestarteten Jobs per `job_stop`, `JobNotFoundError` unterdrückt, dann `stop_postgres`).

**`start_service`**
- Env für alle: `PORT=str(port)`, `APP_URL=app_url(manifest)`.
- Python (`python3.12`):
  - Zusätzlich `STORAGE_DIR = root/.forge/dev/storage/<name>`.
  - `DATABASE_URL`, wenn vorhanden.
  - Schritt 1: `uv sync --locked`.
  - Schritt 2: `uv run --locked alembic upgrade head`, nur bei `database_url` und vorhandener `alembic.ini`.
  - Startbefehl: `uv run --locked <service.command…>`. Das Manifest gibt zum Beispiel `uvicorn app.main:create_app ...` vor (siehe Test: `argv[1:5] == [run, --locked, uvicorn, app.main:create_app]`).
- Sonst (Web, `static` oder `node22`):
  - Zusätzlich `API_URL = api_url(manifest)`.
  - Schritte: `npm ci --no-audit`, nur wenn `node_modules` fehlt.
  - Startbefehl: `static` ergibt `npm run dev -- --port <port> --strictPort`, `node22` ergibt `service.command`.
- `api_url`: Dienst mit `route == "/api"`, sonst der erste Python-Dienst, mit `http://localhost:<port>`, sonst `""`.
- `app_url`: Dienst mit `route == "/"`, `http://localhost:<port>`, sonst `api_url`.
- `prepare`: `show("[{name}] {argv}")`, dann `executor.run(Command(program(argv), cwd=folder, env, timeout_s=900), policy)`. Bei Fehler oder Timeout `show("[{name}] failed:\n{(stdout.strip, stderr.strip)[-3000:]}")` und `False` (nichts wird gestartet).
- Hintergrundstart: `Command(argv=program(argv), cwd, env, timeout_s=24*3600)` mit `background=True`.
  - Ohne `job_id`: `show("[{name}] could not start: {stderr or stdout}")`, `None`.
  - Sonst `show("[{name}] {argv} (port {port})")` und die `job_id`.
- Die Umgebung enthält nur die oben genannten Variablen (Delta). Der Executor mischt sie zur Prozessumgebung.

**`run_dev(root, executor, policy, show, stop: asyncio.Event, database_url=None) -> int`**
- `running_product` bei `None` gibt Exit-Code 1.
- Sonst `show("open {app_url} (ctrl+c stops everything)")` und `follow`.
- `follow`:
  - Schleife bis `stop.is_set()`. Pro Dienst `job_output(job_id, since_line=line)`, Zeilen als `[{name}] {zeile}` zeigen, `line = total_lines`.
  - Endet ein Dienst (`exit_code is not None`): `show("[{name}] stopped (exit {code}); stopping everything")`, Rückgabe 1.
  - Pause `wait_for(stop.wait(), 0.3)`. Rückgabe 0 bei `stop`.
- Es gibt **kein** eigenes Log. Der Executor-Job schreibt sein Logfile (`.forge/jobs/jN.log` im TS-`LocalExecutor`), `follow` liest es zeilenweise nach.
- `run_dev` wartet **nicht** auf Health. Der Health-Wait ist separat (`app_flow`).

**`wait_healthy(manifest, timeout_s=120)`**
- Eine gemeinsame Frist ab Start (`monotonic`).
- Der `httpx`-Client hat 2 s Timeout pro Anfrage. Für jeden Dienst **nacheinander**: `GET http://127.0.0.1:{port}{health}`.
- Status `< 500` zählt als gesund (auch 404). `httpx.HTTPError` wird unterdrückt.
- Ist die Frist überschritten, folgt `False`, sonst 0,3 s Pause und weiter. Am Ende `True`.
- Die Frist wird erst **nach** einem Versuch geprüft (mindestens eine Anfrage pro Dienst).

**Postgres (`runtime/postgres.py`, U40a-Port vorhanden)**
- Nutzt `start_postgres(executor, policy)` und `stop_postgres`. Fehler: `PostgresError(message, hint)`.
- Hinweistexte (aus `postgres-plan.ts`): `POSTGRES_INSTALL_HINT`, `POSTGRES_ROOT_HINT`, `POSTGRES_STEP_HINT`.
- Die Meldung `PostgreSQL is not installed (no initdb found)` und `PostgreSQL refuses to run as root` kommen vor dem Start. Der Rest ist `"{step} failed: {output[-1500:]}"`.

## 4. Zuordnung in TS (ohne CLI)

Ausgangslage, was U40a schon liefert: `Executor`, `Command`, `CommandResult` und `SandboxPolicy` aus `@forge/core` (Modelle und Ports), `which`, `spawnable`, `writeBelow`, `scanSecrets`, `startPostgres`, `stopPostgres`, `LocalExecutor` in `@forge/local`. U39 liefert `loadManifest(path)` und `parseManifest` in `core`, ein Aufruf mit dem Ordner genügt.

| Teil | Paket | Begründung |
|---|---|---|
| Typen `GateResult`, `AppCheckReport`, `Status` | `core` | rein, zod wie in `core/src/factory` |
| `reportText`, `tail`, `failed`, `lockfileProblems` (aus Strings), `secretsGate`-Meldungstexte, `apiUrl`, `appUrl`, `devCommand`, Env-Bau für Dienste | `core` | rein: Texte und Argv-Bau |
| `Checker` und alle Gates, `checkApp`, `saveReport`, `headCommit`, `typesMatch` | `local` | `Executor`-Aufrufe plus Dateien lesen und schreiben |
| `runningProduct`, `waitHealthy`, `follow`, `startService`, `stopAll` | `local` | Prozesse, Dateisystem, `fetch` |
| `programPath` (which) | `local` | `which` |

Die Architekturprüfung (`core/test/architecture.test.ts`) erlaubt in `core` kein I/O. Ob `Executor` selbst in `core` liegt: ja (`port-interfaces.ts`). Damit könnten die Gates technisch auch in `core` liegen, solange sie nur `Executor` und keine Dateien nutzen. Sie lesen aber `package.json`, `uv.lock` und `target` und schreiben `checks.json`. Deshalb `local`.

Einstiege (Funktionen, ohne CLI):
- `checkApp(root, executor, policy, { databaseUrl?, onGate? }) -> Promise<AppCheckReport>`.
- `runDev(root, executor, policy, show, signal: AbortSignal, databaseUrl?) -> Promise<number>`.
- `runningProduct(...)` als `async` Funktion mit `Product | null` und `dispose()`, oder als Callback `withRunningProduct(..., fn)` (Frage 5).
- `waitHealthy(manifest, { timeoutMs, pollMs, signal })`.

## 5. Python-Tests und Zuordnung

**Schnell, gegen `ScriptedExecutor` (`tests/support.py:76`)**
- Verhalten: Kein echter Prozess. `answer(cmd)` entscheidet, sonst Exit 0. Hintergrundjobs geben `job_lines[programm]` aus und laufen, bis sie gestoppt werden oder in `ended` stehen. Dazu `words(cmd)` (entfernt Pfad und `.EXE/.CMD`), `ran(*words)`, `commands`, `stopped`, `jobs`.
- `tests/test_app_checks.py` (292 Zeilen) hat diese Tests:
  - `test_every_gate_passes`: Gate-Reihenfolge und -Namen, cwd, Env (`TEST_DATABASE_URL`, `DATABASE_URL`).
  - `test_the_database_is_thrown_away`: Postgres-Argv (`--auth=trust`, `listen_addresses=''`, `stop`, Ordner entfernt), nur POSIX.
  - Parametrisierter `test_each_gate_fails_alone_and_names_its_fix`: 9 Fälle (je ein fehlgeschlagener Befehl ergibt genau ein fehlgeschlagenes Gate plus fix-Text).
  - `test_without_postgres_the_server_gates_are_skipped`, `test_a_given_database_is_used_as_it_is`.
  - `test_changed_api_types_fail_and_the_file_is_put_back`: prüft, dass `npm test` nicht mehr läuft und die Datei zurückgesetzt wird.
  - `test_a_committed_secret_fails`: Pfad, Zeile, Art, Secret nie im JSON.
  - `test_missing_lockfiles_fail`, `test_a_broken_manifest_stops_the_check`, `test_the_report_is_saved`.
  - `test_secret_patterns`, `test_example_env_files_are_fine`: gehören zu U40a (`scan_text`, `scan_secrets`).
  - `test_programs_found_with_windows_names_still_count`: `which` liefert `C:/Tools/npm.CMD`.
  - Nicht zu U40b: `test_the_tool_is_offered_only_in_products`, `test_the_tool_reports_and_saves` (Werkzeug `app_check`, gehört zur Forge-Web-Karte), `test_forge_app_check_prints_and_exits` (CLI, entfällt).
- `tests/test_app_dev.py` (153 Zeilen), alle mit `ScriptedExecutor` und `fake_postgres`:
  - `test_the_product_runs_on_a_throwaway_database`: Argv, Env, Zeilenpräfixe `[api]`, `[web]`, Stopp-Reihenfolge `job1`, `job2`, dann `pg_ctl stop`.
  - `test_a_service_that_stops_stops_everything`, `test_a_failed_install_starts_nothing`, `test_a_broken_manifest_starts_nothing`.
  - Postgres-Tests (`start/stop`, `failures say what to do`, `refuses root`, `newest installed`): sind in U40a bereits portiert (`local/test/postgres.test.ts`). Nicht doppelt anlegen.
- `fake_postgres`-Fixture: setzt `find_bin_dir` auf einen leeren Ordner und `geteuid` auf 1000. TS-Entsprechung: `PostgresDeps` (`findBinDir`, `geteuid`, `tmpRoot`) aus U40a. Eine Variante, die `deps` durch `checkApp` reicht, wird nötig (Frage 3).

**Echte Werkzeuge (`fullstack`-Marker, standardmäßig übersprungen)**
- Nur ein Test betrifft U40b: `tests/fullstack/test_server_live.py::test_forge_app_check_passes_on_a_throwaway_database`.
  - Bedingungen: `find_bin_dir()` und `npm` vorhanden, nicht root.
  - Ablauf: `git init`, `add`, `commit` (Nutzer `ci@example.com`), dann `check_app` mit `LocalExecutor` und `SandboxPolicy(full-access, network=True)`.
  - Erwartung: `report.ok`, `not report.dirty`, `len(commit) == 40`.
- Die anderen Live-Tests prüfen Template, Wheel und Android (nicht U40b).
- Fixture `product` (Modul-Scope, zwei Varianten plain und payments): `write_app`, dann `uv sync --locked` im Ordner `server`.
- `unavailable(reason)` überspringt oder, mit `FULLSTACK_REQUIRE_ALL`, schlägt fehl.

**CI-Job `fullstack` (`.github/workflows/ci.yml:57-94`)**
- ubuntu-latest, Timeout 40 min.
- Service `postgres:16` (Passwort `ci`, DB `fullstack`, Port 5432, Healthcheck `pg_isready`). Dieser Dienst wird für `FULLSTACK_DATABASE_URL` genutzt (Server-Tests), **nicht** vom throwaway-Test.
- Schritte: `setup-uv` (Python 3.12), `setup-node` 22, `setup-java` 17. Install: `uv sync`, dann `ls /usr/lib/postgresql/*/bin/initdb || sudo apt-get install -y postgresql` (für den Throwaway-Test, der `initdb` braucht), `echo $ANDROID_HOME`.
- Test: `FULLSTACK_DATABASE_URL=postgresql://postgres:ci@localhost:5432/fullstack`, `FULLSTACK_REQUIRE_ALL=1`, `uv run pytest -m fullstack -v -rA`.
- Der Runner ist kein root, deshalb läuft `initdb`.
- Eine TS-Entsprechung braucht dieselben Dinge: uv, Node 22, Postgres-Programme, Netzzugang für PyPI und npm. Es gibt eine Vorgabe aus dem Auftrag: das `fullstack`-Gate gegen ein U39-Produkt. U39 liefert `writeApp`/`appFiles`. Das Gate macht: Produkt per `writeApp` (TS) erzeugen, `git init`/`commit`, `checkApp` mit `LocalExecutor`, `ok`, nicht `dirty`, Hash 40 Zeichen. Gehört in einen **Live-Test** mit `it.skipIf(!tools)`, plus einen CI-Job (Frage 6).

## 6. Node-Fallstricke

- **`.cmd` unter Windows.**
  - Python ruft `shutil.which` je Befehl (`Checker.run`, `program`). TS: `await which(argv[0])` aus `local`, **vor** `executor.run`. Der `LocalExecutor` löst `argv[0]` nicht selbst auf (U40a Entscheidung 10). `spawnable` startet `.cmd`/`.bat` über `cmd.exe /d /s /c` mit Quoting und liefert `null` bei Zeilenumbruch oder NUL im Argument. Das ergibt Exit 127 mit `cannot start <argv0>: EINVAL`.
  - Gilt für `npm`, `npx`, vielleicht `uv` (`uv.exe`, ok). `git` ist `.exe`.
  - Test: `which` per `deps` austauschbar machen (wie `test_programs_found_with_windows_names_still_count`), `argv[0]` des Befehls im Skript-Executor prüfen.
  - Das `ScriptedExecutor`-Pendant muss `words()` wie in Python normalisieren: Pfad weg, `.exe/.cmd/.bat` weg, Groß/Klein egal.
- **Ports und Health-Wait.**
  - `fetch(url, { signal: AbortSignal.timeout(2000) })` je Anfrage. Gesamtfrist 120 s über eine Deadline (`performance.now()`). Pause 300 ms als `await setTimeout(300, undefined, { signal })`, das bei Abbruch wirft (`AbortError` abfangen).
  - Verbindungsfehler sind `TypeError: fetch failed`, Timeouts `DOMException TimeoutError`. Beides als „noch nicht bereit“ behandeln.
  - `fetch` darf nicht in der `Response`-Body hängen bleiben. Body mit `await res.body?.cancel()` verwerfen.
  - Auf localhost `127.0.0.1` verwenden (nicht `localhost`, Node 22 kann auf `::1` auflösen, Python-Version nimmt `127.0.0.1`).
  - Ports sind fest (Manifest, 1024 bis 65535), `--strictPort` verhindert Ausweichen. Es gibt keinen Freiport-Check für Dienste. Nur Postgres-Windows nutzt `freePort`.
- **Langlebige Hintergrundprozesse.**
  - `executor.run(cmd, policy, true)` gibt `job_id` und `exit_code: null`. `jobOutput(id, since)` ist 0-basiert und gibt Zeilen ab `since`. `total_lines` setzt den neuen Zähler.
  - `timeout_s = 24*3600`. Der Timer wird bei sehr großen Werten gekappt (U40a: `MAX_TIMER_MS`).
  - `follow` pollt alle 300 ms (`AbortSignal` statt `asyncio.Event`).
  - `jobStop` beendet den ganzen Prozessbaum (SIGTERM, nach 5 s SIGKILL; Windows `taskkill /T`). Wichtig, weil `npm run dev` Kindprozesse startet. `jobStop` für einen unbekannten Job wirft `JobNotFoundError`, das wird wie in Python geschluckt.
- **Aufräumen bei Fehlern.**
  - `runningProduct` braucht `try/finally` um **alles**, auch die Datenbank. Beim Abbruch mitten in `startService` laufen die bereits gestarteten Jobs weiter, bis `stopAll` sie holt. Reihenfolge: Dienste in Startreihenfolge stoppen, dann Postgres.
  - `checkApp`: `stopPostgres` im `finally`, auch wenn ein Gate wirft.
  - Ein Aufrufer, der den Prozess beendet, ruft `executor.close()`. Eine `SIGINT`-Behandlung gehört zur CLI und entfällt hier. Der Aufrufer reicht ein `AbortSignal`.
  - Der Weg über `Symbol.asyncDispose`/`await using` wäre möglich, hängt vom TS-Ziel ab. Einfacher: Callback-Form oder ein Objekt mit `stop()`.
- **Sonstiges.**
  - Zeichen-Zählung: Python schneidet `[-3000:]` nach Zeichen (Codepoints), JS `slice` nach UTF-16. Für Emoji `[...text].slice(-3000).join("")`. `postgres.ts` macht das schon so (`pyStrip`, Spread).
  - `str.strip()` und `splitlines()` haben Python-eigene Regeln (`pyStrip`, `pystr.ts` in `core/src/models`).
  - `git status --porcelain` bei fehlendem Git: `which` gibt `null`, der Executor gibt 127, `failed` ergibt `("", True)` wie in Python.
  - `process.platform` nur über `deps` oder Konstanten testbar machen.

## 7. Vorschlag: Dateien (je höchstens 500 Zeilen) und Tests

Alle Funktionen, ohne CLI.

**`ts/packages/core/src/factory/` (rein)**
- `app-checks-model.ts` (~110): `GateResult`, `AppCheckReport` (zod), Konstanten (`REPORT_PATH`, Timeouts, `OUTPUT_TAIL`, `SNAPSHOT_CHECK`, Hinweise), `tail`, `failed`, `reportText`, `formatReportJson` (Python-gleiche Floats).
- `app-checks-text.ts` (~140): reine Meldungstexte und Prüfungen. `lockfileProblems(files)`, `secretsOutput`, `webSteps(scripts, root)` (Argv, fix), `typesTarget(script)` (parst `--output`), fix-Texte der Gates.
- `app-dev-plan.ts` (~120): `apiUrl`, `appUrl`, `serviceEnv`, `serviceSteps`, `devCommand`, `Show`-Typ, `healthUrl`.
- Export über `factory/index.ts`.

**`ts/packages/local/src/app/` (I/O)**
- `checker.ts` (~110): `Checker` mit `record`, `run` (which, Timeout, `jobStop` entfällt).
- `gates-python.ts` (~230): `pythonGates`, `pythonService`, `migrationsGate`, `openapiGate`, `testsGate`.
- `gates-web.ts` (~140): `webServices`, `webGate`, `typesMatch`.
- `check-app.ts` (~140): `checkApp`, `secretsGate`, `lockfilesGate`, `headCommit`, `saveReport` (mit `writeBelow`).
- `dev-run.ts` (~200): `runningProduct`, `startService`, `prepare`, `stopAll`.
- `dev-follow.ts` (~110): `follow`, `runDev`, `waitHealthy`.
- Export in `local/src/index.ts`.

**Tests (Vitest)**
- `core/test/factory/app-checks-model.test.ts` und `app-dev-plan.test.ts`: Texte, Float-Format, Lockfile-Logik.
- `local/test/app-checks.test.ts`: die schnellen Python-Tests (Abschnitt 5), gegen einen TS-`ScriptedExecutor`. Bestehende `local/test/support` prüfen, ob es einen gibt. Postgres über `PostgresDeps`.
- `local/test/app-checks-gates.test.ts`: Einzelgates, `typesMatch` (Datei zurückgesetzt, auch bei fehlender Datei), Windows-Namen.
- `local/test/app-dev.test.ts`: die vier `test_app_dev`-Fälle, plus `waitHealthy` gegen einen lokalen `node:http`-Server (200, 404 gesund, 500 ungesund, Frist, Abbruch).
- `local/test/app-fullstack.test.ts`: Live-Gate gegen ein U39-Produkt (`it.skipIf`, wenn `uv`, `npm`, `initdb` fehlen, root, oder `FULLSTACK_REQUIRE_ALL` fehlt). Fordert alles, wenn die Variable gesetzt ist.
- Kommandozeile für die Karte: `vitest run app-checks app-dev` trifft diese Dateinamen.

## 8. Offene Fragen (mit Vorschlag)

1. **Paketzuschnitt (Zuschnitt Frage 8).** Vorschlag: wie in U40a bei `core` (rein) und `local` (I/O) bleiben.
2. **`checks.json` Byte-gleich zu Python?** Floats (`0.0`) und `checked_at`-Ziffern unterscheiden sich. Vorschlag: einen kleinen Schreiber, der `seconds` und `checked_at` als Python-Float druckt (`3.0`, `repr`-artig). `checked_at` ist ohnehin zeitabhängig, daher in Tests nur `seconds` und Struktur vergleichen. Alternativ: nicht byte-gleich, aber semantisch gleich (JSON parsen). Entscheidung nötig.
3. **Postgres-Test-Hook in `checkApp`.** Python patcht `find_bin_dir`. Vorschlag: `checkApp` und `runningProduct` nehmen optionale `deps?: { postgres?: PostgresDeps; which?: typeof which; now?: () => number }`.
4. **Ungültiges JSON in `package.json`/`package-lock.json`.** Python wirft (Absturz). Vorschlag: TS fängt es und meldet im Gate `lockfiles` bzw. `web` einen Fehler mit Text (`package.json is not valid JSON`) statt eines Absturzes. Das ist eine bewusste Abweichung. Test dazu.
5. **`runningProduct`: Callback oder `AsyncDisposable`?** Vorschlag: Funktion `withRunningProduct(root, executor, policy, show, fn, databaseUrl?)`, die im `finally` aufräumt. Einfach zu testen, keine Abhängigkeit vom `await using`-Ziel.
6. **CI.** Vorschlag: ein Job `fullstack` in `.github/workflows/ts.yml` (ubuntu, uv, Node 22, `apt-get install postgresql` für `initdb`, nicht root, `FULLSTACK_REQUIRE_ALL=1`), der `vitest run app-fullstack` ausführt. Das braucht die Freigabe der Orchestrierung. Nicht geprüft, ob `ts.yml` schon so einen Job hat.
7. **`uv.lock` und `package.json` JSON-Zeichensatz, `readFile` mit BOM.** Vorschlag: UTF-8, BOM entfernen (Python `json.loads` auf `str` mit BOM wirft ebenfalls, daher gleiches Verhalten: Fehler. Siehe Frage 4).
8. **`take_screens`-Kette (`app_flow`).** Außerhalb von U40b (Browser, Agent). Vorschlag: `waitHealthy` und `runningProduct` liefern, die Screens-Logik nicht.
9. **MCP-Werkzeug `app_check` und `permission="ask"`.** Gehört nicht zu U40b (Zuschnitt). Vorschlag: `checkApp` liefert alles, was das Werkzeug braucht (`ok`, `reportText`, `saveReport`). Das Werkzeug bleibt eine dünne Hülle in der Forge-Web-Karte.
10. **Dienst-Env und Prozessumgebung.** Python gibt nur das Delta, der Executor mischt zur Prozessumgebung (und der `LocalExecutor` blendet `hiddenEnv` aus). Vorschlag: gleich lassen, in einem Test belegen, dass `DATABASE_URL` aus der Umgebung des Aufrufers **nicht** an `checkApp` weiterwirkt, wenn `database_url` gesetzt ist (Delta überschreibt).

## Entscheidungen der Orchestrierung (2026-12-10)

1. **Paketzuschnitt:** wie vorgeschlagen. Reines in `core/src/factory/` (`app-checks-model.ts`, `app-checks-text.ts`, `app-dev-plan.ts`), I/O in `local/src/app/` (`checker.ts`, `gates-python.ts`, `gates-web.ts`, `check-app.ts`, `dev-run.ts`, `dev-follow.ts`). Export über `factory/index.ts` und `local/src/index.ts`.
2. **`checks.json`:** muss semantisch gleich sein, nicht Byte-gleich. Feldreihenfolge wie Python (`ok, commit, dirty, checked_at, gates`; Gate: `gate, service, status, summary, fix, output, seconds`). `JSON.stringify(…, null, 2) + "\n"`. Geschrieben wird mit `writeBelow`. `seconds` wird auf 1 Nachkommastelle gerundet. `checked_at` ist Sekunden als float (`Date.now()/1000`). Tests vergleichen geparst.
3. **Test-Hook:** `checkApp` und `withRunningProduct` nehmen optional `deps?: { postgres?: PostgresDeps; which?: (name) => Promise<string|null>; now?: () => number; fetch?: typeof fetch }`.
4. **Ungültiges JSON** in `package.json` oder `package-lock.json` (auch mit BOM): kein Absturz. Gemeldet wird im Gate `lockfiles` (Zeile `"{root}/package.json is not valid JSON"` bzw. `package-lock.json`) und im Gate `web` (failed, summary `{root}/package.json is not valid JSON`, fix `fix package.json in {root}`, ohne Befehl). Das ist eine bewusste Abweichung und bekommt einen Test.
5. **`runningProduct`:** als `withRunningProduct(root, executor, policy, show, fn, opts?)`. `fn(product | null)` wird aufgerufen, das Aufräumen (Jobs in Startreihenfolge, dann Postgres) läuft im `finally`, auch wenn `fn` wirft.
6. **CI:** ein neuer Job `fullstack` in `.github/workflows/ts.yml` ist erlaubt. Er läuft auf ubuntu, als normaler Nutzer, mit uv und Node 22 bzw. 24, `postgresql` per apt falls `initdb` fehlt, und `FULLSTACK_REQUIRE_ALL=1`. Er führt `npx vitest run app-fullstack` aus. Ohne die Variable überspringt der Live-Test sich, wenn Werkzeuge fehlen.
7. **BOM:** wie Frage 4.
8. **`take_screens`:** nicht Teil dieser Karte. `waitHealthy` und `withRunningProduct` reichen.
9. **Werkzeug `app_check`:** gehört zur Forge-Web-Karte. Diese Karte liefert `checkApp`, `reportText` und `saveReport`.
10. **Env:** nur das Delta, wie in Python. Der Test belegt, dass ein gegebenes `databaseUrl` die Umgebung überschreibt.
11. **Abweichung bei `typesMatch`:** fehlte die Zieldatei vorher, wird sie danach **gelöscht**. Python legt eine leere Datei an, das macht den Baum `dirty`. Das ist eine bewusste Korrektur und bekommt einen Test. Existierte die Datei, werden die alten Bytes zurückgeschrieben.
12. **Abbruch:** `runDev` nimmt ein `AbortSignal`. Für `waitHealthy` gilt `{ timeoutMs=120000, pollMs=300, signal }`, abgefragt wird `127.0.0.1`. Status < 500 gilt als gesund, der Body wird verworfen.
13. **Zeichen:** Schnitte wie `[-3000:]` und `[-1500:]` zählen nach Codepoints. `strip`/`splitlines` kommen aus den vorhandenen `pystr`-Helfern.
14. **Tests:** `core/test/factory/app-checks-model.test.ts`, `core/test/factory/app-dev-plan.test.ts`, `local/test/app-checks.test.ts`, `local/test/app-checks-gates.test.ts`, `local/test/app-dev.test.ts`, `local/test/app-fullstack.test.ts`. Den `ScriptedExecutor` aus U40a (`local/test/support/scripted-executor.ts`) wiederverwenden und bei Bedarf erweitern (`words()`-Normalisierung, `jobLines`, `ended`). Die Postgres-Tests aus U40a werden nicht doppelt angelegt.
15. **Verify:** `cd ts && npm run gate && npx vitest run app-checks app-dev app-fullstack`.
