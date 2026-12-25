# Port-Notiz UW06: Host-Worker II (Go), Runner mit gVisor

Stand: Branch claude/elegant-tesla-h2iugo, UW05 fertig. Nur gelesen, nichts geändert.
Python liegt unter `forge-web/packages/hostworker/src/forge_hostworker/` (kurz `PY/`). Die Tests liegen unter `forge-web/tests/` (nicht im Paket).

## 0. Kurzbefund

- Es gibt 17 `JobKind`s (`go/wire/host/types.go`). Drei davon sind Blob-Aufträge und in UW05 fertig (`BlobStore`, nicht im Runner). Der Runner braucht also 14 Arten: check, backup, migrate, release, rollback, stop, start, logs, archive, restore_drill, delete, domains, android, sql.
- Es gibt keinen Python-Test, der echtes Docker oder runsc für den Host-Worker braucht. Der CI-Job „docker isolation" (`pytest -m docker`) läuft nur `test_docker_driver.py`, `test_app_projects.py` und `test_install_scripts.py`. Das sind die Projekt-Sandboxen des Servers. Alle Runner-Tests nutzen `tests/docker_standin.py::FakeDocker`.
- Die UW05-Schnittstelle `Docker.Run(ctx, args...)` kennt weder `timeout` noch `out=<Datei>` (Python hat beides). Das braucht eine Erweiterung, siehe 6 und 8.
- Das Go-Interface `Runner.Run(ctx, job, source, values)` liefert Fehler als `error`. Python macht aus `HostError` ein `JobResult` mit `hint`. Der Go-Runner muss das selbst tun, sonst geht der Hint verloren.

## 1. Python-Module

| Datei | Zeilen | Öffentliche API (Kern) |
|---|---|---|
| `runner.py` | 497 | `HostRunner(docker, data_dir, user, health, health_timeout_s=120, on_change, owner)`: `run`, `dispatch`, `usage`, `prepare`, `database_url`, `backup`, `release`, `rollback`, `stop`, `containers`, `stop_release`, `drop_release`, `remove`, `state/save`, `saved_plan/keep_plan`. Dazu `run_args`, `network(app,env)` = `forge-<app>-<env>`, `service_container` = `forge-<app>-<env>-<svc>-r<n>`, `http_health`, `default_user`, `AppState{live,previous}`. |
| `docker.py` | 147 | `DockerCli`, `DockerResult.tail()` (letzte 20 000 Zeichen von out+err), `HostError(msg, hint)`, `hardened(user)`, `require_runsc`, `uses_userns`, `mapped_id`, `container_owner`. |
| `build.py` | 104 | `unpack`, `file_digest`, `hand_over`, `build_args`, `build_release`, `SourceError`. |
| `checks.py` | 98 | `Check(docker, root, user, owner).run(plan, source)`, `with_dev_builds`, `step_args`. |
| `postgres.py` | 171 | `container()`, `password()`, `run_args`, `ensure_database`, `wait_ready`, `throwaway_database`, `dump_database`. |
| `storage.py` | 38 | `files_volume`, `files_mount`, `ensure_files`. |
| `agent_sql.py` | 98 | `refusal`, `run_sql`, `SETUP` (SQL-Text). |
| `backup.py` | 173 | `make_archive`, `pack_files`, `restore_drill`, `count_files`, `restored`, `outgoing`, `backup_key`, `archive_job`, `drill_job`. |
| `lifecycle.py` | 86 | `start_live`, `live_logs`, `delete_app`, `set_domains`, `saved_domains` (Letzteres liest der Edge, UW07). |
| `migrate.py` | 61 | `migrate_args`, `migrate_release`. |
| `android.py` | 105 | `android_args`, `take_bundle`, `android_job`, `bundle_path`. |
| `screens.py` | 19 | `png_size`, `encoded` (Screenshots; gehört zu `android_device`, nicht zu UW06). |
| `doctor.py` | 194 | Docker-Teil: `docker_checks`, `worker_check`, `sandbox_check`. Der Rest (Firewall, Caddy) gehört zu UW07, `data_checks` ist in Go schon da. |
| `metrics.py` | 113 | In UW05 als `Meter` fertig. Das Sperren von `role in (check, build, migrate)` bleibt wie dort. |
| `cli.py` | 309 | `serve()`: `require_runsc`, dann `container_owner(docker, user, is_root())`, dann `HostRunner(...)`. |

### Ablauf aller Aufträge

`run()` ruft zuerst `require_runsc` auf, bei **jedem** Auftrag, also `docker info --format {{json .Runtimes}}` (60 s). Dann kommt `dispatch`. Danach melden `HostError` und `SourceError` ein `JobResult(ok=False, error, hint)`. Bei `ok` und kind in (release, rollback, stop, start, delete, domains) ruft der Runner `on_change` auf (Edge lädt neu, UW07). `seconds` wird auf eine Nachkommastelle gerundet. Fehlt bei check/migrate/release Plan oder Quelle: `the <kind> job came without its plan or source`.

Fallstrick: Pythons Ende von `dispatch` ist `return await self.stop(...)`. Ein `sql`-Auftrag ohne `sql`-Feld oder eine unbekannte Art **stoppt also die App**. In Go bitte ein ausdrückliches `switch` mit `default` als Fehler. Das gilt auch für Blob-Arten im Runner. Außerdem prüft `payloadFits` in Go nicht, ob `sql` gesetzt ist.

