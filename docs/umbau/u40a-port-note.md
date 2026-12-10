# Port-Notiz U40a: Unterbau der App-Fabrik (Executor, LocalExecutor, write_below, secret_scan, postgres)

Stand: Code-Agent `main`. Ich habe nur gelesen und nichts ausgeführt. Nicht geprüft: `tests/support.py` über `ScriptedExecutor` hinaus, `runtime/landlock.py`, `tests/test_sandbox.py`, `tests/test_monitor.py`, `tests/test_live_output.py`, `tests/test_tasks_view.py` (sie nutzen `LocalExecutor` oder `stop_tree`).

## 1. Python-Quellen

| Modul | Zeilen | Öffentliche API |
| --- | --- | --- |
| `src/forge/ports.py` (nur der Executor-Teil) | 260 gesamt | `Command`, `CommandResult`, `SandboxPolicy`, `Executor`-Protocol, `JobNotFoundError(job_id, known)` |
| `src/forge/local/local_executor.py` | 323 | `LocalExecutor(root, hidden_env)` mit `run`, `job_output`, `job_stop`, `close`; `Job`; `stop_tree(proc)`; `STOP_GRACE_S=5`, `LAST_LINES=20` |
| `src/forge/runtime/shell.py` | 325 | `find_shell`, `session_argv`, `one_shot_argv`, `shell_env`, `new_process_group`, `wrap_bash`, `wrap_powershell`, `clean_output`, `decode_output`, `native_path`, `ShellSession` (`start`, `run`, `stream_until`, `close`), `split_marker`, `live_writer`, `take_text` |
| `src/forge/runtime/proc.py` | 59 | `run_argv` (Hilfsprogramme ohne Sandbox), `which`, `QUIET_ENV` |
| `src/forge/runtime/sandbox.py` | 223 | `Launch`, `launch_for`, `is_denied`, `scratch_dir` und mehr (Landlock, bwrap, Seatbelt) |
| `src/forge/runtime/nofollow.py` | 220 | `write_below`, `read_below`, `unlink_below`, `symlink_below`, `open_below`, `folder_below`, `LinkError` |
| `src/forge/runtime/secret_scan.py` | 80 | `scan_secrets(root)`, `scan_text(rel, text)`, `SecretFinding(path, line, kind)`; abhängig von `runtime/ignore.project_files` |
| `src/forge/runtime/postgres.py` | 151 | `start_postgres`, `stop_postgres`, `find_bin_dir`, `free_port`, `Postgres(bin_dir, data_dir, host, port).url`, `PostgresError(message, hint)` |

Aufrufer:
- `app_checks.py` (439): `Checker.run` ruft `executor.run` und bei `timed_out and job_id` danach `job_stop`. Dazu kommen `scan_secrets` in `secrets_gate`, `start_postgres` und `stop_postgres` in `python_gates`, und `write_below` beim Speichern des Berichts.
- `app_dev.py` (223): `executor.run(background=True)`, `job_output(since_line)`, `job_stop`, `start_postgres` und `stop_postgres`. `JobNotFoundError` wird dort abgefangen.
- `write_below` hat weitere Aufrufer: `worktree.py`, `web.py`, `repomap.py`, `files.py`, `apple_flow`, `apple_listing`, `app_flow`.
- `new_process_group` hat Aufrufer in `hook_runner.py` und `local_executor.py`.
- Forge Web: Laut `docs/umbau/app-fabrik-zuschnitt.md` nutzt die Sandbox (`procs.py`, `chats.py`, `containers/local.py`) `local_executor.stop_tree` und `new_process_group`. `app_checks` wird über das neu zu planende MCP-Werkzeug `app_check` gebraucht (UW13).
- U40b nutzt aus U40a:
  - `Executor.run`, `Executor.job_output` und `Executor.job_stop`;
  - `SandboxPolicy`;
  - `start_postgres` und `stop_postgres`;
  - `scan_secrets`;
  - `write_below`.

## 2. Verhalten im Detail

### Prozessstart (`LocalExecutor.run`)
- `run` merkt sich `last_policy`. Dann `launch = launch_for(policy)`.
- Bei `background=True` startet `_start_job`.
- Ein Skript (`script` gesetzt, `shell != "none"` und `env` leer) läuft in einer gepoolten, dauerhaften Shell (`_run_in_shell`). Alles andere läuft einmalig über `_run_once`.
- Ist `launch.mechanism != "none"` und liefert `is_denied(...)` true, wird `sandbox_denied=True` gesetzt.
- Umgebung (`shell_env`): `os.environ` ohne `hidden_env` (die Modellschlüssel von Forge), dann `QUIET_ENV` (`NO_COLOR=1`, `TERM=dumb`, `CI=1`, `PAGER=cat`, `GIT_PAGER=cat`), dann `launch.env` und `cmd.env`.
- Ausnahme: `_run_once` nutzt `run_argv`, und dort ist die Reihenfolge `os.environ` minus hidden, dann `QUIET_ENV`, dann `launch.env` und `cmd.env`. Auch `ShellSession` setzt die Umgebung einmal beim Start; deshalb schickt `run` bei gesetztem `cmd.env` nie in eine Pool-Shell.
- cwd: `Path(cmd.cwd)`. Bei Shell-Skripten setzt der Wrapper `cd -- cwd` oder `Set-Location -LiteralPath`.
- stdin ist immer zu: `DEVNULL` bei Jobs und `_run_once`, `</dev/null` in der Bash-Hülle. Die Shell selbst bekommt stdin als Pipe.
- Unterschiede der Shell-Sitzungen:
  - Bash: `bash --noprofile --norc`, Befehl wird bis NUL-Byte von stdin gelesen und mit `eval` ausgeführt. Ein NUL im Befehl wirft `ValueError`.
  - PowerShell: `-NoLogo -NoProfile -NonInteractive -ExecutionPolicy Bypass -Command -`, Befehl als Base64 eingeschleust, `POWERSHELL_INIT` setzt UTF-8 ohne BOM und PlainText.
  - Windows: Git Bash bevorzugt (`C:/Program Files/Git/bin/bash.exe`), WSL-`bash.exe` in `system32` wird abgelehnt. `FORGE_BASH` und `FORGE_POWERSHELL` überschreiben (`none` heißt: nicht installiert).
