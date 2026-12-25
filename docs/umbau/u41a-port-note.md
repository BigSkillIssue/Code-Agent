# Port-Notiz U41a: Apple-Vorlage und Apple-Client (apple_template, apple_client, Icons)

Ich habe nichts im Repo geändert. Fünf Belege habe ich selbst nachgemessen (Python 3.13 mit zlib 1.3 gegen Node 22.23.5 mit zlib 1.3.1-e00f703). Sie stehen in Abschnitt 3 und sind für die Planung wichtig:
- Die Icon-Bytes mit `node:zlib` sind für Größen ab 128 px nicht gleich Python.
- `pako@2.2.0` liefert für alle 1792 Testbilder dieselben Bytes wie Python.
- Der Inhalts-Hash der Bilder stimmt auch mit `node:zlib`.
- `JSON.stringify(…, null, 2)` trifft beide `Contents.json` byte-genau.
- Beim Runden gibt es im ganzen Farbraum nirgends einen Gleichstand.

Die pako-Messungen liegen im Scratchpad außerhalb des Repos. pako steht nicht im Repo.

## 1. Die Python-Module

**Es gibt kein `src/forge/templates/apple/`.** Die Vorlagen liegen nur unter `android/`, `fullstack/` und `windows/`. Die ganze Apple-App kommt aus Textkonstanten in zwei Python-Dateien. Das hat Folgen:
- Es gibt keine `.pbxproj`- oder `.xcodeproj`-Vorlage. Das Xcode-Projekt erzeugt XcodeGen auf dem Mac aus `project.yml`. `.xcodeproj/` steht in der generierten `.gitignore`.
- Es gibt keine Binärdateien in Vorlagen. Die Icons werden berechnet.
- `Package.swift` und `generate-api.sh` sind Konstanten in `apple_client.py` (`GENERATOR_PACKAGE`, `GENERATE_SH`).
- Die einzige Berührung mit der Vorlagen-Engine ist die Sektion `@@if apple@@` in `fullstack/README.md.tmpl`. Sie ist schon in U39 portiert.

**`src/forge/apple_template.py` (320 Zeilen)**
- Konstanten:
  - `NAME = [A-Za-z][A-Za-z0-9]{0,29}` und `BUNDLE_ID = [A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+`. Beide gelten mit `fullmatch`.
  - `ICON_SET`, `MAC_ICONS` (10 Paare aus Punkten und Skalierung), `IPHONE_TURNS` und `IPAD_TURNS`.
- Textkonstanten, großteils mit `.format`: `PROJECT_YML`, `APP_SWIFT`, `CONTENT_VIEW_SWIFT`, `COUNTER_SWIFT`, `TESTS_SWIFT`, `GITIGNORE`, `README`.
- Öffentlich:
  - `name_problem(name) -> str` und `bundle_problem(id) -> str`. Beide liefern `""` bei Erfolg. Die Texte stehen in `rejections.json`; der Export macht aus `""` ein `null`.
  - `app_files(name, bundle_id) -> dict[str, bytes]`. Das sind 18 Dateien.
  - `write_app(folder, name, bundle_id) -> list[Path]`. Es wirft `FileExistsError("<folder> already exists and is not empty")`. Es setzt **nie** chmod.
  - `icon_files(name)`, `catalog_json(images)`, `rgb(h, s, v)` und `gradient_png(size, top, bottom)`. Die letzte wird auch von `tests/test_golden_providers_export.py` benutzt, deshalb muss sie in TS unter diesem Zuschnitt erhalten bleiben.
- `app_files` baut diese Dateien:
  - `project.yml`, `Shared/{name}App.swift`, `Shared/ContentView.swift`, `Shared/Counter.swift`, `Tests/CounterTests.swift`, `.gitignore`, `README.md`.
  - `Shared/Assets.xcassets/Contents.json`.
  - `Shared/PrivacyInfo.xcprivacy` und `macOS/{name}.entitlements`. Beide kommen von `plistlib.dumps`.
  - Die Icons.

