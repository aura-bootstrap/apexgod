# Compile the Inno installer for admin_client from release\admin_client\windows\ (assemble the release folder first).
param(
  [string]$ReleaseDir = 'release\admin_client\windows',
  [string]$OutputDir = 'installer\admin_client\output'
)
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $MyInvocation.MyCommand.Path   # installer\admin_client
Set-Location (Split-Path -Parent (Split-Path -Parent $root))   # repo root

$iscc = 'W:\localhost\tools\InnoSetup6\ISCC.exe'
if (-not (Test-Path $iscc)) {
    $iscc = (Get-Command iscc -ErrorAction SilentlyContinue).Source
}
if (-not $iscc) { throw 'ISCC.exe not found, install Inno Setup 6 first' }

& $iscc "/DMyReleaseDir=$ReleaseDir" "/DMyOutputDir=$OutputDir" "$root\setup.iss"
if ($LASTEXITCODE -ne 0) { throw 'ISCC compile failed' }
Write-Host "Installer ready: $OutputDir\" -ForegroundColor Green