- Fehlt die Shell: `CommandResult(exit_code=127, stderr="<kind> is not installed")`. Kann das Job-Log nicht geöffnet werden: exit 126.
- Timeout:
  - `_run_once` (argv): `proc.kill()` nur auf den Hauptprozess (kein Baum). `run_argv` meldet Code -1 und `stderr="timed out after Ns"`. Der Executor setzt dann `timed_out=True`, `exit_code=None` und `stderr` wird geleert.
  - Shell-Skript: `asyncio.wait_for(stream_until, timeout)`. Der Befehl läuft weiter. Die Shell wird aus dem Pool genommen und per `_adopt` zum Hintergrund-Job (`j<n>`). Ergebnis: `timed_out=True`, `exit_code=None`, `job_id`, `pid`, `stdout` so weit gelesen.
  - Sonderfall: Beginnt das Skript (nach `lstrip`) mit `sleep`, wird der Baum beendet und kein Job angelegt.
  - Der Aufrufer (`Checker.run`) stoppt den Job selbst, wenn `timed_out and job_id`.
- Abbruch: Ein Abbruch-Signal gibt es nicht. Beendet wird nur über `job_stop` oder `close`. `close()` beendet den Baum jedes laufenden Jobs und jeder Shell mit `busy`. Die übrigen Shells werden über `shell.close()` sanft beendet (stdin zu, 5 s warten, dann `kill`).
- Job-IDs: `j{len(jobs)+1}`. Das Log liegt unter `<root>/.forge/jobs/<id>.log`, geöffnet über `open_below(O_WRONLY|O_CREAT|O_APPEND)`.
- `job_output`: Das Log wird mit `read_below` gelesen, bei `OSError` kommt eine leere Liste. Dann `clean_output(data).splitlines()`, `lines[since_line:]` mit `"\n".join`. Das Ergebnis hat `exit_code=job.exit_code` (None solange er läuft), `job_id`, `pid`, `elapsed_s`, `total_lines`.
- `job_stop`: Läuft der Job nicht mehr, ist `how="already exited"`. Sonst wird `stop_tree` ausgeführt und bis zu 5 s auf den Beobachter-Task gewartet. Das Ergebnis enthält die letzten 20 Zeilen, und `stderr` sagt, wie gestoppt wurde (`SIGTERM`, `SIGKILL`, `taskkill`, `taskkill /F`, `already exited`). Eine unbekannte ID wirft `JobNotFoundError(id, sorted(known))`.

### Ausgabe
- Puffer: Ein Limit oder eine Kappung gibt es im Executor nicht. `run_argv` sammelt per `communicate()` alles im Speicher. `ShellSession` hält `_buffer` und `parts` ohne Obergrenze. Das Kappen (Tail, Spill nach `.forge`) macht die Werkzeugschicht (in dieser Karte nicht enthalten, ungeprüft). Der Checker nimmt nur die letzten `OUTPUT_TAIL` Zeichen.
- Kodierung: UTF-8 mit `errors="replace"`. `decode_output` erkennt BOMs (UTF-8, UTF-16 LE und BE), weil Windows PowerShell 5.1 stderr als UTF-16 mit BOM umleitet. `clean_output` entfernt ANSI (`\x1b\[[0-9;?]*[A-Za-z]|\x1b[=>]`) und ersetzt `\r\n` durch `\n`.
- Live-Ausgabe: `on_output` bekommt nur bei Shell-Skripten Text. `live_writer` nutzt einen inkrementellen UTF-8-Decoder, damit Mehrbyte-Zeichen nicht zerreißen, und entfernt ANSI.
- stderr der Shell geht in eine Temp-Datei `forge-<nonce>.err` im `scratch_dir()` und wird danach mit `take_text` gelesen und gelöscht. Der Prozess wird mit `stderr=STDOUT` gestartet (die Shell selbst).
- Sentinel `\n__FORGE_<nonce>__ <exit> <cwd>\n`. `split_marker` hält den Anfang eines noch ankommenden Markers zurück.
- Das Ergebnis eines Shell-Skripts trägt `cwd`. `native_path` wandelt unter Windows `/c/Users/x` nach `C:/Users/x` um.
- Bei PowerShell wird zusätzlich `strip("\n")` angewendet, bei Bash entfällt nur das Newline vor dem Sentinel.

### Prozessbaum beenden (`stop_tree`)
- Wenn `proc.returncode is not None`: `"already exited"`.
- Windows:
  - `taskkill /PID <pid> /T` über `run_argv`, dann bis zu 5 s warten (Rückgabe `"taskkill"`).
  - Sonst `taskkill /PID <pid> /T /F`, wieder 5 s warten (`"taskkill /F"`).
- POSIX: `os.killpg(pid, SIGTERM)`, `ProcessLookupError` wird unterdrückt, 5 s warten (`"SIGTERM"`). Sonst `SIGKILL` an die Gruppe, noch einmal 5 s warten (`"SIGKILL"`).
- Die Gruppe entsteht beim Start durch `new_process_group()`: POSIX `start_new_session=True` (setsid, pgid gleich pid), Windows `creationflags=CREATE_NEW_PROCESS_GROUP`.
- `taskkill` ohne `/F` sendet nur `WM_CLOSE`; Konsolenprozesse ohne Fenster beenden sich so oft nicht, deshalb folgt `/F`.
- `new_process_group` ist in `ShellSession.start`, `_start_job` und `hook_runner` gesetzt, aber **nicht** in `run_argv` (Hilfsprogramme, `_run_once`).

### Rückgabetypen
- `Command`: `argv | null`, `script | null`, `shell` in `bash|powershell|none` (Standard `none`), `cwd`, `timeout_s=120`, `env={}`.
- `CommandResult`: `exit_code: int|null`, `stdout`, `stderr`, `timed_out=false`, `sandbox_denied=false`, `job_id`, `cwd`, `pid`, `elapsed_s`, `total_lines`.
- `SandboxPolicy`: `mode` (`read-only|workspace-write|full-access`, Standard `workspace-write`), `writable_roots=[]`, `network=false`.
- Diese Typen und das `Executor`-Interface gibt es in TS schon (siehe 3).

### `write_below` (nofollow)
- Signatur: `write_below(base, path, data, *, append=False, executable=None)`.
- Pfadprüfung (`_parts`): Für `base` und `base.resolve()` wird `folder.relative_to(...)` versucht. `..` in den Teilen führt zum Verwerfen. Sonst `LinkError(EXDEV, "<folder> is outside <base>")`. Die Prüfung ist rein lexikalisch (kein realpath des Ziels).
- POSIX-Weg (`POSIX = hasattr(os, "O_NOFOLLOW")` und `open, mkdir, rename, unlink, stat, symlink` unterstützen `dir_fd`):
  - `os.open(base, O_RDONLY|O_DIRECTORY)`, dann jeden Ordnerteil mit `os.open(name, O_RDONLY|O_DIRECTORY|O_NOFOLLOW, dir_fd=parent)` öffnen und das Eltern-fd schließen.
  - Bei `FileNotFoundError` und `create=True`: `os.mkdir(name, dir_fd=parent)`, `FileExistsError` unterdrückt (Race), danach erneut öffnen.
  - Fehler mit `errno` in {`ELOOP`, `ENOTDIR`, `EMLINK`} werden zu `LinkError`.
  - Die letzte Datei wird mit `os.open(name, flags|O_NOFOLLOW|O_BINARY, mode, dir_fd=folder)` geöffnet.