**`src/forge/apple_client.py` (194 Zeilen)**
- `client_files(name, bundle_id, urls, api_tags, digital_goods)`:
  - Es nimmt `app_files(...)` und ersetzt `project.yml` durch `with_api_packages(...)`.
  - Es hängt `openapi-generator-config.yaml`, `generate-api.sh`, `APIGenerator/Package.swift`, `APIGenerator/Sources/APIGenerator/Empty.swift` und `Shared/APIServer.swift` an.
  - Es ersetzt `macOS/{name}.entitlements` (mit `network.client`) und hängt an `.gitignore` und `README.md` an.
  - Nur mit `digital_goods` kommen `Shared/Store.swift`, ein Tag-Filter in der Config und ein README-Abschnitt dazu. Der Filter lässt die Tags in `WEB_TAGS = ("payments",)` aus, die übrigen kommen sortiert mit `", "` gejoint herein.
  - Es sind 18 + 6 Dateien, also 24.
- `with_api_packages(spec)` hat drei Schritte:
  1. Der Block `packages:` wird vor `\ntargets:\n` eingesetzt (`replace(..., 1)`).
  2. Hinter die Sandbox-Zeile kommt die `network.client`-Zeile.
  3. Zeilenweise: Hinter jeder Zeile genau `    sources: [Shared]\n` kommen die zwei `- package:`-Zeilen. Das sind die Ziele iOS, macOS und watchOS. Beim iOS-Ziel folgt `    dependencies:\n`, und die Pakete werden hinter die `- target:`-Zeile gehängt (`lines[at + 2] += USES`). Bei den anderen beiden wird ein `dependencies:`-Block eingefügt.

**Aufrufer**
- `app_template.apple_app(name, title, snapshot, features, apps_domain)`:
  - Swift-Name: `"".join(part.capitalize() for part in re.split(r"[ -]+", title) if part)[:30]`. Beginnt er nicht mit `isalpha()`, wird `f"App{swift}"[:30]` daraus.
  - Bundle-ID: `"com.example." + name.replace("-", "")`.
  - URLs: `https://{name}.staging.{domain}` und `https://{name}.{domain}`.
  - Tags: `api_tags(snapshot)`. Das gibt es in TS schon als `apiTags` in `android.ts`.
  - Alle Ergebnis-Pfade bekommen das Präfix `apple/`.
- `app_files` ruft es **vor** Android und Windows auf. Die TS-Seite hat die Reihenfolge schon.
- `cli.py:cmd_apple` (`forge apple new`): Standard-Bundle-ID ist `com.example.<name.lower()>`. Es prüft `name_problem(...) or bundle_problem(...)` und ruft `write_app`. Es gibt in TS keine CLI (Entscheidung 10 von U39).
- `tests/apple/test_xcode_live.py` (nur macOS): ruft `apple_template.write_app` und `app_template.write_app`, gehört zu U41b.

**Dateien, Rechte, Zeilenenden**
- Es gibt keine CRLF-Datei. Alles ist ASCII (null Nicht-ASCII-Zeichen in beiden Python-Dateien und in allen Apple-Golden-Dateien).
- Ausführbar ist genau **eine** Datei: `apple/generate-api.sh` (beginnt mit `#!/bin/sh`). In der Standalone-App ist keine Datei ausführbar. Im Golden gilt `executable` = "beginnt mit `#!`".
- `crlf: true` und `binary: true` stehen im Golden bei den PNGs, wegen der Magic `\r\n`.

## 2. Wiederverwendbar aus U39, und was fehlt

**Wiederverwendbar**
- `engine.ts`:
  - `FolderNotEmptyError` und `TemplateError`.
  - `encoded` ist für Apple nicht nötig, es gibt kein `.bat`.
  - `render` ist nicht nötig. Die Apple-Texte nutzen Python-`.format` und werden in TS zu Funktionen mit Template-Literalen.
