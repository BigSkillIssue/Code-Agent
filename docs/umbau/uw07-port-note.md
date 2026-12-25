# Port-Notiz UW07 — Host-Worker III (Go): Caddy-Edge, WireGuard-Mesh, Firewall, Android-Gerät

Stand: Branch claude/elegant-tesla-h2iugo, nur gelesen. Python-Quellen: `forge-web/packages/hostworker/src/forge_hostworker/` (kurz `py/`). Go: `forge-web/go/`. Die Python-Tests liegen in `forge-web/tests/`, nicht im Paket.

## 1. Python-Module, API, Aufrufer

| Modul | Z. | Öffentliche API | Aufrufer |
|---|---|---|---|
| `edge.py` | 306 | `LEGAL_PATHS`, `ASK_PORT=47201`, `CADDY_ADMIN`, `CADDY_DATA`, `REFRESH_S=60`; `Upstream`, `LiveApp`; `live_apps`, `running`, `addresses`, `caddy_config`, `app_route`, `download_routes`; `Edge` (`refresh`, `forget`, `changed`, `keep_fresh`, `allowed`, `serve_ask`, `answer`, `close`); `forget_certificates`, `forget_domains`, `folders`, `app_of` | `cli.serve` (`Edge(...)`, `runner.on_change = edge.changed`, `gather(client.serve, edge.keep_fresh)`), `doctor` (`CADDY_ADMIN`) |
| `firewall.py` | 128 | Konstanten (`APP_POOL 10.88.0.0/16`, `BUILD_SUBNET 10.89.0.0/24`, `CHAIN`, `HOST_CHAIN`, `MESH_CHAIN`, `PRIVATE`, `MINING_PORTS`); `rules`, `host_rules`, `restore_script`, `apply`, `jumps`, `mesh_rules`, `mesh_restore_script`, `apply_mesh`, `_run` | `cli.set_firewall`, `doctor.firewall_check` (`CHAIN`, `HOST_CHAIN`, `_run`), `mesh.apply`, `android*.py` (`BUILD_NETWORK`), `runner.py` (`BUILD_NETWORK`, `BUILD_SUBNET`) |
| `mesh.py` | 168 | `MeshNode` (`sync`, `apply`, `syncconf`, `must`, `private_key`), `node_config`, `capture`, `address_in`, `write_private`, `MeshError`, `WG_KEY`, `CONFIG`, `RETRY_S=300` | `cli.serve` (`MeshNode(args.data, config=args.wg_config)`), `client.py` (`await self.mesh.sync(http, revision)` nach jedem Poll, vor dem Job) |
| `mesh_wire.py` | 158 | `MeshPeer`, `MeshRule`, `MeshView`, `mesh_address`, `revision_of`, `wg_quick_config`, Konstanten | `mesh`, `firewall`, Forge Web (`hosting/mesh.py`, nicht Teil von UW07) |
| `android.py` | 105 | `android_args`, `take_bundle`, `android_job`, `bundle_path` | `runner.py` (UW06). Das ist der Gradle-Bundle-Build im gVisor-Container, kein Emulator. |
| `android_device.py` | 298 | `AndroidDevice` (`start`, `build`, `boot`, `act`, `do`, `ui`, `screen`, `close`), `DeviceProblem`, `Element`, `elements`, `find`, `typed`, `KEYCODES` | `device_client` |
| `device_client.py` | 140 | `DeviceClient` (`serve`, `run`, `relay`, `download`, `send`, `report_end`), Protokoll `Device` | `client.role_loops`: nur mit `--devices` und Rolle apps |
| `device_wire.py` | 80 | Modelle `DeviceOffer`, `DevicePoll`, `DeviceAction`, `DeviceNext`, `DeviceAnswer` | Go existiert schon: `go/wire/devicewire` (eine gemeinsame Kopie, UW03) |
| `screens.py` | 19 | `png_size`, `encoded` | `android_device`. In Go: `image/png.DecodeConfig` oder ein 24-Byte-Header-Parser. |

Die Teile in `cli.py`, `doctor.py` und `client.py`:
- **`cli.py`**:
  - `set_firewall(allow, load)`. Ohne `--apply` druckt es `restore_script`, mit `--apply` gibt es `ran: <cmd>` aus. Bei `OSError` kommt `error: ...` auf stderr und Exit 2.
  - `serve()` baut `Edge` nur mit `--apps-domain`. Es setzt `runner.on_change`, startet `serve_ask()` und `gather(client.serve, edge.keep_fresh)`. Beim Ende schließt es den Ask-Server und `edge.close()`.
  - `--devices` und `--wg-config` sind Flags.
  - Das `Downloads`-Objekt wird mit dem `client.http` des Clients gebaut. In Go gehört es dem `API`.
- **`doctor.py`**: `firewall_check` und `caddy_check` fehlen im Go-`doctor.go` noch. Sie gehören zu UW07. Auch `docker_checks` und `worker_check` fehlen, aber die gehören zu UW06.
- **`client.py`**: `role_loops` startet `DeviceClient(self.http, self.runner).serve(stop)` nur mit apps und `--devices`.

## 2. Caddy-Edge

**Admin-API.**
- `CADDY_ADMIN = "http://127.0.0.1:2019"` ist **TCP auf Loopback, kein Unix-Socket**.
- `caddy-api` ist der Name einer systemd-Unit. Sie wird vom Debian-Paket mitgebracht (Annahme, im Repo nicht geprüft) und läuft ohne Caddyfile, vermutlich mit `--resume`. `node.sh` macht `systemctl disable --now caddy; enable --now caddy-api`.
- `caddy_config` schreibt `"admin": {"listen": "127.0.0.1:2019"}` fest ins JSON, auch wenn `Edge(admin=...)` anders gesetzt ist.
- Ein Go-HTTP-Client mit `http://127.0.0.1:2019` reicht. Unix-Socket-Transport ist nicht nötig. Ein optionales Flag dafür gibt es nicht.

**Aufruf.** `POST /load` mit `Content-Type: application/json`, Timeout 30 s, `raise_for_status` (jede Antwort ab 400 ist ein Fehler).