- Schreiben:
  - Anhängen: `O_WRONLY|O_CREAT|O_APPEND`, ein `write`, kein Temp.
  - Ersetzen: Temp `.<name>.forge-<8hex>.tmp` mit `O_WRONLY|O_CREAT|O_EXCL`. Der Modus einer bestehenden regulären Datei bleibt erhalten (`_mode_of` per `lstat`, bei Symlink oder Nicht-Datei `None`, dann Standardmodus des neuen fd). `fchmod`, wenn vorhanden. `executable=True` setzt zu jedem gesetzten Lesebit das zugehörige Ausführbit (`mode | (mode & 0o444) >> 2`), `False` löscht `0o111`. Danach `os.replace(temp, name, src_dir_fd, dst_dir_fd)`, bei `OSError` wird das Temp gelöscht und der Fehler weitergegeben.
- Windows-Weg (`folder is None`):
  - `_check_parts`: Für jeden Teil `is_symlink()` oder `is_junction()` führt zu `LinkError(ELOOP)`. Fehlende Ordner werden mit `mkdir(exist_ok=True)` angelegt. Das ist nur "best effort" und hat ein Zeitfenster (TOCTOU).
  - Die Datei: `path.is_symlink()` führt zu `LinkError`, sonst `os.open(path, flags|O_BINARY)`. `fchmod` fehlt, deshalb keine Modusbehandlung.
- Weitere Funktionen:
  - `read_below`: `FileNotFoundError` bei fehlender Datei, `LinkError` bei Link.
  - `unlink_below`: löscht den Link selbst, fehlende Datei ist kein Fehler.
  - `symlink_below`: `unlink_below`, dann `symlink`. Wo Links nicht gehen (Windows ohne Recht), wird eine Datei mit dem Ziel als Text geschrieben (wie git).
  - `open_below`: gibt das fd zurück, Ordner werden bei `O_CREAT` angelegt.

### `secret_scan`
- Eingabe: `project_files(root, hidden=True)`: in einem Git-Repo `git ls-files --cached --others --exclude-standard -z` (nur reguläre Dateien), sonst ein Walk mit eingebauten Ausnahmen (`.git`, `node_modules`, `.venv`, `venv`, `__pycache__`, `dist`, `build`, `.forge`, `.mypy_cache`, `.pytest_cache`). Sortiert. Das hängt an `runtime/gitops.run_git` und `ignore.py` (U19, nicht in U40a).
- Pro Datei: `rel = as_posix`. Dateiname-Treffer (Zeile 0):
  - `^\.env(\..+)?$` → "an environment file"
  - `\.(pem|p8|p12|pfx|key)$` → "a key or certificate file"
  - `^id_(rsa|ecdsa|ed25519)$` → "an SSH private key"
  - Ausnahme `^\.env\.(example|sample|template)$` (SAFE_FILES).
- Inhalt wird übersprungen bei Lockfiles (`uv.lock`, `package-lock.json`, `poetry.lock`, `yarn.lock`) und bei Größe über `MAX_BYTES=1_000_000`. Binär oder nicht lesbar (`UnicodeDecodeError`, `OSError`, strikt UTF-8) bedeutet: nur der Name zählt.
- Inhaltsmuster (pro Zeile; ein Befund pro Zeile **und** Art, über `splitlines`, ab Zeile 1):
  - `-----BEGIN (?:[A-Z]+ )?PRIVATE KEY-----` → "a private key"
  - `AKIA[0-9A-Z]{16}` mit Wortgrenzen (`(?<![A-Za-z0-9])...(?![A-Za-z0-9])`) → "an AWS access key"
  - `[sr]k_live_[0-9A-Za-z]{16,}` → "a Stripe live key"
  - `sk_test_...{16,}` → "a Stripe test key"
  - `whsec_...{20,}` → "a Stripe webhook secret"
  - `gh[pousr]_[A-Za-z0-9]{36,}` und `github_pat_[A-Za-z0-9_]{50,}` → "a GitHub token"
  - `xox[abprs]-[A-Za-z0-9-]{10,}` → "a Slack token"
  - `AIza[0-9A-Za-z_-]{35}` → "a Google API key"
  - `sk-ant-[A-Za-z0-9_-]{20,}` → "an Anthropic API key"
  - `(?<![A-Za-z0-9-])sk-(?:proj-)?[A-Za-z0-9_-]{40,}` → "an OpenAI API key"
  - `(?i)(?:postgres(?:ql)?|mysql|mongodb(?:\+srv)?)://[^:/\s]+:[^@\s]{6,}@(?!localhost|127\.0\.0\.1|db[:/]|postgres[:/])` → "a database URL with a password"
- Ausgabe: `SecretFinding(path, line, kind)`, nie das Geheimnis selbst. Reihenfolge: je Datei erst Namens-, dann Inhaltstreffer, Dateien sortiert. `app_checks` formatiert `path[:line]: kind`.
- `scan_text` ist rein (kein I/O). Die Python-Regexe sind für JS portierbar, einziger Unterschied: das Inline-Flag `(?i)` muss zum `i`-Flag werden.

### Postgres (`runtime/postgres.py`)
- Konstanten: `USER="forge"`, `DATABASE="app"`, `START_TIMEOUT_S=60`.
- `find_bin_dir`: zuerst `which("initdb")`, sonst Glob-Suche in `SEARCH` (`/usr/lib/postgresql/*/bin`, `/usr/pgsql-*/bin`, `/opt/homebrew/opt/postgresql@*/bin`, `/usr/local/opt/postgresql@*/bin`, `/Applications/Postgres.app/Contents/Versions/*/bin`, `C:/Program Files/PostgreSQL/*/bin`). Sortierung absteigend nach den Zahlen im Ordnernamen (`_version_key`); der erste Treffer mit `initdb[.exe]` gewinnt.
- Fehlt `initdb`: `PostgresError("PostgreSQL is not installed (no initdb found)", hint=...)`.
- Als root unter POSIX (`geteuid()==0`): `PostgresError("PostgreSQL refuses to run as root", hint=...)`.
- Datenordner: `mkdtemp("forge-pg-", dir=scratch_dir())`, Daten in `<folder>/data`. Das ist der einzige Ort, an dem sandboxierte Befehle Unix-Sockets erreichen dürfen. Das Log liegt in `<folder>/postgres.log`.
- Host und Port: POSIX Unix-Socket im Ordner (`host=<folder>`, Port 5432, nur Socketdatei-Name), Windows `127.0.0.1` mit `free_port()` (bind auf `127.0.0.1:0`, Port lesen, schließen).
- `url`: bei Host mit `/` `postgresql://forge@/app?host=<host>&port=<port>`, sonst `postgresql://forge@127.0.0.1:<port>/app`.
- Befehle (alle als `Command(argv, cwd=<folder>, timeout_s=60)` über `executor.run(cmd, policy)`, Fehler bei `exit_code != 0` als `PostgresError("<step> failed: <letzte 1500 Zeichen von stderr oder stdout>", hint="fix what it says, or pass --database-url with a throwaway database")`):
  1. `initdb -D <data> -U forge --auth=trust -E UTF8 --no-sync`
  2. `pg_ctl -D <data> -l <log> -o "<options>" -w start`. Optionen POSIX: `-k <folder> -c listen_addresses='' -p <port> -c fsync=off`; Windows: `-c listen_addresses=127.0.0.1 -p <port> -c fsync=off`. Die einfachen Anführungszeichen um `''` bleiben im `-o`-Wert, weil pg_ctl ihn durch eine Shell reicht.
  3. `createdb -h <host> -p <port> -U forge app`