- `png-ico.ts`: `chunk(kind, data)` (Länge, Art, Daten, CRC). Die Python-Funktion `chunk` in `gradient_png` ist gleich. Magic und IHDR-Aufbau stehen bisher privat in `logo`.
- `android.ts`: `apiTags(snapshot)`. Das Android-`appTags` joint mit `|`, Apple joint mit `", "`. Dafür ist eine eigene Funktion nötig.
- `names.ts`: `compareCodePoints` aus `models/pystr.ts`, `startsWithLetter` (privat), `capitalize` (privat) und `titleOf`.
- `app-files.ts`: der Haken `AppleApp` ist da (siehe unten). Die Schreibfunktion mit `chmod` auf `#!` gilt auch für `apple/generate-api.sh`.
- Tests:
  - `content-hash.ts` hat `pngContentHash`, `contentHash`, `sha256`, `isBinary`, `hasCrlf` und `startsWithShebang`.
  - `golden-data.ts` hat `readGolden` und `Rejections`.
  - `template-files.ts` hat `expectYamlMapping`.
  - `xml.ts` ist ein kleiner XML-Leser für die Plist-Tests.

**Der Haken `appleApp`**
- Er ist `AppleApp = (name, title, snapshot, features, appsDomain) => Map | Promise<Map>`. Er liefert Pfade **mit** dem Präfix `apple/`, wie Python `apple_app`.
- `AppOptions.appleApp` wird einmal aufgerufen, wenn `features` `"apple"` enthält. Er wird zwischen dem Rendern der Fullstack-Vorlagen und Android eingefügt. Der Snapshot ist `files.get("server/openapi.json")`. Der Titel ist schon aufgelöst (`options.title || titleOf(name)`). `features` ist die Liste der Aufrufer.
- **Ohne** Haken wirft `appFiles` heute `Error("the Apple app is not ported yet (U41a): pass appleApp")` (`app-files.ts:48`). Der Test `write-app.test.ts` "Apple app's hook" nutzt ein `fakeApple`.
- **Vorschlag:** U41a schreibt die echte `appleApp(name, title, snapshot, features, appsDomain)` und `appFiles` nutzt `options.appleApp ?? appleApp`. Der Fehlerzweig und das Wort "not ported" entfallen. `AppOptions.appleApp` bleibt als Test-Einspeisung. Kein Test prüft den Fehlertext (grep).

**Was fehlt**
- Ein PNG-Encoder mit beliebigen Zeilen. `logo` kodiert nur einfarbig. Ein gemeinsames `encodePng(width, height, rows, compress)` in `png-ico.ts` wäre sauber (`PNG_MAGIC` und IHDR liegen dort).
- Gradient-Farben, `colorsys.hsv_to_rgb` und `hashlib.sha256(name)[0] / 255`.
- Pythons Rundung `round()` (Banker-Rundung, `pyRound`).
- Plist-XML (`plistlib.dumps`) für Bool und leere Arrays. Das sind genau zwei Dateien mit festem Inhalt.
- `catalog_json` (JSON mit zwei Leerzeichen Einzug und `\n` am Ende).
- Die Swift-Name-Ableitung aus dem Titel (`capitalize` und Aufteilen an `[ -]+`). Dafür muss `capitalize` aus `names.ts` exportiert werden.
- Die Apple-Validatoren und `appleFiles` und `writeAppleApp`.
- **Kein UUID/Object-ID-Problem:** Es gibt keine pbxproj-Erzeugung. XcodeGen erzeugt die IDs auf dem Mac. In der Ausgabe stehen keine UUIDs, Zeit- oder Zufallswerte. Nur der Hue ist ein Hash des Swift-Namens.

## 3. Fallen für Byte-Gleichheit

