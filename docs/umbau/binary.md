# Einzelne Binärdatei: Node SEA oder `bun build --compile` (Karte U04)

Stand 2026-12-06. Gemessen an der Probe-CLI aus `ts/packages/cli` (`forge --version`, `forge --help`), die über
`@forge/local` auf `@forge/core` aufbaut, also alle drei Pakete enthält.

## Die Wege

| Weg | Befehl | Bündeln | Laufzeit in der Datei |
| --- | --- | --- | --- |
| **SEA, gebündelt** | `npm run probe:sea` | `bun build --target=node` erzeugt eine ESM-Datei; dann `node --build-sea` (`mainFormat: "module"`, `useCodeCache: true`) | Node 26.14 |
| **SEA, VFS** | `npm run probe:sea:vfs` | keiner: frische `tsc -b`-Ausgabe (nach `--clean`) der drei Pakete als ZIP (`node:zlib` `zipFiles`), eingebunden mit `useVfs` + `vfsArchive` | Node 26.14 |
| **bun** | `npm run probe:bun` | `bun build --compile` bündelt die TS-Quellen selbst | bun 1.4.4 |

- `node --build-sea` (seit Node 25.5) ersetzt `postject` vollständig; Node 24 kann es nicht. Gebaut wird daher mit
  Node 26, laufen muss die Binärdatei nirgends mit installiertem Node.
- Ein SEA führt genau **ein** Skript aus und lädt sonst nur eingebaute Module. Ohne Bündler gibt es zwei Wege:
  `tsc` kann ESM nicht zu einer Datei zusammenfügen, also entweder **bun als Bündler** (Werkzeug, kein npm-Paket)
  oder das **SEA-VFS** (Node ≥ 26.9, „Early development“), das `import` innerhalb der eingebetteten ZIP auflöst.
  Beide funktionieren. `rolldown` liegt zwar als Abhängigkeit von vitest/vite schon in `node_modules`, wird aber
  bewusst **nicht** genutzt: als direkter Bündler wäre es ein neues Paket (Regel 9).
- Die Paketversion wird per `import manifest from "../package.json" with { type: "json" }` eingebaut, nicht zur
  Laufzeit gelesen – in einer Binärdatei gibt es kein `package.json` daneben.
- macOS: nach `--build-sea` ad-hoc signieren (`codesign --sign - --force`), so die Node-Doku; bun signiert selbst.
  Windows: Ausgabe muss auf `.exe` enden (beide Skripte tun das), Signieren ist optional.
- Workspace-Pakete exportieren ihre Quellen unter der Bedingung `@forge/source`; bun (`--conditions`) und vitest
  lesen so direkt die `.ts`-Dateien, Node und `tsc` nehmen `dist/`.

## Messwerte (Linux x86_64, 4 Kerne; `npm run probe:measure`)

Start = kürzeste von 5 Läufen `--version`, Spitzen-RSS = `getrusage(RUSAGE_CHILDREN).ru_maxrss` eines Laufs. Zwei
Messdurchgänge; die Startzeiten schwanken auf dieser VM um etwa ±30 %.

| Kandidat | Größe | gzip -9 | xz -6 | Start | Spitzen-RSS |
| --- | --- | --- | --- | --- | --- |
| SEA, gebündelt + Code-Cache | 145,8 MiB | 45,7 MiB | 31,0 MiB | 22–34 ms | 42 MiB |
| SEA, VFS (ohne Bündler, ohne Code-Cache) | 145,8 MiB | – | – | 37–53 ms | 54 MiB |
| bun `--compile` | 104,1 MiB | 49,2 MiB | 37,7 MiB | 10–14 ms | 19–20 MiB |
| zum Vergleich: `node` 26 + `tsc`-Ausgabe (npm-Weg) | – | – | – | 23–34 ms | 49 MiB |
| zum Vergleich: `node` 24 + `tsc`-Ausgabe | – | – | – | 28 ms | 47 MiB |

Die Größe ist fast ganz die Laufzeit selbst (das `node`-26-Programm hat 145,8 MiB, `bun` 102 MiB); die Forge-CLI
macht 1,6 KB aus. Komprimiert, also beim Herunterladen, ist SEA sogar kleiner.

## Risiken

- **SEA** ist laut Node-Doku „Stability 1.1 – Active development“, das VFS sogar „1.0 – Early development“ und
  `zipFiles` experimentell (Warnung beim Bauen). macOS x64 wird von Node für SEA nicht getestet (nur arm64).
  VFS schließt Code-Cache und Snapshot aus → langsamer Start. Native Addons (`.node`) müssen erst in eine
  temporäre Datei geschrieben werden.
- **bun** ist eine zweite Laufzeit neben Node: Tests, CI und Entwicklung laufen auf Node, ausgeliefert würde bun.
  Jede Abweichung zwischen beiden wird erst im Produkt sichtbar. Geprüft: `node:sqlite` mit FTS5 und
  `node:child_process` laufen unter bun 1.4.4 (Linux), `WebAssembly` ist da. Nicht geprüft und bekannt heikel:
  **Playwright** (startet Chromium über Node-spezifische Pipes; offiziell nur Node), `web-tree-sitter`-WASM-Laden
  aus der Binärdatei, `@modelcontextprotocol/client` mit stdio-Transport, Ink im Raw-Mode unter Windows.
- **Bündeln mit bun für SEA** koppelt den SEA-Weg doch an bun – aber nur als Bauwerkzeug, nicht als Laufzeit.

## Empfehlung

**Node SEA, gebündelt** (bun nur als Bündler beim Bauen), mit dem npm-Paket als Rückweg.

Begründung: Forge wird auf Node entwickelt und getestet (vitest, CI-Matrix Node 24/26); ausgeliefert werden soll
dieselbe Laufzeit, sonst prüfen die Tests etwas anderes, als die Nutzer bekommen – besonders bei Playwright,
`node:sqlite` (U27), WASM-Grammatiken (U25) und Prozessbäumen (U21). bun ist beim Start rund 15 ms schneller und
braucht halb so viel Speicher, aber bei einem Agenten, der danach Sekunden auf Modelle wartet, zählt das kaum; die
Downloadgröße spricht sogar für SEA. Der VFS-Weg zeigt, dass SEA notfalls ganz ohne Bündler geht, ist aber noch zu
jung. Sollte sich ein Bündler als npm-Paket lohnen (z. B. `rolldown`, steckt ohnehin schon in vite), wäre das eine
eigene Paketfrage an den Nutzer. Neu entscheiden, wenn SEA in U37 (volle CLI) Probleme macht: dann bun mit den
dann vorhandenen Konformitätstests unter bun laufen lassen.

## Was erst die CI beweist

Lokal ist nur Linux x86_64 geprüft. Der Job `probe` in `.github/workflows/ts.yml` baut auf `ubuntu-latest`,
`macos-latest` (arm64) und `windows-latest` alle drei Varianten und prüft `--version`/`--help`: dort zeigt sich, ob
`codesign --sign -` nach `--build-sea` reicht, ob bun auf macOS ohne Nachsignieren startet, ob die `.exe`-Namen
stimmen und ob das VFS unter Windows mit `\`-Pfaden umgehen kann. Spitzen-RSS misst das Skript nur auf Linux und
macOS (über `python3`), unter Windows steht `n/a`.