- Warten: `-w` in `pg_ctl start` (standardmäßig bis 60 s), sonst nichts; kein eigenes Polling.
- Stoppen: `pg_ctl -D <data> -m immediate stop` (Timeout 60 s, Fehler ignoriert), dann `rmtree(folder, ignore_errors=True)` im `finally`. Bei Startfehler wird der Ordner ebenfalls entfernt.
- Die Programme heißen unter Windows `*.exe` (`_exe`).

## 3. Wohin in TS

Stand von `ts/` (U10): `ts/packages/core` (Modelle und Port-Typen), `ts/packages/local` (existiert, nur Platzhalter `LOCAL_PACKAGE`/`packageChain`, `dependencies: @forge/core`, `references: ../core`) und `ts/packages/cli`. Es gibt bereits:
- in `core/src/models/ports.ts`: die zod-Schemas `Command`, `CommandResult`, `SandboxPolicy` (Snake-case-Felder wie Python);
- in `core/src/models/errors.ts`: `JobNotFoundError(jobId, known)`;
- in `core/src/models/port-interfaces.ts`: das Interface `Executor { run(cmd, policy, background?, onOutput?), jobOutput(jobId, sinceLine?), jobStop(jobId) }`.

Der `Executor`-Port muss also **nicht** neu entstehen; U40a ergänzt nur, was fehlt.

Architekturverbot (`core/test/architecture.test.ts`): `@forge/core/src` darf `node:child_process`, `child_process`, `node:sqlite`, `ink`, `react`, `@forge/local` und `@forge/cli` nicht laden. `@forge/local` darf `@forge/cli` nicht laden. Der Test liest die Quelltexte per Regex; er erfasst auch `require`, `import()`, `createRequire` und `getBuiltinModule`.

Zuordnung:

| Teil | Paket |
| --- | --- |
| `Executor`, `Command`, `CommandResult`, `SandboxPolicy`, `JobNotFoundError` | `@forge/core` (vorhanden) |
| `scan_text`-Muster, `SecretFinding`, Dateinamen-Regeln (rein, ohne I/O) | `@forge/core` (neu, `secrets/secret-scan.ts`) |
| `PostgresError`, Typ `Postgres`, `url`-Bildung, Argumentlisten (reine Funktionen `initdbArgv` und andere) | `@forge/core` (rein) |
| `scanSecrets(root)` (Dateien lesen), `projectFiles` | `@forge/local` (braucht `fs`, `git`) |
| `LocalExecutor`, `stopTree`, `newProcessGroup`, Shell-Sitzungen | `@forge/local` (`child_process`) |
| `writeBelow` und Verwandte | `@forge/local` (braucht `fs.open` mit Flags, `node:fs`) |
| `startPostgres`, `stopPostgres`, `findBinDir`, `freePort` (`node:net`) | `@forge/local` (nutzt nur das `Executor`-Interface, aber `fs`, `net`, `os`) |

Hinweis: `ts.yml` führt `npm run gate` auf ubuntu, macos und windows aus. Die Konformität auf 3 OS ist damit schon CI-Realität; es genügt, die Tests in `packages/local/test/` abzulegen (`vitest.config.ts` nimmt `packages/*/test/**/*.test.ts`).

## 4. Python-Tests und Zuordnung

| Python | TS-Ziel | Plattformabhängig |
| --- | --- | --- |
| `tests/conformance/test_executor_conformance.py` (4 Tests: Ausgabe und Exit-Code, Hintergrund-Job mit Ausgabe und Stopp samt `JobNotFoundError("j999")`, langer Befehl wird Job, `on_output` bei laufendem Befehl). Fixture `params=["local"]`, Shell `bash` falls vorhanden, sonst PowerShell | `local/test/executor.conformance.test.ts` (als Funktion `executorConformance(factory)`, damit weitere Executor-Implementierungen sie aufrufen) | `sleep 30` nur bei Bash (`skipif SHELL != "bash"`) |
| `tests/test_nofollow.py` (7 Tests) | `local/test/nofollow.test.ts` | Modus und Ausführbit nur POSIX (`posix_only`); Symlink-Tests übersprungen auf Windows (`can_symlink`) |
| `tests/test_shell.py` (u. a. `test_stop_a_running_job`, `test_stopping_a_job_stops_its_children`, `test_timeout_moves_command_to_background`, `test_sleep_is_killed_instead_of_backgrounded`) | nur die Teile für `stop_tree`/Jobs. Der Rest gehört zu U21, das entfällt | Kind-Prozess-Test nur POSIX (`posix_only`, nutzt `ps`); `is_running` ignoriert Zombies. PowerShell-Tests brauchen `pwsh`; `test_robocopy_exit_one_is_ok` nur Windows |
| `tests/test_ports.py` | nur Port-Modell-Defaults. Die sind in U10 schon gedeckt | keine |
| `tests/test_app_checks.py`: `test_secret_patterns`, `test_example_env_files_are_fine`, `test_a_committed_secret_fails` | `core/test/secret-scan.test.ts` (rein) und `local/test/secret-scan.test.ts` (Dateien) | keine |
| `tests/test_app_dev.py`: `test_postgres_starts_with_a_socket_only_and_is_removed`, `test_postgres_failures_say_what_to_do`, `test_postgres_refuses_root`, `test_the_newest_installed_postgres_is_found` | `local/test/postgres.test.ts` | Socket-Test nur POSIX (`skipif win32`); Root-Test nur POSIX; `_exe`-Name unter Windows |
| `tests/support.py::ScriptedExecutor` | `local/test/support/scripted-executor.ts` (Hilfsklasse für Postgres-Tests und später U40b) | Windows-Namen (`.exe`, `.cmd`) beim Programmnamen |