| Falle | Python | TS und wie U39 sie löst |
| --- | --- | --- |
| **zlib-Bytes der Icons** | `zlib.compress(rows, 9)`. | **Das wichtigste Ergebnis.** Siehe unter der Tabelle. |
| **JSON** | `json.dumps(body \| {"info": …}, indent=2) + "\n"`. Schlüssel in Einfügereihenfolge (`images`, dann `info`), `ensure_ascii` (alles ASCII), leeres `{}` wird nur `info`. | `JSON.stringify(x, null, 2) + "\n"` gibt dieselben Bytes. Gemessen: beide SHA-256 gleich den Golden-Dateien (`909192d5…` und `f5fb0e1f…`). `images` hat in Python Schlüsselreihenfolge `filename, idiom, platform, size` (iOS/watchOS) und `filename, idiom, scale, size` (Mac). Sortierung ist nirgends nötig. U39 hat dafür nichts, das ist neu. |
| **Plist/XML** | `plistlib.dumps(dict)` ist XML mit Tabulator-Einzug, Schlüssel **sortiert** (`sort_keys=True`), `<array/>`, `<true/>`, `<false/>`, endet mit `\n`. Escaping nur bei `&<>` in Schlüsseln. Hier sind alle Schlüssel fest. | Von Hand schreiben, Schlüssel sortiert mit `compareCodePoints`. Keine Escapes nötig, aber ein `escapeXml` für Strings ist billig. In U39 gibt es nur den Test-Leser `xml.ts`. Der Python-Test lädt per `plistlib.loads`. In TS mit `parseXml`. Bei Entitlements kommt `network.client` nach `app-sandbox` (sortiert). |
| **Sortierreihenfolge** | `sorted(sizes)` über **Ganzzahlen** (16, 32, 64, 128, …). Tag-Liste `sorted(t …)` über Strings. | `Array.sort()` ohne Vergleicher sortiert Zahlen als Text. Die Icon-Größen brauchen `(a, b) => a - b`. Tags brauchen `compareCodePoints`. Die Reihenfolge der Dateien ist für den Golden unerheblich (Pfadmengen), aber `Map` hält sie wie das Python-Dict. `files["x"] = …` bei vorhandenem Schlüssel behält die Position, ebenso `Map.set`. |
| **Rundung** | `round()` rundet zur geraden Zahl. | `Math.round` rundet bei .5 auf. Ich habe alle 256 Hue-Bytes, beide Farbpaare und alle sieben Größen durchgerechnet: **kein einziger Gleichstand**, die Formeln liefern also gleiche Werte. Trotzdem `pyRound` einbauen (ein Gleichstand würde sonst still abweichen). Gleichstand in JS: `r = Math.round(x); wenn |x - trunc(x)| === 0.5 und r ungerade, dann r - 1`. |
| **Farben** | `colorsys.hsv_to_rgb` mit `int(h*6.0)`, `i % 6`, `f = h*6 - i`. | Gleiche IEEE-Doubles, `Math.trunc` statt `int`. Die Formel habe ich in Node nachgebaut, sie stimmt für alle 256 Hues. Hue ist `sha256(swiftName)[0] / 255`. Der Hash geht über den Swift-Namen (`TallyNotes`), nicht über den Slug. |
| **Zeilenenden** | Alles LF, kein `.bat`. | `.gitattributes` zwingt `ts/**` auf LF. Die Konstanten mit `\` am Zeilenende (`generate-api.sh`) und `\\(counter.count)` in `CONTENT_VIEW_SWIFT` brauchen in Template-Literalen `\\`. Keine `${` im Text, nur `$(dirname "$0")` und `$0`, das ist unkritisch. |
| **Python `.format`** | `{{` und `}}` sind Klammern. Zum Beispiel `scheme: {{}}`. | In TS als Funktion mit Template-Literal, und `{}` bleibt `{}`. |
| **Ausführbar-Bit** | Nur `write_app` des Produkts setzt `|= 0o111` bei `#!`. `apple_template.write_app` nie. | `writeApp` in `app-files.ts` tut das. `writeAppleApp` (Standalone) darf **kein** chmod tun. |
| **Unicode NFC/NFD** | Keine Normalisierung, `.encode()` ist UTF-8. | Kein Problem: Namen sind ASCII (Regex). Grenzfall in Abschnitt 6. |
| **Python-`$`/`fullmatch`** | `fullmatch` ist strikt, auch bei `"\n"` am Ende. | `^…$` ohne `m`-Flag ist gleich strikt. Es gibt bei Apple die `$`-Falle nicht. |
| **`String.replace` mit `$`** | `str.replace(a, b, 1)` ist wörtlich. | JS `replace` mit String interpretiert `$&`, `$1` und so weiter im Ersatz. Die Konstanten haben kein `$`, aber besser `replace(a, () => b)`. |
| **`splitlines`** | Python trennt auch an `\r`, `\x0b`, `\x0c`, `\x85`, `\u2028` und so weiter. | `project.yml` enthält nichts davon (ASCII, nur `\n`). In TS nach `\n` trennen und `\n` behalten. |
| **Listen-Mutation** in `with_api_packages` | `lines[at + 2] += USES`, und die Schleife liest die Zeile später. | In TS dieselbe Reihenfolge einhalten (vor dem Erreichen von `at + 2` ändern). Mit `noUncheckedIndexedAccess` den Index prüfen. |

**Die PNG-Bytes im Detail (gemessen):**
- **Messung 1, `node:zlib` Level 9 gegen Python `zlib.compress(…, 9)`:** Ich habe 256 Hue-Werte × 7 Größen (16, 32, 64, 128, 256, 512, 1024) berechnet. Die dekomprimierten Pixel sind in allen 1792 Fällen gleich. Die komprimierten Bytes sind bei 16, 32 und 64 px immer gleich. Bei 128 px und größer weichen sie bei 193 von 256 Hues ab (Chromium-zlib mit SIMD, anderer Match-Finder).
- **Folgen:** Von den fünf Golden-Namen sind `TallyNotes` (Hue 195), `Tally` (229), `Tally2` (159) und `NineLives2` (121) betroffen. Nur `A` (85) ist gleich. Im Golden steht `bytes_sha256` aus Python, und `golden.test.ts` prüft ihn unter Linux hart. **Die Apple-Kombinationen würden unter Linux rot, wenn die Icons mit `node:zlib` entstehen.** Der Inhalts-Hash wäre grün. Die Aussage in der U39-Notiz ("für andere Eingaben") gilt also schon hier: Sie war nur für die einfarbigen Windows-Bilder gemessen.
- **Messung 2, `pako@2.2.0` mit `{level: 9}`:** 0 Abweichungen bei allen 1792 Bildern, byte-gleich zu Python (vollständiger PNG-SHA-256). Deshalb mein Vorschlag (Frage 1). Node 24 habe ich hier nicht gemessen (hier läuft 22.23.5), dasselbe Chromium-zlib ist wahrscheinlich.
- Die Windows-Icons (`png-ico.ts`) bleiben unberührt, dort stimmen die Bytes mit `node:zlib`.

## 4. Tests

**Python-Tests und ihre TS-Ziele**

| Python | Ziel in TS |
| --- | --- |
| `test_apple_template.py::test_names_and_bundle_ids_are_checked` | `names.test.ts` (rejections) und `apple-template.test.ts` (die Beispielreihen, `"Tällý"`, `"T" * 40`, `"com.example."`) |
| `test_the_app_has_a_target_for_every_device` | `apple-template.test.ts` (Text, 2er-Einzug, Blöcke je Ziel) |
| `png_size` und `test_icons_are_opaque_pngs…` | `apple-icons.test.ts`. Die PNG-Prüfung ist ein Test-Helfer (CRC, IHDR, Dekompression). Die Funktion `chunks` in `png-ico.test.ts` ist lokal und sollte in einen Helfer, etwa `test/factory/png.ts`. |
| `test_privacy_manifest_and_mac_sandbox` | `apple-template.test.ts` mit `parseXml` aus `xml.ts` statt `plistlib.loads`. Plus ein Byte-Test gegen die Golden-Dateien. |
| `test_the_builder_finds_each_platforms_scheme` | entfällt hier, `pick_scheme` ist U41b |
| `test_write_app_refuses_a_folder_that_is_in_use` | `apple-template.test.ts`, ohne `is_apple_project` (das ist U41b). Stattdessen auf `project.yml` prüfen. |
| `test_forge_apple_new` | entfällt (keine CLI). Optional ein Test für `defaultBundleId`. |
| `product_apple`, die zwei Client-Tests | `apple-client.test.ts` (generate-api.sh, Config, `APIServer.swift`, Pakete je Ziel, Entitlements, Store, Tag-Filter ohne `payments`) |
| `test_app_template.py::test_an_apple_app_is_written_only_when_asked_for` (Zeile 321) | `templates.test.ts`, das `it.todo` in Zeile 295. Der CLI-Teil entfällt, es bleiben `appFiles({ features: ["payments","apple","digital_goods"] })` und die Prüfungen von `manifest.clients`, `payments.kind === "relay"`, `digital_goods`, `server/app/payments.py` und der Staging-URL. |
| `tests/test_golden_providers_export.py::test_image_hash_ignores_the_zlib_level` | bleibt Python (prüft das Export-Skript) |
| `tests/apple/test_xcode_live.py`, `test_xcode_builder.py` | U41b, macOS-Marker |

Die Verify-Zeile der Karte ist `vitest run apple-template`. Der Filter trifft Dateien, deren Pfad `apple-template` enthält. Die Hauptdatei muss also `apple-template.test.ts` heißen.

**`it.todo`s aus U39, die mit dieser Karte grün werden**
- `golden.test.ts`:
  - 19 × `describe.each(WAITING)`: "writes the golden product with its Apple app". Die Menge `WAITING` und `PORTED` wird zu einer Menge von 36. Der Test "has 36 full-stack manifests: 17 … and 19 …" ist anzupassen.
  - 2 × `describe.each(APPLE)`. Hier ist auch ein Defekt im Platzhalter: Das Muster `"%s"` zeigt nur den Index, und die Manifeste haben andere Eingaben (`name`, `bundle_id`). In `golden-data.ts` braucht es ein `GoldenAppleManifest`.
  - `sample/fullstack-all`: jede Textdatei des Produkts mit allen Features. Es gelten dieselben Regeln wie bei `sample/fullstack` (ohne NUL, ohne CR, nicht binär). Es sind auch die Android- und Windows-Teile enthalten.
  - `sample/apple`: 11 Textdateien (7 PNGs und eine `Contents.json`-Datei sind als Hash im Manifest, die `Contents.json`-Dateien liegen als Sample vor).
- `names.test.ts`: `it.todo("apple_names …")` und `it.todo("apple_bundle_ids …")`. Sie lesen `rejections.json` (5 und 5 Fälle, `null` = akzeptiert).
- `templates.test.ts` Zeile 295: `--digital-goods writes the Apple app…`.
- `write-app.test.ts`: die vier Haken-Tests bleiben mit dem `fakeApple`. Neu: ein Test, dass der Standard-Haken die echten Dateien liefert.

**Golden-Daten: Was fehlt in `contracts/`** (der U02-Export deckt Apple im Kern ab: 19 + 2 Manifeste, zwei Samples, 10 Ablehnungen)
1. Die Swift-Namen-Ableitung hat nur vier Fälle: `TallyNotes`, `NineLives2`, `A`, `Tally`/`Tally2`. Nicht abgedeckt sind der Präfix `App` (Titel beginnt mit Ziffer, zum Beispiel Name `9-lives` ohne Titel gibt `App9Lives`), die Kürzung auf 30 Zeichen, `capitalize` bei Großbuchstaben mitten im Wort (`"iOS Notes"` gibt `IosNotes`) und Unicode.
2. Die Hue-Berechnung ist nur für vier Hues (195, 229, 159, 121 und 85 für `A`) im Golden. Ich schlage eine kleine Tabelle `contracts/golden/templates/icons.json` vor (Hue-Byte, oben/unten RGB, Inhalts-Hash für 16 und 1024 px, 256 Einträge, rund 100 KB mit Vollhash). Dazu bräuchte das Export-Skript eine Erweiterung, die der Orchestrator freigeben müsste (`scripts/` ist nicht Teil des Kern-Freeze). Ohne sie stütze ich die Prüfung auf die fünf Golden-Namen und auf meine hier gemessene Tabelle.
3. Digital Goods mit mehreren Tag-Mengen: Nur ein Snapshot (`tally-notes`, Tags `account, auth, moderation`) ist im Golden. Der Filter mit leerer Tag-Liste (`tags: []`) ist nicht abgedeckt. Ein Unit-Test mit einem eigenen Snapshot genügt.
4. `with-digits` hat nur ein Manifest, kein Sample (`Tally2`). Das genügt.

## 5. Vorschlag für Dateien (jede unter 500 Zeilen)

Unter `ts/packages/core/src/factory/`:
- `apple-sources.ts` (ca. 260): die Textfunktionen von `apple_template.py` (`projectYml`, `appSwift`, `contentViewSwift`, `counterSwift`, `testsSwift`, `gitignore`, `readme`) und die Konstanten (`ICON_SET`, `MAC_ICONS`, Orientierungen). Wenn es zu lang wird: Teilung in `apple-project.ts` und `apple-swift.ts`.
- `plist.ts` (ca. 50): `plistXml(dict)` mit Bool und Arrays, sortierte Schlüssel.
- `apple-icons.ts` (ca. 150): `pyRound`, `hsvToRgb`, `rgbOf`, `gradientPng`, `catalogJson`, `iconFiles`.
- `apple.ts` (ca. 170): `appleNameProblem`, `bundleProblem` (beide `string | null`), `appleFiles(name, bundleId)` und `writeAppleApp(folder, name, bundleId)`. Die Namen vermeiden die Kollision mit `nameProblem` und `writeApp` im `export *` von `index.ts`.
- `apple-client.ts` (ca. 170): die Client-Textkonstanten, `clientFiles(name, bundleId, urls, apiTags, digitalGoods)`, `withApiPackages(spec)` und `appleApp(...)` (das Gegenstück zu `app_template.apple_app`).
- Änderungen: `names.ts` (+ `swiftNameOf(title)` und `capitalize` exportieren), `png-ico.ts` (gemeinsamer `encodePng`, Magic exportieren), `app-files.ts` (Standard-Haken, `holdsFiles` nach `engine.ts` verschieben und exportieren, damit `writeAppleApp` es nutzt), `index.ts` (neue Exporte).
- Falls die Entscheidung "eigene Deflate" fällt (Frage 1): `deflate.ts` (ca. 400, siehe dort).

Unter `ts/packages/core/test/factory/`:
- `apple-template.test.ts`: Namen, Bundle-IDs, Ziele, Datenschutz, Sandbox, `writeAppleApp` und die Golden-Standalone-Manifeste.
- `apple-client.test.ts`: Client, Digital Goods, `withApiPackages` mit Randfällen.
- `apple-icons.test.ts`: PNG-Struktur, Katalog, Hue-Tabelle, `pyRound`.
- Änderungen: `golden.test.ts` (Mengen, Standalone, zwei Samples), `names.test.ts`, `templates.test.ts`, `golden-data.ts` (`GoldenAppleManifest`), und ein `png.ts` als Helfer.
- Verify: `cd ts && npm run gate && npx vitest run apple-template apple-client apple-icons golden`.

## 6. Offene Fragen mit Vorschlägen

1. **Bytes der Icons.** Die Karte verlangt Byte-Gleichheit. `node:zlib` liefert sie nicht (Abschnitt 3). AGENTS.md Regel 9 hat keine zlib-Bibliothek in der Liste. Optionen:
   a) `pako@2.2.0` aufnehmen (rein JS, MIT, ohne Abhängigkeiten, nur für die Apple-Icons). Gemessen: 0 Abweichungen bei 1792 Bildern.
   b) Eine eigene Deflate nach zlib 1.3 (`deflate_slow` und Huffman) schreiben, rund 400 Zeilen, Prüfung gegen meine 1792 Hashes. Riskanter und teurer.
   c) Für Icons ab 128 px nur den Inhalts-Hash fordern. Das bricht "byte-gleich".
   **Vorschlag: a)**, mit einer Zeile in der Paketliste von AGENTS.md. Die Entscheidung gehört dem Orchestrator, weil sie die Paketliste ändert. Der Windows-Icon-Pfad bleibt bei `node:zlib`.
