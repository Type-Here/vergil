# Downloads the vergil binary for this plugin version (Windows), checks it
# against the release's SHA256SUMS and prints its path. Messages go to stderr.
param([Parameter(Mandatory = $true)][string]$Root)
$ErrorActionPreference = 'Stop'
try {
  $version = (Get-Content -Raw (Join-Path $Root '.claude-plugin\plugin.json') | ConvertFrom-Json).version
  $asset = "vergil_${version}_windows_amd64.exe"
  $data = if ($env:CLAUDE_PLUGIN_DATA) { $env:CLAUDE_PLUGIN_DATA } else { Join-Path $env:LOCALAPPDATA 'vergil' }
  $dir = Join-Path $data "bin\$version"
  $bin = Join-Path $dir 'vergil.exe'
  if (-not (Test-Path $bin)) {
    $base = if ($env:VERGIL_DOWNLOAD_BASE) { $env:VERGIL_DOWNLOAD_BASE } else { "https://github.com/Type-Here/vergil/releases/download/v$version" }
    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    $tmp = Join-Path $dir (".download." + [guid]::NewGuid())
    [Console]::Error.WriteLine("vergil: downloading $asset ($base)")
    [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
    Invoke-WebRequest -UseBasicParsing -Uri "$base/$asset" -OutFile $tmp
    $sums = (Invoke-WebRequest -UseBasicParsing -Uri "$base/SHA256SUMS").Content
    if ($sums -is [byte[]]) { $sums = [Text.Encoding]::UTF8.GetString($sums) }
    $want = ($sums -split "`n" | Where-Object { $_ -match "^([0-9a-f]{64})\s+\*?$([regex]::Escape($asset))\s*$" } | ForEach-Object { $Matches[1] } | Select-Object -First 1)
    $got = (Get-FileHash -Algorithm SHA256 $tmp).Hash.ToLower()
    if (-not $want -or $want -ne $got) {
      Remove-Item -Force $tmp
      throw "checksum mismatch for ${asset}: expected $want, got $got"
    }
    Move-Item -Force $tmp $bin
    Get-ChildItem (Join-Path $data 'bin') -Directory | Where-Object { $_.Name -ne $version } | Remove-Item -Recurse -Force
  }
  Write-Output $bin
} catch {
  [Console]::Error.WriteLine("vergil: $($_.Exception.Message)")
  exit 1
}