Die vier Postgres-Tests laufen in Python gegen ein `fake_postgres` (ein Ordner, der Executor führt nichts aus): `find_bin_dir` und `geteuid` werden per `monkeypatch` ersetzt. In TS braucht das Injektion: `startPostgres(executor, policy, deps?)` mit `deps = { findBinDir, geteuid, tmpRoot }`.

## 5. Fallstricke in Node

- **`spawn` und Prozessgruppen:**
  - POSIX: `spawn(cmd, args, { detached: true })` ruft `setsid()` auf (neue Sitzung und Gruppe, pgid = pid). Beenden mit `process.kill(-pid, "SIGTERM")` (negative pid = Gruppe), später `"SIGKILL"`. `ESRCH` abfangen. `child.unref()` nur, wenn der Kindprozess den Eltern überleben darf (hier nicht!), sonst hält ein detached Kind die Event-Loop nicht, bleibt aber nach dem Exit des Elternprozesses am Leben.
  - Windows: `detached: true` bedeutet eine neue Konsole (`DETACHED_PROCESS`) und **keine** Prozessgruppe wie Pythons `CREATE_NEW_PROCESS_GROUP`. Node kennt `CREATE_NEW_PROCESS_GROUP` nicht. Ohne `/T` stirbt nur der Hauptprozess. Das Beenden muss `taskkill /PID <pid> /T` und danach `/F` nutzen; `process.kill` ruft unter Windows nur `TerminateProcess` auf den einen Prozess auf. Für Windows `windowsHide: true` setzen (sonst blitzende Fenster), aber **nicht** `detached`, wenn man die Konsolenbindung braucht (Strg+C-Signale).
  - `proc.pid` kann `undefined` sein, wenn `spawn` fehlschlägt (`error`-Ereignis, z. B. `ENOENT`). Das Python-Äquivalent ist ein Ausnahmefall: `create_subprocess_exec` wirft sofort. In Node muss `error` und `spawn` abgewartet werden, bevor `pid` benutzt wird.
  - `.cmd`/`.bat` (npm) lassen sich unter Windows ab Node 22 ohne `shell: true` nicht mehr starten (`EINVAL`, CVE-2024-27980). `Checker.run` löst das in Python mit `shutil.which`; in TS braucht es eine `which`-Funktion und entweder `shell: true` (mit sauberem Quoting) oder den Aufruf über `cmd.exe /d /s /c`. Das ist die größte plattformspezifische Falle für U40b.
- **`AbortSignal`:** Python kennt kein Abbruch-Signal im Port. Vorschlag: Das `Executor`-Interface bleibt unverändert (U10-kompatibel); `LocalExecutor.run` nimmt intern einen optionalen Parameter. `spawn({ signal })` sendet bei Abbruch nur SIGTERM an den **Hauptprozess**, nicht an die Gruppe. Daher `signal.addEventListener("abort", () => stopTree(...))` selbst verdrahten und `spawn` ohne `signal` starten.
- **Timeout:** `spawn({ timeout })` tötet ebenfalls nur den Hauptprozess. Timer selbst führen und bei Ablauf `stopTree`. Beim argv-Pfad hat Python **nur** `kill()` (kein Baum); TS sollte hier bewusst entscheiden (Vorschlag unten).
- **Ausgabe als Stream mit Kappung:**
  - Python sammelt unbegrenzt. In Node besser `stdout.on("data")` mit `StringDecoder("utf8")` (verhindert zerrissene Mehrbyte-Zeichen; `StringDecoder` ersetzt kaputte Bytes mit U+FFFD, wie `errors="replace"`). `setEncoding("utf8")` am Stream leistet das Gleiche.
  - Die Marker-Logik (`split_marker`, Sentinel) arbeitet auf Bytes; in Node mit `Buffer`.
  - Backpressure: Wird der Stream nicht gelesen, blockiert das Kind (Pipe voll). `data`-Handler immer anhängen oder `stdio: "ignore"`.
  - Für Job-Logs: `stdio: ["ignore", fd, fd]` mit einem von `openBelow` gelieferten fd, damit das Kind direkt in die Datei schreibt (wie Python `stdout=log`). Das fd danach im Elternprozess schließen.
  - Ein Limit empfehle ich (zum Beispiel 10 MiB, Rest verwerfen, Kennzeichnung), sonst läuft der Speicher voll; Python hat es nicht. Das wäre eine Abweichung vom Verhalten, also als Frage (Abschnitt 7).
- **Exit-Code:** `close`-Ereignis (nicht `exit`) abwarten, sonst fehlt Ausgabe. Bei Signaltod ist `code === null` und `signal` gesetzt; Python meldet `-SIGNUM`. Entscheiden, was `exit_code` dann wird (Vorschlag: `128 + n`? Python gibt negative Zahl: `-15`; zum Gleichziehen negative Signalnummer via `os.constants.signals`).
- **`fs.open` und `O_NOFOLLOW`:**
  - `fs.constants.O_NOFOLLOW` und `O_DIRECTORY` sind unter Windows `undefined`. Mit `?? 0` abfangen, wie Python mit `getattr`.
  - **Node hat kein `openat`/`dir_fd`.** Das ist der größte Unterschied: Pythons relatives Öffnen Teil für Teil ist in Node nicht direkt möglich. Optionen: (a) pro Teil `fs.open(absPath, O_RDONLY|O_DIRECTORY|O_NOFOLLOW)` mit **absolutem** Pfad (jede Stufe wird ohne Link-Folgen geöffnet, aber der Pfad wird bei jedem Schritt neu aufgelöst, also Race zwischen den Stufen); (b) über `/proc/self/fd/<fd>/name` (nur Linux) oder `/dev/fd/<fd>/name` (macOS) einen fd-relativen Zugriff nachbauen. Die Stufe (b) gibt echte Race-Festigkeit auf Linux. Empfehlung in Abschnitt 7.
  - `fs.mkdir` hat kein `dir_fd`; `mkdir` auf absolutem Pfad plus anschließendes `open` mit `O_NOFOLLOW|O_DIRECTORY` prüft nachträglich (genau wie Python den Ordner nach `mkdir` neu öffnet).
  - `fs.rename`, `fs.unlink`, `fs.lstat` ebenfalls nur mit Pfad. Ein Austausch des Zielordners gegen einen Link zwischen Öffnen und `rename` ist möglich, wenn nur absolute Pfade genutzt werden.
  - Fehlercodes: Node liefert `ELOOP` (Linux, macOS beim Öffnen eines Links mit `O_NOFOLLOW`), `ENOTDIR` bei `O_DIRECTORY` auf einen Link (Linux gibt `ENOTDIR`, macOS `ELOOP`), `EMLINK` (BSD). Die Menge {ELOOP, ENOTDIR, EMLINK} aus Python gilt auch hier.
  - `O_EXCL|O_CREAT` für das Temp. Datei-Modus: `fs.fchmod` (nicht unter Windows sinnvoll). Auf Windows ignoriert Node `mode` weitgehend.
  - Windows: Junctions erkennt `lstat().isSymbolicLink()` **nicht** immer; Python hat `is_junction()` (ab 3.12). In Node: `fs.lstat` meldet Junctions als Symlinks (seit libuv 1.x ja, aber zu prüfen); sicherer ist zusätzlich `realpath(parent) === parent` zu vergleichen.
