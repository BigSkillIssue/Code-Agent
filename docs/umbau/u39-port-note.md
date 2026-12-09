# Port-Notiz U39: App-Fabrik I (Vorlagen-Motor, App-Manifest, Android, Windows)

Alles gelesen, nichts geändert. Zwei Belege habe ich nachgemessen: Python und Node liefern für die Windows-Icons dieselben Bytes (Abschnitt 4), und die Golden-Prüfung für Bilder arbeitet über Inhalts-Hashes (Abschnitt 5).

## 1. Python-Quellen (src/forge)

Die Größe der Dateien ist klein: app_template.py 216 Zeilen, app_manifest.py 211, android_template.py 45, windows_template.py 49. `toml_writer` wird von diesen vier Modulen nicht benutzt. Er dient nur `config*`. Die Vorlagen werden gelesen (`tomllib`), nicht geschrieben. Es gibt keine eigene Icon-Datei: das Icon entsteht in `windows_template.icon()`.

**app_template.py**

Konstanten: `KIND="fullstack"`, `SUFFIX=".tmpl"`, `OPTIONAL="+"`, `APPS_DOMAIN="apps.example.com"` und `FEATURES=("payments","apple","android","windows","digital_goods")`. `NAME` ist `SLUG` aus app_manifest, nämlich `^[a-z][a-z0-9-]{0,39}$`. `TITLE` ist `^[A-Za-z0-9][A-Za-z0-9 -]{0,59}$`. `PLACEHOLDER` ist `@@([a-z_]+)@@`.

Öffentliche Funktionen:
- `name_problem(name) -> str|None` und `title_problem(title) -> str|None`. Die Texte stehen exakt in `rejections.json`.
- `title_of(name) -> str`: `"tally-notes"` wird `"Tally Notes"`, per `split("-")`, leere Teile weg, `capitalize()`.
- `template_files(kind="fullstack", features=()) -> dict[path, text]`
- `encoded(path, text) -> bytes`
- `render(text, values, features=()) -> str`
- `blocks(text, features) -> str`
- `app_files(name, title=None, kind, features=(), apps_domain=APPS_DOMAIN) -> dict[path, bytes]`
- `android_app(name, title, snapshot, features, apps_domain)`
- `windows_app(name, title, features, apps_domain)`
- `apple_app(...)`
- `api_tags(snapshot: bytes) -> list[str]`
- `write_app(folder, name, title=None, features=(), apps_domain=APPS_DOMAIN) -> list[Path]`

**android_template.py**
- Konstanten: `KIND="android"`, `SOURCES`, `WRAPPER="gradle/wrapper/gradle-wrapper.jar"`, `WRAPPER_SHA256` (8.14.3) und `WEB_TAGS=("payments",)`.
- `package_of(name) -> str`
- `placed(path, package) -> str`
- `app_tags(api_tags) -> str`
- `wrapper_jar() -> bytes`

**windows_template.py**
- Konstanten: `KIND`, `COLOUR=(0x25,0x63,0xEB)`, `ICON="App/App.ico"` und `ICON_SIZES=(16,24,32,48,256)`.
- `namespace_of(title)`, `chunk(kind, data)`, `logo(w, h)` und `icon()`.

**app_manifest.py**: siehe Abschnitt 3.

**Aufrufer**
- `app_cli.py` ruft `write_app`, `name_problem`, `title_problem`, `title_of` und `APPS_DOMAIN` auf. `features_of(args)` ist die CLI-Logik: `payments = --payments oder --digital-goods`, und `--digital-goods` ohne anderen App-Flag setzt `apple`.
- `app_dev.py`, `app_checks.py`, `blueprint.py` und `tools.py` benutzen `app_manifest` (`load_manifest`, `AppManifest`, `Service`, `MANIFEST`, `Client`, `ResourceClass`). Das sind U40-Themen, aber sie brauchen das Modell aus U39.
- `app_template` importiert außerdem `apple_client.client_files` und `apple_template`. Das gehört zu U41 (siehe Offene Fragen).
- Forge Web ruft `app_files` und `write_app` vermutlich direkt. Das habe ich nicht geprüft; Forge Web liegt nicht in diesem Repo.

## 2. Der Vorlagen-Motor

