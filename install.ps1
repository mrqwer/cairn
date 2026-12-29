# Install cairn-desk on Windows from its GitHub release (PowerShell 5.1 or 7):
#
#   irm https://raw.githubusercontent.com/mrqwer/cairn/main/install.ps1 | iex
#
# It downloads cairn-desk_windows_<amd64|arm64>.zip and checksums.txt, refuses
# to install when the zip's SHA256 does not match, and unpacks it into
# %LOCALAPPDATA%\Programs\cairn-desk, which it adds to your user PATH. No admin.
#
# Settings (environment): CAIRN_VERSION (a release such as v4.1.0; default
# the latest), CAIRN_INSTALL_DIR (where cairn-desk.exe goes), CAIRN_RELEASE_URL
# (where the release files are; default the GitHub release).
& {
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

$repo = 'mrqwer/cairn'
$arch = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
switch ($arch) {
  'AMD64' { $arch = 'amd64' }
  'ARM64' { $arch = 'arm64' }
  default { throw "cairn-desk install: no release for the $arch CPU (amd64 and arm64 only)" }
}
$version = if ($env:CAIRN_VERSION) { $env:CAIRN_VERSION } else { 'latest' }
if ($version -eq 'latest') {
  $base = "https://github.com/$repo/releases/latest/download"
} else {
  if (-not $version.StartsWith('v')) { $version = "v$version" }
  $base = "https://github.com/$repo/releases/download/$version"
}
if ($env:CAIRN_RELEASE_URL) { $base = $env:CAIRN_RELEASE_URL.TrimEnd('/') }
$asset = "cairn-desk_windows_$arch.zip"
$dir = if ($env:CAIRN_INSTALL_DIR) { $env:CAIRN_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\cairn-desk' }

$tmp = Join-Path ([IO.Path]::GetTempPath()) ("cairn-desk-" + [Guid]::NewGuid())
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
  Write-Host "cairn-desk install: downloading $asset ($version) from $base"
  Invoke-WebRequest -UseBasicParsing -Uri "$base/checksums.txt" -OutFile (Join-Path $tmp 'checksums.txt')
  Invoke-WebRequest -UseBasicParsing -Uri "$base/$asset" -OutFile (Join-Path $tmp $asset)

  $line = Get-Content (Join-Path $tmp 'checksums.txt') | Where-Object { $f = -split $_; $f.Count -eq 2 -and $f[1].TrimStart('*') -eq $asset } | Select-Object -First 1
  if (-not $line) { throw "cairn-desk install: checksums.txt lists no $asset" }
  $want = (-split $line)[0].ToLower()
  $got = (Get-FileHash -Algorithm SHA256 (Join-Path $tmp $asset)).Hash.ToLower()
  if ($got -ne $want) { throw "cairn-desk install: checksum mismatch for $asset (want $want, got $got): not installing" }
  Write-Host 'cairn-desk install: sha256 verified'

  Expand-Archive -Path (Join-Path $tmp $asset) -DestinationPath (Join-Path $tmp 'x') -Force
  $exe = Join-Path $tmp 'x\cairn-desk.exe'
  if (-not (Test-Path $exe)) { throw "cairn-desk install: $asset holds no cairn-desk.exe" }
  New-Item -ItemType Directory -Force -Path $dir | Out-Null
  Copy-Item -Force $exe (Join-Path $dir 'cairn-desk.exe')
  $v = try { & (Join-Path $dir 'cairn-desk.exe') --version } catch { $null }
  if (-not $v) { $v = 'cairn-desk' }
  Write-Host "cairn-desk install: installed $v to $dir"
} finally {
  Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}

$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if (-not (($userPath -split ';') -contains $dir)) {
  [Environment]::SetEnvironmentVariable('Path', ($(if ($userPath) { "$userPath;" }) + $dir), 'User')
  $env:Path = "$env:Path;$dir"
  Write-Host "cairn-desk install: added $dir to your user PATH (new terminals see it)"
}
Write-Host 'cairn-desk install: run: cairn-desk (claude and codex must be on your PATH)'
}
