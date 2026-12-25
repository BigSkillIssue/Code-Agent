# Port-Notiz U41b (XcodeBuilder, build_report, AppleConfig) und U41c (Store-Eintrag, Freigabe-Konstanten, Textfunktionen)

Nur gelesen, nichts geändert.

Gemessen habe ich mit dem Repo-venv (Python 3.12.3, pydantic 2.13.5) und mit Node 22.23.5 und zod 4.6.7 aus `ts/node_modules`. Gemessen sind die pydantic-Fehlertexte, die URL- und Locale-Regex, JSON-Ausgabe und Escapes, Rundung, `repr` und die Parser-Fälle. Alles ohne Dateien zu schreiben.

## 0. Kurzfassung (für die Planung)

1. **Es gibt in Python keinen `xcresult`-Parser.** Die Suche nach `xcresult`, `resultBundlePath` und `xcresulttool` in `src`, `tests`, `docs`, `ts/packages` und `forge-web/packages` hat keinen Treffer. Die Testzahlen kommen allein aus dem Text von `xcodebuild` (`TESTS`, `src/forge/local/xcode_builder.py:53`, `parse_build` 353-378). Swift-Testing-Ausgaben (`Test run with 2 tests passed ...`) liefern `tests_run=0` (gemessen).
2. **Es gibt für Karte U41b keine goldenen Daten.** `contracts/golden/` hat nichts für Apple-Bau, Parser oder Bericht.
3. **Für Karte U41c fehlen die Verträge für `StoreListing`.** In `contracts/schemas/` steht nur `structured/apple_listing.PrivacyAnswer.json` (`scripts/export_schemas.py:90`). `AgeRating`, `ListingDraft` und `StoreListing` sind nicht exportiert. Das Byte-Limit der Schlüsselwörter steht auch im Schema nicht, weil es ein Validator ist. Nötig sind eine Erweiterung von `scripts/export_schemas.py` und neue goldene Daten (B5, B7).
4. **`XcodeBuilder` darf nicht in `@forge/core`.** Er braucht `node:child_process`, das verbietet `AGENTS.md:45` und `ts/packages/core/test/architecture.test.ts:15-16`. Der Text von UW15 (`docs/UMBAU.md:237`: „Job mit `XcodeBuilder` aus `@forge/core`") ist damit falsch. Richtig ist `@forge/local`. `docs/umbau/app-fabrik-zuschnitt.md:132` sagt nur „aus U41b". Das Reine (Parser, Schemawahl, Gerätewahl, argv, Bericht) gehört nach `core/src/factory/`, wie in U40b beschlossen (`docs/umbau/u40b-port-note.md:326`).
5. **Node kann stdout und stderr nicht in einer Pipe mischen.** Pythons `stderr=STDOUT` (`xcode_builder.py:293`) ist für die Reihenfolge der Meldungen und das `log_tail` nötig. Vorschlag in A7 Frage 2: eine Logdatei mit demselben Dateideskriptor für beide Ströme.
6. **Der Mac-Worker kürzt Ergebnisse nicht.** `forge_macworker/wire.py:24-25,142-147` lässt höchstens 500 Meldungen und 100 000 Zeichen `log_tail` zu. `parse_build` kürzt nicht. Ein größeres Ergebnis scheitert beim Bauen von `JobResult` (`job.py:77,82`). Das fängt `client.py:140` mit „the Mac could not run the job: ..." ab. Der Nutzer verliert damit das Ergebnis eines gebauten Projekts. Gehört in UW15 (A7 Frage 9).
7. **Der Server braucht nur vier Konstanten und zwei Optionslisten.** Aus `apple_flow` und `app_flow` ruft Forge Web nur `APPROVE`, `NOT_YET`, `SEND_BACK` und `GO_LIVE` auf. Die Textfunktionen (`blocking`, `fixes`, `problems`, `findings_text`, `stop_reason`, `review_question`) hat in Forge Web **niemand**, und in Python rufen sie nur die Abläufe selbst auf (B1, Stufen).

---

# Teil A – U41b

## A1. Öffentliche API, Aufrufer, Weglassbares

### Python (alles in `src/forge`)

| Name | Datei:Zeile | Signatur |
| --- | --- | --- |
| `XcodeBuilder` | `local/xcode_builder.py:65` | `__init__(root: Path, cfg: AppleConfig, *, data_dir: Path \| None = None, launch_wait_s: float = 4.0)` (68-81) |
| `.build` | 83 | `async (platform, action, scheme=None) -> AppleBuildResult` |
| `.release_archive` | 104 | `async (platform, build_number: int, scheme=None) -> AppleBuildResult` |
| `.screenshot` | 120 | `async (platform, device=None, dark=False) -> AppleScreen` |
| `.mac_screenshot` | 147 | `async (dark) -> AppleScreen` |
| `.expect_running`, `.boot`, `.close` | 168, 181, 193 | siehe A2 |
| `.project`, `.scheme`, `.device`, `.destination`, `.built_app`, `.plist_value` | 205, 221, 234, 260, 263, 282 | Hilfen |
| `.run`, `.start`, `.checked` | 288, 310, 318 | Programmstart (öffentlich; der Test ruft `run` direkt auf, `tests/test_xcode_builder.py:325`) |
| `.derived` | 201 | Property: `data / "DerivedData"` |
| Attribute | 76-81 | `root`, `cfg`, `data`, `launch_wait_s`, `booted: list[str]` |
| `stop`, `stopped` | 327, 396 | freie Funktionen |
| `pick_scheme(schemes, platform) -> str \| None` | 341 | rein |
| `parse_build(out, ok, platform, action, scheme, artifact) -> AppleBuildResult` | 353 | rein |
| `severity(word)`, `runtime_version(runtime) -> tuple[int, ...]`, `png(path) -> ImagePart` | 381, 385, 391 | |
| `is_apple_project(root) -> bool` | `runtime/apple.py:12` | |
| `build_report(result, root) -> str`, `issue_line(issue, root) -> str` | `runtime/apple.py:19, 41` | rein |
| `AppleConfig` | `config.py:150-167` | `_Strict` (`extra="forbid"`, 62-63); Felder siehe unten |
| `forge_home() -> Path` | `config.py:241-244` | `$FORGE_HOME`, sonst `~/.forge` (ein leerer Wert zählt als nicht gesetzt) |

`AppleConfig` (`config.py:150-167`): `timeout_s: float = 1800`, `max_screenshots: int = 40`, `review: bool = False`, `listing: bool = True`, `devices: dict[str,str]` mit Fabrik `{"ios": "iPhone 16", "ipados": "iPad Pro 13-inch (M4)", "watchos": "Apple Watch Series 10 (46mm)"}`. **Der Vertrag** (`contracts/schemas/config/ForgeConfig.json`, `$defs.AppleConfig`) **nennt für `devices` keinen Standardwert**, die Vorgabe steht nur im Code. Deshalb braucht es einen eigenen Test.

Die Port-Typen (`ports.py:207-260`: `ApplePlatform`, `AppleAction`, `AppleBuildError`, `AppleIssue`, `AppleBuildResult`, `AppleScreen`, `AppleBuilder`) sind **in TS schon da** (`core/src/models/ports.ts:109-152`, `errors.ts:37-47`, `port-interfaces.ts:87-92`). Ebenso `imagePart(mediaType, dataB64)` (`messages.ts:125`).

### Aufrufer in Forge Web (Worktree `/home/user/fw`, Branch `claude/elegant-tesla-h2iugo`)

- `forge-web/packages/macworker/src/forge_macworker/job.py:17-19` importiert `AppleConfig`, `XcodeBuilder` und `AppleBuilder`, `AppleBuildError`, `AppleBuildResult`, `ApplePlatform`, `AppleScreen`.
  - `xcode_builder(root, data)` (32-34) ist `XcodeBuilder(root, AppleConfig(), data_dir=data)`. Das `timeout_s` des Auftrags (`wire.py JobOffer.timeout_s`) wird **nicht** an den Builder gegeben, es gilt `AppleConfig().timeout_s = 1800`. Der Auftragsrahmen bricht über `asyncio.wait_for(..., offer.timeout_s)` in `client.py:130-132` ab. Der Builder muss das Abbrechen vertragen (A2 „Abbruch").
  - `perform` (64-86) ruft `builder.screenshot(...)` oder `builder.build(...)` und im `finally` immer `builder.close()`.
  - `release_archive` (89-98) holt die Methode per `getattr(builder, "release_archive", None)`. Fehlt sie: `AppleBuildError("this Mac's builder cannot make App Store archives", hint="update forge on the Mac")`.
- `macworker/wire.py:16` und `store_shots.py:13-14` nutzen nur Port-Typen und `ImagePart`.
- `sandbox/src/forge_sandbox/apple_remote.py:17` nutzt nur Port-Typen. `RemoteAppleBuilder` ist ein HTTP-Client und wird neu geplant (UW13).
- `server/.../apple/sandbox_api.py:12` nutzt nur `AppleAction`, `ApplePlatform`.
- Aufrufer im Kern: `wiring.py:16,101,140-141`, `tools.py:51-66,1571-1632` (Agent-Werkzeuge `apple_build`, `apple_screenshot`), `agent.py:30,147-153` (`is_apple_project` für den Prompt-Block), `apple_flow.py:27,144` (`build_report`). **Nichts davon wird portiert.** Es spezifiziert aber den künftigen MCP-Wrapper (UW13: `apple_build`/`apple_screens`, `app-fabrik-zuschnitt.md:44,46,128-129`).

### Was in TS portiert werden muss, und was nicht

| Port | Wo | Grund |
| --- | --- | --- |
| `XcodeBuilder` samt `releaseArchive`, `run`, `checked`, `start` | `local` | UW15 |
| `pickScheme`, `parseBuild`, `runtimeVersion`, Gerätewahl, `GENERIC`/`ARCHIVE`/…, argv-Bauer | `core/factory` | rein, wird von UW13/UW15 und Tests gebraucht |
| `buildReport`, `issueLine` | `core/factory` | der MCP-Wrapper `apple_build` des SDK-Agenten braucht den Berichtstext. Heute ruft ihn in Forge Web niemand, nur `tools.py:1596` |
| `isAppleProject` | `local` (liest den Ordner) | `tests/test_apple_template.py:106` (U41a-Notiz sagt „U41b") |
| `AppleConfig` (zod, streng) | `core` | U11 baut später `ForgeConfig` darauf |
| `forgeHome()` | `local` (3 Zeilen) | nur für den Standard von `dataDir` |
| `AppleBuilder` um `releaseArchive` erweitern | `core/src/models/port-interfaces.ts` | siehe A7 Frage 7 |

**Weglassbar:**
- `AppleConfig.max_screenshots`, `review` und `listing` nutzt `XcodeBuilder` nicht. Sie bleiben im Modell, weil `ForgeConfig.apple` sie enthält und `extra="forbid"` gilt.
- Der Standard-`data_dir` über `forge_home()` und `sha256(str(root))[:12]` (78-79) wird vom Mac-Worker nie benutzt (immer `data_dir=`). Behalten, aber billig.
- `start()` und die Windows-Fälle: keine, der Builder läuft nur auf macOS.

---

## A2. Verhalten genau

### Konstanten (wörtlich, `xcode_builder.py:29-62`)

```
XCODE_HINT = "install Xcode (App Store) and run `sudo xcode-select -s /Applications/Xcode.app`"
GENERIC   = {ios: "generic/platform=iOS Simulator", ipados: "generic/platform=iOS Simulator",
             watchos: "generic/platform=watchOS Simulator", macos: "platform=macOS"}
ARCHIVE   = {ios: "generic/platform=iOS", ipados: "generic/platform=iOS",
             watchos: "generic/platform=watchOS", macos: "generic/platform=macOS"}
SIMULATOR = {ios: "iOS Simulator", ipados: "iOS Simulator", watchos: "watchOS Simulator"}
RUNTIME   = {ios: "iOS", ipados: "iOS", watchos: "watchOS"}
FAMILY    = {ios: "iPhone", ipados: "iPad", watchos: "Apple Watch"}
PRODUCTS  = {ios: "Debug-iphonesimulator", ipados: "Debug-iphonesimulator",
             watchos: "Debug-watchsimulator", macos: "Debug"}
SCHEME_WORDS = {ios: ("ios","iphone"), ipados: ("ipados","ipad","ios"),
                macos: ("macos","mac"), watchos: ("watchos","watch")}
ISSUE       = ^(?P<file>/[^:\n]+):(?P<line>\d+)(?::\d+)?: (?P<sev>error|warning): (?P<msg>.+)$   (re.M)
PLAIN_ISSUE = ^(?:xcodebuild: )?(?P<sev>error|warning): (?P<msg>.+)$                              (re.M)
TESTS       = Executed (\d+) tests?, with (\d+) failures?
LOG_TAIL_LINES = 60      BOOT_TIMEOUT_S = 600
AD_HOC   = ("CODE_SIGN_IDENTITY=-", "CODE_SIGN_STYLE=Manual", "CODE_SIGNING_REQUIRED=NO",
            "DEVELOPMENT_TEAM=", "PROVISIONING_PROFILE_SPECIFIER=")
UNSIGNED = ("CODE_SIGNING_ALLOWED=NO",)
```

`runtime/apple.py:7-9`: `MAX_ERRORS = 30`, `MAX_WARNINGS = 15`, `LOG_LINES = 40`.

### Programmstart (`run` 288-308, `start` 310-316, `checked` 318-324)

- argv ohne Shell (`create_subprocess_exec`), `cwd = self.root`, `stdin = DEVNULL`, stdout und stderr in **einem** Strom. **`env` wird nicht gesetzt**, das Programm erbt die ganze Umgebung. PATH-Suche übernimmt das Betriebssystem.
- Ausgabe: `out.decode("utf-8", "replace")`; Rückgabe `(proc.returncode if not None else -1, out)`. Bei einem Signal ist der Code negativ (`-9`).
- Programm nicht gefunden (`FileNotFoundError`; auch bei fehlendem `cwd`): `AppleBuildError(f"{argv[0]} not found", hint="brew install xcodegen")` wenn `argv[0] == "xcodegen"`, sonst `hint=XCODE_HINT`. Ein nicht ausführbares Programm (`PermissionError`) wird **nicht** gefangen.
- Frist (`asyncio.wait_for(proc.communicate(), timeout)`): bei Ablauf `stopped(proc)` (`kill()` = SIGKILL **nur** auf den Kindprozess, ohne Wartefrist, dann `wait()`), dann `AppleBuildError(f"{argv[0]} took longer than {timeout:.0f} s")` (Hint leer). Die bis dahin gelesene Ausgabe geht verloren.
- Abbruch (`CancelledError`, 303-305): `await asyncio.shield(stopped(proc))`, danach erneut werfen. Test: `test_a_cancelled_step_stops_its_program` (`tests/test_xcode_builder.py:320-342`).
- `checked(argv, timeout=120)`: bei Code ≠ 0 `last = out.strip().splitlines()[-1] if out.strip() else f"exit code {code}"` und `AppleBuildError(f"{' '.join(argv[:3])} failed: {last[:300]}")` (Hint leer). Beispiele: `xcrun simctl bootstatus failed: ...`, `plutil -extract CFBundleIdentifier failed: ...`, `screencapture -x /…/macos.png failed: ...` (der Pfad steht in `argv[:3]`!), `xcodegen generate --spec failed: ...`, `xcodebuild -list -json failed: ...`.
- `start(argv, log)`: öffnet `log` mit `"wb"` (überschreibt), stdout und stderr dorthin, `cwd=self.root`, stdin DEVNULL.
- `stop(proc)` (327-338): nichts, wenn schon beendet. Sonst `terminate()` (SIGTERM), 10 s warten, danach `kill()` und `wait()`.

### `project()` (205-219)

1. Gibt es `root/project.yml` (Datei), läuft `checked(["xcodegen", "generate", "--spec", "project.yml", "--quiet"])` (Frist 120 s).
2. `sorted(root.glob("*.xcworkspace"))` nicht leer: `["-workspace", <erster>.name]`.
3. Sonst `sorted(root.glob("*.xcodeproj"))` nicht leer: `["-project", <erster>.name]`.
4. Sonst gibt es `Package.swift` (Datei): `[]`.
5. Sonst `AppleBuildError("no Xcode project here", hint="add a project.yml (XcodeGen) or an .xcodeproj")`.

Das Sortieren ist ein Vergleich nach Codepunkten (`compareCodePoints`, `core/src/models/pystr.ts`). `glob` trifft auch Namen mit Punkt am Anfang und prüft nicht, ob es ein Ordner ist.

### `scheme()` (221-232) und `pick_scheme` (341-350)

- `json.loads(await self.checked(["xcodebuild", "-list", "-json", *project]) or "{}")`. Die Liste ist `(listing.get("workspace") or listing.get("project") or {}).get("schemes", [])`, jedes Element `str(s)`.
- `pick_scheme`: `names = [(s, s.lower())]`. Zwei Durchläufe, zuerst `endswith`, dann `in` (Teilstring). In jedem Durchlauf die Wörter von `SCHEME_WORDS[platform]` der Reihe nach, das erste Schema, das passt. Sonst das einzige Schema (`schemes[0] if len(schemes) == 1`), sonst `None`. Gemessen: `pick_scheme(["Machine"], "macos") == "Machine"`, `pick_scheme(["App","Mac_Tools"], "macos") == "Mac_Tools"`, `pick_scheme(["A","B"], "ios") is None`, `pick_scheme([], "ios") is None`.
- Kein Treffer: `AppleBuildError(f"which scheme builds {platform}? found: {', '.join(schemes) or 'none'}", hint="pass scheme, or name schemes after their platform (App_iOS, App_macOS)")`.

### `device()` (234-258)

- Plattform nicht in `SIMULATOR` (also `macos`): `AppleBuildError(f"{platform} apps run on the Mac itself, not in a simulator")`.
- `checked(["xcrun", "simctl", "list", "devices", "available", "--json"])`, `devices = json.loads(out or "{}").get("devices", {})`, `name = wanted or self.cfg.devices.get(platform, "")` (leerer `wanted` zählt als nicht gegeben).
- Kandidaten: jedes `d` aus `devices[runtime]`, wenn `f".{RUNTIME[platform]}-" in runtime`, `isinstance(d, dict)` und `d.get("isAvailable", True)` wahr. Dazu `runtime_version(runtime)`.
- `exact` sind die Kandidaten mit `d.get("name") == name` **in Dateireihenfolge** (nicht nach Version sortiert). `family` sind die Kandidaten, deren `str(d.get("name",""))` mit `FAMILY[platform]` beginnt, **nach `runtime_version` absteigend, stabil**.
- `chosen = exact or ([] if wanted else family)`. Leer: `AppleBuildError(f"no {FAMILY[platform]} simulator called {name!r}" if wanted else f"no {FAMILY[platform]} simulator is installed", hint="xcrun simctl list devices available; Xcode > Settings > Platforms")`. `{name!r}` ist Pythons `repr` (`pyRepr`, `core/src/factory/names.ts:19`).
- Rückgabe `(str(chosen[0]["udid"]), str(chosen[0]["name"]))`. Fehlt `udid`, ist das ein `KeyError`, **kein** `AppleBuildError`.
- `runtime_version(r)`: `tuple(int(n) for n in re.findall(r"\d+", r.rsplit(".", 1)[-1]))`. Gemessen: `...iOS-18-2` gibt `(18, 2)`, `...iOS-18-2-1` gibt `(18, 2, 1)`, `"x"` gibt `()`. Tupel vergleichen lexikografisch, das kürzere ist kleiner.
- `destination(platform, udid) = f"platform={SIMULATOR[platform]},id={udid}"`.

### `build(platform, action, scheme=None)` (83-102)

Reihenfolge:
1. `project()` (A2 oben, damit kann `xcodegen generate` laufen).
2. `scheme` gegeben? Sonst `scheme(project, platform)` (`xcodebuild -list -json ...`). Ein gegebenes Schema braucht keine Auflistung (`tests/test_xcode_builder.py:161`).
3. **`archive`**: argv `["xcodebuild", *project, "-scheme", S, "-destination", ARCHIVE[p], "-derivedDataPath", <data>/DerivedData, "archive", "-archivePath", <data>/archives/{S}-{p}.xcarchive]`; `artifact = str(archive)`.
4. **`build` oder `test`**: `simulated = action == "test" and platform in SIMULATOR`. Wenn simuliert: `device(platform, None)` (`simctl list ...`), Ziel `platform=<Sim>,id=<udid>`; sonst `GENERIC[p]`. argv `["xcodebuild", *project, "-scheme", S, "-destination", Z, "-derivedDataPath", <DD>, action]`. Test auf macOS: Ziel `platform=macOS`.
5. `run([*argv, "CODE_SIGNING_ALLOWED=NO"], cfg.timeout_s)`.
6. `parse_build(out, code == 0, platform, action, S, artifact if code == 0 else "")`.

Ein Build ist nie ein `AppleBuildError`, wenn `xcodebuild` lief und scheiterte. Dann ist `ok=False` mit Meldungen (`ports.py:219-239`).

### `release_archive(platform, build_number, scheme=None)` (104-118)

`project()`, Schema wie oben. `archive = <data>/archives/{S}-{p}-{build_number}.xcarchive`. argv:

```
["xcodebuild", *project, "-scheme", S, "-destination", ARCHIVE[p], "-derivedDataPath", <DD>,
 "archive", "-archivePath", <archive>, *(AD_HOC if p == "macos" else UNSIGNED),
 f"CURRENT_PROJECT_VERSION={build_number}"]
```

Frist `cfg.timeout_s`, `artifact = str(archive) if code == 0 else ""`, `parse_build(out, ok, p, "archive", S, artifact)`. Im Gegensatz zu `build` steht **kein** `CODE_SIGNING_ALLOWED=NO` beim Mac. iPhone und Watch bleiben unsigniert (Kommentar 56-59). Es wird **kein Schlüssel oder Zertifikat** benutzt; `DEVELOPMENT_TEAM=` und `PROVISIONING_PROFILE_SPECIFIER=` sind leer.

### `built_app(platform, destination)` (263-280)

`project()`, `scheme(project, platform)` (hier **nie** ein gegebenes Schema), argv `["xcodebuild", *project, "-scheme", S, "-destination", destination, "-derivedDataPath", <DD>, "build", "CODE_SIGNING_ALLOWED=NO"]` mit `cfg.timeout_s`. Bei Code ≠ 0: `result = parse_build(out, False, p, "build", S, "")`, `first = <erste Fehlermeldung> or ""` und `AppleBuildError(f"the build failed: {first or 'see apple_build'}", hint="fix the build with apple_build first")`. Sonst `<DD>/Build/Products/<PRODUCTS[p]>`, `sorted(glob("*.app"))`; leer: `AppleBuildError(f"the build made no app in {products}")`; sonst der **erste**.

### `screenshot(platform, device=None, dark=False)` (120-145)

macOS: sofort `mac_screenshot(dark)` (das Argument `device` entfällt). Sonst, **in dieser Reihenfolge**:
1. `device(platform, device)` (also vor dem Bau; ein fehlendes Gerät scheitert früh).
2. `built_app(platform, GENERIC[platform])` (immer für ein beliebiges Simulator-Ziel gebaut).
3. `plist_value(app/"Info.plist", "CFBundleIdentifier")`: `checked(["plutil", "-extract", KEY, "raw", "-o", "-", <pfad>])`, Ergebnis `.strip()`.
4. `boot(udid)`.
5. Wenn nicht watchOS: `checked(["xcrun", "simctl", "ui", udid, "appearance", "dark" \| "light"])` (120 s).
6. `checked(["xcrun", "simctl", "install", udid, <app>], 300)`.
7. `checked(["xcrun", "simctl", "launch", "--terminate-running-process", udid, <bundle>], 120)`.
8. `asyncio.sleep(launch_wait_s)`.
9. `shot = <data>/shots/{platform}-{udid}.png`, `mkdir(parents, exist_ok)`, `checked(["xcrun", "simctl", "io", udid, "screenshot", "--type=png", <shot>])`.
10. `dark = dark or platform == "watchos"` (die Watch ist immer dunkel), `AppleScreen(platform, device=<Name>, dark, image=png(shot))`.

`png()` ist `ImagePart(media_type="image/png", data_b64=base64(...))`. Fehlt die Datei, kommt `FileNotFoundError` (**kein** `AppleBuildError`; `job.py:55` behandelt `OSError` mit einem irreführenden Text „the job's files could not be unpacked").

### `mac_screenshot(dark)` (147-166)

1. `built_app("macos", "platform=macOS")`.
2. `plist_value(app/"Contents"/"Info.plist", "CFBundleExecutable")`.
3. `shots = <data>/shots`, `mkdir`.
4. `argv = [<app>/Contents/MacOS/<exe>, "-AppleInterfaceStyle", "Dark" \| "Light"]`, `log = shots/"macos.log"`, `proc = start(argv, log)` (cwd Projekt, Ausgabe in die Logdatei).
5. `expect_running(proc, log)` (siehe unten), dann `checked(["screencapture", "-x", <shots>/macos.png], 60)`.
6. Im `finally` immer `stop(proc)` (SIGTERM, 10 s, SIGKILL).
7. `AppleScreen(platform="macos", device="Mac", dark=dark, image=png(...))`.

`expect_running` (168-179): `wait_for(proc.wait(), launch_wait_s)`. Läuft der Prozess noch, ist alles gut. Ist er beendet (auch mit Code 0): `last = log.read_text("utf-8", "replace").strip().splitlines()[-1:]`, `reason = f": {last[0][:300]}" if last else ""`, `AppleBuildError(f"the app quit right after it started (exit code {code}){reason}", hint="run its tests with apple_build, or read its log")`. Der Test (`tests/test_xcode_builder.py:263-272`) prüft, dass `screencapture` dann nicht läuft.

### `boot(udid)` und `close()` (181-197)

- `boot`: Jeden Eintrag von `self.booted` außer `udid` mit `run(["xcrun", "simctl", "shutdown", other], 120)` beenden (Fehler egal, nur `AppleBuildError` aus `run` wie „nicht gefunden" kommt durch) und aus der Liste nehmen. Ist `udid` nicht in `booted`: `run(["xcrun", "simctl", "boot", udid], 120)`; **nur bei Code 0** wird `udid` an `booted` angehängt (sonst gilt: lief schon, bleibt so). Danach immer `checked(["xcrun", "simctl", "bootstatus", udid, "-b"], 600)`.
- `close`: `run(["xcrun", "simctl", "shutdown", u], 120)` für jedes `u` in `booted`, dann `booted.clear()`.

### Fristen in Sekunden (alle Quelle `xcode_builder.py`)

| Aufruf | Frist |
| --- | --- |
| `xcodebuild` bauen/testen/archivieren (`build` 101, `release_archive` 116, `built_app` 270) | `cfg.timeout_s` (1800) |
| `run` und `checked` ohne Angabe: `xcodegen`, `xcodebuild -list`, `simctl list/ui/io/boot/shutdown`, `plutil` | 120 |
| `simctl install` | 300 |
| `simctl launch` | 120 |
| `simctl bootstatus -b` | 600 |
| `screencapture` | 60 |
| `launch_wait_s` (App muss so lange laufen / Wartezeit nach `launch`) | 4.0 |
| `stop`: nach SIGTERM bis SIGKILL | 10 |

### Parser (`parse_build` 353-378)

- `out.splitlines()` (Python-Zeilenenden: `\n`, `\r`, `\r\n`, `\x0b`, `\x0c`, `\x1c-\x1e`, `\x85`, `\u2028`, `\u2029`), für jede Zeile `ISSUE.match`, sonst `PLAIN_ISSUE.match`, sonst weiter.
  - `ISSUE`: `AppleIssue(severity=..., message=msg.strip(), file=file, line=int(line))`.
  - `PLAIN_ISSUE`: `message=msg.strip()`, `file=""`, `line=0`.
  - `severity("error")` ist `"error"`, alles andere `"warning"`.
- Doppelte entfallen: Schlüssel `(severity, file, line, message)`, die erste Fundstelle bleibt, die Reihenfolge der Ausgabe bleibt.
- `counts = TESTS.findall(out)`: **die letzte** Fundstelle zählt (`tests_run`, `tests_failed`), sonst `(0, 0)`.
- `log_tail = "\n".join(out.strip().splitlines()[-60:])`.
- Gemessene Fälle (Python):
  - `"/a/b.swift:1:2: error: x\r\n..."` ergibt `('error','/a/b.swift',1,'x')`.
  - `/a/b.swift:3: warning:  spaced  ` ergibt `('warning','/a/b.swift',3,'spaced')` (Spalte optional, Nachricht gestrippt).
  - `error: top`, `warning: w` und `xcodebuild: error: bad` gehen als Meldungen ohne Datei durch.
  - **Verworfen**: `  error: indented` (Einrückung), `/a:b/c.swift:1:1: error: colon path` (Doppelpunkt im Pfad), `/a/b.m:1:1: fatal error: 'x.h' file not found` („fatal error"), `clang: error: linker command failed` (anderes Präfix), `note:`-Zeilen, Pfade mit `\d`-fremden Zeichen. `/a b/c.swift:1:1: error: space path` wird erkannt (Leerzeichen im Pfad ist erlaubt).
  - `"Executed 3 tests, with 1 failure ..."` dann `"Executed 1 test, with 0 failures ..."` dann `"Executed 4 tests, with 1 failures"` ergibt `(4, 1)`.
  - `"a\x0bb\x0cc\u2028d\x85e\n\n  \n"` ergibt `log_tail == "a\nb\nc\nd\ne"`.
  - Arabisch-indische Ziffern: `/a/b.swift:١٢:3: error: arabic digits` ergibt Zeile `12` (Pythons `\d` ist Unicode, JS `\d` nicht, siehe A4).
  - `line=99999999999999999999` bleibt in Python eine ganze Zahl.

### `build_report` (`runtime/apple.py:19-50`)

```
Zeile 1:  f"{action} for {platform} (scheme {scheme}): {'succeeded' if ok else 'failed'}"
wenn action == "test":  f"tests: {tests_run} run, {tests_failed} failed"
wenn artifact:          f"archive: {artifact}"
Fehler (erste 30):      issue_line(i, root)
wenn mehr als 30:       f"... and {n - 30} more errors"
Warnungen (erste 15):   issue_line(i, root)
wenn mehr als 15:       f"... and {n - 15} more warnings"
wenn nicht ok und log_tail:  "", "end of the build log:", dann die letzten 40 Zeilen von log_tail.splitlines()
Ergebnis: "\n".join(lines)   (kein Zeilenende am Schluss)
```

`issue_line`: ohne `file` `f"{severity}: {message}"`. Sonst `Path(file).relative_to(root).as_posix()`, bei `ValueError` der Pfad unverändert, dann `f"{shown}:{line}: {severity}: {message}"`. Auch `line == 0` wird mitgeschrieben (`"file:0: warning: ..."`). Gemessen:
- `Path("/p/Demo/../x/A.swift").relative_to("/p/Demo")` gibt `../x/A.swift` (rein lexikalisch, `..` wird nicht aufgelöst).
- `/p/Demo` gegen Root `/p/Demo/` gibt `.`.
- Relativer Pfad `rel/A.swift` gegen absoluten Root gibt `rel/A.swift` unverändert.
- 33 Fehler und 16 Warnungen gaben 91 Zeilen mit `... and 3 more errors` und `... and 2 more warnings`.
- `log_tail` mit `\r\n` wird zu Zeilen mit `\n` verbunden.

`is_apple_project` (12-16): `project.yml` ist Datei, oder `*.xcodeproj` oder `*.xcworkspace` im Ordner (`glob`, ohne Prüfung auf Ordner).

### Dateien und Ordner (alles unter `data`, außerhalb des Projekts)

`data = data_dir or forge_home()/"apple"/sha256(str(root))[:12]` (78-79). `str(root)` ist **nicht** aufgelöst, nur von `Path` normalisiert.
- `data/DerivedData` (gemeinsam für alle Plattformen und Aufrufe, damit spätere Builds die früheren nutzen).
- `data/archives/{scheme}-{platform}.xcarchive` und `...-{platform}-{build_number}.xcarchive`. Der Builder legt `archives/` **nicht** an (`xcodebuild` tut es, der Test-Fake mit `mkdir(parents=True)`).
- `data/shots/{platform}-{udid}.png`, `data/shots/macos.png`, `data/shots/macos.log`.
- Im Projekt entsteht nur das Xcode-Projekt durch `xcodegen` (`<name>.xcodeproj`, `.gitignore` der U41a-Vorlage schließt es aus).

### Abbruch (für TS: `AbortSignal`)

Python bricht über `CancelledError` ab (`client.py:130-132`: `wait_for(runner.run(...), offer.timeout_s)`). TS braucht das als `AbortSignal` (Frage 6).

---

## A3. Sicherheitsrelevantes

1. **Das Projekt ist fremder Code.** `xcodebuild` führt Build-Phasen, SwiftPM-Plugins und Makros aus, die Mac-App startet beim Foto (`start`). Der Schutz ist die VM (Tart) oder, im „direkten Modus", ein Mac, der nur vertraute Projekte baut (`runners.py:49-51`). Der Builder selbst schützt nichts. Das gilt unverändert in TS.
2. **Geheimnisse in der Umgebung.** `run` und `start` erben die gesamte Umgebung des Workers (kein `env=`). Im direkten Modus steht dort `MAC_WORKER_TOKEN` (`macworker/cli.py:25,82`). Build-Skripte sehen ihn, und `xcodebuild` druckt bei fehlgeschlagenen Skript-Phasen seine Build-Einstellungen (inkl. der übernommenen Umgebungsvariablen) in die Ausgabe. Das kann im `log_tail` landen, der zum Server und zum Nutzer geht. Ob die letzten 60 Zeilen das typischerweise enthalten, habe ich nicht geprüft (**ungeprüft**). In TS lohnt sich ein Umgebungsfilter. `shellEnv(extra, hidden)` (`local/src/runtime/shell.ts:90-100`) kann das, **setzt aber `QUIET_ENV` (`CI=1`, `TERM=dumb` ...) mit**, was Python hier nicht tut. Vorschlag in Frage 4.
3. **Schlüssel und Signaturen.** `XcodeBuilder` benutzt keinen Schlüssel. Ad-hoc-Signatur nur beim Mac-Archiv (`CODE_SIGN_IDENTITY=-`). Zertifikate, Profile und das Schlüsselbund-Handling gibt es nur in `forge_macworker/export.py:57-69,107-145` (UW15, nicht U41b). Querverbindung: Dort steht ein temporärer Schlüsselbund in der Suchliste des Benutzers, solange ein Export läuft. Bei **gleichzeitig laufenden** Builds fremder Projekte im direkten Modus könnten die den Schlüsselbund sehen (`DirectRunner` sperrt nur je Projekt, `runners.py:62`).
4. **Argument-Einschleusung.** Alle argv sind Listen ohne Shell. Von außen kommen `scheme` (Wire: höchstens 200 Zeichen, **kein Muster**, `wire.py:BuildParams`), `device` (nur zum Vergleich, nie in argv), `build_number` (`int`, 1..10^12), Projektnamen aus dem Ordner und Werte aus dem Projekt (`CFBundleIdentifier`, `CFBundleExecutable`, Schemanamen aus `-list`). Folgen:
   - Ein Schema mit `/` im Namen würde den Archivpfad `data/archives/{scheme}-...` aus `data/archives` herausführen. `xcodebuild` scheitert vorher, wenn das Schema nicht existiert (`artifact` wird nur bei Code 0 gesetzt). Ob Xcode Schemanamen mit `/` zulässt, habe ich **nicht geprüft**. Vorschlag: für den **Dateinamen** alles außer `[A-Za-z0-9._ +()-]` ersetzen (für `Demo_iOS` unverändert, Golden `Demo_iOS-ios.xcarchive` bleibt gleich).
   - `CFBundleExecutable` wird an `app/Contents/MacOS/` gehängt (Zeile 155). Enthält er `../`, startet `start` etwas anderes. Das ist fremder Code, den das Projekt ohnehin laufen lässt, aber eine Prüfung „nur Dateiname, kein `/`, nicht mit `-` beginnend" ist billig.
   - `CFBundleIdentifier` kommt als argv an `simctl launch` (Zeile 138). Beginnt er mit `-`, könnte `simctl` es als Option lesen. Prüfung `^[A-Za-z0-9][A-Za-z0-9.-]*$`.
   - `udid` aus `simctl list --json` fließt in den Dateinamen `shots/{platform}-{udid}.png` und in argv. Echte UDIDs sind UUIDs, der Test benutzt `PHONE`/`TABLET`. Prüfung `^[A-Za-z0-9-]+$` (statt `[0-9A-F-]{36}`).
   - Alle diese Prüfungen sind **Abweichungen von Python**. Sie brauchen Freigabe (Frage 8).
5. **Pfade und Links.** `shots/`, `archives/`, `DerivedData/` liegen unter `data_dir`, außerhalb der Projektkopie. `mkdir` und `open("wb")` folgen Links. Im VM-Modus ist das unkritisch. Im direkten Modus kann ein fremder Build (gleicher Benutzer) dort Links legen. Er hat aber ohnehin alle Rechte des Benutzers. `unpack` (`job.py:101-109`) schützt per `tarfile`-Filter „data" gegen Pfade und Links aus dem Archiv heraus, das ist UW15.
6. **Ergebnisgröße.** Siehe Kurzfassung 6.
7. **Ganzer Bildschirm.** `screencapture -x` nimmt den **gesamten** Bildschirm auf, nicht das Fenster der App. Im direkten Modus kann das fremde Fenster mitnehmen. In der VM ist das unkritisch.

---

## A4. Python-Eigenheiten, die in TS anders laufen

| Thema | Python | TS (was zu tun ist) |
| --- | --- | --- |
| stdout/stderr mischen | `stderr=STDOUT`, ein Strom | Node mischt nicht. Siehe Kurzfassung 5 und Frage 2 |
| Exit-Code bei Signal | `returncode` negativ (`-9`) | `child.on("close", (code, signal))`: bei `code === null` `-os.constants.signals[signal]` bilden, sonst `-1` (Zeile 306 gibt `-1` nur bei `None`) |
| Programm nicht gefunden | `FileNotFoundError` auch bei fehlendem `cwd` | Node `spawn` meldet `ENOENT` auch für beides. Gleiche Doppeldeutigkeit, gleiche Meldung |
| Timeout-Text `{timeout:.0f}` | Banker-Rundung (`0.5` gibt `0`, `2.5` gibt `2`, `1800.0` gibt `1800`, gemessen) | `toFixed(0)` rundet `0.5` und `2.5` auf. Nur bei gebrochenen Fristen sichtbar. `pyRound` aus U41a verwenden oder die Frist ist immer ganz |
| `repr` für `{name!r}` | `'iPhone 99'`; Name mit `'` und ohne `"` gibt `"..."` | `pyRepr` (`core/src/factory/names.ts:19`) |
| `str.strip()`, `splitlines()` | Unicode-Regeln | `pyStrip`, `pySplitlines` (`core/src/models/pystr.ts`). Gebraucht in `parse_build`, `checked`, `expect_running`, `build_report` |
| `last[:300]`, `out[-60:]` | zählt Codepunkte | `pyLast` gibt es. Für `[:300]` fehlt ein `pyHead` (erste N Codepunkte). Vorschlag: in `pystr.ts` ergänzen |
| `sorted(glob(...))`, `sorted(..., key=...)` | Codepunkt-Vergleich; stabil, auch mit `reverse=True` | `compareCodePoints`; `Array.sort` ist stabil. Bei absteigender Version mit Vergleicher `b - a` statt `reverse()` |
| Tupelvergleich der Runtime | `(18,2) < (18,2,1)` | eigener lexikografischer Vergleich, Kürzeres ist kleiner |
| `isAvailable` | `d.get("isAvailable", True)` ist Wahrheitswert (`0`, `""`, `null`, `false` zählen als nein) | `d.isAvailable === undefined \|\| Boolean(d.isAvailable)` |
| Regex `\d` | Unicode-Ziffern, `int()` versteht sie | JS `\d` nur ASCII. Fehlt nur bei exotischen Ziffern. Dokumentierte Abweichung |
| `int(line)` | beliebig groß | JS `number` über 2^53 verliert Genauigkeit; `z.int()` lehnt es ab. Auf `Number.MAX_SAFE_INTEGER` begrenzen oder Zeile ignorieren (Randfall) |
| `\b`, `.` in `ISSUE` | gleiche Wirkung, weil Zeilen schon getrennt sind | `.` in JS trifft kein `\r`, `\u2028`, `\u2029`; nach `splitlines` gibt es die nicht mehr in der Zeile |
| `json.loads(x or "{}")` | leere Ausgabe wird `{}` (Fehler „found: none"), Text mit nur Leerraum wirft `JSONDecodeError` | `JSON.parse` wirft `SyntaxError`. **Beide Fehler sind kein `AppleBuildError`** und fallen im Mac-Worker durch (`job.py:53-60` fängt nur `AppleBuildError`, `TarError/OSError`, `RuntimeError`; `client.py:140` fängt dann alles). Vorschlag: in TS als `AppleBuildError` mit eigenem Text verpacken (Abweichung, Frage 5) |
| Dateien lesen | `read_text("utf-8", "replace")` | `Buffer.toString("utf8")` ersetzt ebenso |
| `plistlib`, plist | nicht benutzt (nur `plutil`-Aufruf) | nichts zu tun |
| JSON-Reihenfolge | `json.loads` behält Schlüsselreihenfolge | JS-Objekte ordnen ganzzahlige Schlüssel vor. Laufzeitnamen (`com.apple...`) sind es nicht. Reihenfolge der Dateien bleibt |
| `hashlib.sha256(str(root))` | `str(Path)` | `str(Path)` normalisiert `//` und `/./`, lässt `..` und Links; `path.normalize` lässt auch Endschrägstrich. Byte-gleich ist nicht nötig (Mac-Worker gibt `dataDir` immer mit) |
| Rundung, Zeit | keine Rundung im Builder | – |
| Mac-Berichtspfad | `Path.relative_to` lexikalisch, `ValueError` wenn nicht darunter, POSIX-Ausgabe | `path.posix` mit Teilvergleich der Segmente verwenden (nicht `path.relative`, das `..` bildet) |

---

## A5. Tests einzeln, TS-Zieldateien, was entfällt

Python-Testdatei `tests/test_xcode_builder.py` (367 Zeilen; Marker nur `skipif win32`, die Fakes sind Skripte). Die Fakes sind Python-Skripte mit `#!{python}`, die argv in `FAKE_LOG` schreiben. In TS: Node-Skripte mit `#!${process.execPath}`, `chmod 755`, nur POSIX (`describe.skipIf(process.platform === "win32")`), `PATH` auf den Fake-Ordner (`withEnv` aus `local/test/support/product.ts:108`). `process.env.PATH` wirkt auf `spawn`.

| Python-Test (Zeile) | Prüft | TS-Ziel |
| --- | --- | --- |
| `test_a_build_generates_the_project_and_picks_the_platforms_scheme` (128) | `xcodegen generate --spec project.yml --quiet`; `-list -json -project Demo.xcodeproj`; die ersten 6 argv und die letzten zwei (`build`, `CODE_SIGNING_ALLOWED=NO`); macOS-Ziel `platform=macOS` | `local/test/xcode-builder.test.ts` |
| `test_a_failed_build_lists_each_message_once` (144) | Reihenfolge und Dedupe der Meldungen, `log_tail` endet auf `** BUILD FAILED **`, gegebenes Schema braucht keine Auflistung, `platform == "ipados"` | dito (und die Parser-Fälle zusätzlich in `core/test/factory/xcode-builder-parse.test.ts`) |
| `test_tests_run_on_a_simulator_of_the_right_family` (164) | Ersatz für nicht installierte Watch (`Series 9` statt `Series 10`), `platform=watchOS Simulator,id=WATCH`, `test[-2] == "test"`, neueste Runtime (`PHONE` statt `OLD1`) | `xcode-builder.test.ts` |
| `test_an_archive_is_unsigned_and_kept_on_the_builder` (179) | Archivpfad `data/archives/Demo_iOS-ios.xcarchive`, `CODE_SIGNING_ALLOWED=NO`, `generic/platform=iOS` | dito |
| `test_a_simulator_screenshot` (193) | die simctl-Aufrufe, App-Pfad, Reihenfolge Bau vor `boot`, `generic/platform=iOS Simulator`; `booted=True` (Code 149) ist in Ordnung | dito |
| `test_forge_shuts_down_the_simulators_it_started` (216) | `shutdown` nur für selbst gestartete, eins nach dem anderen, `close()` | dito |
| `test_a_watch_screenshot_is_always_dark` (239) | kein `ui`-Aufruf, `dark` wahr | dito |
| `test_a_mac_screenshot_starts_the_app_in_its_appearance_and_stops_it` (248) | `Demo -AppleInterfaceStyle Dark`, `screencapture`, Prozess nach dem Foto beendet und abgeholt | dito, `launchWaitS=2` bleibt (Node-Skript startet schneller, aber nicht sofort) |
| `test_a_mac_app_that_quits_at_once_is_an_error` (263) | `AppleBuildError` mit `quit right after it started` und letzter Logzeile `Fatal error: no window`; kein `screencapture` | dito |
| `test_what_cannot_work_is_said_plainly` (275) | `xcodegen` fehlt: Meldung mit „xcodegen", Hint `brew install xcodegen`; ohne `project.yml` und ohne Projekt: `no Xcode project` | dito |
| `test_unclear_schemes_and_devices_are_errors` (287) | `Alpha, Beta` in der Meldung, Hint mit „scheme"; leere Geräteliste: `no iPhone simulator` bei `device="iPhone 99"` | dito |
| `test_without_xcode_the_builder_says_so` (300) | kein Programm im PATH: Meldung „xcodebuild", Hint mit „Xcode" | dito |
| `test_the_default_data_folder_is_per_project` (311) | `FORGE_HOME`, zwei Projekte geben zwei verschiedene `data`, gleicher Elternordner `<home>/apple` | dito (braucht `forgeHome()`) |
| `test_a_cancelled_step_stops_its_program` (320) | Abbruch beendet das Programm (PID verschwindet) | dito, mit `AbortSignal`; `run` bleibt öffentlich |
| `test_a_release_archive_is_signed_ad_hoc_with_its_build_number` (345) | `generic/platform=macOS`, `CURRENT_PROJECT_VERSION=7`, `CODE_SIGN_IDENTITY=-` vorhanden und **kein** `CODE_SIGNING_ALLOWED=NO` | dito |
| `test_an_iphone_release_archive_is_left_unsigned_for_the_export` (358) | `-ios-8.xcarchive`, `CODE_SIGNING_ALLOWED=NO`, kein `CODE_SIGN_IDENTITY=-` | dito |

Aus anderen Python-Dateien:

| Python-Test | TS-Ziel |
| --- | --- |
| `tests/test_apple_template.py:94-101` (`test_the_builder_finds_each_platforms_scheme`, 4 Namen) | `core/test/factory/xcode-builder-parse.test.ts` |
| `tests/test_apple_template.py:104-108` (`is_apple_project` im Test `test_write_app_refuses_a_folder_that_is_in_use`) | `local/test/apple-project.test.ts` (der Rest dieses Tests gehört zu U41a) |
| `tests/test_apple_tools.py:71-77, 79-101, 104-109` (Berichtstext grün, rot mit Tests und Log, Archiv) | `core/test/factory/apple-report.test.ts`; sie prüfen `build_report`, nicht die Werkzeuge |
| `tests/test_apple_tools.py:146-152` (`is_apple_project`) | `local/test/apple-project.test.ts` |
| `tests/test_apple_tools.py:63-69, 112-123, 126-143, 155-162` (Werkzeuge, Rollen, Limit, `keep_screen`, Prompt-Block) | **entfallen**: Agent-Werkzeuge, Rollenwahl, Prompt. Das Screenshot-Limit (`max_screenshots`) wird beim MCP-Wrapper in UW13 neu zu testen sein |

Live-Tests (`tests/apple/test_xcode_live.py`, Marker `apple`, nur macOS): `test_the_template_builds_without_warnings` (43, 3 Plattformen), `test_its_unit_tests_pass` (49, ios und macos, `(tests_run, tests_failed) == (2, 0)`), `test_the_iphone_archive_carries_the_watch_app` (56), `test_screenshots_of_every_device` (64, 4 Fälle, PNG-Kopf und mehr als 2000 Bytes, `APPLE_SHOTS_DIR`), `test_a_release_archive_keeps_its_entitlements_and_build_number` (82, `plistlib`, `codesign -d --entitlements`, Watch-App `CFBundleVersion == "7"`), Fixture `product_app` (107-116, `sh generate-api.sh` bis 1800 s) und `test_a_products_apple_app_builds_with_its_api_client` (119, 3 Plattformen). TS-Ziel: `local/test/xcode-builder-live.test.ts`, nur wenn `process.platform === "darwin"` **und** `FORGE_APPLE_LIVE=1` (sonst liefe es im macOS-Teil der Gate-Matrix von `ts.yml:26`). Es braucht `writeAppleApp` (U41a) und `writeApp` mit `features: ["payments","apple","digital_goods"]` (U39). Der CI-Job: Vorbild `.github/workflows/ci.yml:120-153` (macos-latest, `brew install xcodegen`, `xcodebuild -version`, `xcrun simctl list devices available`, Test mit `APPLE_SHOTS_DIR`, danach `xcrun simctl shutdown all || true`, Artefakte hochladen). Neuer Job `apple` in `ts.yml` (wie der Job `fullstack` für U40b, `u40b-port-note.md:331`, braucht Freigabe).

**Plattformabhängig:**
- Fake-Tool-Tests laufen unter Linux und macOS (beide im Gate), nicht unter Windows.
- Live-Tests nur auf macOS mit Xcode und XcodeGen. Offen auch hier: Swift-Toolchain für `generate-api.sh` (der Python-Test ruft es, es ist nicht im Gate).

**Goldene Daten, die fehlen** (nichts davon gibt es heute; Vorschlag eines neuen Skripts `scripts/export_golden_apple.py` im Stil von `export_golden_templates.py`, mit README-Abschnitt und `--check`; **Änderung an `scripts/` braucht Freigabe**):
1. `contracts/golden/apple/parse-build.json`: Eingaben aus A2 „Parser" (alle gemessenen Fälle) und reale `xcodebuild`-Ausgaben. Echte Logs gibt es im Repo **nicht**. Der CI-Job `apple` müsste rohe Logs als Artefakt sichern, damit die Fälle echt sind.
2. `contracts/golden/apple/build-report.json`: `AppleBuildResult` und Root zu Text (Fälle aus A2 „build_report", inkl. 30/15-Grenzen, Pfade außerhalb, `line=0`).
3. `contracts/golden/apple/schemes.json`: Schemalisten × Plattform zu Ergebnis.
4. `contracts/golden/apple/devices.json`: `simctl`-JSON × (Plattform, `wanted`, Konfiguration) zu `(udid, name)` oder Fehlertext.
5. `contracts/golden/apple/argv.json`: für jede Kombination (Plattform × Aktion, Schema gegeben/nicht, `release_archive`) die vollständige Aufrufliste (`xcodegen`, `-list`, `xcodebuild`). Das Skript kann dafür die Fake-Werkzeuge aus `tests/test_xcode_builder.py:20-83` benutzen.
6. Ein Test des Python-Skripts (wie `tests/test_golden_export.py`) fehlt entsprechend.

---

## A6. Vorschlag für Dateien (jede unter 500 Zeilen)

`ts/packages/core/src/factory/` (rein, kein I/O; Export über `index.ts`):
- `apple-config.ts` (~45): `AppleConfig` als `z.strictObject` in Pythons Feldreihenfolge (`timeout_s`, `max_screenshots`, `review`, `listing`, `devices`), `DEFAULT_DEVICES`. Für U11 wiederverwendbar.
- `apple-build.ts` (~230): Konstanten aus A2, `pickScheme`, `runtimeVersion`, `schemesOf(listing)`, `chooseDevice(devicesJson, platform, wanted, configured)`, `destinationFor`, argv-Bauer (`buildArgv`, `archiveArgv`, `releaseArgv`), `parseBuild`, `severityOf`, `safeFileName` (falls Frage 8 so entschieden).
- `apple-report.ts` (~90): `buildReport`, `issueLine`, `MAX_ERRORS`, `MAX_WARNINGS`, `LOG_LINES`.
- `models/pystr.ts` (kleine Ergänzung): `pyHead(text, count)`.

`ts/packages/local/src/apple/` (I/O):
- `xcode-run.ts` (~170): `runTool(argv, {cwd, timeoutS, signal, env})` mit gemischter Ausgabe, Frist, Abbruch (Baum beenden), `startTool(argv, log)`, `stopProgram`. Nutzt `processGroupOptions`, `stopTree` (`runtime/process-tree.ts`), `which` (`runtime/which.ts`).
- `xcode-builder.ts` (~400): die Klasse; `XcodeBuilderOptions { dataDir?, launchWaitS?, signal?, env? }`.
- `apple-project.ts` (~50): `isAppleProject`, `findProject` (Teil von `project()`).
- `runtime/forge-home.ts` (~15): `forgeHome()`.
- Exporte in `local/src/index.ts`.

Tests (`ts/packages/core/test/factory/`: `xcode-builder-parse.test.ts`, `apple-report.test.ts`, `apple-config.test.ts` mit Vergleich gegen `ForgeConfig.json` `$defs.AppleConfig` über `schema-normalize.ts`; `ts/packages/local/test/`: `xcode-builder.test.ts`, `xcode-builder-live.test.ts`, `apple-project.test.ts`). Alle Namen enthalten `xcode-builder` oder `apple-`, damit `npx vitest run xcode-builder` (Verify von `docs/UMBAU.md:210`) und `apple-report` sie trifft. Für `vitest run xcode-builder` muss mindestens die Parse-Datei diesen Teilstring haben (hat sie).

**Wiederverwendbar** (vorhanden): `AppleBuildError`, Port-Typen und `AppleBuilder` (`core/src/models`); `imagePart`; `pyStrip`, `pyRstrip`, `pySplitlines`, `pyLast`, `compareCodePoints` (`pystr.ts`); `pyRepr` (`factory/names.ts:19`); `stopTree`, `processGroupOptions` (`local/src/runtime/process-tree.ts`); `which` (`runtime/which.ts:53`); `shellEnv` (`runtime/shell.ts:90`); `writeBelow` (für Teil B); `ScriptedExecutor` passt hier **nicht** (der Builder startet Programme selbst, nicht über `Executor`); `withEnv`, `makeRoot`, `removeRoot` (`local/test/support`).

---

## A7. Offene Fragen mit Vorschlag

1. **Paketort.** `XcodeBuilder` in `@forge/local`, Reines in `core/src/factory/`. UW15 (`docs/UMBAU.md:237`) auf „aus `@forge/local`" ändern. Kein neues Paket. Vorschlag: so, wie U40b entschieden hat.
2. **Ausgabe mischen.** Vorschlag: `runTool` öffnet eine Logdatei in `data/` (`fs.openSync(..., "a")`), gibt denselben Deskriptor für stdout und stderr als `stdio: ["ignore", fd, fd]` und liest sie nach dem Ende (so macht es Python bei `start`). Das erhält Reihenfolge und vermeidet, dass große Builds im Arbeitsspeicher liegen. Python hat **kein** Limit (`communicate`); Vorschlag: keines, nur Lesen als Buffer (Obergrenze durch V8-String ~512 MB, dann Fehler). Die Logdatei danach löschen.
3. **Beenden bei Frist und Abbruch.** Python tötet nur den Kindprozess mit SIGKILL (`stopped`, 396-400), seine Kinder (`swift-frontend`, Simulatoren) laufen weiter. Vorschlag: `detached` starten (`processGroupOptions()`) und `stopTree` (SIGTERM, 5 s, SIGKILL) benutzen. Das ist besser, aber eine Abweichung. Der Test `test_a_cancelled_step_stops_its_program` (PID verschwindet) bleibt gültig.
4. **Umgebung.** Vorschlag: `env = process.env` ohne die Namen, die `config.py:38` als Geheimnis erkennt (`key|token|secret|password|authorization|cookie`, ohne Beachtung der Schreibweise) und ohne `MAC_WORKER_TOKEN`; ohne `QUIET_ENV`; überschreibbar über `options.env`. Abweichung, weil Python alles vererbt.
5. **`-list`-Ausgabe kein JSON.** Vorschlag: als `AppleBuildError("xcodebuild -list did not print JSON: <erste Zeile, 300>")` melden (Abweichung; Python lässt den Fehler als `ValueError` durchfallen, `scheme()` 223).
6. **Abbruch.** Vorschlag: `XcodeBuilderOptions.signal?: AbortSignal` (gilt für den ganzen Builder), damit das `AppleBuilder`-Interface (`build`, `screenshot`, `close`) unverändert bleibt. Der Mac-Worker erzeugt pro Auftrag einen Builder (`job.py:76`) und bricht über dessen Signal ab.
7. **`releaseArchive`.** Neues Interface `AppleReleaseBuilder extends AppleBuilder { releaseArchive(platform, buildNumber, scheme?) }` in `core/src/models/port-interfaces.ts` plus Typwächter. Das ist eine kleine additive Änderung an einer U10-Datei. Vorschlag: ja.
8. **Namens- und Pfadprüfungen** (A3 Punkt 4): `safeFileName` für `scheme` im Archivnamen, Prüfung von `CFBundleIdentifier`, `CFBundleExecutable`, `udid`. Vorschlag: ja, als dokumentierte Abweichungen mit je einem Test.
9. **Ergebnis kürzen.** Gehört in UW15 (nicht in `parseBuild`, der soll Python gleich bleiben): `capBuildResult(result)` mit `MAX_ISSUES = 500` (Fehler zuerst) und `MAX_LOG_CHARS = 100_000`, sonst scheitert das Ergebnis am Server (`wire.py:142-147`). Vorschlag: im Mac-Worker.
10. **Pfade im Bericht bei entfernten Builds.** Die Meldungen tragen Pfade der Mac-VM (`/Users/.../src/...`). `build_report` im Sandbox-Container kann sie nicht relativ zum Projektordner zeigen. Vorschlag: im Mac-Worker die Pfade vor dem Senden relativ zur entpackten Quelle machen (`source` ist in `run_job` bekannt).
11. **Swift Testing.** `tests_run` bleibt 0 bei `Test run with N tests ...`. Vorschlag: nicht ändern (Parität). Später eigene Karte, mit echten Logs.
12. **`forgeHome()`.** Vorschlag: `local/src/runtime/forge-home.ts`, U11 importiert es später.
13. **`AppleConfig` ohne U11.** Vorschlag: als eigenständiges zod-Modell in `core/factory/apple-config.ts`, U11 bindet es ein.
14. **CI.** Neuer `apple`-Job in `ts.yml` (A5). Vorschlag: ja, nach Freigabe.
15. **Goldene Daten** (A5, Skript im Verzeichnis `scripts/`): Vorschlag: ja, vor dem Porten der Parser.

---

# Teil B – U41c

## B1. Öffentliche API, Aufrufer, Weglassbares

### Python

`src/forge/apple_listing.py` (171 Zeilen):

| Name | Zeile | Inhalt |
| --- | --- | --- |
| `LISTING = Path(".forge") / "out" / "apple" / "listing.json"` | 26 | |
| `URL = r"^$\|^https://\S{1,1990}$"` | 30 | |
| `Frequency = Literal["NONE","INFREQUENT","FREQUENT"]` | 31 | |
| `Category` (24 Werte) | 32-37 | `BOOKS` ... `WEATHER` |
| `AgeRating` | 40-60 | 13 `Frequency`-Felder, 5 Wahrheitswerte, alles mit Vorgabe |
| `PrivacyAnswer` | 63-69 | `data_type` (1..100), `purposes` (≤10), `linked_to_user`, `used_for_tracking` |
| `ListingDraft` | 72-96 | siehe unten |
| `StoreListing(ListingDraft)` | 99-104 | plus drei URLs |
| `save_listing(root: Path, listing: StoreListing) -> None` (async) | 168-171 | `write_below(root, root / LISTING, model_dump_json(indent=2).encode("utf-8"))` |
| `prepare_listing`, `reviewed_listing`, `draft_listing`, `material`, `violations` | 107-165 | Agent: **entfällt** |

`AgeRating` in Feldreihenfolge: `alcohol_tobacco_or_drug_use_or_references`, `contests`, `gambling_simulated`, `guns_or_other_weapons`, `horror_or_fear_themes`, `mature_or_suggestive_themes`, `medical_or_treatment_information`, `profanity_or_crude_humor`, `sexual_content_graphic_and_nudity`, `sexual_content_or_nudity`, `violence_cartoon_or_fantasy`, `violence_realistic`, `violence_realistic_prolonged_graphic_or_sadistic` (alle `"NONE"`), dann `gambling`, `unrestricted_web_access`, `user_generated_content`, `messaging_and_chat`, `advertising` (alle `false`).

`ListingDraft` (72-96): `locale` (Vorgabe `en-US`, Muster `^[a-z]{2,3}(-[A-Za-z]{2,4})?$`), `name` (2..30), `subtitle` (Vorgabe `""`, ≤30), `description` (1..4000), `keywords` (Vorgabe `""`; Validator `keywords_fit`: höchstens **100 UTF-8-Bytes**, Fehler `"the keywords may take at most 100 bytes"`), `promotional_text` (≤170), `whats_new` (≤4000), `copyright` (≤200), `primary_category`, `secondary_category` (`None`), `age_rating`, `collects_data` (`false`), `privacy` (≤40), `notes` (≤20). Pflicht sind nur `name`, `description`, `primary_category` (gemessen im Schema).

`StoreListing` hängt `support_url`, `marketing_url`, `privacy_policy_url` an (alle `""`, Muster `URL`). Die Schlüsselreihenfolge der Ausgabe ist die der Felder (Entwurf zuerst, URLs zuletzt).

`apple_flow.py` und `app_flow.py` (Konstanten und Text):

| Name | Datei:Zeile | Wert |
| --- | --- | --- |
| `APPROVE` | `apple_flow.py:33` | `"Ready for Apple"` |
| `SEND_BACK` | `apple_flow.py:34`, `app_flow.py:35` | `"Send it back to the agent"` |
| `NOT_YET` | `apple_flow.py:35`, `app_flow.py:36` | `"Not yet"` |
| `GO_ON`, `STOP` | `apple_flow.py:31-32`, `app_flow.py:37-38` | `"Go on anyway"`, `"Stop here"` |
| `GO_LIVE` | `app_flow.py:34` | `"Ready to go live"` |
| `FIX_ROUNDS = 2`, `SEND_BACKS = 3` | `apple_flow.py:36-37`, `app_flow.py:39-40` | |
| `NO_TESTS` | `apple_flow.py:38` | `"is not currently configured for the test action"` |
| `SCREENS = Path(".forge")/"out"/"apple"` | `apple_flow.py:39` | |
| `PLATFORMS` | `apple_flow.py:40` | `{"iOS": "ios", "macOS": "macos", "watchOS": "watchos"}` |
| `OUT = Path(".forge")/"out"/"app"`, `SIZES = {"desktop": (1280, 800), "phone": (390, 844)}` | `app_flow.py:41-42` | |

Textfunktionen: `blocking`, `fixes`, `problems`, `stop_reason`, `review_question`, `findings_text` (Apple: `apple_flow.py:206-235,281-286`; Release: `app_flow.py:176-222`), `save_screen` (169-174, 155-160), `save_approval` (`app_flow.py:163-173`), `apple_platforms`, `devices` (`apple_flow.py:177-197`).

### Wer ruft was auf (Forge Web)

- **`StoreListing`**:
  - `apple/listing.py:15,31-33,46,61,70,90,98`: `missing()` (Pflicht `support_url`, `privacy_policy_url`), `model_validate_json` (Zeile aus der DB), `model_validate(body)` (PUT; Fehler: HTTP 422 mit `problems_of`, `listing.py:102-108`), `model_dump_json()` (kompakt!) in die DB, `model_validate(json.loads(...))` für den Entwurf, `model_dump(mode="json")` für die Antwort.
  - `apple/submission.py:19,250,275`: `StoreListing.model_validate_json(saved.data)`.
  - `apple/submit.py:12`: `copyright` (84), `description`, `keywords`, `promotional_text or None`, `support_url`, `marketing_url or None`, `whats_new` nur wenn nicht die erste Version (95-102), `locale` (105,120,154,166), `primary_category`, `secondary_category` (138-143), `name`, `subtitle or None`, `privacy_policy_url` (149-151), `age_rating.model_dump()` mit `camel()` (178; `camel` ist `head + capitalize(rest)`, 31-34). `privacy` und `notes` und `collects_data` gehen **nicht** an Apple.
  - `apple/submit_api.py:15,141-150`: `listing_ready` (409 mit „the store texts still need: ...").
- **`LISTING`**: `apple/listing.py:27` (`DRAFT_PATH = LISTING.as_posix()`, Lesen per `fs.read` aus dem Sandbox-Projekt, 81). Test `forge-web/tests/test_apple_listing.py:11,46`.
- **`APPROVE`, `NOT_YET`, `SEND_BACK`**: `apple/questions.py:9,11` (`OPTIONS = [NOT_YET, APPROVE, SEND_BACK]`, Erkennung der Frage nur, wenn `options == OPTIONS` **in dieser Reihenfolge** und `kind == "choice"`, 15-25) und `apple/approvals.py:17,49,138,147` (`choices` an die UI; nur `APPROVE` und `SEND_BACK` werden festgehalten).
- **`GO_LIVE`, `NOT_YET`, `SEND_BACK`**: `hosting/questions.py:9,11` (`OPTIONS = [NOT_YET, GO_LIVE, SEND_BACK]`, 24) und `hosting/golive.py:12,56` (nur `GO_LIVE` wird festgehalten).
- Frontend: `frontend/src/api/listing.ts:5-80` hat die Typen von Hand (`AgeRating`, `PrivacyAnswer`, `StoreListing`, `CATEGORIES`, `LIMITS`, `bytes`) und `components/cards/guideline.test.tsx:27` die Texte. Mit UW28 (Typen aus zod) sollten diese Listen aus dem Kern kommen.
- **Sandbox/Worker (Python) nutzen weder `StoreListing` noch die Konstanten**, nur `AppCheckpoint` und `AppleCheckpoint` (`sandbox/.../product_flow.py:23,25`), und die entfallen.

### Was portiert wird, was nicht

- **Muss**: `LISTING`, `URL`, `Frequency`, `Category`, `AgeRating`, `PrivacyAnswer`, `ListingDraft`, `StoreListing`, `saveListing`, die vier Konstanten und die beiden Optionslisten (`APPLE_OPTIONS = [NOT_YET, APPROVE, SEND_BACK]`, `GO_LIVE_OPTIONS = [NOT_YET, GO_LIVE, SEND_BACK]`). Die `PURPOSE`-Texte (`"apple_approval"`, `"app_go_live"`) bleiben beim Server.
- **Stufe B (billig, rein, braucht der SDK-Ablauf vermutlich)**: `blocking`, `fixes`, `problems`, `stop_reason`, `review_question`, `findings_text` für Apple und Release, `applePlatforms`, `appleDevices`, die Dateinamen der Bilder (`{platform}-{light|dark}.png`) samt Verzeichnissen, `saveScreen`, `saveApproval`. Die Modelle `GuidelineReview` und `ReleaseReview` sind schon da (`core/src/models/events.ts:162-198`). Heute ruft sie in Forge Web niemand auf (`screens_api.py:18-19` liest das Verzeichnis und prüft die Namen `^(ios|ipados|macos|watchos)-(light|dark)\.png$` selbst). **Vorschlag: nur die Teile mit Dateiname/Verzeichnis (`SCREENS`, `OUT`, `screenFileName`) jetzt, den Rest erst, wenn UW13 ihn braucht.**
- **Stufe C (entfällt)**: `AppleCheckpoint`, `AppCheckpoint`, `AppleStopped`, `AppStopped`, `finish_product`, `build_everything`, `take_screens`, `user_goes_on`, `ask_approval`, `ask_go_live`, `ask_feedback`, `work_on`, `settle`, `check_plan`, `prepare_listing`, `reviewed_listing`, `draft_listing`, `material`, `violations`. Ihre Texte stehen unten als Spezifikation (B2).

---

## B2. Verhalten genau

### `save_listing` (apple_listing.py:168-171)

- Daten: `listing.model_dump_json(indent=2).encode("utf-8")`: **zwei Leerzeichen Einzug, kein Zeilenende am Schluss**, Schlüssel in Feldreihenfolge, `null` für `secondary_category`, `[]` für leere Listen, Nicht-ASCII-Zeichen roh (UTF-8). Gemessen: `JSON.stringify(x, null, 2)` ergibt für alle Steuerzeichen `\x00-\x9f`, `U+2028`, `U+2029`, `U+FEFF`, Emoji und `U+10FFFF` **dieselben Bytes** wie `model_dump_json`. Der Aufruf `JSON.stringify` gibt aber bei leerer Liste `[]`, genau wie pydantic.
- Schreiben: `write_below(root, root / LISTING, data)` (`runtime/nofollow.py:38-69`): atomar (Temp-Datei `.listing.json.forge-<8 hex>.tmp`, dann umbenennen), Ordner `.forge`, `out`, `apple` werden angelegt, **ohne Links zu folgen**, Modus einer bestehenden Datei bleibt. TS: `writeBelow(root, join(root, ".forge/out/apple/listing.json"), data)` (`local/src/runtime/nofollow.ts:129`; absolute Pfade unterhalb von `base`, sonst `LinkError`).
- Keine Prüfung beim Schreiben: Das Modell wurde vorher gebaut.
- Der Server liest die Datei später per `fs.read` aus der Sandbox und prüft sie neu (`listing.py:81-93`). Fehlerarten dort: `not_found` gibt `{"listing": None, "source": "none", "updated_at": 0, "missing": []}`, JSON- oder Modellfehler gibt HTTP 422 `"Forge's draft does not fit Apple's limits: {err}"`.

### Prüfung des Modells (Validierung, gemessen mit pydantic 2.13.5)

Wortgetreue Fehlertexte (`loc`: `msg`), so zeigt sie die UI (`listing.py:102-108` bildet `"{loc.join('.') or 'listing'}: {msg}"`, getrennt mit `"; "`, auf 2000 Zeichen gekürzt). Der Test `forge-web/tests/test_apple_listing.py:75-80` prüft nur, dass der Feldname im `detail` steht.

| Fall | `loc` | `msg` |
| --- | --- | --- |
| `name` mit 1 Zeichen | `name` | `String should have at least 2 characters` |
| `name` mit 31 Zeichen | `name` | `String should have at most 30 characters` |
| `subtitle` > 30 | `subtitle` | `String should have at most 30 characters` |
| `promotional_text` > 170 | `promotional_text` | `String should have at most 170 characters` |
| `description` leer | `description` | `String should have at least 1 character` |
| `description` > 4000 | `description` | `String should have at most 4000 characters` |
| `whats_new` > 4000 | `whats_new` | `String should have at most 4000 characters` |
| `copyright` > 200 | `copyright` | `String should have at most 200 characters` |
| `keywords` > 100 Bytes (`"ä"*51` = 102 Bytes) | `keywords` | `Value error, the keywords may take at most 100 bytes` |
| `support_url="http://example.com"` | `support_url` | `String should match pattern '^$\|^https://\\S{1,1990}$'` |
| `locale="english"` | `locale` | `String should match pattern '^[a-z]{2,3}(-[A-Za-z]{2,4})?$'` |
| `primary_category="TOYS"` | `primary_category` | `Input should be 'BOOKS', 'BUSINESS', ... 'UTILITIES' or 'WEATHER'` (alle 24 Werte, mit `, ` getrennt, vor dem letzten ` or `) |
| dito `secondary_category` | `secondary_category` | gleiche Zeile |
| `contests="none"` | `age_rating.contests` | `Input should be 'NONE', 'INFREQUENT' or 'FREQUENT'` |
| `age_rating.gambling="maybe"` oder `2` | `age_rating.gambling` | `Input should be a valid boolean, unable to interpret input` |
| `privacy[0].data_type=""` | `privacy.0.data_type` | `String should have at least 1 character` |
| `privacy[0].purposes` mit 11 | `privacy.0.purposes` | `List should have at most 10 items after validation, not 11` |
| `privacy` mit 41 | `privacy` | `List should have at most 40 items after validation, not 41` |
| `notes` mit 21 | `notes` | `List should have at most 20 items after validation, not 21` |
| `name=5`, `name=None`, `subtitle=None` | `name` / `subtitle` | `Input should be a valid string` |
| `name`, `description`, `primary_category` fehlen | je Feld | `Field required` |
| `age_rating="x"` | `age_rating` | `Input should be a valid dictionary or instance of AgeRating` |
| `privacy="x"`, `notes="x"` | `privacy` / `notes` | `Input should be a valid list` |
| `privacy=["x"]` | `privacy.0` | `Input should be a valid dictionary or instance of PrivacyAnswer` |
| `notes=[1]` | `notes.0` | `Input should be a valid string` |
| Eingabe ist kein Objekt (`"x"`, `[]`) | (leer, der Server nennt es `listing`) | `Input should be a valid dictionary or instance of StoreListing` |

- Die Fehler erscheinen in **Feldreihenfolge**.
- **Grenzen** (Anzahl gezählt in **Codepunkten**, nicht UTF-16-Einheiten): `min_length`/`max_length` bei Text, nicht bei Bytes. Nur `keywords` zählt Bytes (`len(value.encode("utf-8"))`).
- **Zusatzfelder** werden **still verworfen** (gemessen: `foo=1` ist ok, ohne Fehler). Das ist der Grund, warum `ListingDraft` keine URLs übernimmt (Test `test_apple_listing.py:54-61`: ein vom Schreiber erfundener `support_url` ist nach `StoreListing(**draft.model_dump())` leer, `draft_listing` 150).
- **Lockere Umwandlung** (pydantic „lax", auch in `model_validate_json`): Wahrheitswerte akzeptieren `True/False`, `0`/`1` und die Texte `1 on t true y yes` / `0 off f false n no` in beliebiger Schreibweise (gemessen: `"yes"` und `"true"` und `1` ok, `"maybe"`, `2` und `"x"` Fehler). Zahlen für Text werden **nicht** umgewandelt.

### URL-Muster, JS gegen Rust-Regex (gemessen)

pydantic wertet `pattern` mit der Rust-Regex aus (Zeichenklasse `\S` = Unicode-White_Space, `$` nur am Ende). Gemessene Abweichungen zwischen pydantic und der naiven JS-Regex `/^$|^https:\/\/\S{1,1990}$/u`:
- **U+0085 (NEL)**: pydantic lehnt `https://a\u0085b` ab (Leerraum), JS erlaubt es.
- **U+FEFF (BOM)**: pydantic erlaubt `https://a\ufeffb` (kein Leerraum), JS lehnt es ab.
- **Astrale Zeichen** (`"😀"*1990` ist gültig, 1991 nicht): braucht das `u`-Flag, sonst zählt JS Einheiten.
- Gleich: `\n` am Ende (beide lehnen ab), U+1C, U+180E, `\u3000`, `\u1680`, `\u2028` stimmen überein.

Lösung, die alle gemessenen Fälle trifft: `/^$|^https:\/\/[^\p{White_Space}]{1,1990}$/u`. zod schreibt das Muster in das JSON-Schema um (`^$|^https:\/\/[^\p{White_Space}]{1,1990}$`). Der Vertragstest vergleicht dann auf Mustertext und muss das Muster für diese Zeilen ausnehmen. Das Muster von `locale` (`^[a-z]{2,3}(-[A-Za-z]{2,4})?$`) ist in beiden gleich (alle gemessenen Fälle, auch `ｅｎ`, `en\n`).

### zod 4.6.7 zählt Codepunkte (gemessen)

`z.string().max(1)` akzeptiert `"😀"`, `min(2)` lehnt es ab, `length(1)` akzeptiert es, `"e\u0301"` mit `max(1)` lehnt ab (zwei Codepunkte). Es braucht also **keinen** eigenen Zähler (`codePointLength` in `node_modules/zod/v4/core/util.js:619`). Das hängt an der zod-Version (`^4.6.7`): ein Test muss es festhalten (`"😀".repeat(30)` als Name).

### Lockere Umwandlung und Fehlertexte in TS

Für das Manifest gibt es das schon: `coerceLax`/`laxBool` (`core/src/factory/manifest-lax.ts:42-64`, `laxBool` privat) und pydantic-gleiche Meldungen (`manifest-issues.ts:29-110`). Dort fehlen die Meldungen für Zeichenketten (`String should have at most N characters`, `at least 1 character` mit Einzahl, `Value error, ...`, Muster) und der Fall „Eingabe ist kein Objekt". Vorschlag: `laxBool` exportieren und eine eigene Funktion `listingProblems(zodError)` mit den Texten oben.

### Konstanten und Fragetexte (Spezifikation, nicht Port)

`ask_approval` (`apple_flow.py:259-269`): `Question(text=f"Is the app ready for Apple? The Apple review: {review.summary}\n" + findings_text(review) + f"\nScreenshots of every device are in {SCREENS.as_posix()}.", kind="choice", options=[NOT_YET, APPROVE, SEND_BACK], default=NOT_YET, why="Only an app you approve counts as ready for the App Store.")`. Antwort leer: `NOT_YET`.

`ask_go_live` (`app_flow.py:248-261`): `text=f"May the product go live? Its checks passed on {commit}. The release review: {review.summary}\n{findings_text(review)}\nScreenshots and the checks are in {OUT.as_posix()}."` mit `commit = checks.commit[:12] or "the working tree"`; `options=[NOT_YET, GO_LIVE, SEND_BACK]`, `default=NOT_YET`, `why="Only a product you approve is offered for hosting; the operator approves it too."`.

`user_goes_on` Apple (`apple_flow.py:244-256`): `Question(text=review_question(review), kind="choice", options=[STOP, GO_ON], default=STOP, why="Apple would most likely reject the app as it is.")`; bei Antwort `GO_ON` kommt in `ctx.state.notes`: `f"You let the {review.stage} go on despite the Apple review: {review.summary}"`. Release (`app_flow.py:231-245`): `why="The product must not go live like this."`, Notiz `f"You let the {review.stage} go on despite the release review: {review.summary}"`.

`ask_feedback` (`apple_flow.py:272-278`): `text="What should the agent change?"`, `kind="text"`, `default=""`, `why="The agent works on it; then the app is built, checked and shown to you again."` (Release: `...then the product is checked, reviewed and shown again.`). Antwort `answers[0].strip()` (Python `strip`, also `pyStrip`) oder `""`.

`review_question` Apple (229-235): `review.error`: `f"{review.summary}\nSo nobody has checked the {review.stage} yet."`; sonst `f"The Apple review of the {review.stage} found problems: {review.summary}\n" + findings_text(review)`. Release (`app_flow.py:216-222`): `f"The release review of the {review.stage} found problems: {review.summary}\n"` + `findings_text`.

`stop_reason`: Apple `f"Stopped at the Apple review of the {review.stage}: {review.summary}"` (225-226), Release `f"Stopped at the release review of the {review.stage}: {review.summary}"` (201-203).

`blocking`: `review.verdict == "violation" or bool(review.error)` (beide).

`fixes`: Apple `f"Apple review ({f.guideline or f.area}): {f.fix or f.reason}"` für Befunde mit `status == "violation"` (211-214); Release `f"Release review ({f.rule or f.area}): {f.fix or f.reason}"` (181-187).

`problems(builds, review)`: Apple (217-222): `review is None` gibt `builds`; sonst Zeilen `f"- {f.guideline or f.area}: {f.reason}. Fix: {f.fix or 'see the guideline'}"` für `violation`, mit `"\n"` verbunden (kann leer sein). Release (`app_flow.py:190-198`): `"- {f.rule or f.area}: {f.reason}. Fix: {f.fix or 'see the rule'}"` und bei `review is None` `report_text(checks)`.

`findings_text`: Apple (281-286) `f"- {f.status} ({f.guideline or f.area}): {f.reason}" + (f" Fix: {f.fix}" if f.fix else "")` für alle Befunde mit `status != "ok"`, mit `"\n"`, sonst `"- no problems found"`. Release (`app_flow.py:206-213`): `f.rule or f.area`.

`apple_platforms(root)` (`apple_flow.py:177-183`): Es gibt kein `project.yml`: `["ios", "macos", "watchos"]`. Sonst `re.findall(r"^\s*platform:\s*(iOS|macOS|watchOS)\b", text, re.M)` (Datei strikt als UTF-8, ein Dekodierfehler wirft) und `[p for name, p in PLATFORMS.items() if name in found]` (feste Reihenfolge, doppelte entfallen). `devices(root)` (186-197): `ipad = "ios" in platforms and (not text or re.search(r'TARGETED_DEVICE_FAMILY:\s*"?[\d,]*2', text))`; Ergebnis: `["ios", "ipados"]` statt `["ios"]`, wenn `ipad`. Gemessen (mit `Path.read_text` gestützt):

| `project.yml` | `apple_platforms` | `devices` |
| --- | --- | --- |
| fehlt | `[ios, macos, watchos]` | `[ios, ipados, macos, watchos]` |
| leer | `[]` | `[]` |
| `platform: [iOS, macOS]` | `[]` | `[]` |
| `platform: iOS` ohne `TARGETED_DEVICE_FAMILY` | `[ios]` | `[ios]` |
| `TARGETED_DEVICE_FAMILY: "1"` | `[ios]` | `[ios]` |
| `"12"` / `"1,2"` / `"21"` | `[ios]` | `[ios, ipados]` |
| `platform: watchOS`, `macOS`, `macOS` | `[macos, watchos]` | `[macos, watchos]` |
| `platform: iOSx`, `tvOS`, `ios` | `[]` | `[]` |
| `"    \n\n   platform: iOS"` | `[ios]` | `[ios]` |

Eine Falle für die Neuplanung: Eine `project.yml`, die nicht genau diesem Schema folgt (Liste, `supportedDestinations`), ergibt **keine** Plattform. `build_everything` baut dann nichts und meldet „grün" (`apple_flow.py:132-150`).

`save_screen` Apple (169-174): Pfad `root / SCREENS / f"{platform}-{'dark' if dark else 'light'}.png"`, Daten `base64.b64decode(image.data_b64)`, Schreiben mit `write_below`. Release (`app_flow.py:155-160`): `root / OUT / f"{name}.png"` mit `name` in `desktop`, `phone`.

`save_approval(root, checks, review)` (`app_flow.py:163-173`): `write_below(root, root/OUT/"approval.json", (json.dumps(body, indent=2) + "\n").encode())` mit `body = {commit, dirty, approved_at: time.time(), checks_ok: checks.ok, review_verdict: review.verdict, review_summary: review.summary}` in dieser Reihenfolge. `json.dumps` hat `ensure_ascii=True` (Nicht-ASCII als `\uXXXX`). Forge Web liest diese Datei **nicht** (keine Fundstelle). Vorschlag wie bei `checks.json` (U40b Entscheidung 2, `u40b-port-note.md:327`): semantisch gleich, nicht byte-gleich.

Ergebnistexte der Abläufe (nur als Spezifikation):
- Apple ohne Mac: `"The app was reviewed but not built: building it needs a Mac with Xcode, so it cannot be approved yet."` (`apple_flow.py:98-99`).
- `"The app is not approved yet."` (108), `f"The app does not build and pass its tests:\n{builds}"` (122), `f"You approved the app for Apple. {listing}".strip()` (128), `"You have not approved it yet."` (129).
- Fehlermeldungen beim Bauen: `f"{platform}: {err} {err.hint}".strip()` (141) und `f"screenshot on {platform}: {err}"` (161).
- Release: `"You have not said that the product may go live."` (`app_flow.py:87`), `f"The product does not pass its checks:\n{report_text(checks)}"` (108), `f"You said {commit} may go live{note}."` mit `note = " (it has uncommitted changes: commit them first)"` wenn `checks.dirty` (114-116), `"You have not said it may go live yet."` (117).
- `prepare_listing` (`apple_listing.py:107-115`): `"The store texts could not be drafted; ask Forge for them again."` und `f"The store texts are drafted in {LISTING.as_posix()} (Apple review: {verdict.verdict}); add the support and privacy policy URLs."`.
- `violations(verdict)` (162-165): `f"- {f.guideline or f.area}: {f.fix or f.reason}"` für `violation`.
- `material` (153-159): `f"The Apple review of the app: {products[-1].summary}"`, `"The Apple reviewer rejected the last draft. Fix this:"` plus die Zeilen, sonst `"(nothing more)"`.

---

## B3. Sicherheitsrelevantes

1. **`save_listing` schreibt mit `write_below`**: in TS `writeBelow`, nicht `writeFile`. Ein Befehl in der Sandbox kann `.forge/out` als Link anlegen (`runtime/nofollow.py:1-9`). Das ist ein Test in `local/test/apple-listing.test.ts` (Link auf `.forge/out` gibt `LinkError`, nichts außerhalb entsteht).
2. **`.forge/out/apple/listing.json` ist Sandbox-Inhalt.** Der Server liest und prüft ihn (`listing.py:81-93`). Wichtig ist die strenge Prüfung: Nur `https://` ohne Leerraum, höchstens 1990 Zeichen. Die URLs gehen an Apple und werden in der UI angezeigt. Die TS-Prüfung muss mit dem Rust-Verhalten übereinstimmen (U+0085, U+FEFF, astral, siehe B2). Ein Muster, das U+0085 erlaubt, ließe einen Zeilenumbruch im Wert zu.
3. **URLs bleiben dem Nutzer.** `ListingDraft` hat keine URL-Felder und verwirft Zusatzfelder (B2). In TS: `ListingDraft` als normales `z.object` (nicht `strict`, nicht `passthrough`), sonst würde ein vom Modell erfundener `support_url` übernommen oder abgelehnt.
4. **Dateinamen der Bilder** (`{platform}-{light|dark}.png`) aus `AppleScreen.platform` (typisiert). In TS **vor** dem Bilden des Namens mit dem zod-Enum prüfen (die Mac-Worker-Antwort ist fremde Eingabe). Die Server-Seite prüft zusätzlich `^(ios|ipados|macos|watchos)-(light|dark)\.png$` und PNG-Kopf (`screens_api.py:19-21`).
5. **Geheimnisse:** keine. Das Listing enthält keine Schlüssel. `save_approval` schreibt Commit und Prüfergebnis.
6. **`b64decode` ohne Prüfung** in `save_screen` (Python verwirft ungültige Zeichen, `Buffer.from(x, "base64")` ebenso). Eine Größenobergrenze fehlt in Python (der Server begrenzt auf 12 MiB, `wire.py:MAX_SCREEN_BYTES`). Vorschlag: gleich lassen.

---

## B4. Python-Eigenheiten, die in TS anders laufen

| Thema | Python | TS |
| --- | --- | --- |
| Länge | Codepunkte | zod 4.6.7 zählt auch Codepunkte (gemessen). Test festhalten |
| `keywords` in Bytes | `len(value.encode("utf-8"))` | `new TextEncoder().encode(text).length`. Eine **einzelne** Ersatzhälfte (Randfall) gibt in Python einen `UnicodeEncodeError` und damit einen Wertfehler mit anderem Text, TS zählt 3 Bytes (U+FFFD). Nicht beachten |
| Muster `$`/`\S` | Rust-Regex | `[^\p{White_Space}]` mit `u` (B2). `$` ohne `m` ist in beiden strikt |
| Lockere Typen | `"yes"`, `1` für Wahrheitswerte | `laxBool` vor der Prüfung, wie bei Manifest (`manifest-lax.ts`) |
| Zusatzfelder | still verworfen | `z.object` (nicht `strictObject`) |
| `model_dump_json(indent=2)` | kein Zeilenende, Feldreihenfolge | `JSON.stringify(x, null, 2)` (gleich, gemessen). Schlüsselreihenfolge: in zod folgt die Ausgabe der Schemareihenfolge. `StoreListing = ListingDraft.extend({...})` hält Entwurf zuerst, URLs zuletzt. `secondary_category` muss `null` (nicht `undefined`) sein, sonst fehlt der Schlüssel |
| `model_dump_json()` kompakt (Server, DB) | ohne Leerzeichen | `JSON.stringify(x)`. Beide Server lesen beide Formen |
| `age_rating.model_dump()` Schlüsselreihenfolge | Feldreihenfolge | Feldreihenfolge aus dem zod-Objekt |
| `json.dumps(indent=2)` in `save_approval` | `ensure_ascii=True` | `JSON.stringify` lässt Nicht-ASCII roh. Semantisch gleich |
| `time.time()` | Sekunden als float | `Date.now() / 1000` |
| `str.strip()` | Unicode | `pyStrip` |
| `or` bei Texten | leerer Text zählt als falsch | `\|\|` bei Texten (nicht `??`) in `fixes`, `problems`, `findings_text` |
| `re.search(TARGETED_DEVICE_FAMILY:\s*"?[\d,]*2)` | `\d` Unicode | `[0-9,]`. `re.M` entspricht dem `m`-Flag. `\b` ist in Python Unicode-fähig, in JS ASCII: `iOSé` trifft in Python nicht, in JS schon. Randfall |
| `Path.read_text("utf-8")` | strikt, wirft bei ungültigen Bytes | `TextDecoder("utf-8", { fatal: true })`, wenn der Fehler gewollt ist. Vorschlag: gleich lassen |
| Reihenfolge `PLATFORMS.items()` | Einfügereihenfolge | feste Liste `[iOS, macOS, watchOS]` |
| `Path(".forge")/"out"/"apple"` | auf Windows Backslash in `str()` | immer `.forge/out/apple/listing.json` mit `/` (der Server benutzt `as_posix()`, `listing.py:27`) |

---

## B5. Tests einzeln, TS-Zieldateien, was entfällt

`tests/test_apple_listing.py` (98 Zeilen):

| Python-Test (Zeile) | Prüft | TS-Ziel |
| --- | --- | --- |
| `test_the_listing_keeps_apples_limits` (38-48) | `StoreListing.model_validate(DRAFT).name == "Tally"`; neun ungültige Änderungen (`name` `"T"`, `"x"*31`; `subtitle` `"y"*31`; `keywords` `"ä"*51` (102 Bytes); `promotional_text` `"z"*171`; `description` `""`; `support_url` `http://...`; `locale` `"english"`; `primary_category` `"TOYS"`) werden abgelehnt; mit `support_url` `https://example.com/help` gültig; `age_rating.violence_realistic == "NONE"`, `gambling` falsch | `core/test/factory/apple-listing.test.ts` (Pflichtname für `vitest run apple-listing`) |
| `test_after_the_approval_forge_drafts_the_listing_and_has_it_reviewed` (51-64) | nur der Kern: `saved = StoreListing.model_validate_json((root / LISTING).read_text())`, `saved.name == "Tally"`, `saved.support_url == ""` (erfundener URL bleibt leer, weil `ListingDraft` keine URLs kennt) | **teilweise**: `apple-listing.test.ts` testet `StoreListing.parse({...ListingDraft.parse(withUrl)})` hat leere URLs; `local/test/apple-listing.test.ts` testet `saveListing` und liest die Datei zurück. Der Rest (Ablauf, Prüfer, Reihenfolge der Stufen) entfällt |
| `test_a_listing_that_breaks_the_rules_is_drafted_once_more_with_the_fixes` (67-81) | Agent: zweiter Entwurf mit den Korrekturen | **entfällt** (Agent) |
| `test_without_a_draft_the_app_stays_approved` (84-91) | Agent | **entfällt** |
| `test_without_the_listing_option_nothing_is_drafted` (94-98) | Agent | **entfällt** |

Weitere Fälle, die Forge Web prüft und die der Kern-Test aufnehmen sollte: `forge-web/tests/test_apple_listing.py:70-80` (Änderungen `name` `"x"*31`, `keywords` `"ä"*51`, `support_url` `http://...`, `primary_category` `"TOYS"`, `promotional_text` `"y"*171`, Entwurf mit `subtitle` `"z"*40`; die 422-Antwort nennt das Feld) sind Black-Box-Tests von UW24 und bleiben dort.

Die Textfunktionen und Konstanten haben **keinen eigenen Python-Test**. Sie sind nur über `tests/test_apple_pipeline.py` und `tests/test_app_pipeline.py` abgedeckt (Ablauftests, **alle entfallen**, weil sie `run_task` brauchen): `test_apple_pipeline.py:189-210` (ruft `devices`, `save_screen`, `SCREENS` über den Ablauf: gespeichert werden 7 Bilder `ios-dark`, `ios-light`, `ipados-dark`, `ipados-light`, `macos-dark`, `macos-light`, `watchos-dark`; Plattformen `ios`, `macos`, `watchos` mit `watchos` zuerst `test` dann `build`; in Zeile 195-201), `test_app_pipeline.py:162-187` (ruft `save_approval` über den Ablauf: `checks.json`, `approval.json`, `desktop.png`, `phone.png`; `approval.json["commit"]`). Das ist die einzige Abdeckung. Für Stufe B müssen **neue** Tests geschrieben werden, am besten aus goldenen Daten.

**Goldene Daten, die fehlen** (Vorschlag, Skript wie in A5 braucht Freigabe):
1. `contracts/schemas/structured/apple_listing.{AgeRating,ListingDraft,StoreListing}.json` (Erweiterung von `STRUCTURED_MODELS`, `scripts/export_schemas.py:85-91`, plus Neu-Erzeugung; `tests/test_contracts_export.py` prüft das). Nur `PrivacyAnswer` existiert (`contracts/schemas/structured/apple_listing.PrivacyAnswer.json`).
2. `contracts/golden/apple/listing.json`: gültige Eingaben mit der Ausgabe von `model_dump_json(indent=2)` (Text, Byte-Vergleich), die gemessenen ungültigen Eingaben mit **`errors()`** (`loc`, `msg`, `type`), die Unicode-Fälle (Emoji in `name`, 100/101 Bytes in `keywords`, URL mit U+0085, U+FEFF, `"😀"*1990` und `*1991`, `\n` am Ende, Locale mit voller Breite).
3. `contracts/golden/apple/flow-texts.json`: für `findings_text`, `fixes`, `problems`, `stop_reason`, `review_question`, `blocking` (Apple und Release) mit je einer `GuidelineReview`/`ReleaseReview` (Befunde in den drei Zuständen, mit und ohne `guideline`/`rule`/`fix`, `error` gesetzt); `apple_platforms` und `devices` mit den Fällen aus B2.
4. `contracts/golden/apple/approval.json`: ein Beispiel von `save_approval` (nur zur semantischen Gleichheit).

---

## B6. Vorschlag für Dateien (jede unter 500 Zeilen)

`ts/packages/core/src/factory/`:
- `store-listing.ts` (~190): `LISTING = ".forge/out/apple/listing.json"`, `LISTING_URL`, `FREQUENCIES`, `CATEGORIES`, `AgeRating`, `PrivacyAnswer`, `ListingDraft`, `StoreListing`, `LIMITS` (für UW28), `listingProblems(error)`, `missingFields(listing)` (die zwei Pflicht-URLs, `listing.py:28,31-33`).
- `apple-flow-text.ts` (~140): die vier Konstanten, `APPLE_OPTIONS`, `GO_LIVE_OPTIONS`, `SCREENS_DIR`, `OUT_DIR`, `screenFileName(platform, dark)`, `blockingApple`, `appleFixes`, `appleProblems`, `appleStopReason`, `appleReviewQuestion`, `appleFindingsText`, `applePlatforms(specText | null)`, `appleDevices(specText | null)` und die Release-Gegenstücke (`releaseFixes` ...). Reine Funktionen auf `GuidelineReview`/`ReleaseReview` aus den Modellen. **Nicht unter `core/src/models/`**, weil `core/test/models/contracts.test.ts:156-162` für jedes dort exportierte `z.ZodObject` eine Vertragsdatei verlangt.
- `manifest-lax.ts`: `laxBool` exportieren.
- `manifest-issues.ts`: Meldungen für Zeichenketten ergänzen (oder eigene Datei `listing-issues.ts`, damit `manifest-issues.ts` nicht über 500 Zeilen wächst; aktuell 126).

`ts/packages/local/src/apple/`:
- `store-files.ts` (~90): `saveListing(root, listing)`, `saveScreen(root, screen)`, `saveApproval(root, ...)`, alles mit `writeBelow`.

Tests:
- `core/test/factory/apple-listing.test.ts` (Grenzen, Fehlertexte, Muster, URL-Fälle, Byte-Grenze, Ausgabe-Text gegen Golden), `core/test/factory/apple-listing-contract.test.ts` (Vergleich mit `contracts/schemas/structured/*.json` über `normalizeSchema` aus `core/test/models/schema-normalize.ts` und `factory/schema-shape.ts`; das URL-Muster ausnehmen), `core/test/factory/apple-flow-text.test.ts` (Golden), `local/test/apple-listing.test.ts` (`saveListing`, Link-Fälle, Zurücklesen).
- Verify: `cd ts && npm run gate && npx vitest run apple-listing`.

**Wiederverwendbar**: `writeBelow` (`local/src/runtime/nofollow.ts:129`), `pyStrip`, `GuidelineReview` und `ReleaseReview` (`events.ts`), `AppCheckReport` (`app-checks-model.ts`, für `saveApproval`), `schema-normalize.ts`, `readGolden` (`core/test/factory/golden-data.ts`), das Fehlertext-Gerüst aus `manifest-issues.ts`.

---

## B7. Offene Fragen mit Vorschlag

1. **Ort der Modelle.** `core/src/factory/store-listing.ts`, nicht `models/` (Orphan-Test). Vorschlag: so.
2. **Verträge erweitern.** `export_schemas.py` um `AgeRating`, `ListingDraft`, `StoreListing` erweitern (Gruppe `structured`), Neu-Erzeugung und TS-Vertragstest. Braucht Freigabe für `scripts/`.
3. **Lockere Umwandlung.** Vorschlag: ja für Wahrheitswerte (`laxBool`), damit ein vom Modell geliefertes `"false"` nicht abgelehnt wird. Nicht für Zahlen und Texte (Python tut es dort auch nicht).
4. **Fehlertexte.** Vorschlag: `listingProblems(zodError)` mit den Texten aus B2 plus gleiches `loc`-Format, damit UI und Server-Tests mit Python gleich bleiben.
5. **Welche Textfunktionen.** Vorschlag: sofort nur Konstanten, Optionslisten, `screenFileName`, `SCREENS_DIR`, `OUT_DIR`, `saveScreen`, `saveListing`. Stufe B erst mit UW13.
6. **Wer schreibt `listing.json` künftig?** Heute der Python-Agent (`prepare_listing`). Mit dem SDK-Agenten muss ein MCP-Werkzeug oder der Server `saveListing` aufrufen. Das ist Neuplanung (`app-fabrik-zuschnitt.md:133`, Frage 6 in Zeile 145). `saveListing` und `LISTING` bleiben so, dass beide Wege gehen.
7. **Fragetexte.** Der Server erkennt die Freigabefrage nur an `kind == "choice"` und den Optionen in fester Reihenfolge (`apple/questions.py:15-25`, `hosting/questions.py:15-25`). Ändert die Neuplanung das Protokoll (UI-Aktion statt Frage), entfallen `APPLE_OPTIONS` und `GO_LIVE_OPTIONS`; die vier Konstanten bleiben (die UI zeigt sie, `approvals.py:49`; Frontend-Texte `hosting.ts:9-10`).
8. **`UI`-Listen.** `CATEGORIES`, `LIMITS`, die Namen der `AgeRating`-Felder aus dem Kern exportieren, damit UW28 die Handkopie `frontend/src/api/listing.ts:55-80` ersetzt. Vorschlag: ja.
9. **`save_listing` ohne Zeilenende.** Vorschlag: gleich lassen (Byte-Gleichheit mit Python, kostet nichts); beide Server lesen JSON.
10. **Datenbank-Zeilen.** Der TS-Server schreibt später `model_dump_json()`-ähnliche Zeilen in dieselbe Tabelle (`AppleListing.data`); der Python-Server muss sie beim Rückweg lesen können (UW41). Jede gültige JSON-Form genügt (lax). Vorschlag: kompaktes `JSON.stringify`.

---

# Anhang: gemeinsame Hinweise

- **Reihenfolge der Arbeit.** U41b: zuerst Golden-Skript und Parser (rein), dann `runTool`, dann die Klasse, zuletzt Live-Test und CI. U41c: zuerst Vertrag und Golden, dann Modelle, dann `saveListing`.
- **Verify-Zeilen** (`docs/UMBAU.md:210-211`): `cd ts && npm run gate && npx vitest run xcode-builder` und `npx vitest run apple-listing`. Dateinamen müssen die Teilstrings enthalten.
- **Dateigrößen**: jede vorgeschlagene Datei bleibt unter 500 Zeilen (`AGENTS.md:49`).
- **Neue Pakete**: keines vorgeschlagen. Alles mit `zod`, `node:`-Modulen und den vorhandenen Helfern.
- **Nicht angefasst, aber im Umfeld**: `forge_macworker/export.py` (Signieren, Schlüsselbund) und `store_shots.py` (`sips`) gehören zu UW15; `apple_template`/`apple_client` zu U41a.
- **Nebenwirkung dieser Arbeit**: `/tmp/py_esc.json` (siehe oben).

---

# Entscheidungen der Orchestrierung (2026-12-25, bindend)

**U41b (zu A7)**
1. `XcodeBuilder` in `@forge/local` (`src/apple/`), alles Reine in `core/src/factory/`. UW15 in `docs/UMBAU.md` heißt künftig „aus `@forge/local`".
2. stdout und stderr gehen in eine gemeinsame Logdatei je Aufruf: eigener Zufallsname unter `data/logs/`, `O_EXCL`, Rechte 0600, nach dem Lesen gelöscht, auch bei Fehler und Abbruch. Kein Größenlimit, aber ein Log über der V8-Grenze ist ein `AppleBuildError`, kein Absturz.
3. Frist und Abbruch beenden den ganzen Prozessbaum (`processGroupOptions`, `stopTree`).
4. Umgebung ohne Geheimnisse (Namensmuster wie `config.py:38`, dazu `MAC_WORKER_TOKEN`), ohne `QUIET_ENV`, überschreibbar über `options.env`. Gilt auch für die gestartete Mac-App.
5. Keine JSON-Antwort von `-list` oder `simctl` ist ein `AppleBuildError` mit der ersten Zeile.
6. `XcodeBuilderOptions.signal`; `AppleBuilder` bleibt unverändert. `close()` fährt Simulatoren auch nach einem Abbruch herunter.
7. `AppleReleaseBuilder` in `port-interfaces.ts`: ja.
8. Prüfungen für Schema im Dateinamen, Bundle-ID, Programmname und UDID: ja, je ein Test. Ein Schema, das mit `-` beginnt, wird ebenfalls abgelehnt.
9./10. Kürzen und relative Pfade: UW15 (offener Punkt in PROGRESS).
11. Swift Testing: Parität, `tests_run` bleibt 0; offener Punkt.
12./13. `forgeHome()` in local, `AppleConfig` in `core/factory/apple-config.ts`.
14. CI-Job `apple` in `ts.yml` (Live-Test hinter `FORGE_APPLE_LIVE=1`): ja, baut die Orchestrierung ein.
15. Goldene Daten: ja, `scripts/export_golden_apple.py` mit `--check`.

**U41c (zu B7)**
1. `core/src/factory/store-listing.ts`. 2. Verträge für `AgeRating`, `ListingDraft`, `StoreListing` erweitern: ja. 3. `laxBool` nur für Wahrheitswerte. 4. `listingProblems` mit Pythons Texten und `loc`-Format.
5. Umfang: Modelle, `saveListing`, die vier Konstanten, beide Optionslisten, `SCREENS_DIR`, `OUT_DIR`, `screenFileName`, `saveScreen`. **Nicht** jetzt: die Textfunktionen der Stufe B und `saveApproval` (erst mit UW13), also auch keine goldenen Daten dafür.
6./7. Neuplanung in UW13/UW24. 8. `CATEGORIES`, `LIMITS`, Feldnamen exportieren: ja. 9. Kein Zeilenende: byte-gleich zu Python. 10. Kompaktes JSON in der Datenbank.

**Nachträge (2026-12-25, bindend)**
1. Ein Schema mit `/` wird gebaut; im Archivnamen wird jedes unerlaubte Zeichen zu `_`. Führendes `-` wird abgelehnt, auch bei der UDID.
2. Ein Abbruch endet mit `signal.reason`, nicht mit `AppleBuildError`.
3. `xcodebuild -list` und `simctl list` liefern JSON nur auf stdout: Für diese beiden Aufrufe wird stdout allein gelesen, stderr nur für die Fehlermeldung. Warnungen dort machen das JSON sonst unlesbar.
4. `close()` kennt einen Simulator schon, bevor `simctl boot` startet; nur ein Exit-Code ≠ 0 nimmt ihn wieder heraus. So fährt auch ein Abbruch mitten im Hochfahren ihn herunter.
5. Fehlt nach einem Foto die PNG-Datei, ist das ein `AppleBuildError` („the screenshot was not written").
6. Der goldene Fall „a line number beyond 2^53" wird im Test ausgelassen, mit Begründung.
