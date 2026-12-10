$ErrorActionPreference = 'Continue'
$control = 'C:\job\.sandbox'
$nonce = '@@NONCE@@'
New-Item -ItemType File -Force -Path "$control\$nonce.started" | Out-Null
$code = 1
try {
  $job = Get-Content -Raw -Encoding UTF8 -Path "$control\$nonce.json" | ConvertFrom-Json
  foreach ($pair in $job.env.PSObject.Properties) {
    Set-Item -Path "env:$($pair.Name)" -Value $pair.Value
  }
  $env:PATH = (@($job.path) -join ';') + ';' + $env:PATH
  Set-Location -LiteralPath $job.cwd
  $argv = @($job.argv)
  $rest = @()
  if ($argv.Length -gt 1) { $rest = $argv[1..($argv.Length - 1)] }
  & $argv[0] @rest 2>&1 | Out-File -Encoding utf8 -FilePath "$control\$nonce.out"
  $code = $LASTEXITCODE
} catch {
  $_ | Out-File -Append -Encoding utf8 -FilePath "$control\$nonce.out"
}
Set-Content -Encoding Ascii -Path "$control\$nonce.exit" -Value "$code"
shutdown.exe /s /t 0