**JSON (`caddy_config(apps, legal_base, ask_port)`).**
```
{admin:{listen:"127.0.0.1:2019"},
 apps:{
  http:{servers:{apps:{listen:[":443"], routes:[ <app_route>... ]}}},
  tls:{automation:{
     on_demand:{permission:{module:"http", endpoint:"http://127.0.0.1:47201/ask"}},
     policies:[{on_demand:true}]}}}}
```
- Es gibt keinen `:80`-Server und keine Issuer-Angabe (ACME-Standard).
- `app_route(app, legal_host, legal_tls, legal_path)`, dabei `legal = urlsplit(legal_base)`, `legal_host = netloc`, `legal_tls = scheme=="https"`, `legal_path = path`:
  - `match:[{host:[app.host, *app.domains]}]`, `terminal:true`.
  - `handle:[ headers, subroute ]`.
  - `headers`: `{handler:"headers", response:{set:{"Strict-Transport-Security":["max-age=31536000"], "X-Content-Type-Options":["nosniff"]}}}`.
  - `subroute.routes = [legal, *download_routes(app.downloads), *app-Routen]`.
- **Legal-Route (Impressum, Datenschutz, Melden, Downloads)** (`--legal-base`, SEC-W4):
  - `match:[{path:["/impressum","/datenschutz","/melden","/downloads"]}]` (exakte Pfade), `terminal:true`.
  - Handler `reverse_proxy` mit `upstreams:[{dial: legal_host}]`. Hat `legal_host` keinen `:`, wird `:443` (https) oder `:80` angehängt.
  - `transport:{protocol:"http"}` plus `tls:{}` bei https.
  - `rewrite:{uri:"<legal_path ohne Schluss-/>/<app>{http.request.uri.path}"}`, also `/legal/<app>/melden`.
  - `headers.request.set`: `Host:[legal_host]` und `X-Forge-App:[app]`.
  - Der Abuse-/Notice-Formularpfad `/melden` (GET/POST) wird so zu Forge Web geleitet (`forge_web/hosting/abuse.py`). Weitere Header setzt der Edge nicht, nur Caddys Standard-`X-Forwarded-For`. Darum sieht Forge Web die Host-Adresse (SEC-W4 offen). Keine Konfigurations-Änderung im Port.
  - Python-Quirk: `legal_host` ist `netloc`. Mit Userinfo oder einem IPv6-Literal ohne Port wird die Dial-Adresse falsch. Go sollte `u.Host`/`u.Port()` nehmen, Userinfo ablehnen und diese Abweichung kommentieren.
- **`download_routes(folder)`:**
  - `/downloads/windows/*`: bei gesetztem `folder` die Kette `rewrite{strip_path_prefix:"/downloads/windows"}`, `headers{Cache-Control:["no-cache"]}`, `file_server{root:folder, hide:[".files.json"]}`. Ohne `folder` nur `static_response 404`. `terminal:true`.
  - `/downloads/*`: `static_response 404`, `terminal:true`.
- **App-Routen:**
  - Ein Eintrag pro Upstream: `match:[{path: ["/*"] bei route "/", sonst [route, route.rstrip("/")+"/*"]}]`, `handle:[reverse_proxy{upstreams:[{dial:"ip:port"}]}]`, `terminal:true`.
  - Die Reihenfolge ist die längste Route zuerst (`-len(route.rstrip("/"))`, stabil). Go braucht `sort.SliceStable`.
  - `Upstream.address` ist die IP aus `docker inspect -f '{{(index .NetworkSettings.Networks "<net>").IPAddress}}' <container>`. Dienste ohne `route` gibt es nicht. Ein leerer `address` lässt den Dienst weg.
- **`live_apps`:**
  - Es läuft über `data_dir/apps/*`. Ordnername `<app>-<env>`, aufgeteilt mit `rpartition("-")`.
  - Danach `runner.state().live`, `runner.saved_plan` und `running()` (`docker container inspect -f {{.State.Running}}` des ersten Dienstes). Ohne laufenden Container wird nichts ausgeliefert.
  - Eigene Domains kommen aus `lifecycle.saved_domains(folder)` (JSON-Liste in `DOMAINS_FILE`).
  - Der Host kommt aus `app_host`: `<app>.<apps_domain>` bzw. `<app>.staging.<apps_domain>`, getrimmt und kleingeschrieben. **`AppHost` fehlt in Go** (`grep` ohne Treffer). UW07 legt es an, etwa in `hostworker`.
- **TLS-Frage (`serve_ask`):**
  - Nur `GET /ask?domain=X` mit genau 3 Request-Zeilen-Teilen. 200 wenn `X.strip(".").lower()` in `self.hosts` (nur die Hosts des *letzten erfolgreichen* Refresh), sonst 404.
  - Antwort `Content-Length: 0`, `Connection: close`, Lesetimeout 5 s.
  - Vor dem ersten Refresh ist `hosts` leer, also kommt 404. In Go reicht `http.Server` auf `127.0.0.1:47201` mit Timeouts.
- **Zertifikats-Aufräumen**, nach jedem erfolgreichen Refresh (`certificates` angegeben):
  - `forget_certificates` löscht in `storage/certificates/*/*` jeden Ordner, dessen Name unter `apps_domain` zu einer `<app>[.staging]` gehört, deren `apps/<app>-<env>` nicht mehr existiert.
  - `forget_domains` merkt sich die eigenen Domains in `data_dir/edge-domains.json`, nicht atomar geschrieben. Es löscht `storage/certificates/*/<domain>` für `before − kept`. Beim ersten Lauf (Datei fehlt) wird nichts gelöscht.
  - Go: das Löschen läuft als root in einem Ordner, in den Caddys User schreiben darf. Es muss über `os.Root` gehen, wie in `downloads.go` (UW05-Lehre). Ein Symlink statt Ordner wird nie gefolgt. Der Domain-Name ist als einzelner Pfadteil zu prüfen (kein `/`, kein `..`, kein Glob-Zeichen). Python globbt mit dem ungeprüften Namen.