- **realpath-Prüfungen:** Python prüft lexikalisch gegen `base` und `base.resolve()`. In Node `fs.realpathSync.native` für `base` verwenden (löst auf macOS `/var` → `/private/var` und auf Windows Kurznamen `RUNNER~1` auf). Die Tests müssen daher `tmpdir` vor dem Vergleich auflösen (`realpath`).
- **Windows-Pfade:** `path.relative` ist unter Windows nicht groß-/kleinschreibungsbewusst; `forceConsistentCasing` in tsconfig betrifft nur Importe. Für den Vergleich `path.win32`-Regeln und `toLowerCase` auf dem Laufwerksbuchstaben beachten.
- **Race-Conditions:**
  - `mkdir`-Wettlauf: `EEXIST` unterdrücken, dann öffnen (wie Python).
  - Temp-Datei und `rename`: `rename` ist auf POSIX atomar, auf Windows ersetzt `fs.rename` bestehende Dateien (MoveFileEx mit REPLACE_EXISTING), schlägt aber mit `EPERM`/`EBUSY` fehl, wenn die Zieldatei offen ist (Virenscanner, Indexer). Empfehlung: kurzer Wiederholungsversuch (3 Versuche) nur unter Windows.
  - Nach `close`/Stopp: `job.task`-Äquivalent (Promise) abwarten, bevor das Log gelesen wird.
  - Mehrere gleichzeitige `write_below` auf dieselbe Datei in Node: asynchrone Schreiber können sich verschränken; die Python-Version ist synchron und wird per `to_thread` aufgerufen. In TS besser eine Funktion pro Aufruf, aber die API synchron (`fs.*Sync`) oder je Pfad serialisiert anbieten (Vorschlag unten).
  - `free_port()`: Zwischen Freigabe und Start von Postgres kann ein anderer Prozess den Port nehmen (gleiches Fenster wie in Python).
  - Zombies: `process.kill(pid, 0)` sagt auch bei Zombies "lebt"; der Python-Test `is_running` filtert per `ps -o stat=`. Gleiches in TS.
- **Node-Version:** Lokal läuft hier Node 22.23.5, `engines` verlangt `>=24`. Pfade und Flags (`fs.constants`, `path.win32`, `process.getBuiltinModule`) sind in beiden gleich; `fs.Dir`/`glob` (`fs.promises.glob`, experimentell in 22, stabil ab 24) nicht für `find_bin_dir` voraussetzen, besser eine kleine eigene Glob-Funktion (Muster haben nur `*` als ganzes Pfadstück).

## 6. Vorschlag: Dateien (je höchstens 500 Zeilen) und Tests

`@forge/core` (rein, ohne Node-I/O):
- `ts/packages/core/src/secrets/secret-scan.ts` (ca. 110): `SecretFinding`, `SECRET_FILES`, `SAFE_FILES`, `PATTERNS`, `scanText`, `secretFileFindings(rel, name)`, `MAX_BYTES`, `LOCKFILES`.
- `ts/packages/core/src/runtime/postgres-plan.ts` (ca. 120): `PostgresError`, `Postgres`-Typ, `postgresUrl`, `initdbArgv`, `pgCtlStartArgv`, `createdbArgv`, `pgCtlStopArgv`, `versionKey`, Konstanten. Reine Funktionen, die bin-Pfad und Plattform als Argumente bekommen.
- Anpassung: `ts/packages/core/src/index.ts` (Exporte) und gegebenenfalls `models/index.ts`.

`@forge/local` (alles mit I/O):
- `ts/packages/local/src/runtime/nofollow.ts` (ca. 300): `writeBelow`, `readBelow`, `unlinkBelow`, `symlinkBelow`, `openBelow`, `LinkError`, Pfadteile (`parts`), POSIX-Weg, Windows-Weg.
- `ts/packages/local/src/runtime/process-tree.ts` (ca. 150): `newProcessGroup(platform)` (liefert die spawn-Optionen), `stopTree(child, deps)` mit `taskkill`/`killpg`, `exitedWithin`.
- `ts/packages/local/src/runtime/shell.ts` (ca. 400): `findShell`, `sessionArgv`, `oneShotArgv`, `shellEnv`, `wrapBash`, `wrapPowershell`, `cleanOutput`, `decodeOutput`, `nativePath`, `ShellSession`. Das ist U21; für U40a nur der Teil, den `LocalExecutor` braucht. Vorschlag: U40a liefert zunächst nur argv-Ausführung und Hintergrund-Jobs, Shell-Sitzungen folgen später (siehe Frage 1).
- `ts/packages/local/src/executor/local-executor.ts` (ca. 350): `LocalExecutor`, `Job`, `run`, `jobOutput`, `jobStop`, `close`.
- `ts/packages/local/src/runtime/postgres.ts` (ca. 150): `findBinDir`, `freePort`, `startPostgres`, `stopPostgres` (nutzt `postgres-plan.ts` aus core).
- `ts/packages/local/src/runtime/secret-scan.ts` (ca. 60): `scanSecrets(root)` mit Dateiliste (Git oder Walk), Größenprüfung, UTF-8-Strenge (`new TextDecoder("utf-8", { fatal: true })`).
- `ts/packages/local/src/runtime/project-files.ts` (ca. 80): Git-Liste und Walk aus `ignore.py`, nur was `scanSecrets` braucht (bis U19 es liefert).
- `ts/packages/local/src/index.ts`: Exporte (Platzhalter `LOCAL_PACKAGE` bleibt).