| Art | Ablauf (genaue Befehle) |
|---|---|
| **release** | (1) `prepare`: Hash der Quelle (SHA-256) mit `plans/<n>.built` vergleichen, bei Treffer überspringen. Sonst Marker löschen, `releases/<n>` löschen, `unpack`, bei `owner` `hand_over`, `ensure_build_network`, `build_release`. Marker schreiben. Build-Fehler: `JobResult(ok=False, release=live, log_tail=out.tail(), error="the build of <svc> failed")`. (2) `database_url`: `ensure_network`, dann bei `plan.database` `ensure_database`. (3) `ensure_files`. (4) `start_release`, je Dienst der Reihe nach: `docker rm -f <name>`, Env-Datei schreiben, `docker run` (`run_args`), `docker inspect -f '{{(index .NetworkSettings.Networks "<net>").IPAddress}}' <name>`, dann HTTP GET `http://<ip>:<port><health>` jede Sekunde bis `<500`, Frist 120 s, 5 s je Anfrage. (5) Ist ein Dienst nicht gesund: alle `docker rm -f`, Ergebnis `ok=False, release=live, rolled_back=(live is not None), error="<a, b> did not get healthy; the release was removed", log_tail=` (je Dienst `--- name\n` plus `docker logs --tail 100`, 4000 Zeichen, gesamt höchstens 20 000). (6) Sonst `keep_plan` (`plans/<n>.json`) und `switch`: das alte live `docker stop`, `previous=live`, `live=n`, `state.json` speichern, das noch ältere `previous` entfernen (`rm -f` plus Ordner, `.json` und `.built` löschen). Ergebnis `ok, release, services[{name,container,healthy}]`. |
| **check** | `ensure_build_network`. In `<data>/checks/<token6>/` entpacken und `hand_over`. `build_release` mit `check_build` statt `build` (`with_dev_builds`). Dann `docker network create --internal --label forge.app=<a> forge-check-<token>`. Bei `plan.database` `throwaway_database` (`forge-check-<token>-db`). Dann je Dienst `migrate` (nur mit DB-URL) und `test`, je ein `docker run --rm` (`step_args`, 1800 s). `CheckState(name="<svc>: migrations\|tests", ok, detail=tail[-1500:])`. `log_tail` ist `--- <svc>: <label>\n<tail[-6000:]>` verbunden, die letzten 20 000. `error="failed: a, b"`. Immer im `finally`: `rm -f` der DB, `network rm`, Ordner löschen. |
| **backup** | `dump_database(..., tag=f"r{live}")`. `docker container inspect -f {{.State.Running}}`, `start` falls nötig, `wait_ready`. Danach `docker exec <db> pg_dump -U app -d app -Fc` (3600 s) mit stdout in `apps/<a>-<e>/backups/<unix>-r<live>.dump` (0600). Bei Fehler Datei löschen und HostError `pg_dump failed: <tail 500>`. Die neuesten 5 `*.dump` bleiben (`sorted(glob)[:-5]`, also nach Dateiname sortiert). Ergebnis `ok, release=live`. Ohne DB: HostError `the app has no database on this host yet`, hint `nothing to back up`. |
| **migrate** | `prepare` (derselbe Build, danach nutzt `release` ihn), `ensure_network`, `database_url`. Je Dienst mit `migrate` und DB-URL: Env-Datei, dann `docker run --rm` (`migrate_args`, 1800 s). `log_tail` ist `--- <svc>\n<tail[-8000:]>`. Fehler: `the migrations of <svc> failed`. |
| **rollback** | Der gespeicherte Plan von `previous` wird gelesen. Fehlt `live` oder der Plan: `there is no previous release`. Je Dienst `docker start <name>` und `healthy`. Nicht alle gesund: `stop_release(previous)`, `ok=False, release=live, services, error="the previous release did not get healthy; the live one stays"`. Sonst `stop_release(live)`, `live,previous = previous,live`, `rolled_back=True`. |
| **stop** | `docker ps -q --filter label=forge.app=<a> --filter label=forge.env=<e>`, dann `docker stop <ids>`. Die DB trägt kein `forge.env`-Label, bleibt also laufen. |
| **start** | `containers(live)` mit `docker ps -a --format {{.Names}}` und den Filtern forge.app, forge.env, forge.release. Dann `docker start <names>`. Fehler: `the app has no live release on this host` oder `the app could not start` mit `log_tail`. |
| **logs** | Je Container `docker logs --tail 200 <name>`, `--- <name>\n<tail[-6000:]>`, gesamt die letzten 20 000. `ok = bool(names)`. |
| **archive** | Siehe 4. |
| **restore_drill** | Siehe 4. |
| **delete** | `docker ps -a -q --filter forge.app --filter forge.env`, dann `docker rm -f <ids> forge-<a>-<e>-db`. Danach `network rm forge-<a>-<e>`, `volume rm -f forge-<a>-<e>-files forge-<a>-<e>-db-data`, den ganzen Ordner `apps/<a>-<e>` löschen (inklusive `db.json` und `backups/`). Nachprüfung per `ps -a -q` und `volume inspect`. Bleibt etwas: `parts of the app could not be removed`. |
| **domains** | Schreibt nur `apps/<a>-<e>/domains.json` (sortiert, Menge, JSON-Liste). Kein Docker. Der Edge (UW07) liest es mit `saved_domains`. Pythons Ordner wird mit `mkdir parents` angelegt (Standard-umask). |
| **android** | `<data>/android/<id>/` entpacken. Prüft `android/gradlew`, sonst `the product has no Android app (android/gradlew)`, hint `make one with \`forge app new --android\``. `hand_over`, `ensure_build_network`. Dann `docker run --rm`, 3600 s, `-e HOME=/tmp -e GRADLE_USER_HOME=/tmp/gradle`, Image aus `job.android.image`, Befehl `./gradlew --no-daemon -PversionCode=N -PversionName=S testReleaseUnitTest bundleRelease`. `take_bundle` kopiert `app/build/outputs/bundle/release/app-release.aab` nach `<data>/outgoing/<id>.aab`, wenn jede Stufe des Pfads eine echte Datei und kein Link ist (`O_NOFOLLOW`, `S_ISREG`). `finally` löscht das Arbeitsverzeichnis. `CheckState("android", detail="<n> bytes")`. |
| **sql** | Siehe 3. |

### Docker-Argumente

Die Vorlage ist `hardened(user)`: `--runtime=runsc --cap-drop ALL --security-opt no-new-privileges --user <uid:gid>`.

Dienst (`run_args`):
```
run -d --name <n> <hardened> --read-only --tmpfs /tmp:rw,size=256m --restart unless-stopped
 --network forge-<a>-<e> --memory <mb>m --cpus <c> --pids-limit <p> --env-file <f>
 -v <release>/<root>:/app:ro -w /app        (static: -v <release>/<root>/<output>:/srv:ro)
 [-v forge-<a>-<e>-files:/data]             (nur wenn storage_gb>0 und nicht static)
 --label forge.app= / forge.env= / forge.release= / forge.service= / forge.port= / forge.route=
 <image> <command...>
```

Build (`build_args`):
```
run --rm <hardened> --read-only --tmpfs /tmp:rw,exec,size=1024m --network <plan.build_image_network, Standard forge-build>
 --memory 2048m --cpus 2 --pids-limit 1024 -v <folder>:/app (schreibbar) -w /app -e HOME=/tmp
 --label forge.app=<a> --label forge.role=build <image> <build...>
```
Kein `--env-file`, kein Geheimnis, kein App-Netz. Die Zeitgrenze ist 1800 s.

| Art | Abweichung von der Build-Vorlage |
|---|---|
| migrate | Dienstlimits aus dem Plan, `--tmpfs /tmp:rw,size=256m`, App-Netz, `--env-file`, `:ro`-Mount, Label `forge.role=migrate`. |
| check-Schritt | `--tmpfs /tmp:rw,exec,size=1024m`, `--tmpfs /data:rw,size=256m`, Netz `forge-check-<t>`, 2048m, 2 CPUs, 1024 PIDs, Mount schreibbar, **alle Env-Werte als `-e K=V` in argv** (inklusive der Wegwerf-DB-URL), Label `forge.role=check`. |
| android | `--tmpfs /tmp:rw,exec,size=4096m`, 6g, 4 CPUs, 4096 PIDs, Netz `forge-build`, Label `forge.role=android`. |

Netze:
- `forge-build`: `network create --driver bridge --subnet 10.89.0.0/24 forge-build`, nur wenn `inspect` fehlschlägt.
- `forge-<a>-<e>`: `network create --driver bridge --label forge.app=<a> <name>`.
- check und drill: `--internal`.

Env eines Dienstes: `{**service.env, PORT, PATH=/app/.venv/bin:/usr/local/sbin:…, HOME=/tmp}`, dazu `DATABASE_URL`, dazu die Geheimnisse, die in `service.secrets` stehen und in `values` vorkommen. Fehlt ein Geheimnis, wird es still ausgelassen.

## 2. gVisor und Docker-Sicherheit