**Neu laden (`keep_fresh`).**
- Sofort beim Start, dann alle 60 s (`REFRESH_S`). Das holt auch einen neu gestarteten Caddy zurück, weil `caddy-api` nur `--resume` hat.
- Zusätzlich `Edge.changed` nach jeder Änderung dessen, was läuft (`CHANGES_WHAT_RUNS = release, rollback, stop, start, delete, domains`).
- Jeder `refresh` ruft zuerst `downloads.sync()`. Dessen Fehler (`HTTPError`, `OSError`, `ValueError`) werden nur als Warnung geloggt. Danach kommen `live_apps`, `POST /load`, `hosts` aktualisieren, Zertifikate aufräumen.
- **Fehler:**
  - `changed()` fängt `httpx.HTTPError` und `OSError` und loggt "the edge could not reach Caddy: ...". Der Job scheitert nicht, der nächste Tick versucht es erneut.
  - Andere Ausnahmen (z. B. aus `live_apps`, `ValueError` aus JSON) beenden `keep_fresh` und damit `gather`. In Go alles loggen und weiterlaufen. Das ist eine bewusste Abweichung, ein Test dafür ist nötig.
- Caddy überspringt ein `/load` ohne Änderung (Python-Kommentar). Der Go-Port sendet dasselbe.

## 3. WireGuard-Mesh

**`wg_quick_config(private_key, address, peers, hooks=(), header)`.**
```
# Forge's WireGuard network, written by forge-host-worker; changes are overwritten.
[Interface]
Address = <addr>/24
ListenPort = 51820
PrivateKey = <key>
[PostUp|PostDown = <cmd>]        (hooks: nur Forge Web, ASCII, druckbar)

[Peer]
# <label>
PublicKey = <key>
AllowedIPs = <ip>/32
[Endpoint = <ep>]
[PersistentKeepalive = 25]       (Standard 25; 0 lässt die Zeile weg)
```
- Der Worker nutzt keine Hooks. Der Dateiinhalt endet mit `\n`.
- **Schlüssel:** `wg.key` wird von `join` angelegt (`wg genkey`, 0600). `private_key()` liest und strippt ihn. `key32` prüft ihn vor dem Schreiben. Fehlt die Datei, kommt `MeshError` ("no WireGuard key in ..."), ohne den Schlüssel zu nennen.
- **Adressen:**
  - Mesh `10.90.0.0/24`, Forge Web = `.1`, Knoten `.2`–`.254`. Netz- und Broadcast-Adresse sind verboten, ebenso `.1` für einen Knoten.
  - Der Knoten schreibt `Address = <ip>/24`. Peers bekommen nur `/32`.
  - `INTERFACE = "forge0"`, `WG_PORT 51820`.
- **Go-Export:** `wire/host.MeshAddress` ist exportiert. Netz, `forgeWebIP` und Broadcast sind **unexportiert** (siehe UW03-Notiz). UW07 braucht Prefix-Länge 24, Port 51820, Interface `forge0`, `KeepaliveS` (exportiert). Vorschlag: `host.MeshPrefixBits = 24`, `host.MeshInterface`, `host.MeshListenPort` exportieren (kleine Änderung an `wire/host/mesh.go`) oder als Konstanten in `hostworker` führen. Netz und `forgeWebIP` brauchen kein Export (Validierung läuft schon in `MeshView.Validate`).
- **Anwenden (`MeshNode.apply`, blockierend, in Thread):**
  1. `firewall.apply_mesh(view.rules)`: `iptables-restore --noflush` mit der Kette `FORGE-MESH`, dann Sprünge `INPUT`/`FORWARD -i forge0 -j FORGE-MESH` (per `iptables -C`, sonst `-I`). Das passiert **vor** der Schnittstelle.
  2. `wg show forge0`: Exit 0 heißt up.
  3. Ist die Schnittstelle up und `Address` in der alten Datei ungleich `<addr>/24`: `wg-quick down <config>`.
  4. `write_private(config, text)`: Temp-Datei im selben Ordner (`mkstemp`), chmod 0600, `os.replace`. Der Ordner wird mit 0700 angelegt.
  5. Nicht up: `wg-quick up <config>`. Sonst `wg-quick strip <config>`, die Ausgabe in eine private Temp-Datei (`mkstemp`, 0600) und `wg syncconf forge0 <tmp>`. Die Temp-Datei wird danach gelöscht. Die Datei steht nicht auf `-`/stdin, kein Prozess-Substitut.
  - `capture` läuft mit 60 s Timeout (Exit 124), nicht gefunden = 127. Fehler sind `MeshError("`wg-quick up` failed (exit N)")`, immer ohne Schlüssel.
  - **Rechte:** der Worker läuft als root (Unit `User` fehlt). Die Befehle haben keine zusätzlichen Capabilities. `NoNewPrivileges=true` schadet root nicht.
- **`sync(http, revision)`:**
  - Nichts tun bei `revision==0` oder `==applied`. War `revision==failed` und `clock < retry_at`: nichts.
  - Sonst `GET /api/host/mesh`, `MeshView` validieren, `apply` im Thread.
  - Bei `HTTPError`/`ValueError`/`OSError`: Warnung "again in 300 s", `failed=rev`, `retry_at=now+300`. Eine andere Revision versucht sofort neu.
  - Ohne `view.address` (Knoten nicht im Netz) macht `apply` nichts, `applied` wird trotzdem gesetzt.
  - `applied` lebt nur im Speicher: nach einem Neustart wird einmal neu angewendet (dann `wg show` = up, also nur `syncconf`).
  - Das Go-`MeshSync`-Interface ist `Sync(ctx, api, revision int64) error`. Die Wiederhol-Sperre muss **im Go-`MeshNode`** liegen, der Client loggt Fehler nur. Der Fehler wird zurückgegeben und geloggt, zugleich bleibt `failed` gesetzt.
- **`mesh_revision`:**
  - Der Server schreibt `revision_of(view)` = die ersten 15 Hex-Stellen von SHA-256 über `view.model_dump_json(exclude={"revision"})`, als Zahl (nie 0, bis 60 Bit, darum `int64`).
  - Der Poll-Antwort-`mesh_revision` ist die Revision der Sicht *dieses Knotens*. Der Knoten holt neu, wenn sich seine Sicht ändert.
  - Der Worker berechnet sie nie selbst und vergleicht nur auf Gleichheit.
