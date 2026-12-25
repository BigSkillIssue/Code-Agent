# Kartografie UW09 "Umschalten" (Forge-Web-Branch, nur gelesen)

Stand: Branch `claude/elegant-tesla-h2iugo`, Commit `de6e9d5`, Worktree `/home/user/fw`. Alle Pfade ohne Präfix liegen unter `forge-web/`. `py/` steht für `packages/hostworker/src/forge_hostworker/`. Mit [unsicher] markiere ich, was ich nicht ausgeführt oder nur aus dem Code erschlossen habe. Gebaut oder gestartet habe ich nichts.

## 0. Kurzfassung und Voraussetzungen

1. **UW07 ist noch nicht gebaut.** PROGRESS.md hat Zeilen für UW00–UW06b und UW08, aber keine für UW07 (Commit `1174337` ist nur die Port-Notiz, geteilt in UW07a Edge/Mesh/Firewall und UW07b Android-Gerät). Das Go-Programm kann deshalb heute nicht:
   - `firewall` (`go/cmd/forge-hostworker/commands.go:284-292` gibt Exit 2 "has no firewall rules yet"),
   - die Caddy-Edge (`serve.go:96-98`: `--apps-domain` loggt nur eine Warnung),
   - das WireGuard-Mesh (`--wg-config` wird geparst, `serve.go:20` und `:51`, aber nichts nutzt es),
   - `--devices` (`go/hostworker/roles.go:33-34` warnt "runs no emulators yet").

   Ein Go-App-Host ohne Edge liefert keine App aus. Ein `node.sh`, das auf Go umstellt, bricht bei `firewall --apply` unter `set -e` ab (`node.sh.tmpl:11` und `:321`). Die eigentliche Umschaltung für Rolle `apps` setzt UW07a voraus. Für `storage` ist sie sofort möglich, ebenso für `db` und `ai`, die nichts zu laufen haben. Beide Dienste brauchen Docker mit gVisor, auch `storage` (`py/cli.py:274-281`, `go/cmd/forge-hostworker/serve.go:85-93`).
2. **UW06a/b stehen noch im Review.** PROGRESS.md Open issues nennt M1–M6, 23 rote Tests als Patch `docs/umbau/pending/uw06a-round1-tests.patch`, "not to be shipped before they are fixed". Außerdem ist nichts gegen echtes Docker gelaufen.
3. **Ein Befund außerhalb von UW09, der es berührt:** `docker/server.Dockerfile:40-42` kopiert `packages/winworker` nicht und installiert es nicht (Zeile 50-51). `packages/server/pyproject.toml:13` verlangt aber `forge-winworker`. `server.Dockerfile.dockerignore` lässt `forge-web/packages/winworker/**` ebenfalls nicht durch.
   - Das ist seit W38a (2026-10-16) so.
   - [unsicher] Der Image-Build scheitert dann an `pip install /src/forge-web`, oder pip holt ein fremdes PyPI-Paket gleichen Namens. Zu diesem Risiko steht `docs/SECURITY.md:56-57`.
   - Das gehört in die UW09-Dockerfile-Arbeit (siehe 5).
4. **Es gibt kein `host.json`.** Die Dateien im Datenordner heißen `host.key`, `token`, `wg.key` (siehe 2.4).
5. **Das Release baut kein Windows-Wheel.** `.github/workflows/forge-web-release.yml:33-38` baut `.`, sandbox, macworker, hostworker und server, nicht winworker.

## 1. Ist-Zustand

### 1.1 Linux-Host (Wheel)

| Schritt | Stelle |
|---|---|
| Admin legt Beitrittscode an. Die Antwort enthält `command`, das ist `curl -fsSL <base>/install/node.sh \| sudo bash -s -- --code fjn_… --roles …` | `hosting/admin.py:141-168`, `install/__init__.py:46-57` |
| `GET /install/node.sh` rendert `node.sh.tmpl` und ersetzt `@@FORGE_SERVER@@` und `@@APPS_DOMAIN@@`, beide per `shlex.quote`. `HTTPS_URL` und `DOMAIN` werden vorher streng geprüft, ohne https-Adresse antwortet die Route mit 500. | `install_api.py:92-102`, `install/__init__.py:15-43` |
| `node.sh` prüft Argumente (90-109) und System (113-127): Ubuntu 24.04 oder Debian 12, `x86_64` oder `aarch64`, root, systemd. | `node.sh.tmpl` |
| Pakete `ca-certificates curl wireguard-tools` (337), `open_wireguard` (142-151, ufw 51820/udp), Docker über `curl get.docker.com \| sh` (153-161). Bei Rolle `apps`: gVisor `runsc` mit `sha512sum -c` (163-173), `daemon.json` (175-200), Caddy per apt-Repo (202-215). Bei Rolle `ai` nur Warnungen (217-228). | `node.sh.tmpl` |
| `make_venv` (230-241): Ubuntu `python3 -m venv /opt/forge-host`. Debian holt uv per `curl https://astral.sh/uv/install.sh \| sh` und Python 3.12. | `node.sh.tmpl:238-239` |
| `install_worker` (243-258): `curl -fsSL --proto '=https' -O -J $FORGE_SERVER/install/forge_hostworker.whl`, dann `pip install` und `pip install --no-deps --force-reinstall`. | `node.sh.tmpl:248-256` |
| `GET /install/forge_hostworker.whl` liefert das neueste `forge_hostworker-*.whl` aus `/opt/forge-web/wheels` als `FileResponse`. Header `Cache-Control: no-store` und `nosniff`, keine Prüfsumme, 404 ohne Wheel. | `install_api.py:75-111` |
| Das Wheel entsteht in der Docker-Stufe `hostworker-wheel` (`pip wheel --no-deps`) und wird nach `/opt/forge-web/wheels` kopiert. | `docker/server.Dockerfile:23-28`, `:45` |
| `join` (260-270): Ist `$DATA/token` nicht leer, wird nicht erneut beigetreten. Sonst läuft `forge-host-worker join --server --code --data [--endpoint]`. | `node.sh.tmpl:261` |
| `install_unit` (272-316) schreibt Unit plus Drop-in (`FORGE_SERVER`, `APPS_DOMAIN`, `LEGAL_BASE`). `ExecStartPre` und `ExecStart` zeigen auf `/opt/forge-host/bin/forge-host-worker`. Der Unit-Text ist testgleich mit `deploy/host/forge-host-worker.service`. | `tests/test_install_scripts.py:94-103` |
| `start_worker` (318-327): bei Rolle apps `firewall --apply` unter `set -e` (321), dann `systemctl enable` und `restart`, am Ende `doctor … \|\| warn`. | `node.sh.tmpl` |

