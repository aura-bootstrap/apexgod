# Compile the Inno installer for dev_client from release\dev_client\ (assemble the release folder first).
param(
  [string]$ReleaseDir = 'release\dev_client',
  [string]$OutputDir = 'installer\dev_client\output'
)
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $MyInvocation.MyCommand.Path   # installer\dev_client
Set-Location (Split-Path -Parent (Split-Path -Parent $root))   # repo root

# 预植字体:仓根 fonts\ → release\dev_client\fonts\(引擎 resolveFont 读 exeDir/fonts)。
# 缺字体只告警不阻断:先跑 installer\fetch_fonts.ps1 补齐(清单 fonts\manifest.json)。
$rel = $ReleaseDir
$dstFonts = Join-Path $rel 'fonts'
$fontFiles = Get-ChildItem 'fonts' -File -ErrorAction SilentlyContinue |
  Where-Object { $_.Extension -in '.ttf', '.otf', '.ttc' }
if ($fontFiles) {
  New-Item -ItemType Directory -Force $dstFonts | Out-Null
  Get-ChildItem $dstFonts -File -ErrorAction SilentlyContinue |
    Where-Object { $_.Extension -in '.ttf', '.otf', '.ttc' } |
    ForEach-Object { Remove-Item $_.FullName -Force }
  foreach ($f in $fontFiles) { Copy-Item $f.FullName $dstFonts -Force }
  Write-Host "fonts: $($fontFiles.Count) 款 -> $dstFonts" -ForegroundColor Green
} else {
  Write-Host "WARN: fonts\ 无字体,安装包将不含预植字体(跑 installer\fetch_fonts.ps1)" -ForegroundColor Yellow
}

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