**Flags**
- `--runtime=runsc` steht in jedem Container, auch in den Hilfscontainern (`ensure_files`, `pack_files`, Postgres).
- `--cap-drop ALL` steht überall. Die Ausnahmen sind Postgres mit `CHOWN, DAC_OVERRIDE, FOWNER, SETGID, SETUID`, und `ensure_files` mit nur `CHOWN` und `--user 0:0 --network none`.
- `--security-opt no-new-privileges` und `--read-only` stehen überall, nur bei `ensure_files` fehlt `--read-only`. `pack_files` läuft mit `--network none` und dem Volume `:ro`.
- Die Benutzer-ID ist `default_user()`: `1000:1000` unter root, sonst uid:gid des Workers. Postgres setzt kein `--user` (das Image startet als root und wechselt zu `postgres`).
- Zusätzlich gelten die Daemon-Einstellungen aus `deploy/host/daemon.json`: `runtimes.runsc`, `userns-remap: default`, `default-address-pools 10.88.0.0/16`, `bip 10.87.0.1/24`, `no-new-privileges`, `live-restore`, `log-driver local` (10m×3). Die Firewall (`firewall.py`) ist UW07.

**Preflight-Texte** (`docker.py`)

| Prüfung | Text und Hint |
|---|---|
| `docker info` schlägt fehl | `Docker does not answer: <tail[-300:]>`, hint `start Docker, and add the worker's user to the docker group` |
| `runsc` nicht in `.Runtimes` | `gVisor (runsc) is not a Docker runtime on this host`, hint ``install gVisor and register it (`sudo runsc install`, then restart Docker); see docs/EINRICHTUNG.md §11`` |
| userns und nicht root | `Docker remaps users (userns-remap), so the worker must run as root`, hint `start it with deploy/host/forge-host-worker.service` |
| keine subuid/subgid-Zeile für `dockremap` | `/etc/subuid or /etc/subgid has no range for dockremap`, hint `set "userns-remap": "default" in /etc/docker/daemon.json and restart Docker` |

`uses_userns` prüft `docker info --format {{json .SecurityOptions}}` auf den Text `name=userns`. `mapped_id(id, subids)` gibt `start+id` zurück, wenn `id < count`. Test: `mapped_id(1000)==232072` in `test_host_edge.py:401`.

**Doctor-Teil**, Reihenfolge und Namen:
1. `gVisor`: ok `Docker has the runsc runtime`. Schlägt das fehl, kommt nur diese eine Prüfung zurück.
2. `user namespaces`: ok `containers run in their own user namespace`, sonst FAIL `Docker runs without userns-remap`, fix `set "userns-remap": "default" in daemon.json (docs/EINRICHTUNG.md §11)`.
3. `worker user`: FAIL `Docker remaps users, but the worker does not run as root`, fix `run the worker as root (deploy/host/forge-host-worker.service)`.
4. `sandbox`: `run --rm <hardened 1000:1000> --read-only --network none --pids-limit 64 --memory 64m mirror.gcr.io/library/busybox:1.37 true` (300 s). Texte `a hardened gVisor container starts` und `a hardened gVisor container does not start: <tail[-300:]>`, fix `see Docker's log (journalctl -u docker) and docs/EINRICHTUNG.md §11`.
5. `build network`: `network inspect forge-build -f {{(index .IPAM.Config 0).Subnet}}` muss `10.89.0.0/24` sein. Texte `forge-build is 10.89.0.0/24` und `the network forge-build is missing or has another subnet`, fix `docker network create --subnet 10.89.0.0/24 forge-build`.