**Versionen.** `py/__init__.py` und `packages/hostworker/pyproject.toml` stehen auf 0.1.0. Der Server meldet `forge_web.__version__ = "0.1.0"`. Der Worker schickt `X-Forge-Host-Worker: <version>` (`deploy_api.py:89`). Der Server speichert und zeigt die Version nur an (`hosts.py:130-132`, `admin.py:105`). Es gibt kein Mindestversions-Gate.

**Updates.** Es gibt keine automatischen. Man führt `node.sh` erneut aus. Die Wheel-Version bleibt oft gleich, deshalb das `--force-reinstall` (`node.sh.tmpl:255-256`).

**Prüfsummen.**
- Das Wheel hat keine, nur TLS.
- gVisor hat sha512 (169-171).
- uv, Docker und Caddy kommen per `curl | sh` beziehungsweise GPG-Schlüssel.

**Wer liefert aus.** Der Python-Server selbst, öffentlich und ohne Login (`install_api.py:1-5`). Er liefert das Wheel aus dem Image, nicht aus einem Release-Asset.

### 1.2 Windows-Rechner

- Es gibt **kein Installationsskript und keine Server-Route** für Windows.
- Anleitung: `docs/EINRICHTUNG.md` §13, Zeilen 1045-1131.
  - Schritt 1: .NET 10 SDK, Python 3.12, Velopack `vpk 1.2.161` (Zeile ~1068-1073).
  - Schritt 2 (Zeile 1074): `pip install forge-winworker` "aus dem Wheel dieses Repositorys, `uv build --package forge-winworker`".
  - Schritt 3 (Zeile 1076): `forge-win-worker check`.
  - Schritt 4: Rechner in Forge Web anlegen, der Token wird einmal gezeigt, in eine Datei legen.
  - Schritt 5 (Zeile 1085 und 1098): `forge-win-worker run …`, mit `--sandbox` als Aufgabe bei Anmeldung.
  - Zeile 1110: "Als Dienst dauerhaft: mit der Aufgabenplanung ausführen lassen".
- Version `0.2.0` (`packages/winworker/src/forge_winworker/__init__.py`). Das Wheel kommt weder aus dem Server noch aus dem Release (siehe 0.5). Es gibt keine Prüfsumme und kein Update, man installiert per `pip` neu.

### 1.3 Zwei Stellen, an denen die Python-Worker im Server stecken

- Der Server importiert `forge_hostworker.{wire,mesh_wire,device_wire,blob_wire}` in rund 30 Dateien. Beispiele: `hosting/deploy_api.py:27-38`, `snapshots/store.py`, `devices/*`, `stores/windows_downloads.py:32`.
- Außerdem importiert er `forge_winworker.wire` und `forge_macworker.wire`.
- Das Image installiert deshalb die Worker-Pakete in die Server-venv (`server.Dockerfile:50-51`).
- UW09 verlangt: "ihre `wire.py` wandert in den Server" (`docs/UMBAU.md:159`).
- Größe: `py/wire.py` 496 Zeilen, `mesh_wire.py` 158, `device_wire.py` 80, `blob_wire.py` 37, `winworker/wire.py` 101, `winworker/device_wire.py` 80. AGENTS.md Regel 6 begrenzt Dateien auf 500 Zeilen (`wire.py` ist schon an der Grenze, PROGRESS W63).

## 2. CLI-Vergleich

### 2.1 Host-Worker: Python `forge-host-worker` gegen Go `forge-hostworker`

Das Go-Programm nennt sich in allen Texten `forge-host-worker` (`go/cmd/forge-hostworker/main.go:27`). Nur der Ordner heißt `forge-hostworker`.

