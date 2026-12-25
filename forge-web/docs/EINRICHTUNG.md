# Forge Web einrichten – Schritt für Schritt

Diese Anleitung bringt Forge Web auf einen eigenen Server, sodass du und andere sich im Browser
anmelden (mit Google, Apple, Facebook, GitHub oder E-Mail und Passwort) und mit Forge an Projekten arbeiten können.
Jedes Projekt läuft in einem eigenen, abgeschotteten Docker-Container.

Es gibt zwei Wege:

- **Weg A – Docker Compose (empfohlen, Linux):** Forge Web, die Projekt-Container und Caddy (für
  HTTPS) laufen alle in Docker. Am wenigsten Handarbeit.
- **Weg B – ohne Docker für den Server:** Forge Web läuft als Dienst direkt auf Linux, macOS oder
  Windows. Die Projekte brauchen trotzdem Docker.

Nur zum Ausprobieren auf dem eigenen Rechner reicht: `uv run forge-web serve --dev --fake`
(siehe `README.md`). Das ist nicht für andere Personen gedacht.

---

## 1. Was du brauchst

- Einen Server mit **Linux** (z. B. Ubuntu 24.04 oder Debian 12), mindestens 2 CPU-Kerne, 4 GB
  Arbeitsspeicher und 40 GB Platte. Mehr, wenn viele Leute gleichzeitig arbeiten (pro aktivem
  Projekt rechnet man mit bis zu 2 Kernen und 4 GB).
- Eine **Domain** für Forge, z. B. `forge.example.com`.
- Eine **zweite Domain für die Live-Vorschau**, z. B. `meine-vorschau.de`. Wichtig: am besten eine
  *eigene* Domain, nicht eine Subdomain von Forge. Dann kann eine Vorschau (die ja beliebigen Code
  aus den Projekten ausführt) niemals an die Anmeldung von Forge heran.
- Die Ports **80 und 443** müssen aus dem Internet erreichbar sein (Firewall/Router freigeben).
- Für die KI: mindestens einen **API-Schlüssel** eines Anbieters (z. B. Anthropic, OpenAI oder
  Google). Den trägst du später in der Weboberfläche ein.

### DNS-Einträge anlegen

Beim Anbieter deiner Domains legst du zwei Einträge an (statt `203.0.113.10` die IP deines Servers):

| Name | Typ | Wert |
| --- | --- | --- |
| `forge.example.com` | A | `203.0.113.10` |
| `*.meine-vorschau.de` | A | `203.0.113.10` |

Der Stern ist ein „Wildcard“-Eintrag: Jede Vorschau bekommt ihren eigenen Namen wie
`p5173-ab12cd34ef56ab78.meine-vorschau.de`. Hat der Server auch IPv6, lege zusätzlich
AAAA-Einträge an.

---

## In drei Befehlen

Sind die DNS-Einträge angelegt, richtet ein Skript Weg A (Abschnitt 2) in einem Rutsch ein. Per
SSH auf dem Server:

```bash
git clone -b claude/elegant-tesla-h2iugo https://github.com/BigSkillIssue/Code-Agent.git
cd Code-Agent
sudo forge-web/deploy/install.sh
```

Das Skript installiert Docker, falls es fehlt, und fragt nach deiner Forge-Adresse, der
Vorschau-Domain und deiner E-Mail für die Zertifikate. Daraus schreibt es `forge-web/.env` (nur für
root lesbar) und legt `forge-web.toml` aus der Vorlage an, baut die beiden Images, startet mit
`docker compose up -d`, ruft `forge-web doctor` auf und zeigt am Ende den **Link für das erste
Admin-Konto**.

- Ohne Fragen: `--domain forge.example.com --preview-domain meine-vorschau.de --email du@example.com --yes`.
- `--release` lädt die veröffentlichten Images, statt sie zu bauen; `--dry-run` zeigt nur, was das
  Skript tun würde.
- Eine vorhandene `.env` überschreibt es nie. Ein zweiter Aufruf baut nur neu und startet neu
  (später aktualisierst du mit `update.sh`, Abschnitt 7).
- Den Hauptschlüssel `secret.key` legt Forge Web beim ersten Start selbst im Daten-Volume an. Sichere
  ihn wie in Abschnitt 7 beschrieben.

Weiter geht es mit Abschnitt 3. Was das Skript im Einzelnen tut (und wie es von Hand geht), steht
in Abschnitt 2.

---

## 2. Weg A: Docker Compose (empfohlen)

### 2.1 Docker installieren

```bash
curl -fsSL https://get.docker.com | sudo sh
sudo systemctl enable --now docker
docker compose version          # muss eine Version zeigen
```

### 2.2 Dateien holen

```bash
git clone -b claude/elegant-tesla-h2iugo https://github.com/BigSkillIssue/Code-Agent.git
cd Code-Agent/forge-web
cp deploy/env.example .env
cp deploy/forge-web.example.toml forge-web.toml
```

(Forge Web liegt noch auf dem Branch `claude/elegant-tesla-h2iugo`, nicht auf `main`. Der Branch bekommt
jede Änderung am Forge-Kern automatisch, siehe Abschnitt 7.)

### 2.3 `.env` ausfüllen

Öffne `.env` mit einem Editor (z. B. `nano .env`) und trage ein:

- `FORGE_DOMAIN` – deine Forge-Adresse, z. B. `forge.example.com`
- `PREVIEW_DOMAIN` – die Vorschau-Domain, z. B. `meine-vorschau.de`
- `ACME_EMAIL` – deine E-Mail für die HTTPS-Zertifikate (Let's Encrypt)
- `DOCKER_GID` – die Nummer der Gruppe „docker“. Du bekommst sie mit:

  ```bash
  getent group docker | cut -d: -f3
  ```

Die Felder `GOOGLE_SECRET` und `GITHUB_SECRET` füllst du in Abschnitt 4 und 5.

### 2.4 Die Images bauen (solange es noch kein Release gibt)

Sobald ein Release veröffentlicht ist, lädt `docker compose` die fertigen Images selbst. Bis dahin
baust du sie einmal aus dem Quellcode (dauert ein paar Minuten):

```bash
cd ..   # in den Ordner Code-Agent
docker build -f forge-web/docker/sandbox.Dockerfile -t forge-web-sandbox:local .
docker build -f forge-web/docker/server.Dockerfile -t forge-web:local .
cd forge-web
```

und trägst in `.env` ein:

```bash
FORGE_WEB_IMAGE=forge-web:local
SANDBOX_IMAGE=forge-web-sandbox:local
```

### 2.5 Starten

```bash
docker compose up -d
docker compose logs forge-web
```

In der Ausgabe steht eine Zeile wie

```text
Forge Web: create the first admin account at https://forge.example.com/setup#token=...
```

Öffne diesen Link im Browser und lege das **erste Admin-Konto** an. Der Link funktioniert nur, solange
es noch kein Konto gibt.

### 2.6 Prüfen

```bash
docker compose exec forge-web forge-web doctor
```

`doctor` prüft Docker, das Sandbox-Image, HTTPS, die Vorschau-Domain und die Anmeldeanbieter und sagt
bei jedem Problem, was zu tun ist. `FAIL` muss weg, `WARN` ist ein Hinweis.

---

## 3. Erste Schritte in der Weboberfläche

1. **Zwei-Faktor-Anmeldung einschalten:** unten links auf das Zahnrad (Einstellungen) →
   „Zwei-Faktor-Anmeldung einrichten“. Mit einer Authenticator-App (z. B. Google Authenticator,
   Microsoft Authenticator, 2FAS oder Bitwarden) den Schlüssel eintragen, Code eingeben,
   **Wiederherstellungscodes sicher aufbewahren**. In der Beispiel-Konfiguration müssen Admins das
   tun, bevor sie die Verwaltung benutzen können.
2. **KI-Schlüssel eintragen:** Schild-Symbol (Verwaltung) → „Server-Schlüssel“ → Anbieter wählen und
   den API-Schlüssel einfügen. Wer ihn nutzen darf, stellst du unter „Einstellungen“ (z. B. „Admins
   und Nutzer mit Freigabe“) und pro Person unter „Nutzer“ ein, mit Monatslimit in US-Dollar.
   Alternativ trägt jede Person in ihren Einstellungen einen eigenen Schlüssel ein.
3. **Leute einladen:** Verwaltung → „Einladungen“ → Einladung erstellen und den Link verschicken.
   Unter „Einstellungen“ kannst du die Registrierung auch öffnen (für alle oder nur bestimmte
   E-Mail-Domains, mit oder ohne Freischaltung).
4. **Erstes Projekt:** links „Neues Projekt“ → leer, Git-Repository, ZIP-Datei oder (nur Admins)
   Ordner auf dem Server.

---

## 4. Anmeldung mit Google einrichten (optional)

1. Öffne <https://console.cloud.google.com/> und lege ein Projekt an (oben links „Projekt
   auswählen“ → „Neues Projekt“).
2. „APIs & Dienste“ → „OAuth-Zustimmungsbildschirm“: Nutzertyp **Extern**, App-Name (z. B.
   „Forge“), Support-E-Mail und Kontakt-E-Mail eintragen. Bei den Bereichen (Scopes) reichen
   `openid`, `email` und `profile`. Danach „App veröffentlichen“, damit sich nicht nur
   Test-Nutzer anmelden können.
3. „APIs & Dienste“ → „Anmeldedaten“ → „Anmeldedaten erstellen“ → „OAuth-Client-ID“ →
   Anwendungstyp **Webanwendung**.
4. Unter „Autorisierte Weiterleitungs-URIs“ eintragen:
   `https://forge.example.com/api/auth/oauth/google/callback` (mit deiner Forge-Domain).
5. Google zeigt **Client-ID** und **Clientschlüssel**. Die Client-ID kommt in `forge-web.toml`:

   ```toml
   [auth.providers.google]
   client_id = "1234-abc.apps.googleusercontent.com"
   ```

   Den Clientschlüssel trägst du in `.env` als `GOOGLE_SECRET=...` ein.
6. Neu starten: `docker compose up -d`. Auf der Anmeldeseite erscheint „Weiter mit Google“.