**Wo es dokumentiert ist**
- `docs/SECURITY.md` Abschnitt „Containers" (Z. 112) beschreibt nur die Projekt-Sandbox des Servers und sagt „gVisor … when installed". Der Host-Worker steht dort nicht.
- Den Host-Worker beschreibt `docs/EINRICHTUNG.md` §11.4 (Z. 786 ff.: runsc, userns, Adressbereich) und die Service-Datei (läuft als root, `NoNewPrivileges`, `ProtectSystem=strict`, `ReadWritePaths=/var/lib/forge-host …`).
- SEC-W6 steht in `PROGRESS.md` Z. 106 (Commit a353809) und in `SECURITY.md` Z. 182 bis 198 („The agent on Forge's servers (W54)"). `PROGRESS.md` Z. 377 hält fest, dass die App-Rolle `app` weiter Superuser ist (Restrisiko, unverändert zu portieren).
- Die Beschreibung der Rechte bleibt unverändert. UW06 ist 🔒: Die Go-Flags müssen die Python-Flags **buchstäblich** wiederholen. Die Tests prüfen `call[call.index("--cap-drop")+1] == "ALL"` und ähnliches.

Lücken, die ein Reviewer sehen soll:
- `build_image_network` kommt vom Server und darf laut Regex `host`, `bridge` oder `none` heißen. Python vertraut dem. Vorschlag in 8.
- `service.root` und `output` haben keine Prüfung auf `:`, `,` und Steuerzeichen. Sie landen in `-v <src>:/app:ro`.
- Env-Datei-Werte: `f"{k}={v}\n"` ohne Prüfung. Ein Wert mit `\n` fügt eine zusätzliche Variable ein.
- Beim Timeout tötet Python nur den `docker`-Client. Container ohne `--name` (Build, Check, Migrate, Android) laufen weiter. In Go benennen und per `rm -f` aufräumen.

## 3. Postgres pro App

- **Container** `forge-<a>-<e>-db`, Image `postgres:16`. Argumente:
  ```
  run -d --name <n> --runtime=runsc --cap-drop ALL [--cap-add CHOWN|DAC_OVERRIDE|FOWNER|SETGID|SETUID]
   --security-opt no-new-privileges --restart unless-stopped --network <App-Netz> --memory <plan.limits.memory_mb>m
   --pids-limit 256 --read-only --tmpfs /tmp --tmpfs /var/run/postgresql -v <n>-data:/var/lib/postgresql/data
   --env-file <f> --label forge.app=<a> --label forge.role=database postgres:16
  ```
  Es gibt kein `forge.env`-Label und kein `--cpus`. Daraus folgt: `stop` lässt die DB laufen, `metrics.Owner` erkennt sie am Namen (UW05 macht das schon), `delete` entfernt sie ausdrücklich.
- **Rollen und Passwort.** Es gibt einen Superuser `app` und die Datenbank `app`. Das Passwort ist `secrets.token_urlsafe(24)`. Es steht **im Klartext, unversiegelt** in `apps/<a>-<e>/db.json` als `{"password": …}` (Datei 0600 per `touch(mode=0o600)`, das Verzeichnis mit Standard-umask, nicht atomar). Das ist ein Lese-prüfen-schreiben-Rennen. Als `DATABASE_URL` geht es `postgresql://app:<pw>@forge-<a>-<e>-db:5432/app` ohne `sslmode` in die Env-Dateien der Dienste und in die Migrationen. Dort steht es nur kurz, die Env-Datei wird nach `docker run` gelöscht. Es steht aber in der Container-Konfiguration (`docker inspect`). Versiegelt wird nur über die Forge-Web-Geheimnisse (`BACKUP_KEY`).
- **Start.** `ensure_database`: Existiert der Container nicht, wird eine Env-Datei `<ordner>/db-<hex4>.env` (0600) mit `POSTGRES_USER=app`, `POSTGRES_DB=app`, `POSTGRES_PASSWORD=<pw>` geschrieben und nach `docker run` gelöscht. Läuft er nicht: `docker start`. Danach `wait_ready`: `docker exec <n> pg_isready -U app -d app` jede Sekunde, höchstens 90 s, sonst HostError `the database did not get ready`, hint ``see `docker logs <n>` ``.
- **Wegwerf-DB** (check und drill): Name `forge-check-<t>-db` oder `forge-drill-<t>-db`, Passwort `token_urlsafe(16)`, `--tmpfs /var/lib/postgresql/data`, 512 MB, optionale `mounts` (drill: `<work>/db.dump:/restore/db.dump:ro`). Der Fehlertext lautet `the check's database could not start: <tail 500>`, hint `see the Docker daemon's log`.
- **Migrationen** laufen im Dienst-Image als `docker run --rm` (siehe 1) mit `DATABASE_URL`. Das alte Release läuft währenddessen weiter. Vorher macht der Server einen `backup`-Auftrag.
- **agent_sql** (`run_sql`), Ablauf:
  1. `refusal()`: Beginnt der Text (nach `lstrip`) mit `\`, kommt `psql's own commands (a leading backslash) are not run; send SQL`. Nur bei `write=False`: `a read is one statement (no ';' before its end); send one query at a time` (`;` irgendwo im Rumpf, auch in Strings), und `a read starts with SELECT, WITH, TABLE, VALUES, EXPLAIN or SHOW; writes need write`. Das erste Wort wird nach dem Entfernen von Leerraum, `--`-Kommentaren, `/*…*/` und `(` genommen.
  2. `docker container inspect -f {{.State.Running}}` muss `true` liefern, sonst `the app has no running database in this environment`.
  3. Einrichtung: `docker exec -e PGOPTIONS=-c client_min_messages=warning <db> psql -U app -d app -X -q -v ON_ERROR_STOP=1 -c <SETUP>` (60 s). Fehler: `the agent's database roles could not be set up: <tail 500>`.
  4. Abfrage: `docker exec -e PGOPTIONS="-c statement_timeout=<s*1000>[ -c default_transaction_read_only=on bei Lesen]" <db> psql -U forge_reader|forge_writer -d app -X -v ON_ERROR_STOP=1 --csv -c <query>`, Frist `timeout_s+15`.
  5. `JobResult(ok=code==0, log_tail=(out+"\n"+err)[:19000], error="" if ok else "the query failed")`. Hier schneidet Python den **Anfang** ab, nicht das Ende.
- **SETUP** ist ein `DO`-Block. Er legt beide Rollen an (`LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS INHERIT CONNECTION LIMIT 4 PASSWORD NULL`), macht `ALTER ROLE … RESET ALL`, entzieht alle Mitgliedschaften außer `pg_read_all_data` (Reader) beziehungsweise `pg_read_all_data` und `pg_write_all_data` (Writer) und vergibt diese. Die Rollen haben kein Passwort und kommen über den Unix-Socket per `docker exec` herein. Von außen kann sich niemand anmelden, solange die `pg_hba.conf` des offiziellen Images `scram-sha-256` für TCP vorgibt (im Repo nicht geprüft). Der Text gehört wörtlich in die Go-Datei. `test_sec_app_sql.py` prüft einzelne Stücke daraus.

## 4. Sicherung und Wiederherstellung

- **Schlüssel:** Ein 32-Byte-Schlüssel kommt als versiegeltes Geheimnis `BACKUP_KEY` (Base64, `validate=True`). Ist er kein gültiges Base64 oder nicht 32 Byte lang: HostError `the job came without the app's backup key`, hint `ask Forge Web again`. Die Auftragsarten `release`, `archive` und `restore_drill` holen Geheimnisse (`WITH_SECRETS`).
- **archive** (`archive_job`): Der gespeicherte Plan der Live-Release liefert das Image des ersten Dienstes. Fehlt er: `the app has no live release on this host`. Das Arbeitsverzeichnis ist `<data>/archives/<job.id>/`.
  1. `container inspect` (sonst `the app has no database on this host`, hint `nothing to back up`), `wait_ready`.
  2. `docker exec <db> pg_dump -U app -d app -Fc` (3600 s) mit stdout nach `db.dump`.
  3. `pack_files`: Gibt es das Volume `forge-<a>-<e>-files` nicht, entsteht ein leeres Tar. Sonst `docker run --rm --runtime=runsc --cap-drop ALL --network none --security-opt no-new-privileges -v <vol>:/data:ro <image> tar -C /data -cf - .` mit stdout nach `files.tar`.
  4. Beides in `backup.tar` (Einträge `db.dump`, `files.tar`), dann `encrypt_file` → `backup.fbk` (FBK1).
  5. Klartexte (`db.dump`, `files.tar`, `backup.tar`) werden sofort gelöscht, das `.fbk` wird per `replace` nach `<data>/outgoing/<id>.fbk` verschoben, das Arbeitsverzeichnis fällt im `finally` weg.
  6. `CheckState("archive", detail="<n> bytes")`.
  - Hochgeladen wird in `job.go` (UW05, `uploads` für Archive und Android, nur bei `ok`, die Datei wird danach immer gelöscht).
  - Die Dateimodi sind nicht gesetzt (nur die Datei im Arbeitsverzeichnis folgt der Standard-umask). `<data>` ist 0700 (`StateDirectoryMode`).
- **FBK1** in Go: `crypto.EncryptFile(key, src, dst)` und `DecryptFile`. Sie schreiben über `.<name>.<digits>.part` (0600, `Sync`, `Rename`, `syncDir`). `crypto.RemoveStaleParts(dir)` löscht übrig gebliebene `.part`-Dateien. Man ruft es nur auf, solange niemand in `dir` schreibt. Vorschlag: beim Start von `run` für `<data>/outgoing`, `<data>/archives/*` und `<data>/drills/*` (die letzten beiden sind komplett wegzuwerfen, siehe 8). `RemoveBlobParts` gibt es für Blobs schon.
- **restore_drill** (`restore_drill`): Arbeitsverzeichnis `<data>/drills/<id>/`. `decrypt_file` → `backup.tar`. Ein Fehler wird zu `JobResult(ok=False, error=str(BackupError))`. Prüft, ob `db.dump` im Tar ist, sonst `the backup holds no database`. `db.dump` wird ausgepackt, `files.tar` als Strom gezählt. Dann:
  - `network create --internal --label forge.app=<a> forge-drill-<t>`,
  - Wegwerf-DB `forge-drill-<t>-db` mit dem Mount `…/db.dump:/restore/db.dump:ro`,
  - `docker exec <db> pg_restore --no-owner -U app -d app /restore/db.dump` (3600 s), Fehler: `pg_restore failed`,
  - `docker exec <db> psql -U app -d app -tAc "select count(*) from information_schema.tables where table_schema = 'public'"`,
  - `CheckState("restore", ok, detail="<n> tables, <k> entries of files")`.
  - Im `finally`: `rm -f <db>`, `network rm`, Arbeitsverzeichnis löschen.
- **Aufbewahrung:**
  - Auf dem Host bleiben nur die Dumps vor Migrationen (5 Stück, `backups/`).
  - Die `.fbk`-Dateien sind nach dem Upload weg.
  - Die Aufbewahrung der Sicherungen (`keep_backups`) und den Zeitplan (`drill_every_days`) regelt der Server in `hosting/ops.py` (nicht im Worker, nicht Teil von UW06).
- Der Rest in der Praxis: Das Wegwerf-DB-Image ist `postgres:16` und muss lokal vorhanden sein, die Netze der Wegwerf-Container sind `--internal`.

## 5. Python-Tests und Zuordnung

| Datei | Wohin in Go | Echtes Docker? |
|---|---|---|
| `test_hostworker.py` Z. 34 bis 180 (release, Builds, Rollback, Rotation, Netz, DB, ohne gVisor, Quellen) und 307 bis 405 (check, backup, migrate, Files, Pin der Images) | `runner_*_test.go` mit Fake-Docker | nein |
| `test_hostworker.py` Z. 182 bis 305 (Pläne, versiegelt, Client, CLI) | in UW05 schon portiert | nein |
| `test_host_ops.py` Z. 66 bis 180 (FBK1, archive, drill) | `backup_test.go`. Die Teile ab Z. 181 (Server, Zeitplan) gehören nicht zu UW06 | nein |
| `test_sec_app_sql.py` (4 Tests, parametrisiert) | `agentsql_test.go` | nein |
| `test_host_edge.py` Z. 343 bis 410 (Doctor, userns, `mapped_id`) | `dockerchecks_test.go` | nein |
| `test_android_build.py` Z. 88 bis 140 | `android_test.go` | nein |
| `test_domains.py` Runner-Teil, `test_hosting_gdpr.py` (delete) | `lifecycle_test.go` | nein |
| `test_doctor.py` | gehört nicht dazu (Doctor des Servers) | — |

- Der CI-Job „docker isolation" läuft den Host-Worker gar nicht. Es gibt also nichts umzuziehen.
- Fake-Docker in Go (`Docker`-Interface aus UW05): Der Stand-in aus `tests/docker_standin.py` lässt sich fast 1:1 als `fakeDocker` mit einer `Run`-Methode nachbauen, die nach `args[0]` verzweigt (`do_info`, `do_network`, `do_run`, `do_ps`, `do_inspect`, `do_stats`, `do_system`, `do_volume`, `do_exec`, `do_rm`, `do_start`, `do_stop`). Dazu kommen Aufrufliste, Fehler-Schalter (`fail`, `failing`) und Env-Dateien, die im `run` gelesen werden. Alles, was oben „nein" heißt, lässt sich damit prüfen. Das Gesundheitsprüfen läuft über eine Funktion `Health func(url, timeout) bool` (wie `health=` in Python).
- Was ein Fake nicht kann (optional, mit Build-Tag oder `FORGE_TEST_DOCKER=1`): echtes `runsc`, `userns-remap`, `tar`-Mount-Rechte, echtes Postgres (`pg_restore`, die SETUP-Rollen), und das Töten von Containern bei Timeouts. Vorschlag: eine kleine Datei `docker_integration_test.go` mit `//go:build docker`, die `DockerCLI` gegen ein lokales `busybox` prüft (ohne `--runtime=runsc`, denn der CI-Runner hat kein runsc) und einen eigenen CI-Job. Der Nutzen ist klein, die Pflicht nicht groß.

## 6. Go-Fallstricke

- **`os/exec`.**
  - `exec.CommandContext` plus `cmd.SysProcAttr{Setpgid: true}` und `cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }` und `WaitDelay` (zum Beispiel 5 s), damit Pipes freigegeben werden. Das braucht `_unix.go` und `_other.go` (wie `disk_linux.go` und `disk_other.go`), sonst bricht der Cross-Build für Windows.
  - `stdin = nil` (entspricht `/dev/null`).
  - Ein `docker`-Aufruf mit Frist: `context.WithTimeout` je Aufruf. Läuft sie ab, gibt Go `DockerResult{Code: 124, Err: "docker <args[0]> took longer than <n>s"}` zurück (wie Python). Bricht dagegen der **Eltern**-Kontext ab (Auftragsfrist, Beenden), kommt `ctx.Err()` zurück, damit `job.go`s `timedOut` greift.
  - Container laufen weiter, wenn man den Client tötet. Alle Wegwerf-Container (`--rm`) müssen ein `--name forge-<rolle>-<token>` bekommen und beim Abbruch mit einem frischen Kontext (kurze Frist) `docker rm -f <name>` erhalten. Das gilt auch für `docker exec` (`pg_dump`, `psql`): beim Abbruch den Prozess nicht im Container weiterlaufen lassen (Statement-Timeout fängt SQL ab, `pg_dump` nicht).
- **Ausgabe kappen.**
  - Python puffert alles im Speicher (`communicate`). Go soll einen Ringpuffer (letzte 64 KiB je Strom, UTF-8-sicher) für stdout und stderr haben. Ein Build kann Gigabyte ausgeben.
  - `out=`: stdout geht direkt in eine Datei (0600, `O_CREATE|O_TRUNC|O_NOFOLLOW`), stderr in den Ringpuffer.
  - `tail()` gilt in **Zeichen** (20 000), nicht Bytes: Das Joinen und Abschneiden per Rune. Die Grenzen der Wire-Felder sind Zeichen (`MaxLen`), `job.go` kürzt zusätzlich.
  - agent_sql nimmt `[:19000]` vom Anfang, andere Stellen `[-n:]` vom Ende. Das ist je Stelle zu übernehmen.
- **Keine Geheimnisse in argv.** Python nutzt für Dienste und Migrationen `--env-file` mit einer Datei `<data>/tmp/<hex16>.env` (0600 per `touch(mode=0o600)`, danach `write_text`) und löscht sie im `finally` gleich nach dem `docker run`. Genauso bei der DB (`<ordner>/db-<hex4>.env`). Nur die Checks legen Werte per `-e K=V` in argv (Wegwerf-DB-Passwort, nicht geheim, aber sichtbar in `ps`). In Go: Datei mit `os.OpenFile(O_WRONLY|O_CREATE|O_EXCL, 0o600)` anlegen (umask kann nur einschränken), kein `touch`-und-dann-schreiben. Die Datei liegt außerhalb des App-Ordners, den der Container nie sieht. Die SQL-Abfrage steht per `-c` in argv (sichtbar in `ps` und im Docker-Daemon). Das Python-Verhalten bleibt, denn `-c` und stdin verhalten sich bei Mehrfachanweisungen verschieden. Im `Docker`-Interface gibt es auch kein stdin. Zu beachten: Fehlermeldungen und Logs dürfen **keine** Env-Werte enthalten. `DockerResult.Err` kann sie aber enthalten, wenn Docker die Zeile zitiert (`docker: invalid env file …`). Vorschlag: die Zeile nicht zitieren und nur Schlüssel melden.
- **Env-Datei-Zeilen.** Werte mit `\n`, `\r` oder NUL werden abgelehnt (Fehler nennt nur den Schlüssel). Sonst kann ein Wert (zum Beispiel `service.env`, nur der Name wird geprüft) eine weitere Variable einschleusen.
- **Dateimodi und Aufräumen.**
  - `state.json`, `plans/*.json`, `*.built`, `domains.json` schreibt Python nicht atomar mit Standard-umask. In Go: ein Helfer „temp + `Sync` + `Rename`" (0600, Ordner 0700 oder 0755). Der Unix-Besitz geht bei `hand_over` auf die gemappte UID, daher `os.Lchown` und `filepath.WalkDir` (die Entsprechung zu `follow_symlinks=False`).
  - `unpack`: Am besten mit `os.OpenRoot(target)` (Go 1.24 und neuer) und der eigenen Prüfung (kein Symlink, Hardlink, Gerät, absolute oder `..`-Pfade, auch `\`-Trenner, Summe der Größen ≤ 2 GiB). Auch die tatsächlich entpackten Bytes zählen, die Anzahl der Einträge und die Pfadlänge begrenzen. Pythons `filter="data"` setzt außerdem Modi (kein setuid/setgid, keine Gruppen- und Fremd-Schreibrechte) und ignoriert Besitzer. Das ist nachzubauen. Das Zielverzeichnis wird vorher gelöscht (`RemoveAll`).
  - `take_bundle` (android): jede Pfadstufe `Lstat`, dann `OpenFile` mit `O_NOFOLLOW`, `Fstat().Mode().IsRegular()`. Der Build-Container ist zu dem Zeitpunkt beendet, es gibt kein Rennen mehr.
  - Alle Arbeitsordner (`checks/`, `drills/`, `android/`, `archives/`, `tmp/`) räumt `defer os.RemoveAll` im Auftrag auf. Beim Start räumt der Worker `<data>/tmp`, `checks`, `drills`, `android` und `archives` komplett weg (nichts davon überlebt einen Auftrag) und `RemoveStaleParts(outgoing)`.
- **Nebenläufigkeit pro App.**
  - Der Client führt bis zu 8 Aufträge gleichzeitig aus. Python hat keine Sperre: Zwei Aufträge derselben App (zum Beispiel `release` und `logs`/`stop`, oder `migrate` und `release` auf dem Marker `plans/<n>.built`) können `state.json` und die Container überschneiden.
  - Vorschlag: `map[string]*sync.Mutex` je `<app>-<env>` im Runner, gehalten über den ganzen Auftrag (außer `logs`, das kann lesen). Für Wegwerf-Arbeit (check, drill, android) braucht es keine Sperre, nur eigene Namen. Ein Sperren ohne Abbruch, die Wartezeit zählt zur Auftragsfrist (ctx). `Usage` läuft ohne Sperre.
  - `ensure_network` und `ensure_database` sind nicht atomar (`inspect`, dann `create`). Unter der App-Sperre reicht das. `ensure_build_network` ist host-weit: eigene `sync.Mutex`, sonst scheitern zwei gleichzeitige Builds am Anlegen.
- **Health-Check.** Go-`http.Client` ohne Umleitungen (`CheckRedirect = ErrUseLastResponse`, Python/httpx folgt nicht, 3xx zählt also als gesund), ohne Proxy (`Transport.Proxy = nil`, sonst gehen `HTTP_PROXY`-Variablen dazwischen), Body nicht lesen und schließen, 5 s je Anfrage, 1 s Pause, Frist `health_timeout_s`. Auch bei abgebrochenem Kontext sofort enden.
- **Docker-Aufrufe schreiben:** Argumente als `[]string`, nie eine Shell. Container-Namen und Pfade kommen aus validierten Feldern (`slug`, `image`-Regex beginnt mit Buchstabe oder Ziffer). Die Befehlszeile eines Dienstes steht hinter dem Image und kann keine Docker-Flags einschleusen.
- **agent_sql-Portierung.** Pythons `str.lstrip()` und `\s` kennen Unicode-Leerraum, Go-`\s` nur ASCII. Die Sicherheitsprüfung (Backslash, `;`, erstes Wort) muss mindestens so streng sein wie Python. Dafür `unicode.IsSpace` verwenden und alle Vektoren aus `test_sec_app_sql.py` übernehmen, auch mit NBSP, `\u2028` und Kommentaren. Die echte Absicherung bleiben die Rollen `forge_reader/forge_writer` und `default_transaction_read_only`.

## 7. Vorschlag: Dateien (je höchstens 500 Zeilen)

Alle unter `forge-web/go/hostworker/`. Die Dateien mit Systemaufrufen haben `_unix.go` und `_other.go`.

| Datei | Inhalt | ca. Zeilen |
|---|---|---|
| `docker.go` | `DockerCLI` (`Run`, plus `RunTo(ctx, out, args...)`), Ringpuffer, Frist und 124, `DockerResult.Tail()`, `HostError{Msg, HintText}` | 220 |
| `docker_unix.go`, `docker_other.go` | Prozessgruppe und Kill | 40 |
| `docker_flags.go` | `hardened`, `RequireRunsc`, `UsesUserns`, `MappedID`, `ContainerOwner`, `DefaultUser`, `Preflight(...)` | 200 |
| `dockerchecks.go` | `DockerChecks` für `doctor` (Texte aus 2) | 130 |
| `runner.go` | `HostRunner` (implementiert `Runner`), `Run`/`dispatch`/`switch`, Sperren, `State`, `Usage` (über `Meter`) | 400 |
| `release.go` | `prepare`, `release`, `startRelease`, `healthy`, `switch`, `rollback`, `stop`, `containers`, `dropRelease`, `runArgs` | 450 |
| `build.go` | `unpack`, `fileDigest`, `handOver`, `buildArgs`, `buildRelease` | 300 |
| `checks.go` | `check` samt `stepArgs` | 220 |
| `migrate.go` | `migrate` und `migrateArgs` | 120 |
| `postgres.go` | Container, `password`, `ensureDatabase`, `waitReady`, `throwawayDatabase`, `dumpDatabase` | 300 |
| `agentsql.go` | `refusal`, `runSQL`, `setupSQL` | 200 |
| `storage.go` | Volume, Mount, `ensureFiles` | 90 |
| `backup.go` | `makeArchive`, `packFiles`, `archive`, `outgoing`, `backupKey` | 250 |
| `drill.go` | `restoreDrill` samt Zählen und `pg_restore` | 200 |
| `lifecycle.go` | `startLive`, `liveLogs`, `deleteApp`, `setDomains`, `SavedDomains` | 200 |
| `android.go` | `androidArgs`, `takeBundle`, `androidJob` | 200 |
| `atomicfile.go` | atomares Schreiben, Env-Datei (0600, `O_EXCL`), Aufräumen | 100 |

Der Test-Fake lebt in `docker_fake_test.go` (nach dem Muster von `standin_test.go` und `helpers_test.go`). Testdateien: `runner_release_test.go`, `runner_rollback_test.go`, `build_test.go` (Quellen, `hand_over`), `checks_test.go`, `migrate_test.go`, `postgres_test.go`, `agentsql_test.go`, `backup_test.go`, `drill_test.go`, `lifecycle_test.go`, `android_test.go`, `docker_test.go` (Frist, Ausgabe, Prozessgruppe, mit einem Fake-Programm statt echtem `docker`), `dockerchecks_test.go`, `unix_test.go` (Modi, Besitz). Dazu kommt in `cmd/forge-hostworker` die Verdrahtung: `osEnv` setzt `preflight` und `runner` (statt `PlaceholderRunner`), und `serve.go` ruft `RemoveStaleParts` für `outgoing`. `iface.go` bleibt, nur `PlaceholderRunner` entfällt oder bleibt als Test-Hilfe.

## 8. Offene Fragen mit Vorschlag

1. **`Docker`-Interface und `out=`/Frist.** `Run(ctx, args...)` hat weder Ausgabe-Datei noch Frist. Vorschlag: `Docker` unverändert lassen, die Frist über `ctx`. Eine zweite Schnittstelle `DockerTo interface{ RunTo(ctx, out string, args ...string) (DockerResult, error) }`, die `DockerCLI` und der Fake erfüllen. `pg_dump` und `tar` bestehen darauf. Das ändert `API.md` nur um eine Zeile: der Orchestrator muss zustimmen.
2. **Hint bei Fehlern.** Der Runner gibt ein `JobResult{Error, Hint}` zurück und keinen `error`. Vorschlag: so lassen, `HostError` mit `Hint()` für `Preflight` und intern.
3. **`require_runsc` bei jedem Auftrag.** Vorschlag: beibehalten (billig, `docker info`), aber den Befund nicht cachen, sonst bleibt ein Runtime-Verlust unentdeckt.
4. **Unbekannte Arten und fehlende Nutzlast.** Vorschlag: Fehler `the <kind> job came without its …` statt `stop`. Eine Abweichung von Python, aber sicherer: `sql` ohne Body stoppt sonst die App.
5. **`build_image_network`.** Vorschlag: nur `forge-build` zulassen und sonst `HostError` (`the plan names another build network`). Python lässt jeden Namen zu, auch `host` oder `bridge`. Ein Test ist nötig, der Python-Test prüft `forge-build`.
6. **`root`/`output` mit `:`, `,`, Steuerzeichen** sowie **Env-Werte mit Zeilenumbruch**: ablehnen (siehe 2 und 6). Abweichung von Python, aber Python nimmt das auch nur zufällig hin.
7. **Wegwerf-Container benennen und bei Abbruch löschen** (`--name forge-<rolle>-<token>` plus `rm -f`). Das ändert die argv der Tests (`runs()[...]`). Die Python-Tests prüfen `call[:2] == ["run","--rm"]`. Vorschlag: `--name` gleich hinter `--rm` (`["run","--rm","--name",n,...]`) und die Tests anpassen. Alternativ ein Label `forge.job=<id>` und `docker ps -q --filter label=forge.job=<id>` bei Abbruch (die argv bleibt dann rein additiv). Ich empfehle das Label.
8. **Passwort in `db.json`.** Vorschlag: Klartext 0600 wie in Python lassen (Port, kein Redesign). Als Hinweis in `PROGRESS.md` festhalten, dass die Passwörter nicht versiegelt sind und in `docker inspect` stehen. Die Frage „versiegeln?" gehört zu einer eigenen Karte.
9. **Nebenläufigkeit.** Vorschlag: Sperre je App und Umgebung (siehe 6). Ohne sie ist das Python-Verhalten bei zwei Aufträgen derselben App nicht definiert.
10. **Aufräumen beim Start.** Vorschlag: `<data>/tmp`, `checks`, `drills`, `android`, `archives` vollständig löschen und `RemoveStaleParts(outgoing)`. Wenn ein Archiv-Auftrag durch einen Absturz verwaist ist, lädt der Client ihn nicht mehr hoch, und der Server bietet den Auftrag neu an (`running`-Liste).
11. **Schreib-Rechte der Pläne.** Pythons `state.json` und Pläne sind 0644. Vorschlag: 0600 (kein Geheimnis, aber nichts spricht dafür, dass andere sie lesen).
12. **Docker-Integrationstest.** Vorschlag: `//go:build docker` und ein eigener CI-Job (ohne runsc, mit `--runtime=runc` per Test-Option). Er ist optional. Zu entscheiden: lohnt sich ein Job, wenn er das gVisor-Verhalten nicht prüfen kann?
13. **Doctor.** Der Befund `user namespaces` meldet FAIL ohne userns, der Preflight lehnt aber nur „nicht root plus userns" ab. Vorschlag: übernehmen wie in Python, in `PROGRESS.md` festhalten.
14. **`firewall --apply`.** Der Service ruft es vor dem Start auf (UW07). Solange es fehlt, scheitert die Service-Datei, siehe schon `PROGRESS.md` Z. 379. Nicht Teil von UW06.
15. **Android-Emulator und `--devices`.** Liegen in `android_device.py` und `device_client.py` und gehören zu UW07. `screens.py` zieht dorthin mit.
## Entscheidungen der Orchestrierung (2026-12-10)

**Zuschnitt.** UW06 ist zu groß für eine Karte (etwa 3500 Zeilen), darum wird es geteilt:
- **UW06a — Runner-Kern.** Inhalt:
  - `docker.go`, `docker_unix.go`, `docker_other.go`
  - `docker_flags.go` (hardened, RequireRunsc, UsesUserns, MappedID, ContainerOwner, DefaultUser, Preflight)
  - `atomicfile.go`
  - `runner.go`: alle 14 Arten im `switch`. Die UW06b-Arten check, archive, restore_drill, sql und android geben bis dahin `JobResult{ok:false, error:"this host worker cannot run <kind> jobs yet"}` zurück.
  - `release.go`: release, rollback, stop, start, logs, switch, Rotation
  - `build.go`: unpack, digest, hand_over, build
  - `migrate.go`
  - `postgres.go` vollständig, auch throwaway und dump
  - `storage.go`
  - `lifecycle.go`: start, logs, delete, domains, SavedDomains
  - Art `backup` (Dump vor Migrationen)
  - Aufräumen beim Start
  - Verdrahtung in `cmd/forge-hostworker`: echter Runner und Preflight statt PlaceholderRunner, `RemoveStaleParts(outgoing)`.
- **UW06b — Wegwerf-Arbeit.** Inhalt: `checks.go` (check), `backup.go` (archive), `drill.go` (restore_drill), `agentsql.go` (sql), `android.go` (Bundle-Build) und `dockerchecks.go` (Docker-Teil des doctor).

Beide Teile sind 🔒 und brauchen eine Sicherheitsprüfung.

**Antworten auf die Fragen in 8:**
1. **Docker-Schnittstelle.** `Docker` bleibt unverändert. Neu in `iface.go` kommt:
   ```go
   type DockerStream interface {
       RunOut(ctx context.Context, stdout io.Writer, args ...string) (DockerResult, error)
   }
   ```
   stdout geht binär-sicher nach `w`, stderr in den Ringpuffer `Err`. Damit kommen pg_dump, tar und (in UW07) `screencap` aus. `DockerCLI` und der Fake erfüllen beide Schnittstellen.
   Die Frist je Aufruf setzt ein Runner-Helfer `dockerFor(ctx, d, timeout, args...)` mit `context.WithTimeout`. Läuft nur die Kind-Frist ab, entsteht `DockerResult{Code:124, Err:"docker <args[0]> took longer than <n>s"}`. Endet der Eltern-ctx, wird `ctx.Err()` zurückgegeben.
   `DockerCLI` tötet beim Abbruch die Prozessgruppe (Setpgid plus Kill, `WaitDelay` 5 s) und begrenzt stdout und stderr mit einem Ringpuffer auf 64 KiB je Strom, UTF-8-sicher.
2. **Fehler als Ergebnis.** Der Runner liefert Fehler als `JobResult{Error, Hint}`, nicht als `error`. Ein `error` gibt es nur bei ctx-Abbruch oder einem Bug. `HostError{Msg, HintText}` mit `Hint()` dient intern und dem Preflight.
3. **runsc bei jedem Auftrag.** `RequireRunsc` läuft vor jedem Auftrag, ohne Cache.
4. **Unbekannte Art oder fehlende Nutzlast.** Das ist ein Fehler, und die App wird **nicht** gestoppt. Diese Abweichung von Python bekommt einen Test, zum Beispiel `sql` ohne sql-Text.
5. **Build-Netz.** Nur `forge-build` ist erlaubt. Für jeden anderen Namen gilt `HostError("the plan names another build network")`. Der Server setzt den Wert nirgends anders als auf den Standard. Test dazu.
6. **Ungültige Werte.** Abgelehnt werden `service.root` und `output` mit `:`, `,` oder Steuerzeichen und Env-Werte mit `\n`, `\r` oder NUL. Der Fehlertext nennt nur den Schlüssel, nie den Wert. Tests dazu.
7. **Wegwerf-Container.** Sie bekommen zusätzlich `--label forge.job=<job.id>`; die argv bleibt sonst gleich. Bei Abbruch oder Frist folgt mit frischem Kontext (30 s) `docker ps -aq --filter label=forge.job=<id>` und dann `docker rm -f`. Auch `docker exec` (pg_dump, psql) wird beim Abbruch über die Prozessgruppe des Clients beendet.
8. **DB-Passwort.** `db.json` bleibt wie in Python im Klartext mit 0600, angelegt per `O_EXCL` oder atomar. Das kommt als offener Punkt in PROGRESS.
9. **Sperre je App.** Es gibt eine Sperre je `<app>-<env>` über den ganzen Auftrag, außer bei `logs`. Die Wartezeit zählt zur ctx-Frist. `ensureBuildNetwork` hat eine eigene host-weite Sperre.
10. **Aufräumen beim Start.** `<data>/tmp`, `checks`, `drills`, `android` und `archives` werden vollständig gelöscht, dazu `RemoveStaleParts(outgoing)`.
11. **Dateirechte.** `state.json`, `plans/*.json`, `*.built` und `domains.json` werden atomar mit 0600 geschrieben, Ordner mit 0700. Abweichung von Python (0644).
12. **Kein Docker-Integrationsjob.** Das kommt als offener Punkt in PROGRESS: runsc ist in CI nicht verfügbar. Pflicht sind nur Fake-Tests.
13. **Doctor.** Wie in Python.
14 und 15 gehören zu UW07.

**Feste Regeln für beide Teile.**
- Die Sicherheits-Flags (`hardened`, `--read-only`, tmpfs, Limits, Labels) stimmen **buchstäblich** mit Python überein. Tests prüfen das je Rolle.
- Die Env-Datei wird mit `O_WRONLY|O_CREATE|O_EXCL`, 0600 unter `<data>/tmp` angelegt und im `defer` gelöscht.
- `unpack` läuft über `os.OpenRoot` und lehnt Symlinks, Hardlinks, Geräte, absolute Pfade, `..` und `\` ab. Grenzen: Summe höchstens 2 GiB (auch tatsächlich gezählt), höchstens 100 000 Einträge, Pfadlänge höchstens 4096. Modi werden ohne setuid, setgid und g+w/o+w gesetzt.
- Der Health-Check folgt keinen Umleitungen und nutzt keinen Proxy. Er schließt den Body, fragt alle 5 s je Anfrage und wartet 1 s zwischen den Anfragen.
- `tail` zählt in Zeichen (Runen). agent_sql schneidet `[:19000]` vom Anfang.
- Nur stdlib, x/crypto und x/sys. Jede Datei hat höchstens 500 Zeilen.
- Gate: `cd forge-web/go && gofmt -l . && go vet ./... && GOOS=windows go vet ./... && GOOS=darwin go vet ./... && go test -count=1 ./...`.


# Fix round after UW06a's review, with the two faults under real gVisor (orchestrator, 2026-12-25, binding)

**Round 1** (M1–M6, N1–N4) as in `hostworker/API-UW06a.md` and the tests of `pending/uw06a-round1-tests.patch`. In addition:
1. Deploying the live release again from the same source starts its existing containers, checks their health and answers
   ok; nothing is removed or rebuilt.
2. The clean-up at the start (`(*HostRunner).CleanUp`) removes every container and every network with a `forge.job`
   label: also UW06b's checks and drills and UW07b's builds and emulators. So all of them carry it, the networks too.

**Names under gVisor** (Docker's name server 127.0.0.11 does not exist inside runsc):
3. `DATABASE_URL` holds the database's address, not its container's name.
4. The worker chooses the app network's subnet itself: the first free /24 of 10.88.0.0/16, found by looking at Docker's
   networks. `docker network create --subnet 10.88.N.0/24 --ip-range 10.88.N.128/25 --label forge.database=10.88.N.2`;
   the database runs with `--ip 10.88.N.2`, which no other container of the network can get, also after Docker's
   restart. Docker says the subnet overlaps: the next one, a few times, then a `*HostError`. No free one: a `*HostError`.
5. A network without that label (made by the Python worker) stays as it is: no `--ip`, and the URL has the address that
   `docker inspect` gives once the database runs. The throwaway databases of checks and drills do the same.
   An empty or odd address is an error, never a URL without a host.
6. Containers of gVisor that reach the internet (builds, Android builds, services, migrations) get
   `--mount type=bind,source=<data>/resolv.conf,target=/etc/resolv.conf,readonly`. The worker writes the file (0644,
   atomic) at its start: `nameserver` lines, `options timeout:2 attempts:2`. Never for `--network none` or `--internal`.
7. Which servers: `run --dns ADDRESS` (repeatable, at most 3), else the host's own from
   `/run/systemd/resolve/resolv.conf`, then `/etc/resolv.conf`, else 9.9.9.9 and 149.112.112.112. IPv4 only, and
   none of the networks the firewall closes (`privateNetworks`): from the host's files such a one is skipped, given with
   `--dns` it is refused with a reason (exit 2).
8. `pg_isready` asks with `-h 127.0.0.1`, everywhere.
9. `doctor` checks names under gVisor: a hardened container on the build network with that resolv.conf looks up a public
   name (as `pypi.org`) with the test image's own tools; the fix names `--dns` and the firewall. Not a failure of the
   other checks, and only when Docker, gVisor and the build network are ok.

The Python worker gets both fixes as well (user, 2026-12-25; `review-phase1.md`).

**Confirmed after the tests (2026-12-25):** the live release again with one of its containers missing is `ok` false and
rebuilds nothing (the text says that a new release number helps); `doctor` without a `resolv.conf` uses a temporary file
and leaves the data folder alone; changed settings under the same number and source are not taken over; at most 5 tries
for a subnet. The Python worker gets the same fixes (user, 2026-12-25; `review-phase1.md`).
