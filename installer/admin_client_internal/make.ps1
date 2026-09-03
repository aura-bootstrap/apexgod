# Compile the Inno installer for admin_client_internal from release\admin_client_internal\windows\ (assemble the release folder first).
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $MyInvocation.MyCommand.Path   # installer\admin_client_internal
Set-Location (Split-Path -Parent (Split-Path -Parent $root))   # repo root

$iscc = 'W:\localhost\tools\InnoSetup6\ISCC.exe'
if (-not (Test-Path $iscc)) {
    $iscc = (Get-Command iscc -ErrorAction SilentlyContinue).Source
}
if (-not $iscc) { throw 'ISCC.exe not found, install Inno Setup 6 first' }

& $iscc "$root\setup.iss"
if ($LASTEXITCODE -ne 0) { throw 'ISCC compile failed' }
Write-Host "Installer ready: $root\output\" -ForegroundColor Green