**Auflösung der Dateien**
- Die Vorlagen liegen unter `src/forge/templates/{fullstack,android,windows}/` (66, 18 und 20 `.tmpl`-Dateien, zusammen 104). Dazu kommt eine einzige Nicht-Template-Datei: `android/gradle/wrapper/gradle-wrapper.jar`. Die `.jar` wird vom Sammler übersprungen (kein `.tmpl`-Suffix) und über `wrapper_jar()` getrennt gelesen.
- `_collect` geht rekursiv durch einen Ordner. Die Einträge sind nach `entry.name` sortiert (Python-Codepoint-Reihenfolge, in TS also `compareCodePoints` aus `models/pystr.ts`, nicht `.sort()`). Einträge, deren Name mit `+` beginnt, werden übersprungen.
- Ein Pfadteil `dot-x` wird zu `.x`. Das gilt für Ordner wie `dot-github` und für Dateien wie `dot-gitignore.tmpl` und `dot-python-version.tmpl`. Der Test ist `startswith("dot-")` auf jedem Pfadteil, Ordner und Datei.
- Nur Dateien mit Suffix `.tmpl` werden aufgenommen. Das Suffix wird entfernt. Der Schlüssel ist der POSIX-Pfad.
- Feature-Dateien: `templates/<kind>/+<feature>/…` wird nur eingesammelt, wenn das Feature gewünscht ist, in sortierter Feature-Reihenfolge. Eine Datei mit gleichem Pfad ersetzt die Basisdatei, der Dict-Schlüssel behält dabei seine erste Position. Ein Feature ohne `+`-Ordner ist erlaubt (`is_dir()` wird geprüft).
- `+`-Ordner im Repo: `fullstack/+payments` und `android/+digital_goods`. Windows hat keinen.

**Syntax der Vorlage**
- Platzhalter: `@@name@@` mit Regex `@@([a-z_]+)@@`. Der Wert wird ohne Escaping eingesetzt. Ein unbekannter Platzhalter ist ein `KeyError`, also ein Vorlagenfehler.
- Platzhalter in Dateinamen gibt es nicht. Nur `dot-` und die `+`-Ordner wirken auf Pfade. Der Android-Pfad wird zusätzlich durch `placed()` umgeschrieben (siehe unten).
- Block: eine Zeile, die nach `.strip()` genau `@@if <feature>@@` ist, öffnet. `@@else@@` und `@@end@@` stehen ebenfalls allein in der Zeile (nach `strip()`). Die Markerzeile selbst fällt weg. Zeilen werden mit `splitlines(keepends=True)` getrennt und unverändert wieder zusammengesetzt.
- Ein Block bleibt, wenn `flags[0] == flags[1]` gilt, also Feature gewünscht und vor `@@else@@`, oder Feature nicht gewünscht und nach `@@else@@`.
- Fehler (alle `ValueError`):
  - Verschachtelung: `if` innerhalb eines Blocks.
  - Ein `@@if`-Feature, das nicht in `FEATURES` steht: Meldung `a nested block or an unknown feature: <marker>`.
  - Ein nicht geschlossener Block: `a block is not closed with @@end@@`. Ein einzelnes `@@else@@` oder `@@end@@` außerhalb eines Blocks wird als normale Zeile behandelt. Dieses Verhalten bitte 1:1 übernehmen.
- Das Feature-Set für `render` kann eine Collection sein; geprüft wird `feature in features`.

**Werte je Vorlage**
- Fullstack: `name`, `title` (Default `title_of(name)`) und `clients = ", ".join(f'"{c}"')`. Die Clients sind `["web", ...]`, in der festen Reihenfolge apple, android, windows, aber nur die gewünschten.
- Android:
  - Werte: `name`, `title`, `package`, `staging=https://{name}.staging.{domain}`, `production=https://{name}.{domain}` und `app_tags`.
  - `app_tags` ist `"|".join(sorted(api_tags − {"payments"}))`. Die Tags kommen aus `server/openapi.json` des schon gerenderten Fullstack-Ergebnisses (`api_tags` liest `paths.*.*.tags`, sortiert, dedupliziert).
  - Feature-Set für die Android-Blöcke: nur `digital_goods`, falls gewünscht.
  - Die `+digital_goods`-Dateien werden mit diesem Set eingesammelt.
  - Ausgabe unter dem Präfix `android/`.
- Windows:
  - Werte: `name`, `title`, `namespace`, `staging` und `production`.
  - Feature-Set: nur `payments`, falls gewünscht (Windows verkauft über die Website, nicht über einen Store).
  - Ausgabe unter `windows/`.
  - `windows/App/App.ico` kommt aus `icon()`.
- `package_of(name)`: `name.lower()`, alles außer `[a-z0-9]` entfernt, dann `com.example.` plus Teil. Beginnt der Teil nicht mit einem Buchstaben, wird `app` vorangestellt.
- `placed(path, package)`: Pfade mit Präfix `app/src/main/java/app/` oder `app/src/test/java/app/` werden zu `app/src/main/java/<package mit / statt .>/<Rest>`. Das Präfix ohne das letzte `app/` bleibt.
- `namespace_of(title)`: `re.split(r"[^A-Za-z0-9]+")`, leere Teile weg, `word[:1].upper() + word[1:]`, zusammengesetzt, `[:40]`. Beginnt das Ergebnis nicht mit einem Buchstaben, wird `App`+name `[:40]` daraus. `isalpha()` ist bei ASCII-only-Eingaben (Titel-Regex) gleich dem ASCII-Test; für `package_of` gilt das auch.
- Hinweis `.upper()`: Eingaben sind durch `TITLE` auf ASCII beschränkt. Bei `write_app` direkt ohne Validierung könnte Unicode ankommen; in TS bitte `title` vorher prüfen oder den gleichen Verlauf wie Python akzeptieren (`toUpperCase` kann sich bei Sonderfällen unterscheiden).