- **Injektion:**
  - `MeshView`, `MeshPeer`, `MeshRule` haben `extra="forbid"`. `label` muss `^[a-z0-9-]{1,40}$` sein. Der Schlüssel muss 32-Byte-Base64 sein. `allowed_ip` muss `a.b.c.d/32` im Netz sein. `endpoint` läuft durch `endpoint_ok`. Alles andere (Port, Keepalive, Adressen) ist typisiert.
  - **Offenes Problem UW03:** Python (`wire.endpoint_ok`) akzeptiert `[fe80::1%a#b]:80` und `[1.2.3.4:80`.
    - Das `#` fängt in wg einen Kommentar an. Die Zeile bleibt eine Zeile (kein Zeilenumbruch, kein zweites Setting). Aber der Endpunkt wird abgeschnitten oder ungültig, und `wg setconf`/`syncconf` kann scheitern.
    - **Go (`wire.EndpointOK`) lehnt Zonen ab**, also auch `%a#b`. Damit ist das `#`-Beispiel in Go zu. Offen bleibt `[1.2.3.4:80`: `Trim("[]")` macht daraus 1.2.3.4, und die Prüfung `bracketed && Is6` läuft nicht, weil `bracketed` falsch ist (kein `]`). Es wird akzeptiert, ist aber keine Injektion, nur ein kaputter Endpunkt.
    - `PlainDomain` lässt kein `#` zu (Regex, nicht geprüft; ich vermute das, weil die Regex nur Domain-Zeichen kennt).
  - **Empfehlung:** der Go-Renderer prüft vor dem Schreiben noch einmal selbst (Verteidigung in der Tiefe, unabhängig vom Wire): `netip.ParseAddrPort` bzw. `net.SplitHostPort`, danach Zeichenklasse `[0-9A-Za-z.:\[\]-]`, nie `#`, `;`, Leerzeichen, Steuerzeichen. Außerdem eine Prüfung der Gesamtausgabe: kein `\r`, kein `\n` innerhalb eines Wertes. Ein Test mit allen Fällen aus `test_nothing_from_the_server_breaks_into_the_configuration` plus `#`.
  - Der Server-Check ist erst mit dem Server-Port zu beheben (nicht UW07).

## 4. Firewall

Es gibt **nur `iptables`** (`iptables-restore --noflush`, `iptables -C/-I`). Kein nft, kein ufw. Bei der Installation mit ufw öffnet `node.sh` nur UDP 51820 und `allow in on forge0`. Auf Ubuntu 24.04 und Debian 12 ist `iptables` das nft-Backend (nicht geprüft).

`restore_script(allow)` gibt aus (`*filter`, `:FORGE-EGRESS - [0:0]`, `:FORGE-HOST - [0:0]`, `-F` beider, dann die Regeln, `COMMIT`, eine abschließende Leerzeile):
- **`FORGE-EGRESS`** (von `DOCKER-USER`):
  1. `-m conntrack --ctstate RELATED,ESTABLISHED -j RETURN`.
  2. `-m physdev --physdev-is-bridged -j RETURN`.
  3. Pro Quelle in `(10.88.0.0/16, 10.89.0.0/24)`: erst `-s S -d <allow> -j RETURN` für jede `--allow`-Adresse, dann `-s S -d <PRIVATE> -j DROP` für `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10`, `127.0.0.0/8`, `169.254.0.0/16`, `224.0.0.0/4`, `0.0.0.0/8`.
  4. Build-Netz: `-s 10.89.0.0/24 -p udp --dport 53 -j RETURN`; `-p tcp -m multiport --dports 53,80,443 -j RETURN`; `-s 10.89.0.0/24 -j DROP`.
  5. App-Pool: `-p tcp --dport 25 -j DROP`; `-p tcp -m multiport --dports 3333,4444,5555,7777,8888,9999,14444,45700 -j DROP`; `-m conntrack --ctstate NEW -m hashlimit --hashlimit-above 20/sec --hashlimit-burst 100 --hashlimit-mode srcip --hashlimit-name forge-new -j DROP`.
  6. `-j RETURN`.
- **`FORGE-HOST`** (von `INPUT`): `ESTABLISHED,RELATED -j RETURN`; je Quelle `-d <allow> -j RETURN` und `-s S -j DROP`; zuletzt `-j RETURN`.
- **`apply(allow)`:** der Restore, dann `iptables -C DOCKER-USER -j FORGE-EGRESS` und `-C INPUT -j FORGE-HOST`. Fehlt ein Sprung: `-I` an den Anfang. Gedruckt wird `ran: <cmd>`. Ein fehlerhafter Restore oder `-I` führt zu `OSError` und Exit 2. Nicht gefunden = Exit 127 intern.
- **Mesh-Kette** wird **nicht** von `--apply` geladen, sondern von `MeshNode`. `apply_mesh` lädt `FORGE-MESH`: `ESTABLISHED,RELATED -j RETURN`, dann pro Regel `-s <src>/32 -p <tcp|udp> --dport <von[:bis]> -j RETURN`, am Ende `-j DROP`. Sprünge `INPUT`/`FORWARD -i forge0 -j FORGE-MESH`.
- **Validierung `--allow`:** Python prüft nichts. Ein Wert mit Zeilenumbruch könnte Regeln in den `iptables-restore`-Text schmuggeln (nur vom Operator, aber root). Go: `netip.ParseAddr` oder `ParsePrefix` pro Wert, sonst Fehler (Exit 2).
- **`node.sh.tmpl`** (`packages/server/src/forge_web/hosting/install/node.sh.tmpl`):
  - **`set -euo pipefail`** steht in Zeile 11.
  - `start_worker`: bei Rolle apps `run "$VENV/bin/forge-host-worker" firewall --apply` **unter `set -e`**. Beim Go-Worker mit Exit 2 bricht der Installer an dieser Stelle ab (bisher Exit 2 durch `commands.go`). Die Unit hat außerdem `ExecStartPre=.../forge-host-worker firewall --apply`.
  - Danach kommen `systemctl enable/restart` und `doctor ... || warn`. Ohne Go-Firewall (UW07) gibt es also keinen laufenden Dienst. UW09 muss das berücksichtigen.
  - `--allow` übergibt der Installer nie.
  - `open_wireguard` (ufw) und das Unit-File stehen im Template. Der Installer installiert die Python-Wheel (`$VENV/bin/forge-host-worker`). UW09 stellt auf das Go-Binary um.