| Teil | Python (`py/cli.py`) | Go | Unterschied |
|---|---|---|---|
| `--version` | `forge-host-worker 0.1.0` | `forge-host-worker 0.0.0-dev`, per `-ldflags -X main.version=` setzbar (`main.go:31`) | Ohne Stempel `0.0.0-dev`. Nur vor dem Unterbefehl erlaubt, wie bei Python. |
| `join --server --code --data [--endpoint]` | Exit 0 oder 2 | gleich (`commands.go:204-230`), Texte wortgleich, Reihenfolge der Prüfungen gleich | Gleich. Go legt `--data` mit 0700 an, Python mit Umask. Beide schreiben `token`, `host.key`, `wg.key` mit 0600. |
| `keygen --data` | Exit 0 | gleich (`commands.go:233-257`) | Gleich. |
| `doctor --data [--docker] [--test-image]` | Exit 0 oder 1 | gleich (261-281) | **Fehlt in Go:** `firewall_check` und `caddy_check`. Go meldet also OK, wo Python FAIL meldet (`go/hostworker/doctor.go:17-19` sagt es selbst). |
| `firewall [--apply] [--allow ADDR…]` | druckt Regeln oder lädt sie, Exit 0 oder 2 | **Exit 2 immer** (`commands.go:284-292`) | **Fehlt (UW07a).** Die Unit nutzt es als `ExecStartPre`. |
| `run --server --data` | Pflicht | Pflicht | gleich |
| `--token-file`, `--slots 2`, `--docker docker`, `--blob-quota-gb 0` | alle da | alle da. `--slots` wird auf 1–8 begrenzt, Python prüft das nicht (`serve.go:56`). | Kleiner Unterschied. |
| `--apps-domain` und `--legal-base` | müssen zusammen kommen, bauen die Caddy-Edge | gleiche Paarprüfung, **Edge fehlt**, nur Warnung (`serve.go:96-98`) | **Fehlt (UW07a).** |
| `--caddy-data`, `--downloads`, `--wg-config` | Defaults wie in Go | Flags da, ohne Wirkung. `--wg-config` muss laut UW07-Notiz `forge0.conf` heißen. | Fehlt (UW07a). |
| `--devices` | startet Android-Emulator-Schleife | nur Warnung (`roles.go:33`) | **Fehlt (UW07b).** |
| Umgebung | nur `FORGE_HOST_TOKEN`, nach Token-Datei (`cli.py:252-256`) | gleich (`join.go:228-241`) | Gleich. |
| Flag-Syntax | argparse: Abkürzungen (`--serv`), `--opt=wert` | Go `flag`: keine Abkürzungen, `-opt` und `--opt` beide, Parsing stoppt am ersten Nicht-Flag (`main.go:161-180`) | Hilfetext auf stderr statt stdout. Unit und Installer nutzen volle Namen, also unkritisch. |
| Fehlende Pflicht-Option | argparse-Text, Exit 2 | `error: the following arguments are required: --server, …`, Exit 2 | Textform leicht anders. |
| Exit-Codes | `run` 2 bei fehlendem Token, Key oder gVisor, 0 nach Signal. Uncaught Exception gibt 1. | 0 nach SIGINT/SIGTERM, 2 für `failed(...)` auch bei Laufzeitfehlern (`serve.go:100-102`) | Systemd-Unit hat `Restart=on-failure`, also beides ok. |
| Logs | `logging` auf stderr | `slog` Text auf stderr | journald-Zeilen sehen anders aus. |

**Dateien im Datenordner** (`--data`, installiert als `/var/lib/forge-host`):

| Datei | Python | Go |
|---|---|---|
| `host.key` (32 Rohbytes X25519) | `cli.py:48` | `join.go:26` gleich |
| `token` (`fhw_…`, 0600) | `cli.py:49` | `join.go:27` gleich |
| `wg.key` | `mesh.py:27` | `join.go:28` gleich |
| `blobs/<owner>/<id>` | `client.py:79`, `blobs.py` | `client.go:58` |
| `apps/<app>-<env>/{state.json, db.json, plans/N.json, plans/N.built, releases/N/, backups/, domains.json}` | `runner.py:112-114, 195-196, 375`, `postgres.py:29`, `lifecycle.py:20` | `runner.go:61-84`, `release.go:118-119`, `postgres.go:89`; Kommentar `runner.go:31` sagt "as the Python worker wrote it" |
| `outgoing/<job>.aab\|.fbk` | `android.py:33`, `backup.py:134` | `backup.go:157`, `job.go:100` |
| `edge-domains.json` | `edge.py:218` | fehlt (Edge, UW07a) |
| `tmp/ checks/ drills/ android/ archives/` | nein | `runner.go:387` (Go-eigene Aufräumordner) |

### 2.2 Windows-Worker: Python `forge-win-worker` gegen Go `forge-winworker`

| Teil | Python (`packages/winworker/.../cli.py`) | Go (`go/cmd/forge-winworker`) | Unterschied |
|---|---|---|---|
| Programmname und Version | `forge-win-worker 0.2.0` | `forge-win-worker 0.0.0-dev` oder gestempelt (`main.go:34-38`) | Name gleich. |
| `check` | Exit 0 oder 1 | gleich, dazu neu `check --sign` (ohne Sandbox-Prüfung) | Go hat mehr. |
| `run --server` | Pflicht | Pflicht (`commands.go:152`) | gleich |
| `--token-file`, Umgebung `WIN_WORKER_TOKEN` | Umgebung wird entnommen, Datei hat Vorrang | gleich, Variable wird auch bei Dateiangabe aus der Umgebung entfernt (`commands.go:96-97`) | gleich |
| `--sandbox`, `--direct`, `--sign-template`, `--devices`, `--work` | alle da | alle da, `modeProblem` wortgleich (`commands.go:164-183`) | gleich |
| `--slots` | `choices=(1,2)` | 1 oder 2, anderer Text (`commands.go:154`) | Textform. |
| Fehlende Tokendatei | Traceback, Exit 1 | "the token file cannot be read", Exit 2 | Besser in Go. |
| **`service install\|uninstall [--account NAME]`** | gibt es nicht ("mit der Aufgabenplanung") | neu, nur für `--direct` oder `--sign-template`, nie `--sandbox` oder `--devices` (`service.go:324-326, 360-363`). Der Dienst läuft als `NT SERVICE\ForgeWinWorker`, nie als LocalSystem. | Neu. Work-Ordner `%ProgramData%\ForgeWinWorker`. Der Token-Datei vergibt der Worker keine ACL (PROGRESS UW08). |
| Voraussetzung Python | Python 3.12 und `pip` nötig | nicht nötig | .NET SDK und `vpk` bleiben nötig. |
| Windows-Sandbox-Skripte | als Python-Modul | eingebettet (`go:embed scripts/*.ps1`, `winworker/sandbox_script.go:12,19`) | Skript `device.ps1` ist byte-gleich (PROGRESS UW08). |

### 2.3 Umstellung eines laufenden Python-Hosts ohne neues `join`?

- **Ja, vermutlich, und zurück ebenso.** Gründe:
  - Token, Schlüssel und `wg.key` sind identisch benannt und formatiert.
  - `node.sh` überspringt `join`, wenn `token` vorhanden ist (`node.sh.tmpl:261`).
  - `state.json`, Pläne, `.built`-Marker und `db.json` haben dasselbe Layout.
  - Der Docker-Namensraum (`forge-<app>-<env>-<dienst>-r<n>`) ist gleich, und die Aufrufe sind laut PROGRESS UW06a "all 140 Docker calls the same but for the wanted `forge.job` label".
