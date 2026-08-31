# 一键出安装包:先构建 release\, 再调 Inno Setup 编译 installer\setup.iss
# 用法: powershell -ExecutionPolicy Bypass -File installer\make.ps1
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location (Split-Path -Parent $root)   # 仓库根

powershell -ExecutionPolicy Bypass -File "$root\..\build.ps1"
if ($LASTEXITCODE -ne 0) { throw 'build.ps1 失败' }

$iscc = 'W:\localhost\tools\InnoSetup6\ISCC.exe'
if (-not (Test-Path $iscc)) {
    $iscc = (Get-Command iscc -ErrorAction SilentlyContinue).Source
}
if (-not $iscc) { throw '找不到 ISCC.exe,请先安装 Inno Setup 6(见 README)' }

& $iscc "$root\setup.iss"
if ($LASTEXITCODE -ne 0) { throw 'ISCC 编译失败' }
Write-Host "安装包已产出: $root\output\" -ForegroundColor Green