Ein Google-Konto wird mit einem bestehenden Forge-Konto nur verbunden, wenn Google die E-Mail
bestätigt hat und das Forge-Konto dieselbe bestätigte E-Mail hat. Sonst verknüpft man es selbst in
den Einstellungen („Verknüpfte Anmeldungen“).

## 5. Anmeldung mit GitHub einrichten (optional)

1. Auf GitHub: Profilbild → **Settings** → **Developer settings** → **OAuth Apps** →
   **New OAuth App**.
2. *Homepage URL*: `https://forge.example.com`,
   *Authorization callback URL*: `https://forge.example.com/api/auth/oauth/github/callback`.
3. Nach dem Anlegen: **Client ID** kopieren und **Generate a new client secret** klicken.
4. In `forge-web.toml`:

   ```toml
   [auth.providers.github]
   client_id = "Ov23li..."
   ```

   und in `.env`: `GITHUB_SECRET=...`. Danach `docker compose up -d`.

Dieselbe App dient auch dazu, **private Repositories** zu klonen und zu pushen: In den Einstellungen
unter „Git-Zugang“ auf „GitHub für Repositories verbinden“ klicken. GitHub fragt dann zusätzlich die
Berechtigung `repo` an. Der Schlüssel dafür bleibt verschlüsselt auf dem Server und gelangt nie in
die Container der Projekte. Statt GitHub-Anmeldung geht auch ein persönliches Zugangs-Token
(„Fine-grained token“) im selben Abschnitt.

### Mit Apple anmelden (optional)

Dafür brauchst du ein Apple-Entwicklerkonto.

1. Auf developer.apple.com → **Certificates, Identifiers & Profiles** → **Identifiers**: eine
   **App ID** mit der Fähigkeit „Sign in with Apple“ anlegen, dann eine **Services ID** (z. B.
   `com.example.forge.signin`). Bei der Services ID „Sign in with Apple“ einschalten, die Domain
   `forge.example.com` und die Return-URL
   `https://forge.example.com/api/auth/oauth/apple/callback` eintragen.
2. Unter **Keys** einen Schlüssel mit „Sign in with Apple“ anlegen und die Datei
   `AuthKey_<KEY-ID>.p8` herunterladen (das geht nur einmal). Die **Team-ID** steht oben rechts.
3. Die `.p8`-Datei neben `forge-web.toml` legen und in `forge-web.toml` eintragen:

   ```toml
   [auth.providers.apple]
   client_id = "com.example.forge.signin"   # die Services ID
   team_id = "ABCDE12345"
   key_id = "XYZ987WVU6"
   key_file = "/config/AuthKey_XYZ987WVU6.p8"
   ```

   Danach `docker compose up -d`. Forge Web bildet aus dem Schlüssel bei jeder Anmeldung ein
   kurzlebiges Client-Geheimnis; der Schlüssel selbst verlässt den Server nie.

Apple nennt den Namen nur bei der allerersten Anmeldung und erlaubt, die E-Mail-Adresse zu
verbergen („E-Mail verbergen“); dann bekommt das Konto eine Weiterleitungsadresse von Apple.

### Mit Facebook anmelden (optional)

1. Auf developers.facebook.com → **Meine Apps** → **App erstellen** → Anwendungsfall „Personen
   mit ihrem Facebook-Konto authentifizieren“. Unter **Facebook Login** → **Einstellungen** die
   gültige OAuth-Weiterleitungs-URI `https://forge.example.com/api/auth/oauth/facebook/callback`
   eintragen und die Berechtigung `email` hinzufügen.
2. Unter **App-Einstellungen** → **Allgemeines** stehen **App-ID** und **App-Geheimcode**; dort
   auch die Datenschutz-URL eintragen und die App auf **Live** stellen.
3. In `forge-web.toml`:

   ```toml
   [auth.providers.facebook]
   client_id = "1234567890"   # die App-ID
   trust_email = true
   ```

   und in `.env`: `FACEBOOK_SECRET=...`. Danach `docker compose up -d`.

Meta sagt nicht ausdrücklich, ob eine E-Mail-Adresse bestätigt ist. Mit `trust_email = true` zählt
sie als bestätigt: Neue Konten entstehen dann auch über Facebook, und ein Konto, das bisher nur
per Google oder Apple angemeldet war, wird über dieselbe Adresse verbunden. Ohne diese Zeile gehen
nur Facebook-Konten, die jemand angemeldet in den Einstellungen verknüpft hat.

Andere Anbieter (Microsoft Entra, GitLab, Keycloak …) gehen über OpenID Connect, siehe `README.md`.

---

## 6. Weg B: Forge Web ohne Docker für den Server

Die Projekte laufen weiterhin in Docker-Containern, also muss Docker installiert sein. Nur der Server
selbst läuft als normaler Dienst.

### Linux (systemd)

```bash
sudo useradd --system --create-home --home-dir /var/lib/forge-web --groups docker forge-web
sudo mkdir -p /etc/forge-web /opt/forge-web
sudo python3.12 -m venv /opt/forge-web
# Die drei Wheels aus dem Release (forge, forge_sandbox, forge_web):
sudo /opt/forge-web/bin/pip install ./forge-*.whl ./forge_sandbox-*.whl ./forge_web-*.whl
sudo cp deploy/forge-web.example.toml /etc/forge-web/forge-web.toml
sudo cp deploy/forge-web.service /etc/systemd/system/
```

In `/etc/forge-web/forge-web.toml` mindestens eintragen:

```toml
[server]
public_url = "https://forge.example.com"

[preview]
domain = "meine-vorschau.de"
```

Geheimnisse kommen in `/etc/forge-web/forge-web.env` (nur für root lesbar, `chmod 600`):

```bash
FORGE_WEB_GOOGLE_SECRET=...
FORGE_WEB_GITHUB_SECRET=...
```

Starten und den Link für das erste Admin-Konto ansehen:

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now forge-web
sudo journalctl -u forge-web | grep setup
sudo -u forge-web FORGE_WEB_DATA_DIR=/var/lib/forge-web \
  FORGE_WEB_CONFIG=/etc/forge-web/forge-web.toml /opt/forge-web/bin/forge-web doctor
```

Für HTTPS installierst du Caddy (`sudo apt install caddy`), kopierst `deploy/Caddyfile` nach
`/etc/caddy/Caddyfile` und setzt für den Caddy-Dienst die Umgebungsvariablen `FORGE_DOMAIN`,
`PREVIEW_DOMAIN`, `ACME_EMAIL` und `FORGE_UPSTREAM=127.0.0.1:8420` (mit
`sudo systemctl edit caddy`, Abschnitt `[Service]`, Zeilen `Environment=...`).

### macOS (launchd)

Docker Desktop muss installiert sein und laufen. Python 3.12 und die Wheels wie oben in z. B.
`/usr/local/opt/forge-web` installieren, dann `deploy/com.forge.web.plist` anpassen (Pfade) und:

```bash
cp deploy/com.forge.web.plist ~/Library/LaunchAgents/
launchctl load ~/Library/LaunchAgents/com.forge.web.plist
```

### Windows (WinSW)

Am zuverlässigsten ist **WSL2 mit Ubuntu** und darin Weg A. Wer Forge Web direkt unter Windows
betreiben will: Python 3.12 installieren, ein venv in `C:\forge-web\venv` anlegen, die Wheels
installieren, [WinSW](https://github.com/winsw/winsw) als `forge-web-winsw.exe` neben
`deploy\forge-web-winsw.xml` legen und

```powershell
.\forge-web-winsw.exe install
.\forge-web-winsw.exe start
```

Docker Desktop braucht unter Windows einen angemeldeten Benutzer; für einen Server ohne Anmeldung
ist deshalb WSL2 mit Docker Engine besser.

---

## 7. Sichern und aktualisieren

**Was gesichert werden muss:**

- Das Daten-Volume `forge-web_forge-web-data` (Datenbank, Konfiguration) – darin die Datei
  `secret.key`. **Ohne diese Datei sind gespeicherte API-Schlüssel und Tokens verloren.**
- Die Projekt-Volumes `forge-web-<projekt>-workspace` (der Code der Projekte).

```bash
docker run --rm -v forge-web_forge-web-data:/data -v "$PWD":/backup busybox \
  tar czf /backup/forge-web-data.tgz -C /data .