- **[unsicher], nie gegen einen echten Datenordner getestet.** Vorschlag: ein Roundtrip-Test. Python schreibt state, Plan, Marker und Blobs, Go liest und schreibt weiter, Python liest wieder. Er läuft mit Fixture-Ordner und Fake-Docker.
- **Stolpersteine:**
  - Go verweigert ein Release, das `live` oder `previous` ist, aber den `.built`-Marker verloren hat (PROGRESS, Entscheidungen). Python-Releases haben den Marker (`runner.py:196`).
  - Go-Wegwerfcontainer tragen zusätzlich das Label `forge.job`. Bereits laufende Python-Container haben es nicht, auch ein Absturz-Aufräumen findet sie nicht (offener Punkt UW06b).
  - `edge-domains.json` kennt Go nicht (bis UW07a).
  - Laufende Apps bleiben beim Binärwechsel stehen, weil Docker `live-restore` hat (`node.sh.tmpl:185`). Aufträge im Flug gehen verloren, der Server bietet sie nach `REOFFER_AFTER_S` erneut an.

## 3. Soll

### 3.1 Bauen

- **Go-Stufe in `docker/server.Dockerfile`** statt Binärdateien aus der CI, damit `install.sh` und `update.sh` aus einem Checkout bauen (`deploy/update.sh:25-26`, die Kommandozeile ist in `tests/test_deploy.py:153-156` festgenagelt).
  - Neues `ARG GO_IMAGE=golang:1.27-bookworm`, in `DOCKER_BUILD_ARGS` spiegelbar (`EINRICHTUNG.md:408`).
  - COPY von `forge-web/go`, `go mod download` mit Secret `ca` für den Proxy.
  - Version aus `forge_web/__init__.py` per `sed`, damit `update.sh` unverändert bleibt. Fallback `0.0.0-dev`.
  - **[unsicher]** Das Modul lädt `golang.org/x/{crypto,sys}` aus dem Netz. Die Build-Umgebung braucht GOPROXY oder alternativ `go mod vendor`.
- **Ziele:**

  | Programm | Ziele |
  |---|---|
  | `forge-hostworker` | `linux/amd64`, `linux/arm64` (`node.sh` unterstützt nur `x86_64` und `aarch64`) |
  | `forge-winworker` | `windows/amd64`, `windows/arm64` |

  Kein macOS: der Mac-Worker bleibt Python, und die CI baut darwin nur zur Kontrolle (`.github/workflows/forge-web.yml:127-141`).
- **Flags:** `CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "-s -w -X main.version=$VERSION"`. `forge-web.yml:122-126` prüft den Stempel schon (`--version | grep -qx "forge-host-worker 9.9.9"`).
- **Ablage im Image:** `/opt/forge-web/workers/` (neben `/opt/forge-web/wheels`). Dateinamen `forge-host-worker_linux_amd64`, `forge-host-worker_linux_arm64`, `forge-win-worker_windows_amd64.exe`, `forge-win-worker_windows_arm64.exe`, dazu `SHA256SUMS`.
- **`.dockerignore`:** `!forge-web/go/**` ergänzen, optional `forge-web/go/**/*_test.go` ausnehmen.
- **Release-Workflow:** Go-Binärdateien und `SHA256SUMS` zusätzlich als Release-Assets anhängen. Optional `actions/attest-build-provenance`, damit Admins die Herkunft unabhängig vom Server prüfen können.
- **Behoben nebenbei:** Winworker-COPY und Install im Dockerfile (siehe 0.3), `uv build` für winworker im Release (siehe 0.5).

### 3.2 Routen (in `install_api.py`, jetzt 56 Zeilen)

| Route | Schicksal |
|---|---|
| `GET /install/node.sh` | bleibt, Platzhalter `@@WORKER@@` kommt dazu |
| `GET /install/forge_hostworker.whl` | **bleibt eine Version lang** (Rückweg). Danach löschen. |
| `GET /install/workers/SHA256SUMS` | neu, `sha256sum -c`-Format |
| `GET /install/workers/{name}` | neu. `{name}` gegen feste Liste und Muster `forge-(host\|win)-worker_(linux\|windows)_(amd64\|arm64)(\.exe)?`, nie ein Pfad aus der Eingabe zusammengesetzt. Header wie beim Wheel (`no-store`, `nosniff`). |

### 3.3 Prüfsumme im Installer

- `node.sh` lädt Binärdatei und `SHA256SUMS` von demselben Server und prüft mit `sha256sum -c`, wie schon bei gVisor (`node.sh.tmpl:169-171`).
- **Das schützt nur gegen Übertragungsfehler**, nicht gegen einen kompromittierten Server, weil beides von dort kommt.
- Optional `--sha256 HEX` für Admins, die den Wert vom GitHub-Release haben. Der Server rendert ihn nicht ins Skript, sonst wäre er wieder nur der Server selbst.
- Download mit `curl --proto '=https' --tlsv1.2`, in `$work`, dann Rechte `0755`, dann `mv -f` auf den Zielpfad (nie in eine laufende Datei schreiben).
- Windows: `Invoke-WebRequest` und `Get-FileHash -Algorithm SHA256` gegen `SHA256SUMS`. Das steht in der Anleitung, ohne Skript.

### 3.4 Schalter Python/Go

- **Server:** `hosting.worker` mit `"python"` oder `"go"` in `HostingSettings` (`settings.py:279`, die Datei hat 476 Zeilen).
  - Vor dem Umschalten Standard `python`, danach `go`.
  - Der Wert wird als `@@WORKER@@` ins Skript gerendert und gegen eine feste Liste geprüft.
