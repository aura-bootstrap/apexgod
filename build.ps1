# One-click release build: Go engine + Flutter desktop shell -> release\ folder
# Usage: powershell -ExecutionPolicy Bypass -File build.ps1 [-Flavor user|internal]
# flavor: user = default release (INFO logs only); internal = debug build (keeps DEBUG logs), outputs to release\internal\
param([ValidateSet('user','internal')][string]$Flavor = 'user')
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $root

$env:PATH = "W:\tools\goroot\bin;W:\tools\flutter\bin;$env:PATH"

$outDir = if ($Flavor -eq 'internal') { 'release\internal' } else { 'release\user' }

Write-Host "== 1/3 Build Go engine (flavor=$Flavor) ==" -ForegroundColor Cyan
# Go module lives under src\user_client\backend\, build from module dir
Set-Location src\user_client\backend
$ldflags = '-s -w -H=windowsgui'
if ($Flavor -eq 'internal') { $ldflags += ' -X fengshen-slicer/internal/build.Flavor=internal' }
go build -trimpath -ldflags="$ldflags" -o "$root\$outDir\fengshen-engine.exe" .\cmd\fengshen-engine
if ($LASTEXITCODE -ne 0) { throw 'go build failed' }
Set-Location $root

Write-Host '== 2/3 Build Flutter shell ==' -ForegroundColor Cyan
Set-Location src\user_client\frontend
flutter build windows --release
if ($LASTEXITCODE -ne 0) { throw 'flutter build failed' }
Set-Location $root

Write-Host '== 3/3 Assemble release folder ==' -ForegroundColor Cyan
New-Item -ItemType Directory -Force $outDir | Out-Null
Copy-Item -Recurse -Force src\user_client\frontend\build\windows\x64\runner\Release\* $outDir
# Flutter main exe name matches project name (fengshen_ui.exe); rename for consistency.
# Remove stale fengshen-slicer-ui.exe first to avoid picking the wrong file.
$flutterExe = "$outDir\fengshen_ui.exe"
if (Test-Path $flutterExe) {
    Remove-Item -Force "$outDir\fengshen-slicer-ui.exe" -ErrorAction SilentlyContinue
    Rename-Item $flutterExe 'fengshen-slicer-ui.exe'
}
New-Item -ItemType Directory -Force "$outDir\bin" | Out-Null
Copy-Item -Force -Path bin\ffmpeg.exe, bin\ffprobe.exe -Destination "$outDir\bin\"

Write-Host "Done: $root\$outDir" -ForegroundColor Green
Write-Host '  fengshen-slicer-ui.exe  <- double-click to start (auto-spawns engine)'
Write-Host '  fengshen-engine.exe     <- engine (standalone -headless debug)'
Write-Host '  bin\                    <- bundled ffmpeg.exe / ffprobe.exe'