```

### Sicherungen nach jedem Lauf

Nach jedem Lauf des Agenten (und höchstens einmal je 30 Sekunden, `[snapshots] debounce_s`) hält Forge
den Stand des Projekts fest – auch Dateien, die noch nicht committet sind; was `.gitignore` ausschließt,
bleibt draußen. Branch, HEAD und Index der Nutzer werden dabei nicht angefasst. Forge verschlüsselt jede
Sicherung mit einem eigenen Schlüssel des Projekts (er liegt im Tresor von Forge Web, nie auf dem
Speicher-Server) und legt sie dorthin:

- **Auf einen Speicher-Server**, wenn einer verbunden ist: ein Server, den du wie in 11.2 anschließt,
  nur mit `--roles storage` (auch zusätzlich zu anderen Rollen, z. B. `--roles apps,storage`). Er
  speichert die verschlüsselten Dateien unter `/var/lib/forge-host/blobs/` und lässt 10 % der Platte
  frei; `--blob-quota-gb 500` beim Dienst (`forge-host-worker run …`, in seinem Drop-in) begrenzt den
  Platz zusätzlich. Gibt es mehrere, bekommt der mit dem
  meisten freien Platz die nächste Sicherung.
- **Sonst auf dem Forge-Server** unter `<Datenverzeichnis>/snapshots/`; die Seite „Sicherungen“ im
  Projekt sagt das dann. Kommt später ein Speicher-Server dazu, wandern sie von selbst dorthin.

Aufbewahrt wird alles der letzten 48 Stunden, danach eine Sicherung je Tag für 30 Tage und eine je
Woche für 26 Wochen (`keep_all_h`, `keep_daily_days`, `keep_weekly_weeks`). Eine Sicherung, auf der
eine aufbewahrte aufbaut, bleibt ebenfalls. Eine einzelne Sicherung darf höchstens `max_mb` (200 MB)
groß sein; ausschalten lässt sich alles mit `[snapshots] enabled = false`.

**Wiederherstellen:** Im Projekt **Sicherungen** öffnen, bei der gewünschten Sicherung
**Als Branch wiederherstellen** wählen und bestätigen. Forge legt einen neuen Branch
`restore/JJJJ-MM-TT-HHMM` (UTC) mit genau diesem Stand an; der aktuelle Branch und die Dateien bleiben,
wie sie sind. Das dürfen Eigentümer und Bearbeiter, nicht Betrachter; jede Wiederherstellung steht im
Audit-Log.

**Aktualisieren** (Weg A) – ein Befehl im Ordner `Code-Agent`:

```bash
forge-web/deploy/update.sh            # neuen Stand holen, beide Images neu bauen, neu starten
forge-web/deploy/update.sh --release  # stattdessen die veröffentlichten Images laden
```

Das Skript holt mit `git pull` den neuen Stand, baut die Images unter den Namen aus `.env` (Abschnitt 2.4),
startet mit `docker compose up -d` neu und ruft danach `forge-web doctor` auf. Braucht dein Server einen
Spiegel für die Basis-Images, gib ihn mit, z. B.
`DOCKER_BUILD_ARGS="--build-arg PYTHON_IMAGE=mirror.gcr.io/library/python:3.12-slim-bookworm"`.

- Die Datenbank wird beim Start automatisch auf den neuen Stand gebracht.
- **Projekte behalten ihre Dateien.** Jedes bekommt das neue Forge beim nächsten Start seiner Sandbox. Eine
  gerade laufende Sandbox (mit laufenden Chats) wird nicht unterbrochen; sie wechselt nach ihrem
  Leerlauf-Stopp.
- `forge-web doctor` zeigt mit „The sandbox's Forge is this server's“, dass Server und Sandbox-Image
  dasselbe Forge haben.

**Woher die neuen Stände kommen:** Änderungen am Forge-Kern landen auf `main`. Nach jedem solchen Push
mischt der GitHub-Workflow „Forge Web sync“ sie in den Forge-Web-Branch, prüft Forge Web damit und
übernimmt sie nur, wenn alles grün ist. Geht das nicht (Konflikt, rote Tests), öffnet er im Repository ein
Issue „Forge Web: Kern-Änderung nicht übernommen“. Was übernommen ist, holst du mit `update.sh` auf den
Server.

---

## 8. Wenn etwas nicht geht

| Problem | Lösung |
| --- | --- |
| Die Seite lädt nicht, Zertifikatsfehler | DNS-Einträge prüfen (`nslookup forge.example.com`), Ports 80/443 offen? `docker compose logs caddy` |
| „The sandbox image … is missing“ | Sandbox-Image ziehen oder bauen (2.4), `SANDBOX_IMAGE` in `.env` prüfen |
| „The Docker daemon is not reachable“ | `DOCKER_GID` in `.env` stimmt nicht; neu ermitteln (2.3) |
| Vorschau zeigt „This preview is private“ | Vorschau aus Forge heraus öffnen (Tab „Vorschau“). In Safari ggf. „In neuem Tab öffnen“ nutzen |
| Vorschau lädt nicht | Wildcard-DNS `*.meine-vorschau.de` prüfen, `forge-web doctor` |
| Anmeldung mit Google/GitHub fehlt | Client-Geheimnis in `.env` gesetzt? `forge-web doctor` zeigt es |
| Admin kommt nicht in die Verwaltung | Zwei-Faktor-Anmeldung in den Einstellungen einschalten |
| Zwei-Faktor-Handy verloren | Wiederherstellungscode nutzen, oder ein anderer Admin schaltet es unter „Nutzer“ aus |

Logs ansehen: `docker compose logs -f forge-web`.

---

## 9. Apple-Apps: einen Mac anschließen (optional)

Forge kann fertige, native Apps für **iPhone, iPad, Mac und Apple Watch** bauen (Swift und SwiftUI).
Xcode gibt es nur für macOS, deshalb braucht Forge Web dafür mindestens einen Mac. Der Mac
verbindet sich **von selbst** mit deinem Server (nur ausgehend): Du musst am Mac keinen Port öffnen,
und er kann auch zu Hause oder bei einem Mac-Vermieter stehen.

So läuft es ab: Wer in Forge ein Projekt „Apple-App“ anlegt, bekommt eine SwiftUI-Vorlage für alle
vier Geräte. Jeder Bau, jeder Test und jedes Bildschirmfoto geht als Auftrag an einen Mac. Dort
läuft jedes Projekt in einer **eigenen macOS-VM** (mit Tart), getrennt vom Mac selbst und von
anderen Projekten. Ein unabhängiger Prüfer vergleicht Anfrage, Plan und fertige App mit Apples
Richtlinien; am Ende gibst du die App auf der Seite „Zur Freigabe“ selbst frei.

### 9.1 Einen Mac mieten

Jeder Mac mit **Apple-Chip (M1 oder neuer)** geht, auch ein gemieteter Cloud-Mac. Achte auf:

- **macOS 15** oder neuer, **mindestens 16 GB** Arbeitsspeicher, **mindestens 200 GB** Platte
  (Xcode und die Simulatoren brauchen viel Platz),
- **SSH-Zugang** (zum Einrichten) und einen Benutzer mit Admin-Rechten.

Ein Mac baut höchstens **zwei Projekte gleichzeitig** (Apples Lizenz erlaubt zwei macOS-VMs pro
Mac); weitere Aufträge warten, bis einer frei wird. Für mehr Leute einfach einen zweiten Mac
anschließen.

### 9.2 Werkzeuge installieren

Per SSH auf dem Mac:

```bash
# Homebrew, falls noch nicht da: siehe https://brew.sh
brew install cirruslabs/cli/tart cirruslabs/cli/softnet
curl -LsSf https://astral.sh/uv/install.sh | sh
```

- **Tart** startet die macOS-VMs.
- **softnet** sorgt dafür, dass eine VM ins Internet kommt (für Swift-Pakete), aber **nicht** an
  den Mac und dein restliches Netz.

### 9.3 Forge auf den Mac bringen

Lege die beiden Wheels aus dem Release in einen Ordner, z. B. `~/forge-wheels`:
`forge-….whl` (Forges Kern) und `forge_macworker-….whl` (der Mac-Dienst). Dann:

```bash
cd ~/forge-wheels
uv tool install --python 3.12 ./forge_macworker-*.whl --with ./forge-*.whl
```

Wichtig: Gib die Dateien so an wie oben. Auf PyPI gibt es ein fremdes Paket, das auch „forge“
heißt; ein einfaches `uv tool install forge-macworker` würde das falsche erwischen.

### 9.4 Das VM-Image vorbereiten

Forge braucht ein macOS-Image mit Xcode. Cirrus Labs stellt fertige Images bereit; Forge legt davon
eine Kopie an und installiert XcodeGen, uv und den Auftrags-Runner hinein:

```bash
forge-mac-worker prepare-image --from ghcr.io/cirruslabs/macos-sequoia-xcode:latest \
  --name forge-xcode --wheels ~/forge-wheels
forge-mac-worker check
```

Das Herunterladen dauert beim ersten Mal (das Image ist rund 50 GB groß). `check` sagt
„this Mac is ready“, wenn alles da ist, sonst, was fehlt.

### 9.5 Den Mac in Forge anmelden

1. In Forge: **Verwaltung → Apple → Mac hinzufügen**, einen Namen eingeben (z. B. `mac-mini-1`).
2. Forge zeigt **einmalig** einen Schlüssel und den Befehl zum Starten. Lege den Schlüssel auf dem
   Mac in eine Datei, die nur du lesen kannst:

   ```bash
   nano ~/.forge-mac-token        # Schlüssel einfügen, speichern
   chmod 600 ~/.forge-mac-token
   ```

3. Zum Ausprobieren im Vordergrund starten:

   ```bash
   forge-mac-worker run --server https://forge.example.com --token-file ~/.forge-mac-token
   ```

   In der Verwaltung steht der Mac jetzt als **verbunden**.

4. Auf derselben Seite: **„Apple-Apps auf den Macs dieses Servers bauen“** einschalten, festlegen,
   **wer** bauen darf (nur Admins, Freigegebene oder alle) und wie viele **Mac-Minuten** jede Person
   im Monat hat. Optional ein eigenes **Prüfer-Modell** eintragen (z. B. `openai/gpt-5`): Der
   Richtlinien-Prüfer sollte ein anderes Modell sein als das, das die App baut, damit er nicht
   dieselben blinden Flecken hat.

Wer einen Schlüssel verliert: Mac in der Verwaltung löschen und neu hinzufügen; der alte Schlüssel
gilt dann nicht mehr.

### 9.6 Den Mac-Dienst dauerhaft laufen lassen

Damit der Dienst nach einem Neustart von selbst startet, legst du einen launchd-Dienst an. Datei
`~/Library/LaunchAgents/de.forge.mac-worker.plist` (Benutzername und Server anpassen):

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>de.forge.mac-worker</string>
  <key>ProgramArguments</key>
  <array>
    <string>/Users/DEINNAME/.local/bin/forge-mac-worker</string>
    <string>run</string>
    <string>--server</string><string>https://forge.example.com</string>
    <string>--token-file</string><string>/Users/DEINNAME/.forge-mac-token</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict><key>PATH</key><string>/opt/homebrew/bin:/usr/bin:/bin</string></dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardErrorPath</key><string>/Users/DEINNAME/Library/Logs/forge-mac-worker.log</string>
</dict>
</plist>
```

```bash
launchctl load ~/Library/LaunchAgents/de.forge.mac-worker.plist
tail -f ~/Library/Logs/forge-mac-worker.log
```

Damit die VMs laufen, muss der Benutzer **angemeldet** sein (bei einem Cloud-Mac: automatische
Anmeldung in den Systemeinstellungen einschalten).

### 9.7 Ohne VMs: der Direktmodus

`forge-mac-worker run … --direct` baut ohne VM direkt auf dem Mac. Das ist nur für Macs gedacht,
auf denen ausschließlich **deine eigenen, vertrauenswürdigen Projekte** gebaut werden, und für die
automatischen Tests (GitHubs Macs können keine VMs starten). Für einen Server, auf dem andere
Leute arbeiten, immer mit VMs.

### 9.8 Für den App Store: das Apple-Entwicklerkonto