## 5. Android-Gerät

**Ablauf (`AndroidDevice.start`).** Alles läuft im Python über `runner.docker(...)` (`docker` CLI), nicht über Docker-API.
1. Ohne `/dev/kvm`: `DeviceProblem("this host cannot run Android emulators: it has no /dev/kvm", hint "the admin turns on KVM ...")`. Fehlen `build_image` oder `device_image`: Fehler "the server sent no build or emulator image".
2. `build`: erst `rmtree(work)`, dann `unpack(source, work/src)` (Zip-Slip-geschützt, 2-GB-Grenze). `android/gradlew` muss es geben. `hand_over(work, owner)` per chown, `ensure_build_network()`.
   - `docker run --rm --runtime=runsc --cap-drop ALL --security-opt no-new-privileges --user U --read-only --tmpfs /tmp:rw,exec,size=4096m --network forge-build --memory 6g --cpus 4 --pids-limit 4096 -v <folder>:/app -w /app -e HOME=/tmp -e GRADLE_USER_HOME=/tmp/gradle --label forge.app=A --label forge.role=device-build <build_image> ./gradlew --no-daemon assembleDebug`.
   - Zeitlimit 1800 s. APK = `android/app/build/outputs/apk/debug/app-debug.apk`, kein Symlink, wird nach `work/apk/app-debug.apk` kopiert.
3. `boot`: `docker run -d --rm --name forge-device-<id[:16]> --cap-drop ALL --security-opt no-new-privileges --user U --group-add <gid von /dev/kvm> --device /dev/kvm --read-only --tmpfs /tmp:rw,exec,size=8192m -e HOME=/tmp --network forge-build --memory 4g --cpus 4 --pids-limit 2048 -v <apk_dir>:/apk:ro --label forge.app=A --label forge.role=device <device_image>`.
   - Kein gVisor (kein KVM). Zeitlimit 120 s für `docker run`.
   - Dann `adb wait-for-device` (600 s) und alle 2 s `adb shell getprop sys.boot_completed` bis `1` (höchstens 300 Durchläufe).
   - Image: `docker/android-emulator.Dockerfile` (temurin-17, SDK-Tools 11076708, API 34 `google_apis;x86_64`, AVD `pixel_6`). Skript `forge-emulator` kopiert das AVD nach `/tmp`, startet `emulator -avd forge -no-window -no-audio -no-boot-anim -no-snapshot -no-metrics -gpu swiftshader_indirect -memory 3072 -cores 2`. Der Prozessbaum liegt im Container, Python greift nur per `docker exec <name> adb ...` zu.
4. `adb install -r /apk/app-debug.apk` (300 s). Das Paket kommt aus `offer.package` oder dem ersten `pm list packages -3`-Eintrag. Start mit `adb shell monkey -p <pkg> -c android.intent.category.LAUNCHER 1`, dann 3 s warten, dann erster Screenshot (seq 0, Text "<pkg> runs on the emulator").

**Sitzung (`device_client.py`, `devicewire`).**
- Der Pfad `/api/host/devices` hat diese Endpunkte:
  - `POST /poll` (Long-Poll, `DevicePoll.session` oder `null`).
  - `GET /{id}/source` (das gepackte Commit, nach `data/devices/<id>.tar.gz`).
  - `POST /{id}/next` (`DeviceNext`; 409 heißt Server hat die Sitzung vergessen, Ende).
  - `POST /{id}/answer` (`DeviceAnswer`, Antwort hat evtl. `{"ended": true}`; 409 zählt als ended).
  - `POST /{id}/ended` (Fehlerbericht mit `DeviceAnswer(seq=0, ok=False, error, hint)`).
- `serve`: Poll-Fehler mit Backoff 1 bis 60 s. Pro Host eine Sitzung gleichzeitig, `run` blockiert die Schleife.
- `run`: Download, dann `wait_for(device.start, offer.start_timeout_s)` (900 s Standard, höchstens 7200 s), erste Antwort senden, dann `relay`.
- Fehler: `DeviceProblem` → `ended` mit Text und Hinweis. `TimeoutError` → "the device did not start in time". Sonstige Ausnahme → "the device stopped: <repr>" (500 Zeichen). `finally`: `device.close()` und die Quelldatei löschen.
- `relay`: bis `offer.max_s` (1800 s Standard, höchstens 14400). Ende bei `ended` oder Aktion `stop`. Eine `DeviceProblem` in einer Aktion wird zu `DeviceAnswer(ok=False, error[:2000], hint)`.
- Aktionen:
  - `read`: `uiautomator dump /sdcard/forge-ui.xml`, dann `exec-out cat`, geparst zu Elementen (`kind text name id (x,y,w,h) tappable`), höchstens 50 000 Zeichen.
  - `tap`: Punkt oder Element, gefunden mit `find` (genau, sonst enthaltend; klickbar zuerst). `input tap x y`.
  - `type`: `input text <shlex.quote(text mit %→\%, Leerzeichen→%s)>`, optional `input keyevent 66`.
  - `swipe`: `input swipe` über die Bildschirmmitte, ±1/3, 300 ms, Standard 1080×1920.
  - `key`: `input keyevent <code>` aus `{back 4, home 3, enter 66, tab 61, escape 111, menu 82, delete 67}`.
  - `screenshot`: nur Screenshot.
  - Nach jeder Aktion 0,8 s warten, dann `adb exec-out screencap -p` direkt in `work/screen.png` (der Docker-Wrapper nimmt `out=`, binär), Breite und Höhe aus dem PNG-Kopf, `image_b64`, `media_type image/png`.
- `adb`-Aufrufe: 60 s Timeout, `check=True` wirft `DeviceProblem("adb <cmd> failed: ...")`.
- `close`: `docker rm -f <name>`, `rmtree(work)`.

