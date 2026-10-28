# Compile the Inno installer for admin_client from release\admin_client\windows\ (assemble the release folder first).
param(
  [string]$ReleaseDir = 'release\admin_client\windows',
  [string]$OutputDir = 'installer\admin_client\output'
)
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $MyInvocation.MyCommand.Path   # installer\admin_client
Set-Location (Split-Path -Parent (Split-Path -Parent $root))   # repo root

# setup.iss 用 ArchitecturesAllowed=x64compatible,需 Inno Setup 6.4.3+;旧 6.1.2 会在该指令报错。
$iscc = @(
  'W:\QoderCN\tools\InnoSetup6\ISCC.exe',
  'W:\localhost\tools\InnoSetup6\ISCC.exe'
) | Where-Object { Test-Path $_ } | Select-Object -First 1
if (-not $iscc) {
    $iscc = (Get-Command iscc -ErrorAction SilentlyContinue).Source
}
if (-not $iscc) { throw 'ISCC.exe not found, install Inno Setup 6 first' }

& $iscc "/DMyReleaseDir=$ReleaseDir" "/DMyOutputDir=$OutputDir" "$root\setup.iss"
if ($LASTEXITCODE -ne 0) { throw 'ISCC compile failed' }
Write-Host "Installer ready: $OutputDir\" -ForegroundColor Green
