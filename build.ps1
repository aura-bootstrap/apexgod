# 一键发布构建:Go 引擎 + Flutter 桌面壳 → release\ 单目录包
# 用法: powershell -ExecutionPolicy Bypass -File build.ps1
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $root

$env:PATH = "W:\tools\goroot\bin;W:\tools\flutter\bin;$env:PATH"

Write-Host '== 1/3 构建 Go 引擎 ==' -ForegroundColor Cyan
# Go 模块在 backend\ 下(仓库四目录:backend/frontend/installer/designs),须进模块目录构建
Set-Location backend
go build -trimpath -ldflags='-s -w -H=windowsgui' -o "$root\release\fengshen-engine.exe" .\cmd\fengshen-engine
if ($LASTEXITCODE -ne 0) { throw 'go build 失败' }
Set-Location $root

Write-Host '== 2/3 构建 Flutter 壳 ==' -ForegroundColor Cyan
Set-Location frontend
flutter build windows --release
if ($LASTEXITCODE -ne 0) { throw 'flutter build 失败' }
Set-Location $root

Write-Host '== 3/3 组装发布目录 ==' -ForegroundColor Cyan
Copy-Item -Recurse -Force frontend\build\windows\x64\runner\Release\* release\
# Flutter 产物主 exe 名与工程名一致(fengshen_ui.exe),统一改名;
# 先删旧的 fengshen-slicer-ui.exe,避免重名残留导致选错文件
$flutterExe = 'release\fengshen_ui.exe'
if (Test-Path $flutterExe) {
    Remove-Item -Force release\fengshen-slicer-ui.exe -ErrorAction SilentlyContinue
    Rename-Item $flutterExe 'fengshen-slicer-ui.exe'
}
New-Item -ItemType Directory -Force release\bin | Out-Null

Write-Host "完成: $root\release" -ForegroundColor Green
Write-Host '  fengshen-slicer-ui.exe  <- 双击启动(自动拉起引擎)'
Write-Host '  fengshen-engine.exe     <- 引擎(可独立 -headless 调试)'
Write-Host '  bin\                    <- 放入 ffmpeg.exe / ffprobe.exe(或界面内下载)'