**Gemeinsam mit Windows (UW08).** Die Windows-`device_client.py` ist laut `diff` fast identisch: nur Präfix `/api/win/devices`, Importe und der Quell-Pfad unterscheiden sich. `device_wire.py` ist byte-gleich (`diff` ohne Ausgabe). In Go hat `winworker/` nur `doc.go`, und `devicewire` ist schon geteilt. Vorschlag: ein gemeinsames Go-Paket (z. B. `go/devicesession` oder `go/devices`) mit `Device`-Interface (`Start`, `Act`, `Close`), `Problem{Msg, Hint}`, `Client{HTTP-Basis, Prefix}` und der Schleife `Serve/Run/Relay`. Die Architektur-Tests (`arch_test.go`) erlauben das: nur `wire` und `crypto` dürfen die Worker nicht importieren. Beide Worker importieren das Paket und setzen nur den Präfix und den `Device`-Maker. Die Absprache mit UW08 ist offen (Frage 4).

## 6. Python-Tests und Zuordnung

Echte Werkzeuge braucht **keiner**. Alle laufen mit Stand-ins (`FakeDocker`, `Caddy().transport()`, `FakeWireGuard`, `EmulatorDocker`).

| Datei | Z. | Inhalt (Zeilen) | Go-Ziel |
|---|---|---|---|
| `test_host_edge.py` | 427 | Edge/Zertifikate 72–112, Host-Namen 114, Legal-Routen 127, Downloads 158, Routen-Reihenfolge aus echtem Release 169 (braucht UW06-Runner); **Firewall-Simulator** `Packet`/`matches`/`verdict` mit `EGRESS_CASES` 230–300 (liest die iptables-Zeilen und wertet sie in Python aus, in Go portierbar); CLI 298–315; Doctor 322–390 (Docker/gVisor, UW06); Runner/`mapped_id` 396–427 (UW06) | UW07: `edge_test`, `firewall_test`, `doctor`-Anteile für Caddy und Firewall. UW06: die Runner-Tests. |
| `test_mesh.py` | 486 | **Server** (Adressen, Policy, `mesh config`, Route 95–285, 433–475): nicht UW07. **Worker:** `test_the_rendered_configuration` 174, Injektion 195–213, `firewall_rules_on_forge0_as_data` 287, Apply/Revision/neue Adresse/Retry 326–410, Poll-Schleife 410 (braucht `LiveServer`, in Go Stand-in-HTTP wie `standin_test.go`), Installer 476 (UW09) | `mesh_test.go`, `meshconf_test.go` |
| `tests/mesh_standin.py` | 115 | Hilfen; `FakeWireGuard` zeichnet `wg`, `wg-quick`, `iptables` auf (nur Aufrufe, schreibt kein echtes WireGuard) | `Exec`-Fake in `helpers_test.go` |
| `test_android_device.py` | 271 | Elemente und `find` 122, Build/Boot/Install mit `EmulatorDocker` 134, Aktionen→`adb` 156, ohne KVM oder mit Build-Fehler 179, Relais mit `LiveServer` 218 | `android_device_test.go`, `device_client_test.go` (Stand-in-Server) |
| `test_doctor.py` | 158 | **Nicht der Worker.** Es testet `forge_web.doctor` (Server-Doctor, Wheel mit Web-UI) | gehört nicht zu UW07 |

Die Doctor-Tests für den Worker stecken in `test_host_edge.py` (322–390).

## 7. Go-Fallstricke

- **Admin-API:** keine Unix-Socket-Besonderheit (TCP Loopback). Der Client braucht einen eigenen Timeout (30 s). Keine Redirects folgen. `Content-Type: application/json` setzen. Ein Status ab 400 ist ein Fehler; den Antworttext (er nennt Caddys Konfigurationsfehler) abgeschnitten loggen, nie die Konfiguration.
- **Datei-Modi `forge0.conf`:** 0600 vom ersten Byte an. `os.CreateTemp` im selben Verzeichnis (0600 schon durch den Standard), `Chmod(0600)` zur Sicherheit, `Write`, `Sync`, `Close`, `os.Rename`. Verzeichnis 0700 (`MkdirAll(0o700)`). Bei Fehler die Temp-Datei löschen. Der Python-Code macht kein `fsync`, ein Absturz nach `replace` kann eine leere Datei hinterlassen (leichte Verbesserung in Go).
- **Dateiname und Schnittstellenname:** `wg-quick up <pfad>` leitet den Namen aus dem Dateinamen ab. Mit einem anderen `--wg-config`-Namen als `forge0.conf` passt `wg show forge0` nicht mehr. Der Go-Port sollte entweder den Basisnamen prüfen oder ihn für den Schnittstellennamen nehmen (Frage 6).
- **Temp-Datei für `wg syncconf`:** `/tmp` ist `PrivateTmp` und 0600, funktioniert unter `ProtectSystem=strict`. Der Inhalt von `wg-quick strip` enthält den privaten Schlüssel, nie loggen, nie in Fehlertexte.
- **root:** Der Worker läuft als root. `iptables`, `wg`, `wg-quick`, `docker` kommen aus dem `PATH`. Die Unit hat `NoNewPrivileges` und `ProtectSystem=strict`; unter `strict` ist nur beschreibbar: `ReadWritePaths=/var/lib/forge-host /run -/var/lib/caddy -/etc/wireguard` (das `-` heißt "falls vorhanden", `PrivateTmp=true`). Ein neuer Pfad (z. B. `/var/lib/caddy/forge-downloads`, `/etc/wireguard`) ist darin schon. Neu zu beachten, falls Go andere Orte nutzt: `/run` ist drin (für z. B. eine PID- oder Socket-Datei).
- **Atomarität:** `edge-domains.json` und Download-Ordner ebenfalls über Temp und Rename schreiben.
- **Emulator-Prozessbaum:** Der Emulator läuft im Container, Go startet nur `docker run -d --rm` und `docker exec`. Ein Abbruch (`ctx` beendet) muss `docker rm -f forge-device-<id>` auslösen, auch wenn `ctx` schon beendet ist. Dafür einen frischen `context.WithTimeout(context.Background(), 60s)` benutzen. Ein hängender `adb` im Container wird durch das Timeout des `docker exec`-Kindprozesses abgebrochen. Dafür `exec.CommandContext` mit `WaitDelay` und gegebenenfalls `Setpgid` und Kill der Gruppe nutzen.
- **Docker-Schnittstelle in Go (`iface.go`):** `Run(ctx, args...)` hat **weder Timeout noch Ausgabe-Datei** (Python hat `timeout=` und `out=`). Screenshots sind binär (`screencap -p`). Go braucht eine Variante für binäre Ausgabe (`[]byte` oder `io.Writer`), dies mit UW06 abstimmen (Frage 5).
- **Zeitlimits:** `docker run` des Emulators 120 s, `adb` 60 s, `wait-for-device` 600 s, Boot-Schleife 300 × 2 s, Install 300 s, Build 1800 s. Ein Abbruch per Timeout liefert im Python Exit 124 mit Text. Das Go-`Docker`-Interface bildet das nicht ab, daher als Fehler oder Code 124 abbilden.
- **Symlinks:** `take_bundle`/APK-Prüfung (`is_symlink`) und `unpack` laufen gegen einen Ordner, den fremder Code beschrieben hat und der als root gelesen wird. In Go `os.Root` oder `O_NOFOLLOW` für jedes Stück des Pfads verwenden, plus `Fstat` auf reguläre Datei.
- **Caddy-Reihenfolge:** `Downloads.Sync` läuft vor `live_apps`, damit `Offered` den neuen Ordner sieht.
- **Beenden:** `keep_fresh` und der Ask-Server müssen auf `ctx` hören. Der Ask-Listener wird danach geschlossen.