**Zeilenenden**
- Python liest die Vorlagen mit `Traversable.read_text(encoding="utf-8")`. Das ist der Textmodus mit universellen Zeilenenden: `\r\n` und `\r` werden zu `\n`. In TS also beim Lesen `\r\n` und `\r` durch `\n` ersetzen. `.gitattributes` erzwingt LF für `src/forge/templates/**` ohnehin.
- `encoded(path, text)`: nur Pfade, die auf `.bat` enden, bekommen `\n` zu `\r\n`. `.cmd` kommt in den Vorlagen nicht vor. Der Test ist `endswith(".bat")` auf dem Zielpfad, also `android/gradlew.bat`. Das ist die einzige CRLF-Datei im Golden-Satz.
- Danach `.encode()`, also UTF-8 ohne BOM.

**Ausführbarkeit**
- Nur in `write_app`: Wenn die Bytes mit `#!` beginnen, wird `chmod |= 0o111` gesetzt. Das gilt für jede geschriebene Datei, auch in `apple/` (dort startet `gradlew` bzw. die Apple-Skripte mit `#!`).
- Im Golden ist `executable` genau dieses Ergebnis, zum Beispiel `android/gradlew`.
- `app_files` selbst liefert nur Bytes. Die TS-API sollte `app_files()` (rein) und `write_app()` (Dateisystem plus chmod 0o111 bei `#!`) trennen.
- Python lässt die Rechte auf Windows ungenutzt. In TS also `chmod` nur unter POSIX prüfen und im Test die Regel `startsWith("#!")` verwenden, wie es das Export-Skript für `win32` tut.

**Binärdatei und Reihenfolge**
- `wrapper_jar()` liest die JAR als Bytes aus `templates/android/gradle/wrapper/gradle-wrapper.jar` und prüft SHA-256 `7d3a4ac4…2296172`. Die Größe laut Golden ist 43764 Bytes. Bei Abweichung: `ValueError("the Gradle wrapper in Forge's templates is not Gradle's own")`.
- Die Ausgabe-Reihenfolge ist die Einfügereihenfolge des Dicts. Erst Fullstack (sortiert, `+`-Overrides an alter Stelle), dann nacheinander `apple/…`, `android/…` (mit der JAR als letztem Eintrag der Android-Dateien), `windows/…` (Icon zuletzt). Die Golden-Manifeste vergleichen nach Pfad, Reihenfolge ist also nicht entscheidend. Ein Python-gleiches `Map`/Objekt in Einfügereihenfolge schadet aber nicht. Achtung: JS-Objekte sortieren Ganzzahl-ähnliche Schlüssel vor; Pfade sind das nie, aber `Map` ist trotzdem sicherer.

**Fehlerfälle (`rejections.json`)**
- `write_app` mit unbekanntem Feature: `ValueError("no such feature: nope")`, mehrere sortiert, kommagetrennt: `no such feature: aaa, zzz`. Die Prüfung läuft in `template_files`, also vor dem Rendern.
- Ordner nicht leer: `FileExistsError("<folder> already exists and is not empty")`. Ein fehlender Ordner oder ein leerer Ordner ist erlaubt.
- Fehlen die Vorlagen eines Kinds: `FileNotFoundError("no templates for 'x' in the forge package")`.
- Regex-Falle: Pythons `$` passt auch vor einem abschließenden `\n`. `name_problem("abc\n")` gibt also `None`. In JS ohne `m`-Flag ist das nicht so. Entweder `(?:\n)?$` nachbauen oder bewusst abweichen und im Test dokumentieren. Prüfen, ob `rejections.json` so einen Fall enthält. Ich habe nur die Zahl der Fälle gesehen (9 Namen, 7 Titel).

## 3. App-Manifest

- Dateiname `forge.app.toml` (`MANIFEST`), TOML, gelesen mit `tomllib`. Die Vorlage `fullstack/forge.app.toml.tmpl` schreibt ihn mit `@@name@@`, `@@clients@@` und den Blöcken `payments` und `digital_goods`.
- TS-Parser: `smol-toml` steht in der Paketliste für `core` (AGENTS.md Zeile 97). Es muss noch zu `ts/packages/core/package.json` hinzugefügt werden (`zod` ist dort schon drin).

**Modell** (pydantic, alle Modelle `extra="forbid"`, die Fehlermeldung dafür ist `unknown key`)
- `AppManifest`:
  - `version: Literal[1] = 1`
  - `name`: Regex SLUG
  - `resource_class`: `small|medium|large`, Default `small`
  - `services: list[Service]`, `min_length=1`
  - `database: Database | None`
  - `storage: Storage | None`
  - `mail: Mail | None`
  - `env: dict[str,str] = {}`
  - `secrets: list[str] = []`
  - `clients: list[web|apple|android|windows] = ["web"]`
  - `payments: Payments`
