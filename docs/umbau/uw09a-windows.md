# Entwurf: der Windows-Dienst als Go-Programm

**Entwurf.** Er gilt erst ab der Umschaltung (UW09b) und ersetzt dann in `forge-web/docs/EINRICHTUNG.md`, Abschnitt 13,
die Schritte mit Python und `pip`. Bis dahin gilt die Anleitung dort. Auf einem echten Windows-Rechner ist er noch nicht
ausprobiert. Python braucht der Rechner danach nicht mehr, das .NET 10 SDK und Velopack (`vpk`) weiterhin.

Alle Befehle laufen in einer PowerShell **als Administrator**. `https://forge.example.com` steht für dein Forge Web. Eine
Adresse mit `http://` nimmt der Dienst nur für den eigenen Rechner an.

## 1. Herunterladen und prüfen

```powershell
$server = "https://forge.example.com"
$name = "forge-win-worker_windows_amd64.exe"      # auf ARM: forge-win-worker_windows_arm64.exe
$new = (New-Item -ItemType Directory "$env:TEMP\forge-$([guid]::NewGuid())").FullName
Invoke-WebRequest -UseBasicParsing "$server/install/workers/$name" -OutFile "$new\$name"
Invoke-WebRequest -UseBasicParsing "$server/install/workers/SHA256SUMS" -OutFile "$new\SHA256SUMS"

$want = "$(Get-Content "$new\SHA256SUMS" | Where-Object { $_.EndsWith("  $name") })".Split(" ")[0]
$got = (Get-FileHash -Algorithm SHA256 "$new\$name").Hash
$folder = "$env:ProgramFiles\Forge"
if ($got -eq $want) {
    New-Item -ItemType Directory -Force $folder | Out-Null
    Copy-Item "$new\$name" "$folder\forge-win-worker.exe"
    "Prüfsumme stimmt, das Programm liegt in $folder"
} else {
    "FALSCHE PRÜFSUMME: nichts installiert"
}
Remove-Item -Recurse $new
```

Diese Prüfsumme kommt vom selben Server wie das Programm. Sie findet **nur kaputte Downloads**, keinen übernommenen
Server. Nutzt dein Forge Web das veröffentlichte Image, setze `$want` stattdessen auf den Wert aus `SHA256SUMS` im
GitHub-Release derselben Version. Das Programm ist nicht signiert.

Unter `C:\Program Files` dürfen nur Administratoren schreiben. So kann der Code eines Produkts den Dienst nicht austauschen.

```powershell
& "$folder\forge-win-worker.exe" check            # auf dem Signier-Rechner: check --sign
```

muss „this machine is ready“ melden.

## 2. Den Schlüssel ablegen

Der Dienst ändert die Rechte der Schlüsseldatei nicht, und unter `C:\` dürfte sonst jeder Benutzer sie lesen. Sperre
deshalb zuerst den Ordner (die Nummern stehen für Administratoren und SYSTEM, in jeder Windows-Sprache):

```powershell
New-Item -ItemType Directory C:\Forge | Out-Null
icacls C:\Forge /inheritance:r /grant:r "*S-1-5-32-544:(OI)(CI)F" "*S-1-5-18:(OI)(CI)F"
Set-Content -Encoding ascii C:\Forge\win-token (Read-Host "Schlüssel aus Forge Web (fww_...)")
```

So steht der Schlüssel weder im Verlauf der PowerShell noch in einer Befehlszeile.

## 3. Starten

**Als Dienst**, für einen Signier-Rechner (`--sign-template`) oder einen Build-Rechner ohne Sandbox (`--direct`):

```powershell
& "$folder\forge-win-worker.exe" service install --server $server --token-file C:\Forge\win-token --direct
icacls C:\Forge\win-token /grant "NT SERVICE\ForgeWinWorker:R"
Start-Service ForgeWinWorker
```

Das Konto `NT SERVICE\ForgeWinWorker` gibt es erst nach `service install`, deshalb kommt `icacls` danach. Mit
`--account NAME` läuft der Dienst unter einem eigenen Konto; dann bekommt dieses das Leserecht. In `--sign-template` gehört
kein Geheimnis: Der Befehl steht lesbar in den Einstellungen des Dienstes. Das Protokoll liegt in
`C:\ProgramData\ForgeWinWorker\worker.log`.

**Mit Windows-Sandbox** (`--sandbox`) geht es nicht als Dienst, weil die Sandbox eine angemeldete Sitzung braucht. Lege wie
bisher eine Aufgabe „bei der Anmeldung“ an und gib dem angemeldeten Benutzer das Leserecht:

```powershell
icacls C:\Forge\win-token /grant "$env:USERDOMAIN\$($env:USERNAME):R"
```

## 4. Prüfen, aktualisieren, entfernen

- Prüfen: `icacls C:\Forge\win-token` zeigt nur Administratoren, SYSTEM und das Konto des Dienstes.
- Aktualisieren: `Stop-Service ForgeWinWorker`, Schritt 1 noch einmal, `Start-Service ForgeWinWorker`.
- Entfernen: `& "$env:ProgramFiles\Forge\forge-win-worker.exe" service uninstall`, dann `C:\Forge\win-token` löschen und den
  Rechner in Forge Web abschalten.