2. **Standard-Haken.** `appFiles` nutzt `options.appleApp ?? appleApp`. Vorschlag: ja (Abschnitt 2).
3. **Namen der Exporte.** `appleNameProblem`, `bundleProblem`, `appleFiles`, `writeAppleApp`, `clientFiles`, `appleApp`. Rückgabe `null` statt `""` bei Erfolg, passend zu `nameProblem` in `names.ts` und zur Golden-Form. Vorschlag: ja.
4. **Swift-Name für nicht geprüfte Titel.** Python erwartet ASCII (TITLE-Regex), prüft aber in `app_files` nichts. `capitalize` und `isalpha` verhalten sich bei Unicode anders als JS. Vorschlag: gleiche Entscheidung wie in U39 für `namespaceOf`: ASCII-Verlauf nachbauen und die Abweichung bei Nicht-ASCII-Titeln im Test dokumentieren. Der Titel ist an den Aufrufern geprüft.
5. **Vorlagen als TS-Konstanten oder als `templates/apple/*.tmpl`.** Vorschlag: TS-Konstanten (das Python-Paket ist eingefroren, und die Texte lassen sich später leicht in die Binärdatei einbetten). Gegenargument: ein Vorlagenordner würde die Python-Seite ändern.
6. **`defaultBundleId(name)`** (`com.example.<name.lower()>`) aus `cmd_apple`: aufnehmen (3 Zeilen), wenn die CLI später kommt? Vorschlag: ja, mit einem Test, weil sonst die Standardregel verloren geht.
7. **Hue-Tabelle als Vertrag** (Abschnitt 4, Punkt 2): Soll der Orchestrator `export_golden_templates.py` um `icons.json` erweitern? Vorschlag: ja, klein und billig. Sonst genügen die fünf Golden-Namen.
8. **PNG-Prüfhelfer.** Die Chunk-Parser in `png-ico.test.ts` und `content-hash.ts` und der neue für `png_size` sollten in einen Helfer. Vorschlag: `test/factory/png.ts`, gemeinsam genutzt.
9. **`golden.test.ts` aufräumen.** `WAITING` und die `it.todo`-Blöcke durch echte Tests ersetzen, aber die Zahl 36 und die Prüfung "has the golden line ends, binary flags and executable bits" beibehalten. Das ist eine Änderung an Tests, die bisher ein anderer Porter geschrieben hat (AGENTS.md: wer Tests portiert, schreibt nicht den Code). Die Aufteilung zwischen Test- und Code-Porter ist Sache des Orchestrators.

## Entscheidungen der Orchestrierung (2026-12-25)

1. **Icon-Bytes:** `pako` ist vom Nutzer freigegeben (2026-12-25), nur für die Apple-Icons. Alle 1792 Bilder müssen
   byte-gleich zu Python sein. Das Windows-Icon bleibt bei `node:zlib`. `pako` bringt keine Typen mit: eine kleine
   eigene Deklarationsdatei statt eines weiteren Pakets.
2. Der Standard-Haken in `appFiles` ist die echte Apple-App.
3. bis 6., 8. und 9.: wie vorgeschlagen.
7. **Farbtabelle:** `contracts/golden/templates/icon-colours.json` (256 Zeilen, je oben und unten RGB) statt `icons.json`.