## 8. Vorschlag: Dateien (je ≤ 500 Zeilen)

Alle in `go/hostworker/` (Paket `hostworker`, damit `API.callJSON`/`Downloads` direkt nutzbar sind):
- `edge_config.go` (~220): `LiveApp`, `Upstream`, `CaddyConfig`, `appRoute`, `downloadRoutes`, `AppHost`. Reine Funktionen, JSON über `map[string]any` oder getypte Strukturen.
- `edge.go` (~260): `Edge`, `Refresh`, `Changed`, `KeepFresh`, `Allowed`, `ServeAsk`; Quelle der Apps als Interface `LiveSource` (siehe Frage 1).
- `edge_certs.go` (~120): `forgetCertificates`, `forgetDomains` mit `os.Root`, `appOf`.
- `firewall.go` (~230): `Rules`, `HostRules`, `RestoreScript`, `Apply`, `MeshRules`, `ApplyMesh`; `Run`-Typ als `func(ctx, argv, stdin) (int, error)`.
- `meshconf.go` (~120): `WGQuickConfig`, `Address`, `IsolatedEndpoint`-Prüfung.
- `mesh.go` (~230): `MeshNode` (`Sync(ctx, api, revision)`), `WritePrivate`, `addressIn`, Retry-Sperre; erfüllt `MeshSync`.
- `android_device.go` (~330, falls nötig geteilt in `android_args.go` + `android_ui.go` für `Element`, `elements`, `find`, `typed`; `encoding/xml`).
- Gemeinsames Paket (Frage 4): `go/devicesession/client.go` (~200).
- `doctor.go` ergänzen um `FirewallCheck`, `CaddyCheck` (+~60 Zeilen, bleibt unter 500).
- `cmd/forge-hostworker`: `firewallCommand` echt machen (Ausgabe `ran: ...`, Exit 2 bei Fehler), `serve.go` verdrahtet Edge, Mesh und Devices (die Warnung "this worker has no edge yet" entfällt). `--allow` wird ein wiederholtes Flag mit Validierung. `commands.go`/`serve.go` sind jetzt 106/121 Zeilen.

Testdateien (neben dem Code):
- `edge_config_test.go` mit Golden-Dateien in `testdata/caddy/*.json`, erzeugt mit einem kleinen Python-Skript (`scripts/export_caddy_golden.py`, neu, nach dem Vorbild von `scripts/export_wire_*.py`). Verglichen wird semantisch (decodiertes JSON), nicht textlich.
- `edge_test.go` (Fake-Caddy per `httptest`, Fake-Docker, Ask-Server, Fehler und Wiederholung).
- `edge_certs_test.go` (inkl. Symlink-Fälle).
- `firewall_test.go` (Textgleichheit mit Python-Ausgabe von `restore_script`, Simulator `verdict` portiert, `Apply` Sprünge einmal, Fehlerpfade).
- `mesh_test.go` und `meshconf_test.go` (Befehlsfolge wie in `test_mesh.py`, Injektionsfälle, 0600, Neustart bei neuer Adresse, Retry 300 s mit Fake-Uhr).
- `android_device_test.go` und `device_session_test.go`.
- `cmd/forge-hostworker/cmd_firewall_test.go` (Ausgabe, Exit 2 ohne Root).

## 9. Offene Fragen (mit Vorschlag)