- **Installer:** Option `--worker python|go`. Sie gilt je Knoten und ist der Rückweg: `curl … | sudo bash -s -- --worker python`.
- **Go-Pfad im Skript:**
  - `make_venv`, uv und `python3-venv` entfallen (Debian 12 braucht dann kein `curl astral.sh/uv | sh` mehr).
  - Das Skript lädt die Binärdatei, prüft sie und legt sie als `/opt/forge-host/go/forge-host-worker` ab.
  - **Vorschlag** für sauberen Wechsel und Rückweg: die Unit zeigt auf einen Symlink `/usr/local/bin/forge-host-worker`, den `ln -sfn` auf `/opt/forge-host/bin/…` (Python-venv, bleibt liegen) oder `/opt/forge-host/go/…` (Go) setzt. So überschreibt die Go-Datei nicht den pip-Starter.
  - Das ändert `deploy/host/forge-host-worker.service` und die Zeilen `ExecStartPre` und `ExecStart` im Heredoc (`node.sh.tmpl:289-291`). `tests/test_install_scripts.py:94-98` hält beide gleich.
  - **[unsicher]** Alternative ohne Symlink: gleicher Pfad `/opt/forge-host/bin/forge-host-worker` für beide. Dann überschreibt jeder Wechsel die Datei des anderen.
- **Schutz gegen halb fertiges Go:** Solange UW07a fehlt, lehnt `--worker go` die Rolle `apps` ab oder fällt mit Warnung auf Python zurück. Sonst bricht Zeile 321 ab.

### 3.5 Was ohne sichtbare Umstellung vorbereitet werden kann

| Teil | Sichtbar für Nutzer? |
|---|---|
| Go-Build-Stufe, Routen, `SHA256SUMS`, CI-Job (siehe 4.3), Release-Assets | nein, solange `hosting.worker = python` |
| `--worker go` im Skript, Standard `python`, mit Dry-run-Test | nein |
| https-Pflicht in beiden Go-Programmen, ausgenommen Loopback (`127.0.0.0/8`, `::1`, `localhost`) | nur für Go. Behebt den Punkt aus PROGRESS "UW05: `--server http://…` is accepted". Die Interop-Tests nutzen `http://127.0.0.1:<Port>` und bleiben so möglich. |
| `wire.py` der Worker in den Server verschieben, mit Test, dass die Python-Worker-Kopie byte-gleich bleibt | nein, aber großer, mechanischer Eingriff (rund 30 Importstellen, `mypy_path` in `pyproject.toml`). Der Python-Worker darf den Server nicht importieren, bleibt also bei seiner Kopie. |
| Roundtrip-Test Datenordner Python↔Go | nein |
| Anleitung als Entwurf (nicht im Hauptzweig der Doku sichtbar) | nein |

**Die eigentliche Umschaltung** ist nur:
1. Standard `hosting.worker = "go"`.
2. Die Anleitung in `EINRICHTUNG.md` auf Go umschreiben.
3. Das Release liefert die Go-Dateien und kündigt den Wheel-Weg als "letzte Version" an.
4. Die Python-Worker und das Wheel fallen eine Version später weg.

Voraussetzung dafür sind UW07a/b, das UW06-Review und die Installation auf einem echten Testrechner (Verify-Spalte der Karte).

### 3.6 Anleitungen und Skripte, die sich ändern

- `docs/EINRICHTUNG.md`:
  - 11.2 (Zeile 710 "das Wheel kommt von deinem Forge Web", dazu die Aufzählung 702-716),
  - 11.4 und 11.7 (Zeilen 815 und 951 nennen `forge-host-worker firewall --apply`),
  - Zeile 898-902 (`--devices` im Unit-File),
  - A.3 (1224-1250: Wheel, `python3.12-venv`, `pip install`),
  - §13 Schritte 1, 2 und 3 (1068-1076) und die Dienst-Zeile 1110,
  - §10 "Sicherheit in Kürze" bekommt einen Punkt zur Herkunft der Binärdateien.
- Außerdem `deploy/host/forge-host-worker.service` (Zeile 2-7 Kommentar), `forge-web/AGENTS.md:30-32` (Paketbeschreibung), `go/README.md`.

## 4. Interop-Tests

### 4.1 Wie die Python-Tests heute Worker einbinden

- Fast alle Hosting-Tests nutzen `tests/host_standin.py`, das ist der **echte Python-`HostClient` im selben Prozess** mit einem Runner-Ersatz (`HostStandIn.run`, `host_online`). Das Docker-Ersatzobjekt `FakeDocker` (`tests/docker_standin.py`) ist **kein Programm**, sondern ein asynchrones Objekt, das nur Python-Runner nutzen.
- Der Server läuft in `LiveServer` (`tests/support.py:108-165`): Uvicorn im selben Prozess auf `127.0.0.1:<freier Port>`, deshalb greifen `monkeypatch`es auf `POLL_WAIT_S` auch bei einem fremden Prozess als Client.
- Es gibt schon ein Muster für ein Docker-Programm: `tests/test_hostworker.py:296-300` schreibt ein Skript mit `#!{sys.executable}` und übergibt es als `--docker`.

### 4.2 Einordnung

**Machbar** (Go-Programm als Prozess gegen `LiveServer`):

| Test | Wie |
|---|---|
| `test_host_join.py:303` (`test_the_worker_joins_against_the_real_router`) und `:331` | Go `join --server http://127.0.0.1:… --code … --data …`. `wg` kommt als Skript im `PATH` (Go ruft `wg` aus dem `PATH`, `join.go:174`). Prüfen: Dateien und Rechte 0600, `HostServer`-Zeile, zweiter `join` mit Exit 2. |
| `test_host_join.py:376` (nur Rollenschleifen) | `storage`-Host braucht Fake-Docker (Preflight), meldet nur freien Platz. `apps`-Host meldet Metriken über `docker stats`. Die Zähler `reports` müssen aus der Server-DB gelesen werden, weil kein `CountingHost` mehr existiert. |
| `test_snapshots.py:349-400` | Storage-Knoten mit echten Blobs. Beste Machbarkeit, denn kein App-Docker nötig. `--blob-quota-gb` statt `keep_free=0` (Go hat `keep_free` nur über 10 %-Regel, Platte der CI muss genug frei haben). |
| `test_winworker.py:177-290` (Build, Signieren, Fehler, Slots) | Go `run --direct --token-file --work`. `dotnet` und `vpk` als Skripte im `PATH`, die `FakeTools.run` (`:80-100`) nachbilden. Die Go-`DirectRunner` ist auf Linux lauffähig (`go/winworker/runner.go:91-104`, kein `GOOS`-Zweig). |
| `test_winworker.py:287`, `test_winworker_sandbox.py:19` | nur Modusprüfung, besser als Go-Tabellentest (gibt es: `go/cmd/forge-winworker/cmd_test.go`). |