- `Service`:
  - `name`: SLUG
  - `runtime`: `python3.12|node22|static`
  - `root="."`, `command=[]`, `build=[]`, `output="dist"`
  - `port`: 1024–65535
  - `health="/healthz"`, Regex `^/`
  - `route: str|None`, Regex `^/`
- `Database.engine = "postgres16"`.
- `Storage.max_gb`: Default 1, 1–100.
- `Mail.daily_limit`: Default 200, 1–10000.
- `Payments`: `kind: none|relay`, Default `none`; `digital_goods: bool = False`.
- Pydantic erkennt `{}` für `database`, `storage` und `mail` als gültig und füllt die Defaults. In zod dafür `.default(...)` auf dem inneren Objekt verwenden, damit `{}` die Defaults liefert.

**Validierung, in dieser Reihenfolge** (`parse_manifest(text)` liefert `AppManifest` oder `list[ManifestProblem]`; `ManifestProblem` hat `field`, `message` und `line`)
1. TOML-Syntaxfehler: ein Problem mit `field=""`, `message="not valid TOML: <Fehlertext>"` und `line` aus `at line (\d+)` im Text des `tomllib`-Fehlers. Der Text stammt aus `tomllib`. `smol-toml` formuliert anders und liefert die Zeile eigen (`TomlError` hat `line`). Das ist der erste Punkt, an dem Byte- bzw. Textgleichheit verloren geht.
2. `_secret_values`: Ist `secrets` ein Dict (Name zu Wert), entsteht je Name ein Problem (`field="secrets.<name>"`) und `data["secrets"]` wird zur Namensliste. In `env` werden Schlüssel mit `SECRET_LIKE` (`SECRET|TOKEN|PASSWORD|PASSWD|PRIVATE|_KEY$|^KEY$`, Suche, nicht Vollabgleich) gemeldet und entfernt. Die Meldung ist `"<NAME> looks like a secret: secrets lists names only, never values; add \"<NAME>\" to secrets and set its value in Forge Web"`. Der Wert wird nie wiederholt.
3. Schema-Prüfung. Bei Fehlern kommt `_sorted(secret_problems + pydantic_problems)` zurück. `field` ist der gepunktete `loc`-Pfad, die Meldung ist `str(msg)` von pydantic oder `unknown key`.
4. Nur wenn das Schema stimmt, kommen die Querprüfungen. `_service_problems`:
   - `services.N.name`: `name used twice`.
   - `services.N.port`: `port P is already used by service 'X'`.
   - `services.N.route`: `route R is already served by 'X'`.
   - `services.N.command`: `a <runtime> service needs a command to start it`. Das gilt für alle Runtimes außer `static`.
   `_name_problems`:
   - `env.<NAME>`: `<NAME>: use A-Z, 0-9 and _` (Regex `^[A-Z][A-Z0-9_]*$`).
   - Namen in `RESERVED` (`PORT`, `DATABASE_URL`): `<NAME> is set by hosting`.
   - `secrets.<i>`: dieselben beiden Prüfungen. Wenn die Form stimmt und der Name auch in `env` steht: `<NAME> is also in env`.
5. Sortierung: `sorted(key=(field, message))` nach Codepoint (`compareCodePoints`). Gibt es keine Probleme, kommt das Manifest zurück.
- `load_manifest(path)` nimmt eine Datei oder einen Ordner (dann `forge.app.toml` darin). Ein Lesefehler wird zu `ManifestProblem(field="", message=f"cannot read forge.app.toml: {strerror}")`. Der `strerror`-Text ist die libc-Meldung (`No such file or directory`). In Node stattdessen eine feste Zuordnung `ENOENT` auf diesen Text und `EACCES` auf `Permission denied` verwenden.
- Schema: `contracts/schemas/app/AppManifest.json` und `ManifestProblem.json` (aus `forge.app_manifest:AppManifest` und `:ManifestProblem`, siehe `contracts/schemas/index.json`). Gegen diese Schemas sollte der TS-Test mit `z.toJSONSchema` bzw. ein Strukturvergleich prüfen, wie es `models/contracts.test.ts` für die U10-Modelle macht.
- Pydantic-Fehlertexte (`Input should be…`, `String should match pattern…` usw.) sind nicht 1:1 aus zod zu bekommen. Eine Tabelle der Texte, die `tests/test_app_manifest.py` wirklich prüft, ist die Grundlage der Entscheidung (Offene Fragen).

## 4. ICO/PNG

Alles in `windows_template.py`, ohne Bibliothek.