Tests (Vitest, `packages/*/test/**/*.test.ts`; passt zu `vitest run executor nofollow secret-scan postgres`):
- `ts/packages/local/test/executor.test.ts`: Konformität (`executorConformance`) gegen `LocalExecutor`, dazu Prozessbaum-Test (Kind mit `sleep 60 &`, POSIX; unter Windows ein `cmd /c start /b ...`-Pendant oder Kind-`node`), Job-Log-Seitenweise, `JobNotFoundError`, `taskkill`-Pfad per Dependency-Injection für `run_argv`.
- `ts/packages/local/test/nofollow.test.ts`: die 7 Python-Fälle, Race-Test (parallele `mkdir`), Windows-Junction (`mklink /J`, übersprungen ohne Recht).
- `ts/packages/core/test/secret-scan.test.ts` und `ts/packages/local/test/secret-scan.test.ts`.
- `ts/packages/local/test/postgres.test.ts` mit `ScriptedExecutor`.
- Der Architekturtest (`core/test/architecture.test.ts`) bleibt unverändert grün, weil `core` kein `node:fs`-Verbot hat, aber auch nichts aus `node:child_process` braucht; Vorsicht: `node:net` (`freePort`) und `node:fs` gehören nach `local`.
- Konformitätslauf auf 3 OS: kein neuer CI-Job nötig, da `ts.yml` die Matrix (`ubuntu`, `macos`, `windows`) für `npm run gate` schon fährt. Die Windows-PowerShell-Matrix (`windows-shells` in `ci.yml`) betrifft nur Shell-Sitzungen (U21).

## 7. Offene Fragen (mit Vorschlag)

1. **Wie viel Shell-Sitzung gehört in U40a?** U21 (Shell, `LocalExecutor`) entfällt laut UMBAU, die Zuschnitt-Notiz verlangt aber `LocalExecutor`. Die Python-`LocalExecutor` ist ohne `ShellSession` nicht vollständig (`script`/`shell`). Vorschlag: U40a liefert argv-Ausführung, Hintergrund-Jobs (auch mit `script` über einen Einmal-Aufruf `bash -c`/`pwsh -Command`) und Prozessbaum; **keine** dauerhaften Sitzungen, kein Pool, kein Sentinel, kein Wechsel in den Hintergrund nach Timeout. `U40b` braucht nur argv (`uv`, `npm`, `alembic`, `pg_ctl`). `cwd` nach dem Befehl und `on_output` für Shell-Skripte entfallen damit. Bestätigung nötig.
2. **Sandbox (`Launch`, Landlock, bwrap, Seatbelt):** Gehört nicht in U40a. Vorschlag: `LocalExecutor` führt `policy` nur als Parameter mit, startet immer ohne Sandbox und meldet `sandbox_denied=false`; Hartes Verhalten (`full-access`) gilt in der Sandbox-Umgebung von Forge Web ohnehin. `scratch_dir()` wird als kleine Funktion (`mkdtemp` in `os.tmpdir()`, Aufräumen bei `process.on("exit")`) mitgebracht.
3. **Ausgabelimit:** Python hat keines. Vorschlag: im `LocalExecutor` eine Obergrenze von 8 MiB je Strom, danach verwerfen und `"[output truncated]"` anhängen; Test dafür. Alternativ gar kein Limit (1:1 wie Python). Entscheidung nötig.
4. **Prozessbaum bei Timeout im argv-Pfad:** Python tötet nur den Hauptprozess. Vorschlag: In TS den ganzen Baum beenden (`detached` auf POSIX, `taskkill /T /F` auf Windows), weil `npm`/`uv` Kinder starten und sonst Waisen bleiben. Das ist eine Verhaltensverbesserung, die ich als "bewusste Abweichung" im Test festhalten würde.
5. **`nofollow` ohne `openat`:** Node hat kein `dir_fd`. Vorschlag: Linux über `/proc/self/fd/<fd>/<name>` (fd-relativ, echte Race-Festigkeit), macOS über `/dev/fd/<fd>/<name>` (funktioniert nicht für alle Operationen, deshalb dort Absolutpfade mit `O_NOFOLLOW|O_DIRECTORY` je Stufe plus Nachprüfung per `fstat`/`realpath`), Windows wie Python (Teile prüfen, best effort). Das Verhalten (Fehler `LinkError`, Ergebnisse) bleibt gleich; nur die Race-Eigenschaft ist auf macOS und Windows schwächer. Alternative: ein natives Addon, das ich nicht empfehle.
6. **Synchron oder asynchron?** Python-`write_below` ist synchron und läuft per `to_thread`. Vorschlag: `writeBelow` als `async` mit `fs.promises`, ohne Vorgabe zur Serialisierung (die Aufrufer bekommen "atomar ersetzen" über `rename`); `append` über `O_APPEND` mit einem `write`.
7. **Exit-Code bei Signaltod:** Python liefert negative Nummern (zum Beispiel -15). Vorschlag: `-signalNumber` (über `os.constants.signals`) und `null` nur bei "läuft noch", damit `exit_code` ein `int` bleibt wie im Schema.
8. **`project_files` und `run_git` (U19):** `scan_secrets` hängt daran. Vorschlag: eine kleine private Implementierung in `local` (`git ls-files -z` mit `execFile`, Rückfall auf Walk mit denselben Ausnahmen), damit U40a nicht auf U19 wartet; später durch die U19-Variante ersetzen. Die Git-Aufrufe schalten in Python Filter-Treiber ab (`run_git`); das müsste in der kleinen Variante nachgebaut werden (`-c core.fsmonitor=false` und Ähnliches; ungeprüft, welche Optionen `run_git` setzt).
9. **Paketzuschnitt:** Zuschnitt-Dokument Frage 8 (`core` oder neues Paket). Vorschlag: bei `core` (rein) und `local` (I/O) bleiben, wie im Architekturtest vorgegeben; kein neues Paket in U40a.
10. **`.cmd`-Programme unter Windows:** Vorschlag: `LocalExecutor` löst argv[0] nicht selbst auf; `Checker.run` (U40b) macht `which`. Dazu bringt U40a eine kleine `which` (PATH und PATHEXT) und einen `spawnArgv`-Helfer, der `.cmd`/`.bat` über `cmd.exe /d /s /c` mit gequotetem Argument startet.
11. **Test-Postgres:** Ein echter `initdb`/`pg_ctl`-Lauf ist in Python nur im `fullstack`-Marker (nicht geprüft, wo genau). Vorschlag für U40a: nur Tests mit `ScriptedExecutor` (wie Python); ein optionaler Live-Test, der bei fehlendem `initdb` übersprungen wird.

## Entscheidungen des Orchestrators (2026-12-10)

1. **Umfang LocalExecutor:**
   - Enthalten: argv-Ausführung, Hintergrund-Jobs (Log unter `<root>/.forge/jobs/<id>.log`, `jobOutput`, `jobStop`, `close`) und `script` als Einmal-Aufruf (`bash --noprofile --norc -c` bzw. `pwsh`/`powershell -NoLogo -NoProfile -NonInteractive -Command`).
   - Nicht enthalten: dauerhafte Sitzungen, Pool, Sentinel, `cwd` nach dem Befehl, Übergabe in den Hintergrund nach einem Timeout.
   - Läuft ein Befehl im Vordergrund in den Timeout, wird der ganze Baum beendet: `timed_out=true`, `exit_code=null`, kein Job.
   - `on_output` bekommt die Ausgabe gestreamt (stdout), für argv und Skripte.
   - Die Konformitätstests in Python, die auf der Übergabe in den Hintergrund beruhen, werden angepasst oder mit Begründung ausgelassen.