**Nur mit Aufwand (Fake-Docker als Programm)** `[unsicher, nicht ausprobiert]`:

- `test_hosting_deploy.py`, `test_host_ops.py` (Backup, Drill, SQL), `test_android_build.py`, `test_domains.py`, `test_mail_relay.py`, `test_abuse.py`, `test_legal_pages.py` und weitere mit `HostStandIn`.
- Sie brauchen ein Programm, das `FakeDocker.do_*` (`docker_standin.py:63-170`) nachbildet.
- Es hält den Zustand in einer JSON-Datei (Container, Netze, Volumes, Aufrufprotokoll in einer zweiten Datei).
- Es antwortet auf `info` mit `{"runsc":{}}` und `SecurityOptions`.
- Das Gesundheitsprüfungs-Problem: Go ruft HTTP gegen die Container-Adresse (`go/hostworker/runner.go:44-45`). Das Fake muss `127.0.0.1` zurückgeben, und der Plan muss auf einen Test-HTTP-Server zeigen.
- Das Programm schreibe man ohne Import aus `forge_hostworker`, damit es den Wegfall der Python-Worker überlebt.
- Jeder Aufruf startet einen Prozess (rund 30 ms), für ein Deploy mit 140 Aufrufen unproblematisch.

**Nicht machbar vor UW07:**

| Test | Grund |
|---|---|
| `test_mesh.py:410` (Worker-Schleife) und die Worker-Tests 174-410 | Mesh, `wg-quick`, `iptables` fehlen in Go. Nur der Server-Teil (95-285, 433-475) bleibt Python-Server-Test ohne Worker. |
| `test_hosting_gdpr.py`, `test_host_edge.py`, Teile von `test_domains.py` | `Edge` (Caddy) fehlt. |
| `test_windows_downloads.py` | `Downloads` hängt am Edge. In Go gibt es `downloads.go`, aber nur als Bibliothek, kein CLI-Pfad. |
| `test_android_device.py`, `test_devices.py` (Android-Teil) | `--devices` fehlt (UW07b). |
| `test_hostworker.py`, `test_host_edge.py` (Unit-Tests der Python-Module) | bleiben Python-intern. Go hat sie portiert. |
| Black-Box-Suite `blackbox/` | prüft nur Bereich Auth, startet keine Worker. |

**Zwei Hinweise:**
- Die Python-Server-Tests mit `HostStandIn` (rund 20 Dateien) prüfen den **Server**, nicht den Worker. Es bringt wenig, sie alle auf die Go-Binärdatei zu drehen. Besser ist eine kleine Datei mit repräsentativen Abläufen.
- Der langfristige Ort für Interop ist `blackbox/`: sprachneutral, später auch gegen den TS-Server nutzbar. Das ist ein Vorschlag, nicht Teil von UW09.

### 4.3 Vorschlag `tests/test_go_workers.py` und CI-Job

- **Marker:** neuer Marker `go_workers` in `pyproject.toml` (`markers` und `addopts`, wie `docker`, `mac`, `npm`). So bleibt der normale Gate (drei Betriebssysteme, `forge-web.yml:20-40`) unverändert.
- **Fixtures:**
  - `go_bins` (Session): nutzt `FORGE_GO_BIN_DIR`, sonst `go build -trimpath` der beiden `cmd/` in `tmp_path_factory`, sonst `pytest.skip`.
  - `fake_bin` (Ordner): `wg`, `docker`, `dotnet`, `vpk` als ausführbare Python-Skripte mit Shebang `sys.executable`. Nur Linux und macOS, unter Windows übersprungen.
  - `process(...)`: startet das Go-Programm mit `PATH=fake_bin:…`, sendet am Ende SIGTERM und erwartet Exit 0 in 10 s. Liest stderr für Fehlermeldungen.
- **Tests (erste Stufe):** Join und Ablehnung, Rollen `storage` und `apps` melden, Snapshot auf Storage-Knoten, Windows-Build und -Signieren, Windows-Fehlerfall, Slots. Zweite Stufe: ein Deploy mit Fake-Docker. Zusätzlich ein Test, dass `node.sh --worker go --dry-run` die erwarteten Befehle druckt, wie `test_install_scripts.py:233-260`.
- **CI-Job `go-workers`** in `forge-web.yml` (ubuntu-latest): `setup-go` mit `go-version-file: forge-web/go/go.mod`, `setup-uv`, `uv sync`, `go build` nach `$RUNNER_TEMP/gobin`, dann `FORGE_GO_BIN_DIR=… uv run pytest -q -m go_workers`. Laufzeit [unsicher] rund 5–10 Minuten, `timeout-minutes: 15`.
- Der vorhandene `go`-Job (`forge-web.yml:90-141`) baut schon beide Programme für sechs Ziele und prüft den Versionsstempel. Er braucht nur die Ziele der Auslieferung als Artefakt.

## 5. Dateien, Tests, Risiken, offene Fragen

### 5.1 Zu ändern