**PNG** (`logo(w, h)`)
- Einfarbig `COLOUR = (0x25, 0x63, 0xEB)`, RGB 8 Bit, Farbtyp 2.
- Eine Zeile ist `b"\x00"` (Filtertyp 0) plus `bytes(COLOUR) * width`, und die Zeile wird `height`-mal wiederholt. Es gibt kein Interlacing.
- IHDR ist `struct ">IIBBBBB"` = Breite, Höhe, 8 (Tiefe), 2 (Farbtyp), 0, 0, 0 (Kompression, Filter, Interlace).
- Die Chunk-Reihenfolge ist Magic `89 50 4E 47 0D 0A 1A 0A`, `IHDR`, `IDAT`, `IEND`. Es gibt genau einen IDAT-Chunk, keine weiteren Chunks (kein gAMA, pHYs, tEXt).
- `chunk(kind, data)` ist `len (BE uint32) + kind + data + crc32(kind+data) (BE uint32)`. `IEND` hat leere Daten (CRC `AE426082`).
- IDAT-Daten sind `zlib.compress(zeilen, 9)`: Level 9, Default-Strategy, Default-wbits (zlib-Header `78 DA`), memLevel 8.

**ICO** (`icon()`)
- Header ist `struct "<HHH"` = (0, 1, 5) (Reserviert, Typ 1 = Icon, Anzahl).
- Je Größe in der Reihenfolge `16, 24, 32, 48, 256` ein Eintrag mit `"<BBBBHHII"`:
  - Breite `size % 256` (256 wird 0).
  - Höhe `size % 256`.
  - Farbanzahl 0.
  - Reserviert 0.
  - Planes 1.
  - Bits pro Pixel 24.
  - Bytelänge des Bildes.
  - Offset.
- Offset beginnt bei `6 + 16*5 = 86`. Danach folgen die fünf PNGs direkt hintereinander, in derselben Reihenfolge.
- Das Ergebnis im Golden `windows/App/App.ico` ist 1036 Bytes (`bytes_size`), `bytes_sha256 = 06dbbec3…`.

**Was für Byte-Gleichheit exakt nachgebaut werden muss, und das Risiko**
- Das Golden verlangt für Bilder nur Gleichheit des Inhalts, nicht der Bytes (README: `content_sha256`, die komprimierten Bytes gelten ausdrücklich als zlib-abhängig und werden ignoriert). Der Hash lässt die CRCs weg, hasht die IDAT-Daten dekomprimiert, und beim ICO die ersten 8 Bytes jedes Eintrags plus den PNG-Inhaltshash. Byte-Länge und Offset im Eintrag zählen also nicht.
- Dieser Test ist robust gegen Unterschiede in zlib. Strenger ist die Anforderung aus der Karte ("byte-gleich"). Das ist trotzdem erfüllbar: ich habe in dieser Umgebung mit `python3` und `node -e` für alle fünf Größen `zlib.compress(…, 9)` gegen `zlib.deflateSync(…, {level: 9})` verglichen. Die SHA-256 stimmen für 16, 24, 32, 48 und 256 überein (Längen 22, 31, 42, 58 und 512 Bytes).
- Das Risiko ist die zlib-Version. Python hier hat zlib 1.3, Node hat `1.3.1-e00f703`, also den Chromium-Fork. Dieser hat SIMD-Pfade, die für andere Eingaben und Level andere Bytes erzeugen können. Für die einfarbigen Bilder mit hochrepetitiven Daten gibt es offenbar keinen Unterschied; andere Plattformen (zum Beispiel Windows-CI mit Python-zlib-ng, Python 3.14 auf manchen Systemen nutzt zlib-ng) können abweichen. Deshalb gilt:
  1. Der vitest-Vergleich soll die Inhalts-Hash-Logik des Golden-Skripts nachbauen (dekomprimierte IDAT-Daten). Das ist der verbindliche Test.
  2. Zusätzlich ein weicher Test auf `bytes_sha256`, der nur auf der Referenzplattform (Linux) hart ist. Oder ein fest eincodierter Vergleich der fünf IDAT-Längen.
  3. Alternative ohne Risiko: die PNG-Daten als "stored"-Blöcke (Level 0) oder ein eigener Deflate-Schreiber. Das wäre aber nicht byte-gleich zu Python. Nicht empfohlen.
- `zlib.crc32` aus Python entspricht `zlib.crc32` in Node (seit Node 22 vorhanden, Node ≥24 ist Pflicht). Alternativ eine kleine Tabelle. Beides ist ohne Abhängigkeit.
- `Buffer.alloc`, `writeUInt32BE` und `writeUInt16LE` / `writeUInt32LE` genügen für die Structs.

## 5. contracts/golden/templates und Tests

**Inhalt** (in `README.md` beschrieben, erzeugt von `scripts/export_golden_templates.py`, Prüfung per `--check`)
- `index.json`: `{ "files": [...] }`, 43 Manifeste.
- `manifests/fullstack/<features>.json`: 32 Dateien, alle Teilmengen der fünf Features in Engine-Reihenfolge, mit `+` verbunden, `none` für leer. Beispiel: `payments+apple+android+windows.json`.
- `manifests/fullstack-variants/`: 4 Dateien.
  - `digit-name-all`: Name `9-lives`, Titel `Nine Lives 2`.
  - `one-letter-all`: Name `a`, Titel `A`.
  - `own-domain-all`: Name `tally-notes`, Domain `apps.test`.
  - `dashes-android-windows`: Name `my-app-2-go`, Titel `My App - 2 Go`.
