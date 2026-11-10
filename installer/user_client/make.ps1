# Compile the Inno installer for user_client from release\user_client\ (assemble the release folder first).
param(
  [string]$ReleaseDir = 'release\user_client',
  [string]$OutputDir = 'installer\user_client\output'
)
$ErrorActionPreference = 'Stop'
$repo = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)   # installer\user_client → 仓根
if (-not [IO.Path]::IsPathRooted($ReleaseDir)) { $ReleaseDir = Join-Path $repo $ReleaseDir }
if (-not [IO.Path]::IsPathRooted($OutputDir)) { $OutputDir = Join-Path $repo $OutputDir }

# 清场(app.lock/config.json/cardkey.json/device_identity.json/license.json/*.db*
# 与 logs\ workspace\ output\ v3-data\)、字体预植、ISCC 定位与分卷断言全部收敛在
# components\installer_packaging.ps1,由 build_installer.ps1 统一驱动;
# 需要 -ResourceCenterPart/-Version/-Build 时直接调 components\build_installer.ps1。
& (Join-Path $PSScriptRoot '..\components\build_installer.ps1') `
  -Channel user -ReleaseDir $ReleaseDir -OutputDir $OutputDir