| Datei | Änderung |
|---|---|
| `docker/server.Dockerfile` | Go-Stufe, Kopie nach `/opt/forge-web/workers`, winworker kopieren und installieren (Befund 0.3), `ARG GO_IMAGE` |
| `docker/server.Dockerfile.dockerignore` | `forge-web/go/**` und `forge-web/packages/winworker/**` freigeben |
| `packages/server/src/forge_web/hosting/install_api.py` | Routen aus 3.2 |
| `packages/server/src/forge_web/hosting/install/__init__.py` | Platzhalter `@@WORKER@@` mit Prüfung gegen `python\|go` |
| `packages/server/src/forge_web/hosting/install/node.sh.tmpl` | `--worker`, Download plus `sha256sum -c`, Symlink, Wegfall von venv und uv im Go-Zweig |
| `packages/server/src/forge_web/settings.py` | `HostingSettings.worker` |
| `packages/server/src/forge_web/hosting/admin.py` | optional Hinweis auf Versionsunterschied zum Server (heute nur Anzeige) |
| `deploy/host/forge-host-worker.service` | Pfad der Programmdatei (Symlink) |
| `deploy/install.sh`, `deploy/update.sh` | nur wenn `DOCKER_BUILD_ARGS` für `GO_IMAGE` dokumentiert wird. **Nicht** die `docker build`-Zeile ändern, `tests/test_deploy.py:153-156` nagelt sie fest. |
| `.github/workflows/forge-web.yml` | Job `go-workers` |
| `.github/workflows/forge-web-release.yml` | `uv build` winworker, Go-Binärdateien plus `SHA256SUMS` als Assets, optional Attestierung |
| `go/cmd/forge-hostworker/serve.go`, `commands.go` | https-Prüfung (Loopback ausgenommen) für `join` und `run` |
| `go/cmd/forge-winworker/commands.go` | dieselbe Prüfung, am besten über ein gemeinsames Hilfspaket (`go/wire`-Ebene, damit `arch_test.go:42-64` nicht verletzt wird) |
| `docs/EINRICHTUNG.md`, `deploy/host/*.service`-Kommentar, `AGENTS.md`, `go/README.md` | siehe 3.6 |
| Verschiebung der `wire`-Module | `packages/server/src/forge_web/…` und rund 30 Importstellen (1.3) |

### 5.2 Neu

- `tests/test_go_workers.py`, `tests/fake_programs.py` (oder ein Ordner `tests/fakebin/`), ein Docker-Fake-Programm.
- Optional `docs/umbau/uw09-port-note.md`.
- Der Test für den Roundtrip des Datenordners.

### 5.3 Testzuordnung

| Änderung | Test |
|---|---|
| Routen, `SHA256SUMS`, Namenswhitelist | `tests/test_install_scripts.py` (ergänzen, neben `:179-226`) |
| `node.sh --worker`, Platzhalter, Unit-Gleichheit | `tests/test_install_scripts.py:94-103, 123-160, 232-260`, `tests/test_mesh.py:476-486` (prüft Zeilen des Skripts und der Unit) |
| Dockerfile | `tests/test_deploy.py:93-111` (Stufe, `-trimpath`, `main.version`) |
| Go-Stempel und Cross-Build | CI-Job `go` (`forge-web.yml:122-141`) |
| https-Prüfung | neue Go-Tests in `go/cmd/*/` |
| Interop | `tests/test_go_workers.py` |
| Wire in den Server | `tests/test_contracts_export.py`, `tests/test_wire_examples_export.py` und ein Gleichheitstest gegen die Worker-Kopie |

### 5.4 Risiken

**Sicherheit**
- **Herkunft der Binärdatei:** `curl | sudo bash` lädt eine ausführbare Datei, die als root läuft (Unit läuft als root, `forge-host-worker.service:6`). Die Prüfsumme vom selben Server schützt nicht gegen einen kompromittierten Server. Gegenmittel: Release-Asset plus Attestierung, `--sha256` (3.3).
- **https-Pflicht:** Python und Go akzeptieren `http://` (PROGRESS UW05), das Bearer-Token fährt dann offen. Go bekommt die Prüfung, der Installer hat sie schon (`HTTPS_URL`, `curl --proto '=https'`). Loopback-Ausnahme nötig für die Tests. [unsicher] ob ein zusätzlicher Notausgang per Umgebungsvariable für Entwicklung gewünscht ist.
- **Rechte:**
  - Binärdatei root-eigen, `0755`, nicht beschreibbar durch den Dienst (`ReadWritePaths` enthält sie nicht).
  - Ablage nicht in einem Ordner, den ein anderer Benutzer schreiben darf.
  - Keine Datei in `/tmp` mit festem Namen.
- **Token-Dateien:**
  - Host: `token` und `host.key` mit 0600 in einem Ordner 0700 (Installer erzeugt ihn, `node.sh.tmpl:257`).
  - Windows: der Worker setzt keine ACL auf die Token-Datei (PROGRESS UW08), die Anleitung muss den Weg nennen (`icacls`).
  - Das Windows-Token-Env wird in Go und Python aus Auftragsumgebungen entfernt (`commands.go:96-97`).
- **Windows-Binärdatei:** nicht signiert, SmartScreen warnt [unsicher, nicht geprüft]. Das ist eine Entscheidung für den Nutzer.
- **Dependency Confusion:** im Dockerfile gibt es den Fall aus 0.3. `docs/SECURITY.md:56` nennt das Muster für `forge`.

**Betrieb**
- **UW07 fehlt:** ohne Firewall, Edge, Mesh sind Go-Hosts mit Rolle `apps` unbrauchbar. `doctor` meldet das nicht, weil die Prüfungen fehlen.
- **Go-Build im Image:** braucht Netz für Module. Das Image wird größer (4 Binärdateien, unstripped je rund 10 MB [unsicher, nicht gebaut]).
- **Versionsabgleich:** Pyproject-Versionen (0.1.0, 0.2.0) und Go-Stempel laufen auseinander. Vorschlag: Go bekommt die Server-Version.
- **Review offen:** UW06a M1–M6, UW06b offene Punkte, keine Tests gegen echtes Docker.
- **Beide CI-Windows-Läufe:** Der Python-Gate ist unter Windows seit 2026-11-26 rot (PROGRESS, CI-Eintrag), das Go-Windows-Gate ist grün. Interop-Tests laufen daher nur unter Linux.