- `manifests/apple/`: 2 Dateien. Das ist ein eigenständiges `forge apple new` und gehört zu U41. Gesamt also 38 Manifeste für Fullstack plus 2 für Apple plus 3 weitere, die zu Fullstack gehören. Das passt zu "38 Manifeste" aus der Karte nur, wenn man 32 + 4 + 2 Apple zählt. Bitte nachzählen: `ls manifests/*/ | wc -l` meldet 43 Zeilen inklusive Verzeichnisköpfen.
- Manifest-Struktur: `inputs` (`name`, `title`, `apps_domain`, `features`), `reachable_from_cli_flags` (bool), `totals` (`files`, `bytes_without_images`) und `files[]`.
  - Je Datei: `path` (POSIX), `executable`, `binary`, `crlf`, plus bei normalen Dateien `size` und `sha256` über die geschriebenen Bytes.
  - Bei Bildern stattdessen `content_sha256`, plus `bytes_size` und `bytes_sha256`, die nur zur Information dienen.
  - `binary` ist wahr, wenn die Bytes kein UTF-8 sind oder ein NUL enthalten. `crlf` ist wahr, wenn irgendwo `\r\n` vorkommt (deshalb ist es auch beim ICO wahr, wegen der PNG-Magic).
  - Die Gradle-JAR wird über Größe und SHA-256 der Bytes verglichen.
- `rejections.json`: `app_names` (9), `app_titles` (7), `apple_bundle_ids` (5), `apple_names` (5) und `write_app` (3). Die Fälle sind `{input:[…], problem}` bzw. `{case, error, message}`.
- `sample/fullstack` (keine Features), `sample/fullstack-all` (alle Features, also mit Android, Windows und Apple) und `sample/apple`. Dateien heißen `<pfad>.golden`. 186 Dateien. Binärdateien und CRLF-Dateien sind nicht dabei, nur als Hash im Manifest.
- Feste Eingaben: Name `tally-notes`, Titel `Tally Notes`, Domain `apps.example.com`. Es gibt keine Datums-, Zufalls- oder Nutzerwerte.

**Wie ein vitest-Test es liest**
- Pfad relativ zur Testdatei auflösen (`new URL("../../../../../contracts/golden/templates/", import.meta.url)`; das Muster steht in `ts/packages/core/test/models/contracts.test.ts`, das ich nicht im Detail gelesen habe).
- Pro Manifest `JSON.parse`, dann `appFiles(inputs)` aufrufen und je Eintrag `path`, `executable` (Regel `startsWith("#!")`), `crlf`, `size` und `sha256` prüfen. Außerdem müssen die Pfadmengen gleich sein (kein Extra, nichts fehlt) und `totals.files` stimmen.
- Bilder: den Inhalts-Hash mit der Logik aus `png_content_hash` und `ico_content_hash` berechnen (Chunk-Parser, IDAT zusammenfügen und mit `inflateSync` entpacken). Die Golden-Skript-Funktionen sind die Referenz.
- Beim Abgleich von `bytes_without_images` die Bilder auslassen.
- Samples: für `fullstack` und `fullstack-all` jede `.golden`-Datei gegen die gerenderten Bytes vergleichen. `sample/apple` gehört zu U41.
- Jede Kombination liegt als eigene Datei vor, ein `describe.each` über `index.json` bietet sich an.

**Python-Tests, die nach U39 gehören**
- `tests/test_app_manifest.py` (176 Zeilen, 11 Tests): `test_a_full_manifest_loads` und `test_a_minimal_manifest_gets_the_defaults` bis `test_load_reads_a_file_or_a_folder`. Das sind das Modell, die Defaults, Geheimnisse, Dienstregeln, Namensregeln, Zeilennummer bei TOML-Fehlern und das Laden aus Datei oder Ordner.
- `tests/test_app_template.py` (332 Zeilen): fast alle Tests. Der Test der Kombination mit Apple (`test_an_apple_app_is_written_only_when_asked_for`, Zeile 321) und alles, was nur mit Python-Werkzeugen prüft (`test_every_python_file_compiles`), muss in TS angepasst oder weggelassen werden. YAML-, TOML- und JSON-Parse-Tests gehen in TS (JSON, `smol-toml`, für YAML bräuchte es ein Paket; vermutlich weglassen oder nur Struktur prüfen). `test_templates_are_package_data` ist in TS neu zu fassen (Vorlagen werden während des Umbaus aus `src/forge/templates` gelesen).
- `tests/test_android_template.py` (117 Zeilen, 7 Tests). `test_forge_app_new_android` geht über die Python-CLI und ist erst mit der TS-CLI (U40) relevant.
- `tests/test_windows_template.py` (166 Zeilen, 10 Tests). Er benutzt `png_size`, `ICON_SIZES` und XML-Parsing mit `ElementTree`. `test_forge_app_new_windows` geht wieder über die CLI.
- Nicht in U39: `tests/windows/test_windows_live.py` und `tests/fullstack/test_server_live.py` (laufen echte Builds), `tests/test_app_pipeline.py`, `test_app_dev.py`, `test_app_checks.py` und `test_blueprint.py` (U40).