Bauen, Testen und Bildschirmfotos gehen ohne Konto. Für **TestFlight und den App Store** brauchst
du eine Mitgliedschaft im **Apple Developer Program** (99 $ im Jahr, <https://developer.apple.com/programs/>)
und einen **App-Store-Connect-Teamschlüssel**:

1. <https://appstoreconnect.apple.com> → **Benutzer und Zugriff → Integrationen → App Store Connect
   API → Teamschlüssel** → **Schlüssel generieren**, Zugriff **Admin** (Forge legt Zertifikate und
   Profile an; mit „App-Manager“ lehnt Apple das ab).
2. Die Datei `AuthKey_….p8` herunterladen (das geht **nur einmal**) und sicher aufbewahren; die
   **Schlüssel-ID**, die **Aussteller-ID** (Issuer ID) und deine **Team-ID** (developer.apple.com →
   Konto → Mitgliedschaft) brauchst du gleich.
3. In Forge Web: **Einstellungen → App Store Connect** → die IDs eintragen, die `.p8`-Datei wählen,
   **Speichern**. Forge prüft den Schlüssel sofort.

Der Schlüssel wird verschlüsselt gespeichert und kommt nie in eine VM oder die Sandbox eines
Projekts; nur der Server signiert damit.

**Einmal von Hand in App Store Connect** (das kann Apples API nicht):

- **Vereinbarungen** annehmen (Geschäft → Vereinbarungen), sonst lehnt Apple jeden Upload ab.
- **EU-Händlerstatus** (Digital Services Act) angeben (Geschäft → Händlerstatus), sonst erscheint die
  App in der EU nicht.
- Den **App-Eintrag** anlegen: Apps → **+ → Neue App**, Plattformen iOS und macOS, Name, Sprache,
  SKU (frei wählbar) und die **Bundle-ID** deiner App. Startest du zuerst ein Release, registriert
  Forge die Bundle-ID und sagt dir, dass der App-Eintrag noch fehlt; danach steht die ID zur Auswahl.
- **App-Datenschutz** beantworten (App → App-Datenschutz). Forges Entwurf der Store-Texte listet,
  welche Daten die App erhebt; übertrage das dort.
- In **TestFlight → Interne Tests → Forge** dich selbst als Tester hinzufügen (die Gruppe legt Forge
  beim ersten Release an).

**Der Weg in Forge Web** (Seite „Zur Freigabe“ → „Zum Veröffentlichen“):

1. **Zu TestFlight**: Forge baut genau den freigegebenen Commit, signiert ihn in einer eigenen VM und
   lädt ihn hoch; nach Apples Verarbeitung ist er in TestFlight.
2. **Store-Texte** prüfen und speichern (Support- und Datenschutz-URL sind Pflicht).
3. **Für den App Store vorbereiten** mit deinem Kontakt für App Review: Forge füllt die Version aus und
   lädt Bildschirmfotos aller Geräte in Apples Größen hoch. Eingereicht ist damit noch nichts.
4. **Bei Apple einreichen** – nur nach deiner Bestätigung. Forge zeigt, was App Review sagt.
5. **Im App Store veröffentlichen**, wenn Apple die Version freigegeben hat – wieder nur auf deinen
   Klick.

**In-App-Käufe einer gehosteten App:** Verkauft die iPhone-App einer gehosteten App digitale
Inhalte (mit StoreKit 2, wie Apple es verlangt), trägst du in App Store Connect unter **App →
App-Informationen → App Store-Server-Benachrichtigungen** für Produktion und Sandbox die Adresse
`https://<deine Forge-Web-Adresse>/api/apple/notifications/<Name der App>` ein, **Version 2**.
Forge Web nimmt nur Benachrichtigungen an, die Apple signiert hat (geprüft bis zu Apples
Root-Zertifikat), zählt jede einmal und sagt der App über ihr Zahlungs-Relay, was ihre Kunden
gekauft haben; Sandbox-Käufe gehen an Staging, echte an die Produktion.

### 9.9 Wenn etwas nicht geht

| Problem | Lösung |
| --- | --- |
| Mac steht als „nicht verbunden“ | `forge-mac-worker run …` läuft? Server-Adresse richtig (mit `https://`)? Log ansehen |
| „no Mac is connected to this server“ im Chat | Mac-Dienst starten (9.5) und in der Verwaltung prüfen |
| „Apple builds are turned off“ | Verwaltung → Apple → „Apple-Apps … bauen“ einschalten |
| „you may not build Apple apps“ | Unter Verwaltung → Apple bei der Person „Darf Apple-Apps bauen“ anhaken |
| „Mac minutes of this month are used up“ | Minuten pro Monat erhöhen oder bis zum nächsten Monat warten |
| `check`: „the image … does not exist“ | `prepare-image` ausführen (9.4) |
| `check`: „softnet is missing“ | `brew install cirruslabs/cli/softnet` |

---

## 10. Sicherheit in Kürze

- **Der Docker-Zugang ist so mächtig wie root.** Forge Web braucht ihn, um Projekt-Container zu
  starten. Betreibe Forge Web deshalb auf einem eigenen Server (oder einer eigenen VM), auf dem
  sonst nichts Wichtiges läuft.
- **gVisor** (`runsc`) macht die Container noch sicherer; `forge-web doctor` sagt, ob es installiert
  ist. Anleitung: <https://gvisor.dev/docs/user_guide/install/>.
- Die **Vorschau-Domain** soll eine eigene Domain sein (siehe Abschnitt 1).
- **Zwei-Faktor-Anmeldung** für Admins einschalten (Standard in der Beispiel-Konfiguration).
- **Docker-Daten auf eine eigene Partition** legen (`data-root` in `/etc/docker/daemon.json`).
  Forge Web misst den Platz der Projekte alle paar Minuten und stoppt Projekte über ihrer Quote;
  dazwischen kann ein Projekt kurz mehr schreiben. Auf einer eigenen Partition legt eine volle
  Platte dann nie den Server selbst (und seine Datenbank) lahm.
- **Cloud-Metadaten sperren**: Git-Aufträge (Klonen, Push, Pull) laufen in kurzen Containern im
  normalen Docker-Netz. Auf Cloud-Servern den Zugriff aus Docker-Netzen auf `169.254.169.254` und
  auf interne Dienste des Hosts per Firewall sperren, z. B.
  `iptables -I DOCKER-USER -d 169.254.169.254 -j DROP`.
- Lokale Modell-Server (Ollama, LM Studio, vLLM) bietet Forge Web nur an, wenn ein Admin ihre
  Adresse unter `[gateway.upstreams]` einträgt, z. B. `ollama = "http://gpu-rechner:11434/v1"`.
- Regelmäßig **sichern** (Abschnitt 7) und **aktualisieren**.
- Mehr dazu: `docs/SECURITY.md`.

---

## 11. Eigene Apps hosten: einen App-Server anschließen (optional)

Forge kann fertige Produkte bauen: Server, Datenbank und Web-App (Projektart „App“). Damit sie
für alle erreichbar sind, laufen sie auf einem **eigenen Linux-Server, dem App-Server**. Er holt
sich seine Aufträge selbst bei Forge Web ab (nur ausgehend, wie der Mac in Abschnitt 9), baut jede
Version in einem Wegwerf-Container und startet sie abgeschottet. Jede App bekommt eine eigene
Adresse mit HTTPS, z. B. `shop.meine-apps.de` (live) und `shop.staging.meine-apps.de` (zum Testen).

> **Wichtig:** Der App-Server ist **nie derselbe Rechner wie Forge Web.** Die Apps sind fremder
> Code; der Forge-Web-Server hält den Docker-Zugang und alle Schlüssel. Nimm einen eigenen Server
> (oder eine eigene VM bei deinem Anbieter).

Ein Server kann mehr als Apps: Jeder bekommt beim Anschließen eine oder mehrere **Rollen**
(`apps` für die Apps, `db` für Datenbanken, `ai` für eigene KI-Modelle, `storage` für
Sicherungen). Dieser Abschnitt beschreibt vor allem die Rolle `apps`.

### 11.1 Der Server

- **Linux** mit x86-64 oder ARM64, am besten **Ubuntu 24.04** oder **Debian 12**.
- Mindestens **4 CPU-Kerne, 8 GB Arbeitsspeicher, 80 GB Platte**. Pro App rechnet man mit
  1 Kern und 1 GB (Server, Web und Datenbank zusammen); mehr, wenn die Apps viel genutzt werden.
- Die Ports **80 und 443** aus dem Internet erreichbar, **SSH** am besten nur von deiner Adresse.
- Nichts anderes Wichtiges auf diesem Server.

### 11.2 Ein Befehl auf dem neuen Server

In Forge: **Verwaltung → Server → Server hinzufügen**, einen Namen eingeben und die Rollen wählen.
Forge zeigt **einmalig** einen Befehl mit einem **Beitrittscode** (er beginnt mit `fjn_`, gilt
24 Stunden und nur ein einziges Mal). Den führst du per SSH auf dem neuen Server aus:

```bash
curl -fsSL https://forge.example.com/install/node.sh | sudo bash -s -- --code fjn_… --roles apps
```

Für die Rolle `apps` hängst du die Apps-Domain aus 11.3 an, falls sie noch nicht in Forge Webs
Einstellungen steht (`[hosting] apps_domain`): `--apps-domain meine-apps.de`. Das Skript

- prüft, dass es als root auf **Ubuntu 24.04** oder **Debian 12** läuft (andere Systeme: siehe
  Anhang),
- installiert **Docker** (falls es fehlt) und **wireguard-tools**,
- für `apps`: **gVisor** (`runsc`, mit Prüfsumme), die Docker-Einstellungen aus
  `deploy/host/daemon.json` und **Caddy** mit `caddy-api`,
- für `ai`: prüft den NVIDIA-Treiber (`nvidia-smi`) und das NVIDIA Container Toolkit und warnt
  deutlich, wenn eines fehlt (beides installierst du selbst),
- legt `/opt/forge-host` mit dem App-Dienst an (das Wheel kommt von deinem Forge Web,
  `/install/forge_hostworker.whl`) und `/var/lib/forge-host` (nur für root lesbar),
- meldet den Server mit dem Code bei Forge Web an (`forge-host-worker join`: Schlüssel erzeugen,
  Token abholen und speichern),
- richtet den Dienst `forge-host-worker` mit den Adressen von Forge Web ein, lädt die Firewall,
  startet ihn und ruft am Ende `doctor` auf.

Das Skript darfst du jederzeit noch einmal ausführen: Was schon da ist, bleibt; der App-Dienst wird
erneuert und neu gestartet. Hat der Server schon seinen Token, braucht es keinen Code mehr.
`--dry-run` zeigt jeden Befehl, ohne etwas zu ändern. `--endpoint 198.51.100.20:51820` nennt die
Adresse, unter der andere Server diesen über WireGuard erreichen.

Wer jeden Schritt selbst machen will (oder ein anderes Linux hat), findet ihn im **Anhang: App-Server
von Hand einrichten** am Ende dieser Anleitung.

#### Forges WireGuard-Netz

Die Server sprechen untereinander nur über ein eigenes WireGuard-Netz, `10.90.0.0/24` auf der
Schnittstelle `forge0`. Forge Web selbst hat `10.90.0.1`, jeder Server bekommt beim ersten Kontakt
automatisch eine Adresse (sie wird wieder frei, wenn der Server entfernt wird). Der App-Dienst
schreibt `/etc/wireguard/forge0.conf` selbst und lässt auf `forge0` nur durch, was Forges feste
Regeln erlauben: App-Server → Datenbank-Server (Postgres), Forge Web → KI-Server (Modelle);
Speicher-Server nehmen nichts an, alles andere wird verworfen.

Auf dem **Rechner von Forge Web** richtest du das Netz einmal ein (und nach jedem neuen Server
noch einmal, damit er ihn kennt):

```bash
sudo apt install wireguard-tools
sudo sh -c 'cd /pfad/zu/Code-Agent/forge-web && docker compose exec -T forge-web forge-web mesh config > /etc/wireguard/forge0.conf'
sudo chmod 600 /etc/wireguard/forge0.conf
sudo wg-quick up forge0          # beim ersten Mal; danach: sudo wg syncconf forge0 <(wg-quick strip forge0)
sudo systemctl enable wg-quick@forge0
```

Ohne Docker heißt der Befehl einfach `forge-web mesh config > /etc/wireguard/forge0.conf`. Die Datei
enthält Forge Webs **privaten WireGuard-Schlüssel** (er wird aus `secret.key` abgeleitet, nirgends
gespeichert und nie protokolliert): nur für root lesbar lassen und nicht weitergeben.

Auf **allen Servern** (Forge Web und jeder Knoten) muss **UDP 51820** von den anderen Servern
erreichbar sein. Ist `ufw` aktiv, öffnen `deploy/install.sh` und das Knoten-Skript den Port selbst;
sonst gibst du ihn in der Firewall deines Anbieters frei. Läuft Forge Webs Domain über einen
Proxy wie Cloudflare, erreicht UDP ihn so nicht: Dann sollte jeder Knoten mit `--endpoint IP:51820`
angeschlossen sein, damit Forge Web die Verbindung aufbaut.

### 11.3 DNS und die Apps-Domain

Nimm für die Apps eine **eigene Domain**, z. B. `meine-apps.de` – nicht die von Forge und nicht die
der Vorschau. Lege beim Domain-Anbieter zwei Wildcard-Einträge an (statt `198.51.100.20` die IP
des App-Servers):

| Name | Typ | Wert |
| --- | --- | --- |
| `*.meine-apps.de` | A | `198.51.100.20` |
| `*.staging.meine-apps.de` | A | `198.51.100.20` |

Hat der App-Server IPv6, lege zusätzlich AAAA-Einträge an.

**Die Public Suffix List (dringend empfohlen).** Alle Apps teilen sich `meine-apps.de`. Ohne
weiteres dürfte eine App Cookies für die ganze Domain setzen und damit die Anmeldung einer anderen
App stören. Browser verhindern das, wenn die Domain in der **Public Suffix List** steht, dann gilt
jede `app.meine-apps.de` als eigene Website (so machen es auch GitHub Pages und Heroku):

1. Beim Domain-Anbieter einen TXT-Eintrag `_psl.meine-apps.de` mit dem Link zu deinem Antrag
   anlegen (den bekommst du in Schritt 2).
2. Auf <https://github.com/publicsuffix/list> einen Pull Request stellen: im Abschnitt
   **PRIVATE DOMAINS** die zwei Zeilen `meine-apps.de` und `staging.meine-apps.de`, mit deinem
   Namen als Betreiber. Die Regeln stehen in der Vorlage des Pull Requests.
3. Die Aufnahme dauert einige Wochen, bis sie in allen Browsern ankommt. Bis dahin laufen die Apps
   trotzdem; Forges Vorlage setzt ihre Cookies ohnehin nur für die eigene Adresse.

Die Domain muss danach **dauerhaft** bei dir bleiben; ein Eintrag in der Liste lässt sich nur
langsam wieder entfernen.

### 11.4 Was auf dem App-Server läuft

**Docker mit gVisor.** Die Einstellungen aus `deploy/host/daemon.json` sorgen für

- **gVisor** als Laufzeit `runsc`: Jede App läuft mit einem eigenen kleinen Kernel, nicht direkt
  auf dem Linux des Servers. Ohne `runsc` startet der App-Dienst gar nicht erst.
- **User-Namespaces** (`userns-remap`): Auch „root“ in einem Container ist auf dem Server nur ein
  unbedeutender Benutzer.
- **Ein fester Adressbereich** (`10.88.0.0/16`) für die Netze der Apps; die Firewall kennt ihn.

Docker legt beim Neustart den Benutzer `dockremap` und seine Einträge in `/etc/subuid` und
`/etc/subgid` selbst an. Eine vorhandene `/etc/docker/daemon.json` hebt das Skript als
`daemon.json.before-forge` auf.

**Caddy (HTTPS für jede App).** Caddy nimmt die Anfragen an und holt für jede App automatisch ein
Zertifikat von Let's Encrypt, aber **nur für Apps, die der App-Dienst als live meldet**. So kann
niemand mit erfundenen Namen Zertifikate für deinen Server anfordern. `caddy-api` startet Caddy
ohne Caddyfile und merkt sich die letzten Einstellungen über einen Neustart hinweg. Die
Admin-Schnittstelle hört nur auf `127.0.0.1:2019`, also nur auf dem Server selbst.

**Impressum, Datenschutz und „Inhalt melden“** liefert Caddy für jede App von Forge Web aus, unter
festen Adressen (`/impressum`, `/datenschutz`, `/melden`). Eine App kann diese Seiten weder
entfernen noch überdecken.

**Die Laufzeit-Images.** Die Apps laufen auf festen Images (Python mit uv, Node, und eines für
statische Web-Seiten), die jedes Release mitbringt (`ghcr.io/bigskillissue/forge-runtime-python:3.12`,
`…-node:22`, `…-static:1`). Der App-Server lädt sie beim ersten Deploy selbst. Wer eigene baut
(`docker/runtime-*.Dockerfile`), trägt sie in Forge Webs Einstellungen unter `[hosting.images]`
ein.

**Die Firewall.** Vor jedem Start lädt der Dienst die Regeln für die Apps
(`forge-host-worker firewall --apply`; ohne `--apply` zeigt der Befehl die Regeln nur an). Sie
erlaubt einer App das Internet, aber

- keine privaten Netze und keine Cloud-Metadaten (`169.254.169.254`),
- keine andere App und nicht den Server selbst (SSH, Caddys Admin-Schnittstelle),
- keinen Mailversand über Port 25 (Mails gehen nur über Forges Mail-Relay),
- keine bekannten Mining-Ports und nur eine begrenzte Zahl neuer Verbindungen pro Sekunde.

Die Wegwerf-Container, die eine Version bauen (z. B. `npm install`), bekommen keine Geheimnisse und
erreichen nur DNS, HTTP und HTTPS (die Paket-Server). Braucht eine App einen Dienst in einem
privaten Netz (etwa Forges Mail-Relay), gibst du ihn mit `--allow 10.1.2.3` frei
(`ExecStartPre` in `systemctl edit forge-host-worker` anpassen).

**Der Dienst.** `forge-host-worker` läuft als systemd-Dienst
(`/etc/systemd/system/forge-host-worker.service`, wie `deploy/host/forge-host-worker.service`); die
Adressen von Forge Web, der Apps-Domain und der Rechtstexte stehen in
`/etc/systemd/system/forge-host-worker.service.d/forge.conf`. Sein Protokoll:
`journalctl -u forge-host-worker -f`.

### 11.5 Rechtstexte und Mail der Apps

In Forge Webs Einstellungen trägst du unter `[hosting]` dich als **Hosting-Anbieter** ein
(`provider_name`, `provider_address`) und eine **Kontaktadresse** für Behörden und Meldungen
rechtswidriger Inhalte (`contact_email`). Jede App bekommt daraus und aus den Angaben ihres
Erstellers ein Impressum (`/impressum`) und eine Datenschutzerklärung (`/datenschutz`); ohne die
Angaben des Erstellers geht keine App live. Die Texte sind eine sorgfältige Vorlage für Betreiber in
Deutschland – lass sie einmal von einer Anwältin oder einem Anwalt lesen.

Apps verschicken Mails nur über Forge Web (auf dem App-Server ist Port 25 gesperrt). Dafür braucht
Forge Web einen SMTP-Zugang: in `forge-web.toml` unter `[auth.smtp]` `host`, `port`, `username`
und `from_address`, das Passwort in der Umgebungsvariablen `FORGE_WEB_SMTP_PASSWORD`. Jede App
sendet unter ihrem Namen von dieser Absenderadresse, Antworten gehen an den Ersteller, und pro Tag
höchstens so viele Mails, wie ihre Vorlage angibt (und `mail_daily_max` erlaubt).

Jede live geschaltete App wird **täglich gesichert**: Der App-Server verschlüsselt Datenbank und
Dateien, bevor sie ihn verlassen, und Forge Web bewahrt die verschlüsselten Sicherungen auf
(`<Datenordner>/hosting/backups/`, die neuesten 14). Einmal pro Woche spielt der App-Server die
neueste Sicherung probeweise in eine Wegwerf-Datenbank zurück; das Ergebnis steht in der
Verwaltung unter **Hosting → Gehostete Apps**. Den Datenordner von Forge Web sicherst du wie in
Abschnitt 7 – der Schlüssel der Sicherungen liegt verschlüsselt in Forge Webs Datenbank.

Alle fünf Minuten meldet jeder App-Server, was seine Apps **verbrauchen** (Rechenzeit, Speicher,
Datenverkehr, Platz). Forge Web hebt das 31 Tage auf und prüft dabei, ob etwas nicht stimmt: ein
App-Server, der sich nicht meldet oder wenig Platz hat, eine App, die nicht vollständig läuft oder
ihren Speicher oder Platz ausreizt, eine überfällige Sicherung, eine fehlgeschlagene
Probe-Wiederherstellung. Jede solche **Störung** geht einmal per Mail an alle Admins (dafür braucht
es den SMTP-Zugang oben) und steht unter **Hosting → Störungen**; kommt sie nach ihrem Ende wieder,
gibt es eine neue Mail.

Auf der Seite **Live schalten** kann der Eigentümer eines Projekts die Daten seiner App
**exportieren** (eine frische Sicherung je Umgebung: `db.dump` für `pg_restore` und `files.tar`,
beim Herunterladen entschlüsselt) und die App **löschen**: Dann entfernt der App-Server Container,
Netz, Datenbank, Dateien und den Ordner der App und das Zertifikat aus Caddys Speicher
(`/var/lib/caddy/.local/share/caddy`, anders mit `--caddy-data`), und Forge Web löscht
Sicherungen und Einstellungen der App. Das Projekt bleibt; ein Projekt mit gehosteter App lässt
sich erst nach der App löschen. Ist der App-Server nicht erreichbar, steht der Grund auf der Seite;
schaltet ein Admin den Server ab, wird die App ohne ihn gelöscht.

**Eigene Domains:** Auf derselben Seite kann eine App zusätzlich unter der Domain ihres Erstellers
erreichbar werden. Forge Web nennt dafür einen TXT-Eintrag (`_forge-verify.<domain>`) und das Ziel
(CNAME auf die Adresse der App); erst wenn der TXT-Eintrag gefunden ist, bekommt die Domain ein
Zertifikat. Forge Web fragt das DNS über DNS-over-HTTPS (`dns_resolver` unter `[hosting]`,
vorgegeben ist Cloudflare); der Forge-Web-Server braucht dafür Zugang nach außen.

**Android-Apps:** Hat ein Produkt eine Android-App (`forge app new --android`), baut sie der
App-Server der App, sobald sie einmal in Staging lief: in einem Wegwerf-Container mit gVisor, ohne
Geheimnisse und nur mit dem Build-Netz (HTTP und HTTPS, für Maven, Google und Gradle). Erst laufen
die Unit-Tests, dann entsteht das unsignierte Release-Bundle (AAB), das Forge Web aufbewahrt. Dafür
trägst du unter `[hosting]` ein Docker-Image mit JDK 17 und dem Android SDK (Plattform 35,
Build-Tools 34) ein, dem du vertraust, am besten mit festem Digest:

```toml
[hosting]
android_image = "ghcr.io/cirruslabs/android-sdk:35@sha256:<digest>"
max_bundle_mb = 500  # größere Bundles nimmt Forge Web nicht an
```

Ohne `android_image` baut Forge Web keine Android-Apps. Ein Build braucht 6 GB Arbeitsspeicher
und 4 CPU-Kerne auf dem App-Server und darf eine Stunde dauern; jeder Build bekommt eine höhere
Versionsnummer (`versionCode`), wie Google Play sie für jedes Hochladen verlangt.

**Der Agent am Android-Gerät (optional):** Damit Forges Agent die Android-App beim Bauen bedienen
kann wie ein Mensch, startet der App-Server einen Emulator. Er braucht KVM (`ls /dev/kvm`; auf einer
VM verschachtelte Virtualisierung), ein Emulator-Image und den Schalter `--devices`:

```sh
docker build -t forge-android-emulator:34 -f docker/android-emulator.Dockerfile docker
# in deploy/host/forge-host-worker.service an "forge-host-worker run" anhängen: --devices
```

Dann unter *Verwaltung → Einstellungen → Geräte des Agenten* „Android-Emulatoren“ einschalten und
`forge-android-emulator:34` als Image eintragen. Der Agent baut eine Debug-APK (in gVisor, wie
jeden Build), der Emulator läuft ohne gVisor (das reicht KVM nicht durch), aber ohne Rechte, mit
schreibgeschütztem Image und nur im Build-Netz; die App selbst läuft in der Android-VM. Pro
App-Server läuft ein Emulator zur Zeit (4 GB, 4 Kerne).

**Google Play:** Jeder Kunde veröffentlicht seine Android-App mit seinem eigenen
Google-Play-Entwicklerkonto. Am besten ist ein Organisationskonto (mit D-U-N-S-Nummer); ein
persönliches Konto, das nach dem 13. November 2023 angelegt wurde, muss vor der ersten
Veröffentlichung in der Produktion 14 Tage lang mit mindestens 12 Testern geschlossen testen
(Track „alpha“). Einmal pro Konto:

1. In der Play Console die App anlegen, mit der Application-ID aus
   `android/app/build.gradle.kts` (Forge Web zeigt sie beim Build).
2. In der Google Cloud Console die „Google Play Android Developer API“ einschalten, ein
   Dienstkonto anlegen und dafür einen JSON-Schlüssel erstellen.
3. In der Play Console unter **Nutzer und Berechtigungen** die E-Mail des Dienstkontos einladen,
   mit dem Recht, Releases zu veröffentlichen.
4. Die JSON-Datei in Forge Web hinterlegen (`PUT /api/me/play-key` mit `key_file` und
   `account` = `personal` oder `organisation`; eine Seite dafür gibt es noch nicht).

Forge Web erzeugt für jede App einen Upload-Schlüssel und signiert jedes Bundle selbst; der
Schlüssel verlässt den Server nie. Google behält die erste Veröffentlichung einer App als
Entwurf: Store-Eintrag, Einstufung und App-Inhalte füllt der Kunde in der Play Console aus und
schickt sie dort zur Prüfung; alle weiteren Veröffentlichungen gehen aus Forge Web. Wie ein
Produktions-Deploy braucht jede Veröffentlichung die Freigabe eines Admins (vertrauenswürdige
Nutzer und Admins brauchen keine): `GET /api/admin/stores/play` zeigt die wartenden,
`POST /api/admin/stores/play/<id>/approve` gibt eine frei.

### 11.6 Prüfen

```bash
/usr/local/bin/forge-host-worker doctor --data /var/lib/forge-host
```

Gibt es den Befehl nicht, ist der Server noch von einem älteren Forge Web eingerichtet: Führe das
Skript aus 11.2 noch einmal aus (mit denselben Rollen, ohne Code).

`doctor` prüft gVisor, die User-Namespaces, ob ein abgeschotteter Test-Container startet, die
Firewall, Caddy, Schlüssel, Token und freien Platz. Fehlt etwas, steht unter der Zeile `FAIL`, was
zu tun ist. Als root ausführen, sonst kann er die Firewall nicht prüfen.

### 11.7 Wenn etwas nicht geht

| Problem | Lösung |
| --- | --- |
| `gVisor (runsc) is not a Docker runtime` | das Skript aus 11.2 noch einmal ausführen (von Hand: Anhang A.1) |
| `FAIL sandbox` | `journalctl -u docker` ansehen; gVisor zusammen mit den User-Namespaces braucht ein aktuelles `runsc` |
| `FAIL user namespaces` | `"userns-remap": "default"` in `/etc/docker/daemon.json`, Docker neu starten |
| `FAIL firewall` | `forge-host-worker firewall --apply` als root (der Dienst tut das bei jedem Start) |
| `FAIL Caddy` | `systemctl status caddy-api`; nur `caddy-api` darf laufen, nicht `caddy` |
| App ohne Zertifikat | DNS-Einträge aus 11.3 prüfen; die App muss live sein (`journalctl -u caddy-api`) |
| `no host token` | in Forge einen neuen Code holen, das Skript aus 11.2 mit `--code` ausführen |

## 12. Bezahlen lassen: Stripe anschließen (optional, erst im Testmodus)

Kunden bezahlen dich über dein eigenes Stripe-Konto; Kartendaten sehen weder du noch Forge Web.
Solange die Rechtstexte (AGB, Widerruf, Datenschutz) nicht von deiner Anwältin oder deinem
Steuerberater kommen, bleibt alles im **Testmodus**: Forge Web nimmt nur Testschlüssel an.

1. In `forge-web.toml`:
   ```toml
   [billing]
   enabled = true
   # allow_live = true   # erst, wenn die Rechtstexte da sind
   ```
2. Im Stripe-Dashboard (Testmodus) unter **Entwickler → Webhooks** einen Endpunkt anlegen:
   `https://<deine Forge-Web-Adresse>/api/billing/stripe/webhook`. Stripe zeigt dann das
   **Signing secret** (`whsec_…`).
3. In Forge Web unter **Verwaltung → Abrechnung** den **Secret key** (`sk_test_…`, unter
   Entwickler → API-Schlüssel) und das Signing secret eintragen. Beide liegen danach verschlüsselt
   in der Datenbank und werden nie wieder angezeigt, nur ihre letzten vier Zeichen.
4. Darunter legst du den **Katalog** an: Tarife (monatlich und jährlich, mit Testzeitraum und
   Grenzen wie Projekte, KI-Budget pro Monat und pro Produkt, gehostete Apps), einen Einmalpreis
   pro App, Hosting pro App und Monat, Zusätze und Gutscheine. **Mit Stripe abgleichen** legt alles
   bei Stripe an; ein geänderter Betrag wird dort ein neuer Preis, Entferntes wird archiviert, nie
   gelöscht, damit laufende Abos weiter funktionieren.

Kunden bestellen unter **Einstellungen → Tarif und Abrechnung**: Sie wählen einen Tarif, setzen
das Häkchen für den sofortigen Beginn (damit erlischt ihr Widerrufsrecht) und klicken
„Zahlungspflichtig bestellen“; die Karte geben sie auf Stripes eigener Seite ein, die Steuer
rechnet Stripe Tax (in Stripe unter **Steuern** einrichten). Damit die Bestellung ankommt, wählst
du beim Webhook in Stripe mindestens diese Ereignisse: `checkout.session.completed`,
`checkout.session.async_payment_succeeded`, `checkout.session.async_payment_failed`,
`checkout.session.expired`, `charge.refunded`, `customer.subscription.created`,
`customer.subscription.updated`, `customer.subscription.deleted`. Die Grenzen des gekauften Tarifs
gelten, sobald Stripe das Abo meldet. Eine Testphase gibt es nur bei Tarifen und nur einmal pro
Kunde; wer schon einen Tarif hat, wechselt ihn im Kundenportal.

Verkaufst du einen **Einmalpreis pro App**, wählt der Kunde beim Bestellen eine seiner Apps; erst
wenn bezahlt ist (bei SEPA erst, wenn das Geld da ist), darf diese App in den Live-Betrieb.
Staging bleibt frei. Erstattest du die Zahlung in Stripe ganz, ist die App wieder gesperrt; eine
schon laufende App läuft weiter, nur ihr nächster Livegang braucht die Zahlung.

Kündigen geht ohne Anmeldung unter `https://<deine Forge-Web-Adresse>/kuendigen` (der Link
„Verträge hier kündigen“ steht auch auf der Anmeldeseite) und für Angemeldete auf der Seite Tarif
und Abrechnung; jede Kündigung wird sofort per Mail bestätigt, mit Eingangszeit und dem Tag, an dem
sie wirkt. Was Forge Web nicht selbst zuordnen kann (außerordentliche Kündigungen, kein
passendes Konto), landet per Mail bei den Admins und oben unter **Verwaltung → Kunden**; dort führst
du sie aus (zum Periodenende, sofort oder „nichts zu beenden“), und der Kunde bekommt die
Bestätigung mit dem Tag, an dem sie wirkt. Für
„Zahlungsart und Rechnungen“ schaltest du in Stripe unter **Einstellungen → Billing →
Kundenportal** das Portal ein.

Bleibt eine Rechnung offen (Stripe meldet `invoice.payment_failed`; diese Ereignisse und
`invoice.paid` im Webhook mit auswählen), schreibt Forge Web dem Kunden und hält nach 14 Tagen
seine gehosteten Apps an. 14 Tage später legt es einen Export an und kündigt das Löschen an; erst
30 Tage danach, und nur wenn der Export da ist, werden die Apps gelöscht. Konto und Projekte
bleiben. Wird die offene Rechnung bezahlt (oder stornierst du sie in Stripe; dafür auch
`invoice.voided` auswählen), laufen die Apps wieder; eine andere bezahlte Rechnung zählt nicht. Die
Fristen stehen unter `[billing]` (`grace_days`, `notice_after_days`, `delete_after_days`).

**Alles im Griff als Admin:** Unter **Verwaltung → Kunden** siehst du jedes Konto mit dem, was es
bezahlt, seinem geschenkten Tarif und seiner Mahnung. Öffnest du einen Kunden, siehst du seine
Grenzen, Abos, Bestellungen, Apps, den Mahnfall und seine Kündigungen, und du kannst eingreifen:
einen Tarif schenken (dauerhaft oder bis zu einem Tag; er gilt wie ein bezahlter), ein Abo zum
Periodenende oder sofort beenden, eine App kostenlos freischalten oder sperren, einen Mahnfall
anhalten, fortsetzen oder schließen (erlassen; angehaltene Apps laufen dann wieder). Jede dieser
Änderungen steht im Audit-Log.

**Rechtstexte:** Unter **Verwaltung → Abrechnung → Rechtstexte** fügst du die AGB, die
Datenschutzerklärung, den Vertrag zur Auftragsverarbeitung (mit TOMs und Unterauftragsverarbeitern)
und die Nutzungsregeln ein, so wie deine Anwältin oder dein Anwalt sie geschrieben hat (reiner
Text). Jedes Speichern ist eine neue Version; jeder kann sie unter
`https://<deine Forge-Web-Adresse>/rechtstexte/terms` (und `privacy`, `dpa`, `aup`) lesen.
Bestellen kann ein Kunde erst, wenn er der aktuellen Version jedes Textes zugestimmt hat; nach einer
neuen Version fragt Forge Web erneut. Jede Zustimmung wird mit Version und Uhrzeit gespeichert.
Welche Texte Pflicht sind, steht unter `[billing]` in `required_texts`. Unternehmen tragen auf der
Seite Tarif und Abrechnung ihre USt-IdNr. ein; Forge Web prüft sie beim VIES-Dienst der EU.

**Zahlungen in den Apps (Stripe Connect):** Damit die gehosteten Apps deiner Kunden selbst Geld
einnehmen, schaltest du im Stripe-Dashboard unter **Einstellungen → Connect** Connect ein und
wählst **Express**-Konten. Deinen Anteil an jeder Zahlung legst du unter `[billing]` fest
(`connect_fee_percent = 10` heißt 10 %). Jeder Kunde verbindet auf der Seite Tarif und Abrechnung
sein eigenes Stripe-Konto; Stripe fragt dort nach Identität und Bankkonto, Forge Web sieht davon
nichts. Eine App, deren `forge.app.toml` `[payments] kind = "relay"` enthält, bekommt beim Deploy
automatisch ihren Zugang zum Zahlungs-Relay; dein Stripe-Schlüssel kommt nie in eine App.

Forge Web nimmt nur Ereignisse an, die Stripe signiert hat und die höchstens fünf Minuten alt
sind; jedes wird einmal gespeichert und in der Reihenfolge verarbeitet, in der Stripe es erzeugt
hat.


## 13. Windows-Apps: zum Herunterladen auf der Website der App (optional)

Hat ein Produkt eine Windows-App (`forge app new --windows`), laden die Leute sie von der Website
der App: `https://<app>.<Apps-Domain>/downloads` bietet einen **Installer** (`…-win-Setup.exe`,
installiert ohne Administratorrechte) und ein **ZIP ohne Installation**. Beide aktualisieren sich
selbst von derselben Website (Velopack). Einen Microsoft Store gibt es nicht.

Dafür gibt es zwei Arten von Windows-Rechnern. Beide verbinden sich selbst mit Forge Web, wie ein
Mac, und brauchen keinen offenen Port:

- Ein **Build-Rechner** testet und übersetzt den Code der Produkte. Weil das fremder Code ist, läuft
  jeder Schritt (Tests, Übersetzen, Verpacken) in einer eigenen **Windows Sandbox**: einem
  Wegwerf-Windows, das nur den Ordner dieses Auftrags sieht (und dotnet und vpk zum Lesen), nicht
  den Schlüssel des Dienstes, nicht andere Aufträge, nicht deine Dateien, und das danach weg ist.
  Nimm dafür trotzdem eine **Windows-VM, die nur dafür da ist** (Windows 11 Pro, 16 GB RAM,
  4 Kerne, 100 GB Platte, mit verschachtelter Virtualisierung, z. B. bei Hyper-V
  `Set-VMProcessor -ExposeVirtualizationExtensions $true`), und schalte darin unter
  **Windows-Features** die **Windows-Sandbox** ein. Die Sandbox hat Internet (NuGet lädt die
  Pakete), aber gib der VM in deinem Netz keinen Zugang zu anderen Rechnern.
- Ein **Signier-Rechner** (optional) signiert die fertigen Programme mit deinem
  Code-Signing-Zertifikat. Er führt **nie** Code eines Produkts aus, deshalb ist dein
  Signierschlüssel dort sicher. Nimm dafür eine **zweite** VM, nicht den Build-Rechner. Ohne
  Signier-Rechner verpackt der Build-Rechner die Apps unsigniert; dann warnt Windows SmartScreen
  beim ersten Start („Der Computer wurde durch Windows geschützt“), und die Download-Seite sagt das.

Auf jedem der Rechner:

1. Das **.NET 10 SDK** installieren (`winget install Microsoft.DotNet.SDK.10`), Python 3.12 und
   **Velopack** (`dotnet tool install -g vpk --version 1.2.161`).
2. Den Dienst installieren: `pip install forge-winworker` (aus dem Wheel dieses Repositorys,
   `uv build --package forge-winworker`).
3. `forge-win-worker check` muss „this machine is ready“ melden (auf dem Build-Rechner auch mit
   der Windows-Sandbox).
4. In Forge Web unter `[stores]` `windows_enabled = true` setzen und mit
   `POST /api/admin/stores/windows/workers` einen Rechner anlegen: `{"name": "win-1"}` für einen
   Build-Rechner, `{"name": "sign-1", "signs": true}` für einen Signier-Rechner. Die Antwort zeigt
   den Schlüssel **einmal**. Lege ihn in eine Datei, die nur der Dienst lesen kann.
5. Starten, als Build-Rechner:

   ```powershell
   forge-win-worker run --server https://forge.example.com --token-file C:\forge\win-token --sandbox
   ```

   Die Windows-Sandbox startet nur in einer angemeldeten Sitzung: lass die VM sich automatisch
   anmelden und den Dienst in der Aufgabenplanung **bei der Anmeldung** starten. Es läuft ein
   Auftrag nach dem anderen. Geht die Sandbox auf einem Rechner nicht, baut `--direct` direkt auf
   dem Rechner; dann muss er wirklich nur dafür da sein und regelmäßig auf einen sauberen Snapshot
   zurückgesetzt werden.

   oder als Signier-Rechner, mit dem Befehl, der eine Datei signiert (`{{file}}` steht für sie),
   z. B. mit Azure Artifact Signing:

   ```powershell
   forge-win-worker run --server https://forge.example.com --token-file C:\forge\sign-token `
       --sign-template "signtool sign /fd sha256 /tr http://timestamp.acs.microsoft.com /td sha256 /dlib C:\forge\Azure.CodeSigning.Dlib.dll /dmdf C:\forge\signing.json {{file}}"
   ```

   Mit `--devices` (nur zusammen mit `--sandbox`) bedient Forges Agent auf diesem Rechner auch die
   Windows-App seines Produkts: sie startet in einer eigenen Windows Sandbox mit Desktop, der Agent
   klickt, tippt, scrollt und sieht Screenshots. Solange eine solche Sitzung läuft (höchstens
   30 Minuten), wartet jeder Build auf diesem Rechner. Einschalten unter *Verwaltung →
   Einstellungen → Geräte des Agenten*.

   `--sandbox`, `--direct` und `--sign-template` schließen sich aus: ein Rechner baut oder signiert.
   Der Signier-Rechner startet die Programme der Produkte nie, auch nicht zum Prüfen (vpk mit
   `--skipVeloAppCheck`). Als Dienst dauerhaft: mit der Aufgabenplanung ausführen lassen.

Ein Build (`POST /api/projects/<id>/windows/builds`) nimmt den neuesten freigegebenen Commit mit der
nächsten Versionsnummer (`1.0.<n>`). Der Build-Rechner lässt die Tests laufen und übersetzt die
App; gibt es einen Signier-Rechner, verpackt und signiert der sie, sonst verpackt der Build-Rechner
sie unsigniert. Forge Web prüft, was ankommt (nur die erwarteten Dateien, die Prüfsumme in der
Update-Liste, bei signierten Builds die Signatur des Installers), und behält es; auf den
Windows-Rechnern bleibt nichts. Ein Rechner, der sich eine Stunde (`windows_timeout_s`) nicht
meldet, lässt den Build scheitern. Abschalten: `PATCH /api/admin/stores/windows/workers/<id>` mit
`{"enabled": false}`.

**Auf die Website:** Ist die App in Produktion live, bietet `POST /api/projects/<id>/windows/releases`
(`{"build_id": "..."}`) einen fertigen Build zum Herunterladen an. Wie ein Produktions-Deploy
braucht das die Freigabe eines Admins (`GET /api/admin/stores/windows/releases`,
`POST /api/admin/stores/windows/releases/<id>/approve`), außer für vertrauenswürdige Nutzer und
Admins. Eine neue Version ersetzt die alte; `…/releases/<id>/withdraw` nimmt eine Version vom Netz
(Admins mit `POST /api/admin/stores/windows/releases/<id>/withdraw`). Der App-Server holt die
Dateien selbst bei Forge Web ab, prüft ihre Prüfsummen und liefert sie aus
(`/var/lib/caddy/forge-downloads`, anders mit `forge-host-worker run --downloads`); auf der Domain
von Forge Web liegt nie ein Programm eines Kunden. Eine Seite dafür in der Weboberfläche gibt es
noch nicht.

---

## 14. Agenten: wer plant, wer baut, wer prüft

Forge Web lässt Nutzer nicht mehr steuern, *wie* gearbeitet wird; sie beschreiben, was entstehen soll,
beantworten die Rückfragen und können anhalten oder rückgängig machen. Alles andere entscheiden die
Agenten:

1. Jede Aufgabe wird geplant, auch kleine; die Rückfragen des Plan-Agenten gehen an den Nutzer.
2. Ein Agent entscheidet, was das Projekt wird: nichts Gehostetes, eine **Website** oder eine
   **App mit Server und Datenbank**, dazu Apps für iPhone/iPad/Mac, Android oder Windows. Er legt die
   Startdateien an oder ergänzt sie später.
3. Ein Plan mit mehreren Bereichen (`server:`, `web:`, `android:` …) läuft als Team, ein Agent pro
   Bereich.
4. Nach den Programmierern laufen die **Pflicht-Agenten**: der UI-Agent (bei Produkten mit Oberfläche),
   dann Test- und Sicherheits-Agent; was sie finden, geht an den Programmierer zurück.
5. Der Agent deployt sein Produkt selbst auf **Staging**, liest dort Logs und Datenbank und baut die
   Apps. **Produktion** nur, wenn du unter *Verwaltung → Einstellungen → Der Agent auf den Servern*
   den Haken setzt; Impressum, Tarif und deine Freigabe bleiben Bedingung.

Unter **Verwaltung → Agenten** legst du fest:

- ob Nutzer das Modell ihres Chats wählen dürfen,
- welches Modell (mit Ersatzkette, z. B. `anthropic/claude-sonnet, openai/gpt-5`) jede Rolle nutzt –
  Planer, Programmierer, Prüfer, Zusammenfasser und jeder Agent – für alle oder pro Tarif,
- welche Agenten es gibt: die eingebauten (UI, Test, Sicherheit, Datenbank, Netzwerk, Mathematik)
  mit deinen Änderungen, ausgeschaltete, und eigene (z. B. „seo“) mit Anweisungen, jeweils als
  **Pflicht** oder **Empfohlen** und für welche Aufgaben sie gelten.

**Geräte des Agenten.** Der Agent kann die Android- und Windows-Apps seines Produkts bedienen wie
ein Mensch – tippen, schreiben, wischen, Tasten, Screenshots, die Elemente des Bildschirms lesen –,
während er sie baut. Du schaltest das unter *Verwaltung → Einstellungen → Geräte des Agenten* ein:

- **Android:** ein Emulator auf dem App-Server, der die App schon in Staging betreibt. Der Server
  braucht dafür KVM (`/dev/kvm`, auf einer VM verschachtelte Virtualisierung) und ein
  Emulator-Image (Abschnitt 11, `forge-android-emulator`); das Build-Image für Android muss auch
  gesetzt sein.
- **Windows:** eine frische Windows Sandbox auf einer Windows-Build-Maschine (Abschnitt 13); solange
  sie läuft, wartet dort jeder Build.
- **Minuten:** pro Person und Monat (Standard 300) oder pro Tarif (`device_minutes`). Eine Sitzung
  dauert höchstens 30 Minuten und endet nach 5 Minuten ohne Aktion.

Wer lieber selbst steuert, schaltet den Ablauf in `forge-web.toml` ab:

```toml
[agents]
product_flow = false   # dann gibt es wieder Modus, Aufwand und alle Slash-Befehle
```

---

## Anhang: App-Server von Hand einrichten

Das tut das Skript aus Abschnitt 11.2 der Reihe nach. Den Weg von Hand brauchst du nur auf einem
anderen Linux oder wenn du jeden Schritt selbst sehen willst. Alle Befehle per SSH als root (oder
mit `sudo`); die Dateien aus `deploy/host/` liegen dafür auf dem Server.

### A.1 Docker und gVisor installieren

```bash
curl -fsSL https://get.docker.com | sh
# gVisor (runsc): https://gvisor.dev/docs/user_guide/install/
ARCH=$(uname -m)
URL=https://storage.googleapis.com/gvisor/releases/release/latest/${ARCH}
apt install -y zstd
wget ${URL}/gvisor.tar.zstd ${URL}/gvisor.tar.zstd.sha512
sha512sum -c gvisor.tar.zstd.sha512 && tar --zstd -xf gvisor.tar.zstd --no-same-owner -C /usr/local/bin
```

Dann die Docker-Einstellungen aus `deploy/host/daemon.json` übernehmen und Docker neu starten:

```bash
cp deploy/host/daemon.json /etc/docker/daemon.json
systemctl restart docker
docker info | grep -iE 'runsc|userns'
```

Was die Datei einstellt, steht in 11.4.

### A.2 Caddy installieren

```bash
apt install -y debian-keyring debian-archive-keyring apt-transport-https curl
curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' \
  | gpg --dearmor -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' \
  > /etc/apt/sources.list.d/caddy-stable.list
apt update && apt install -y caddy
# Der App-Dienst gibt Caddy seine Einstellungen über die Admin-Schnittstelle:
systemctl disable --now caddy
systemctl enable --now caddy-api
```

### A.3 Den App-Dienst installieren

Lege das Wheel `forge_hostworker-….whl` aus dem Release auf den Server (oder lade es von deinem
Forge Web: `curl -fsSLOJ https://forge.example.com/install/forge_hostworker.whl`). Der App-Dienst
braucht Forges Kern nicht, aber Python 3.12. Debian 12 hat nur 3.11; dort legt
`uv venv --seed --python 3.12 /opt/forge-host` die Umgebung an (so macht es das Skript).

```bash
apt install -y python3.12-venv
python3.12 -m venv /opt/forge-host
/opt/forge-host/bin/pip install ./forge_hostworker-*.whl
# Der Dienst startet das Programm über diesen Link:
ln -sfn /opt/forge-host/bin/forge-host-worker /usr/local/bin/forge-host-worker
mkdir -p /var/lib/forge-host && chmod 700 /var/lib/forge-host
/opt/forge-host/bin/forge-host-worker keygen --data /var/lib/forge-host
```

`keygen` legt den Schlüssel des Servers an und zeigt seinen **öffentlichen Schlüssel**. Den trägst
du gleich in Forge Web ein: Forge verschlüsselt die Geheimnisse jeder App (API-Schlüssel,
Passwörter) mit ihm, sodass nur dieser Server sie lesen kann.

Statt Schlüssel und Token von Hand zu übertragen, geht es auch mit einem Beitrittscode aus
**Verwaltung → Server**:

```bash
/opt/forge-host/bin/forge-host-worker join --server https://forge.example.com \
  --code fjn_… --data /var/lib/forge-host
```

`join` erzeugt die Schlüssel, holt den Token und speichert ihn (dann entfällt Schritt 1 in A.4).

### A.4 In Forge anmelden, Firewall und Start

1. In Forge: **Verwaltung → Hosting → Server hinzufügen**, einen Namen eingeben und den
   öffentlichen Schlüssel aus A.3 einfügen. Forge zeigt **einmalig** einen Token (er beginnt mit
   `fhw`). Auf dem App-Server speichern:

   ```bash
   nano /var/lib/forge-host/token     # Token einfügen, speichern
   chmod 600 /var/lib/forge-host/token
   ```

2. Den Dienst einrichten und die drei Adressen eintragen (Forge Web, die Apps-Domain, die
   Rechtstexte von Forge Web):

   ```bash
   cp deploy/host/forge-host-worker.service /etc/systemd/system/
   systemctl edit forge-host-worker
   ```

   Im Editor:

   ```ini
   [Service]
   Environment=FORGE_SERVER=https://forge.example.com
   Environment=APPS_DOMAIN=meine-apps.de
   Environment=LEGAL_BASE=https://forge.example.com/legal
   ```

3. Starten:

   ```bash
   systemctl daemon-reload
   systemctl enable --now forge-host-worker
   journalctl -u forge-host-worker -f
   ```

Vor dem Start lädt der Dienst jedes Mal die **Firewall** für die Apps (was sie erlaubt: 11.4).
Danach prüft `doctor` den Server (11.6).