### 5.5 Offene Fragen mit Vorschlag

1. **Reihenfolge:** UW09 erst nach UW07a? *Vorschlag:* Ja. Vorbereitungen aus 3.5 vorher, die Umschaltung selbst danach. Rolle `storage` und `db`/`ai` dürfen schon früher auf Go.
2. **Schalter:** Serverweit (`hosting.worker`) und je Knoten (`--worker`)? *Vorschlag:* beides, Standard `python` bis zur Umschaltung.
3. **Programmpfad:** Symlink `/usr/local/bin/forge-host-worker` oder gleicher Pfad wie das venv? *Vorschlag:* Symlink (Rückweg bleibt unversehrt).
4. **Prüfsummen-Vertrauen:** Reicht SHA256 vom selben Server, oder Release-Asset plus Attestierung? *Vorschlag:* erst SHA256 plus `--sha256`, Attestierung im Release, Signatur (minisign) später.
5. **Windows:** Nur Anleitung (Download plus `Get-FileHash`) oder ein `install-win-worker.ps1` vom Server? *Vorschlag:* nur Anleitung, passend zur Karte ("Windows-Anleitung angepasst"). Skript später.
6. **Windows-Binärdatei signieren?** *Vorschlag:* offen lassen und Nutzer fragen; mit Signier-Rechner (§13) wäre es machbar.
7. **`wire.py` in den Server:** jetzt in UW09 oder getrennte Karte? *Vorschlag:* getrennte Karte direkt nach UW09, sonst wächst UW09 um rund 30 Importstellen und blockiert den Rückweg.
8. **Docker-Fake als Programm:** Python-Skript im Testordner (Vorschlag) oder Go-Testbinär mit `TestMain` (Muster `go/hostworker/docker_test.go:28`)? Ein neues `cmd/` bräuchte eine Änderung an `arch_test.go:92-94`. *Vorschlag:* Python-Skript.
9. **Interop dauerhaft in `blackbox/`?** *Vorschlag:* ja, ab UW17, wenn der TS-Server dieselben Verträge bedienen muss.
10. **http-Ausnahme:** Nur Loopback, oder auch ein Schalter für Entwicklung? *Vorschlag:* nur Loopback.
11. **Wheel-Route:** Wie lange? *Vorschlag:* eine Version, mit Warnung im `node.sh --worker python`-Lauf und in den Release-Notizen.
12. **Dockerfile-Befund 0.3:** gleich in UW09 oder als eigene Korrektur? *Vorschlag:* in UW09 mitnehmen, weil dieselbe Datei angefasst wird. [unsicher, ob der Release-Job grün lief]
13. **Go-Stufe aus dem Netz oder vendored?** Das hängt davon ab, ob die Build-Umgebung Zugriff auf den Go-Proxy hat. *Vorschlag:* `go mod download` mit Secret `ca` wie bei npm und pip (`server.Dockerfile:14-16`).


# Decisions of the orchestrator (binding)

UW09 is split: **UW09a** prepares everything without a visible change, **UW09b** is the switch itself.

**UW09a** (after UW07a/b are on the branch; the collected review covers it):
1. Order: tests and code of UW09a need UW07a, because `node.sh` calls `firewall --apply`. No fallback per role: with
   UW07a merged the Go worker can do every role.
2. Switch: `hosting.worker` = `python` (default) or `go`, and `node.sh --worker python|go` for one node. Both are
   checked against the two fixed words. The default stays `python` until UW09b.
3. Path: the unit starts `/usr/local/bin/forge-host-worker`, a symlink that the installer sets to
   `/opt/forge-host/bin/forge-host-worker` (Python) or `/opt/forge-host/go/forge-host-worker` (Go). The way back only
   changes the link. An older unit is rewritten by the next run of `node.sh`, as today.
4. Build: a Go stage in `docker/server.Dockerfile` (`ARG GO_IMAGE`, `go mod download` with the secret `ca`),
   `CGO_ENABLED=0 -trimpath -buildvcs=false -ldflags "-s -w -X main.version=…"`, host worker for linux amd64/arm64,
   Windows worker for windows amd64/arm64, into `/opt/forge-web/workers` with `SHA256SUMS`. The version is the
   server's. The `docker build` line in `update.sh` stays.
5. Routes: `/install/workers/SHA256SUMS` and `/install/workers/{name}` with a fixed list of names; the wheel route stays.
6. Trust: SHA256 from the same server finds broken downloads only, and the guide says so. Whoever wants more passes
   `--sha256` with the value from the GitHub release. The release attaches the binaries and `SHA256SUMS`.
   No attestation and no signing for now (open question for the user before UW09b).
7. https only for `join` and `run` in both Go programs; loopback addresses may use http. No other way out.
8. Interop tests: `tests/test_go_workers.py` with the marker `go_workers` (off by default) and a CI job `go-workers`
   on Linux; stand-in programs (`docker`, `wg`, `dotnet`, `vpk`) as Python scripts that import nothing from the workers.
   First: join, roles, snapshots on a storage node, Windows build/sign/failure/slots, one deployment with the stand-in
   Docker, the round trip of a data folder Python → Go → Python. The other server tests stay as they are: they
   test the server, not the worker.
9. Windows: the guide only (download, `Get-FileHash`, `icacls` for the token file), as a draft in UW09a.

**UW09b** (only after the collected review, its fixes and an installation on a real test machine; needs the user):
default `go`, `docs/EINRICHTUNG.md`, release notes, the wheel for one more version.

**Wire models into the server**: a card of its own (UW09c) when the Python workers go; until then nothing is gained by
two more copies. The new server (phase 4) reads the exported contracts anyway.

**Done at once** (finding 0.3 and 0.5): the server image and the release did not bring `forge-winworker`; pip would have
taken it from PyPI, where the name is free. Fixed with a test that compares the image, its ignore file and the release
with the server's dependencies.