## 6. Vorschlag für Dateien

Ein eigenes Paket ist nicht nötig. `core` darf `node:fs` und `node:zlib` benutzen. Die Architekturtest-Verbote (`child_process`, `sqlite`, `ink` und `react`) betreffen sie nicht.

`ts/packages/core/src/factory/`:
- `names.ts` (ca. 80 Zeilen): `FEATURES`, `APPS_DOMAIN`, `nameProblem`, `titleProblem`, `titleOf`, `packageOf` und `namespaceOf`. Dazu die Python-Regex-Eigenheiten (`$`).
- `engine.ts` (ca. 150 Zeilen): `templateFiles(root, kind, features)`, `blocks`, `render` und `encoded`. Die Vorlagenwurzel ist ein Parameter (`TemplateSource`, Standard `<repo>/src/forge/templates`). Die Auflösung der Wurzel (`import.meta.url`, Umgebungsvariable oder Option) bitte an einer Stelle halten. Fehler als eigene Klassen mit den Python-Meldungen.
- `manifest.ts` (ca. 200 Zeilen): zod-Modelle `AppManifest`, `Service` usw. im Stil von `models/plan.ts` (Feldreihenfolge wie Python, `.default(() => [])`). Dazu `parseManifest`, `loadManifest` und `ManifestProblem`.
- `png-ico.ts` (ca. 100 Zeilen): `chunk`, `logo`, `icon` und die Konstanten. Nur `node:zlib` und `Buffer`.
- `android.ts` (ca. 80 Zeilen): `placed`, `appTags`, `wrapperJar` (mit SHA-256-Prüfung) und `androidApp`.
- `windows.ts` (ca. 50 Zeilen): `windowsApp`.
- `app-files.ts` (ca. 120 Zeilen): `appFiles`, `apiTags` und `writeApp` (Ordnerprüfung, Schreiben, chmod). `apple` wird als optionaler Aufrufer (`appleApp?: (…) => Map<string, Buffer>`) eingehängt, bis U41 existiert.
- `index.ts` exportiert; `ts/packages/core/src/index.ts` bekommt `export * from "./factory/index.js"`.

Jede Datei bleibt weit unter 500 Zeilen. `smol-toml` kommt in `core/package.json` dazu (steht in der Paketliste).

`ts/packages/core/test/factory/`:
- `engine.test.ts`: Blöcke, `else`, Verschachtelung, nicht geschlossener Block, unbekannter Platzhalter und `dot-`.
- `names.test.ts`: `rejections.json` (Namen, Titel) sowie `packageOf` und `namespaceOf` (Fälle aus den Python-Tests).
- `manifest.test.ts`: Port der 11 Tests und der Schema-Vergleich mit `contracts/schemas/app/*.json`.
- `png-ico.test.ts`: Struktur und Größen sowie Inhalts-Hash der Golden-Datei.
- `golden.test.ts`: `describe.each` über alle Manifeste und die Samples (Abschnitt 5).
- `write-app.test.ts`: Fehlerfälle (`rejections.write_app`), chmod unter POSIX und CRLF auf `.bat`.
- `templates.test.ts`: die Vorlagen-Eigenschaften aus `test_android_template.py`, `test_windows_template.py` und `test_app_template.py` (Platzhalter ersetzt, JSON und TOML parsen, Versionen gepinnt).

## Offene Fragen