1. **UW06-Abhängigkeit:** `live_apps` braucht `HostRunner` (`state`, `saved_plan`, `data_dir`, `service_container`, `network`). Ein Go-Runner existiert noch nicht. *Vorschlag:* `edge` hängt nur an einem kleinen Interface `LiveSource.LiveApps(ctx) ([]LiveApp, error)`. UW07 liefert Stand-in-Tests. UW06 oder ein späteres Kärtchen schreibt `live.go` mit `docker inspect`.
2. **Edge-Fehlerverhalten:** Python beendet `keep_fresh` bei unerwarteten Ausnahmen. *Vorschlag:* in Go alles loggen und im nächsten Tick weitermachen.
3. **`#` und `[1.2.3.4:80` in Endpunkten:** *Vorschlag:* wie in Abschnitt 3: eigene Prüfung im Go-Renderer. Das Server-seitige Problem bleibt für den Server-Port.
4. **Gemeinsame Geräteschleife mit UW08:** *Vorschlag:* ein Paket `go/devicesession` (mit Interface `Device`), das beide Worker nutzen. Das muss UW08 mittragen, sonst entsteht doppelter Code wie in Python (dort bewusst, damit die Worker einander nicht brauchen; mit eigenem Paket tun sie das auch nicht).
5. **`Docker`-Interface:** fehlt Timeout und binäre Ausgabe. *Vorschlag:* UW06 erweitert es um `RunOpts{Timeout, Stdout io.Writer}`; sonst ein eigenes kleines Interface `deviceDocker` in UW07.
6. **`--wg-config`-Dateiname vs. `forge0`:** *Vorschlag:* ablehnen, wenn der Basisname nicht `forge0.conf` ist (Exit 2 mit Hinweis), oder den Namen daraus ableiten.
7. **`AppHost`, Mesh-Konstanten:** *Vorschlag:* `AppHost` nach `wire/host` (reine Funktion, passt zu `app_host` in `wire.py`) mit Python-Vektor. `MeshPrefixBits`, `MeshListenPort`, `MeshInterface` ebenfalls dort exportieren (UW03-Notiz hat das schon vorgesehen).
8. **`legal_base` mit Userinfo oder IPv6-Literal:** *Vorschlag:* in Go `url.Parse`, `u.Host`, Userinfo ablehnen, fehlenden Port ergänzen. Die Abweichung steht kommentiert im Test.
9. **`node.sh` unter `set -e` mit `firewall --apply`:** *Vorschlag:* UW07 muss die Firewall liefern, bevor UW09 den Installer auf das Go-Binary umstellt. Bis dahin bleibt die Python-Wheel im Installer.
10. **Echte Werkzeuge im Test:** *Vorschlag:* optionaler Integrationstest, übersprungen ohne `caddy`, `wg`, `iptables` oder KVM (`exec.LookPath`/`/dev/kvm`). Pflicht sind nur die Stand-in-Tests. Vor allem der Caddy-`rewrite` (Query bleibt erhalten?) und `file_server hide: [".files.json"]` sind mit echtem Caddy zu prüfen (nicht verifiziert).
11. **`--allow`-Adressen:** *Vorschlag:* Adressen und CIDR validieren (Exit 2 mit "not an address: ..."), nichts anderes in die Regeln lassen.
12. **Sitzung auf dem Gerät:** Das Python-Gerät hält eine Sitzung pro Host. *Vorschlag:* beibehalten (ein Emulator ist schwer). Bei Abbruch `docker rm -f` mit frischem Kontext.

## Entscheidungen der Orchestrierung (2026-12-10)

**Reihenfolge und Zuschnitt.** UW07 folgt auf UW06a, denn es braucht dessen Docker-Schnittstelle, `unpack`, `handOver` und den Runner. Es wird geteilt:
- **UW07a: Edge, Firewall, Mesh, Doctor-Teil.**
  - `edge_config.go`, `edge.go`, `edge_certs.go`.
  - `live.go`: `LiveSource`, umgesetzt über den UW06a-Runner.
  - `firewall.go`, `meshconf.go`, `mesh.go`, dazu `FirewallCheck` und `CaddyCheck` in `doctor.go`.
  - In `cmd`: `firewall [--apply] [--allow …]` echt; `serve` verdrahtet Edge (mit `--apps-domain`), Mesh und `runner.OnChange`.
  - In `wire/host`: `AppHost` mit Python-Vektor, `MeshPrefixBits=24`, `MeshListenPort=51820`, `MeshInterface="forge0"`.
  - Golden-Dateien für Caddy kommen aus `scripts/export_caddy_golden.py`.
- **UW07b: Android-Gerät.**
  - `android_device.go` mit `android_ui.go`.
  - Ein gemeinsames Paket `go/devicesession` (Interface `Device`, `Problem`, Client mit `Prefix`, `Serve`/`Run`/`Relay`).
  - Der UW08-Code `winworker/device_client.go` wird auf dieses Paket umgestellt. Die Tests von winworker bleiben unverändert und grün; sie sind das Sicherheitsnetz.
- Beide Teile sind 🔒.

**Antworten auf 9:**
1. **LiveSource:** Interface, die echte Umsetzung über den UW06a-Runner kommt in UW07a.
2. **Fehler im Edge:** loggen und im nächsten Tick weitermachen. Bewusste Abweichung, mit Test.
3. **Prüfung im Renderer:** Der Go-Renderer prüft Endpunkt, Label und Schlüssel selbst. Endpunkt per `SplitHostPort`, erlaubt ist nur `[0-9A-Za-z.:\[\]-]`, nie `#`, `;`, Leerraum oder Steuerzeichen. `[1.2.3.4:80` wird abgelehnt.
4. **Gemeinsames Gerätepaket:** ja, `go/devicesession`, in UW07b.
5. **Docker-Schnittstelle:** Es gilt `DockerStream.RunOut(ctx, w, args...)` aus UW06a. Die Fristen setzt der Helfer `dockerFor` (Code 124).
6. **`--wg-config`:** Der Basisname muss `forge0.conf` sein, sonst Exit 2 mit Hinweis.
7. **Konstanten:** `AppHost` und die Mesh-Konstanten gehören in `wire/host`.
8. **`legal_base`:** Parsen mit `url.Parse` und `u.Host`. Userinfo wird abgelehnt, ein fehlender Port ergänzt.
9. **Installer:** Er bleibt bis UW09 auf der Python-Wheel.
10. **Integrationstest mit echtem Caddy/wg/iptables:** nicht Pflicht. Er kommt als offener Punkt in PROGRESS, besonders `rewrite` mit Query und `file_server hide`.
11. **`--allow`:** Jeder Wert wird mit `netip.ParseAddr` oder `ParsePrefix` geprüft, sonst Exit 2 mit `not an address: …`.
12. **Sitzungen:** eine Sitzung je Host. Beim Abbruch folgt `docker rm -f` mit frischem Kontext.

**Weitere Vorgaben:**
- `restore_script` ist textgleich mit Python. Der Firewall-Simulator aus `test_host_edge.py` wird nach Go portiert.
- `forge0.conf` wird über eine Temp-Datei mit 0600, `Sync` und `Rename` geschrieben, in einem Ordner mit 0700.
- Schlüssel tauchen nie in Logs oder Fehlern auf.
- Zertifikate werden nur über `os.Root` gelöscht. Ein Name muss ein einzelner Pfadteil sein.