2. **Sandbox:** Die Policy wird angenommen, aber es wird ohne Sandbox gestartet; `sandbox_denied=false`. Das steht im Doc-Kommentar. Forge Web isoliert ohnehin selbst.
3. **Ausgabelimit:** 8 MiB je Strom. Danach wird verworfen und einmal `\n[output truncated]` angehängt. Das ist eine bewusste Abweichung und bekommt einen Test.
4. **Prozessbaum:** Bei Timeout, `jobStop` und `close` wird immer der ganze Baum beendet. POSIX: `detached` plus `process.kill(-pid)`, erst SIGTERM, nach 5 s SIGKILL. Windows: `taskkill /T`, dann `/T /F`. Das ist eine bewusste Abweichung im argv-Pfad.
5. **nofollow ohne openat:**
   - Linux: fd-relativ über `/proc/self/fd/<fd>/<name>`.
   - macOS und Windows: jede Stufe mit absolutem Pfad und `O_NOFOLLOW|O_DIRECTORY` (Windows wie Python: Teile per `lstat`/Junction prüfen), danach per `fstat`/`realpath` nachprüfen.
   - Die schwächere Race-Festigkeit auf macOS und Windows wird im Modul dokumentiert und unter Decisions eingetragen.
   - Fehlerverhalten (`LinkError` mit `ELOOP`/`EXDEV`, Texte) wie in Python.
6. **async:** `writeBelow` und die anderen Funktionen sind async (`fs.promises`).
7. **Signaltod:** `exit_code = -signalnummer` (über `os.constants.signals`); `null` nur bei Timeout und solange ein Job läuft.
8. **project_files:** Es gibt eine kleine private Version in `@forge/local`: `git ls-files --cached --others --exclude-standard -z` per `execFile`, mit denselben `-c`-Optionen wie Pythons `run_git` (nachsehen). Sonst ein Walk mit denselben Ausnahmen.
9. **Pakete:** Was rein ist, kommt nach `@forge/core` (`secrets/secret-scan.ts`, `runtime/postgres-plan.ts`), alles mit I/O nach `@forge/local`. Es gibt kein neues Paket und keine neuen npm-Pakete.
10. **Windows `.cmd`:** U40a bringt `which` (PATH, PATHEXT) und einen Spawn-Helfer mit. Dieser startet `.cmd`/`.bat` über `cmd.exe /d /s /c` mit korrektem Quoting.
11. **Postgres:**
    - Es gibt Tests mit `ScriptedExecutor` (Hilfsklasse unter `packages/local/test/support/`) und Injektion von `findBinDir`, `geteuid` und `tmpRoot`.
    - Dazu kommt ein Live-Test, der ohne `initdb` übersprungen wird (`it.skipIf`, Grund im Namen). Ein Skip auf Plattformen, denen ein Werkzeug fehlt, ist erlaubt. Ein Test darf aber nie übersprungen werden, damit etwas grün wird.
12. **Tests auf 3 OS:** Plattformabhängige Tests verwenden `it.skipIf(process.platform …)` mit Grund, wie die Python-Marker. Jedes Feature hat mindestens einen Test, der auf allen drei OS läuft. Ein CI-Job kommt nicht dazu (`ts.yml` hat die Matrix schon).
13. **Sicherheitsprüfung:** Wegen nofollow bekommt U40a zusätzlich zum Code-Review eine Sicherheitsprüfung.

## Nachtrag des Orchestrators nach der Testportierung (2026-12-10)

14. **argv[0] lässt sich nicht starten** (`ENOENT`, `EACCES`): Python wirft hier eine Ausnahme. TS gibt einen Wert zurück, wie es die Regel „erwartbare Fehler sind Werte“ verlangt: `exit_code: 127` und `stderr: "cannot start <argv0>: <code>"`, der Pfad ohne Umgebung. Bei einem Hintergrund-Job ist es dasselbe Ergebnis, und es wird kein Job angelegt.
15. **`scanSecrets` und Symlinks:** Symlinks werden nicht verfolgt. Eine Datei, die ein Symlink ist, wird nur über ihren Namen geprüft, der Inhalt nicht. Das ist eine bewusste Abweichung, weil ein Link nach außen sonst fremde Dateien lesen würde.
16. **Ersetzendes `writeBelow` auf einen Symlink als Ziel:** wie in Python. Der Link selbst wird durch die neue Datei ersetzt, das Linkziel bleibt unberührt, und es gibt keinen Fehler.

## Prüfung, Runde 1 (2026-12-13)

Behoben, die Tests kamen zuerst:
1. Prozessbaum: Kinder, die SIGTERM ignorieren, werden nach Ablauf der Frist per SIGKILL der Gruppe beendet. Das gilt auch, wenn der Leader schon fort ist. `close()` beendet auch die Gruppen von Jobs, die schon zu Ende sind.
2. Eine Ausnahme beim Start (E2BIG, NUL) wird zu Exit 127 `cannot start …`. Lange Skripte (über 100 KiB, unter Windows über 8 KiB) laufen über eine Temp-Datei im Scratch-Ordner.
3. Job-IDs werden synchron reserviert.
4. Der Logname enthält eine Nonce je Executor, die IDs bleiben j1, j2.
5. Postgres: Nach einem Startversuch wird bei einem Fehler immer zuerst `pg_ctl stop` aufgerufen.
6. DATABASE_URL hat linearen Aufwand: Der Ausdruck verankert am `@`, der Rest steht im Lookbehind. Die vorgeschlagene atomare Form war ebenfalls quadratisch.
8. EPERM gilt beim Signal an eine Gruppe wie ESRCH. Der Timeout-Stopp hat ein `.catch`.
9. git wird über den absoluten Pfad aus `which` gestartet, mit 60 s Timeout.
10. `cmdExe()` nimmt SystemRoot aus `process.env`. `x.cmd.` und `x.cmd ` sind nicht startbar.
11. Der modulweite Scratch-Zustand ist ersetzt durch `Scratch(root?)` und die Option `scratchRoot`.

Bewusste Abweichungen, nicht behoben:
- Der Secret-Scan weicht von Python bei ſ, \x1f, ﻿ und bei einem abschließenden \n im Dateinamen ab.
- In Live-Ausgaben können ANSI-Sequenzen getrennt werden.
- `jobOutput` liest das Log ohne Grenze, wie in Python.