1. **Apple in den Fullstack-Kombinationen.** 16 der 32 Fullstack-Manifeste enthalten das Feature `apple`, und `app_files` ruft dafür `apple_client.client_files` auf (194 Zeilen, importiert `apple_template.app_files`). Das ist laut `UMBAU.md` U41. Die Karte U39 verlangt aber "alle Feature-Kombinationen". Entweder U39 zieht `apple_client` und die zugehörigen Teile von `apple_template` vor, oder die Golden-Tests für Kombinationen mit `apple` bleiben bis U41 offen (ich würde in diesem Fall die Apple-Manifeste per `it.todo`/`skipIf` markieren und die Entscheidung dem Orchestrator überlassen).
2. **Pydantic-Fehlertexte.** Sollen die Meldungen der Schemaprüfung (`field`, `message`) wortgleich zu pydantic sein (also zod-Fehler übersetzen) oder genügt ein stabiler eigener Text? Welche Texte `tests/test_app_manifest.py` konkret prüft, habe ich nicht Zeile für Zeile verglichen.
3. **TOML-Syntaxfehler.** `smol-toml` meldet andere Texte als `tomllib`. Wortgleichheit ist unrealistisch; vorschlagen würde ich: Zeilennummer ja (`TomlError.line`), Text frei.
4. **Wurzel der Vorlagen.** Wie finden `core` und später die Binärdatei (U43, `forge-sea`) die Vorlagen? Während des Umbaus `src/forge/templates` relativ zum Repo. Für die Auslieferung muss das später eingebettet werden. Soll U39 die Wurzel schon als Parameter mit Standardwert führen? Mein Vorschlag ist ja.
5. **Python-`$`-Eigenheit** (`name_problem("x\n")` ist wahr). Nachbauen oder bewusst strenger sein? Ich habe nicht geprüft, ob `rejections.json` so einen Fall enthält.
6. **Zählung "38 Manifeste".** Ich komme auf 32 + 4 Varianten + 2 Apple = 38 Manifeste (die 43 sind die Dateizahl inklusive Verzeichnisköpfen und `index.json`). Die Apple-Standalone-Manifeste gehören zu U41. Bitte bestätigen, dass U39 nur 36 davon abdecken muss.
7. **Bild-Gleichheit.** Reicht der Inhalts-Hash (wie im Golden-README), oder soll der Test zusätzlich `bytes_sha256` erzwingen? Auf der Referenzplattform stimmt es heute (Python zlib 1.3 gegen Node zlib 1.3.1-e00f703), plattformübergreifend nicht garantiert.
8. **chmod und Windows.** Der TS-Test soll die Regel `startsWith("#!")` prüfen. Auf Windows-Runnern ist `chmod` wirkungslos, also die Mode-Prüfung nur auf POSIX.

## Entscheidungen des Orchestrators (2026-12-08)

1. **Apple:** U39 portiert `apple_client`/`apple_template` nicht (das ist U41a). `appFiles` bekommt einen optionalen Haken `appleApp` (Typ wie in der Notiz). Golden-Manifeste, deren Features `apple` enthalten (16 Kombinationen plus die drei `*-all`-Varianten) und `sample/fullstack-all`, sind in U39 `it.todo` mit dem Hinweis „U41a“. U41a macht sie scharf. Die übrigen 17 Manifeste (16 ohne apple, `dashes-android-windows`) und `sample/fullstack` sind in U39 Pflicht und byte-gleich. Ausnahme: Bilder werden über den Inhalts-Hash verglichen.
2. **Manifest-Fehlertexte:** Die Texte aus Forge' eigenen Prüfungen sind wortgleich: Geheimnisse, Dienst-, Namens- und Reserved-Regeln sowie `unknown key`. Die Schemafehler bekommen pydantic-artige Texte für die Fälle, die `tests/test_app_manifest.py` prüft (die Testportierung legt sie fest). Andere Schemafehler dürfen freie, stabile Texte haben. `field` ist immer der gepunktete Pfad wie in Python.
3. **TOML-Syntaxfehler:** `field=""`, die Zeilennummer aus `TomlError.line`, der Text ist `not valid TOML: <smol-toml-Text>`. Nur das Präfix und die Zeile werden getestet.
4. **Vorlagen-Wurzel:** Sie ist ein Parameter mit Standardwert. Der Standard ist `<repo>/src/forge/templates`, aufgelöst an genau einer Stelle über `import.meta.url`. Das Einbetten für die Binärdatei kommt später.
5. **`$`-Eigenheit:** TS ist strenger. Ein abschließendes `\n` ist ein Fehler, weil der Name in Pfade geht. Diese Abweichung steht in PROGRESS unter Decisions. Enthält `rejections.json` so einen Fall, gilt der Golden-Fall, und die Abweichung wird gemeldet.
6. **Umfang:** U39 deckt die 36 Fullstack-Manifeste ab (32 plus 4 Varianten); davon sind 19 todo bis U41a. Die 2 Apple-Manifeste und `sample/apple` gehören zu U41a.
7. **Bilder:** Der Inhalts-Hash ist verbindlich (Logik aus `export_golden_templates.py`). `bytes_sha256` wird zusätzlich nur unter Linux hart geprüft.
8. **chmod:** Die Regel `startsWith("#!")` wird überall geprüft, der Modus nur unter POSIX.
9. **Pakete:** `smol-toml` kommt in `ts/packages/core/package.json` (steht in der Liste). Sonst kommt kein Paket dazu. Für YAML gibt es keinen Parser: Diese Python-Tests werden ausgelassen oder durch Strukturprüfungen per Text ersetzt. Die Begründung steht in der Testdatei.
10. **Ort:** Der Code kommt nach `ts/packages/core/src/factory/` und die Tests nach `ts/packages/core/test/factory/`, mit den Dateien wie in der Notiz, Abschnitt 6. Die CLI-Tests (`test_forge_app_new_*`) entfallen, weil es keine CLI gibt (Neuzuschnitt).
