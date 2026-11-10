# Compile the Inno installer for dev_client from release\dev_client\ (assemble the release folder first).
param(
  [string]$ReleaseDir = 'release\dev_client',
  [string]$OutputDir = 'installer\dev_client\output'
)
$ErrorActionPreference = 'Stop'
$repo = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)   # installer\dev_client → 仓根
if (-not [IO.Path]::IsPathRooted($ReleaseDir)) { $ReleaseDir = Join-Path $repo $ReleaseDir }
if (-not [IO.Path]::IsPathRooted($OutputDir)) { $OutputDir = Join-Path $repo $OutputDir }

# 清场、字体预植、ISCC 定位与分卷断言收敛在 components\installer_packaging.ps1,
# 由 build_installer.ps1 统一驱动;需要 -ResourceCenterPart/-Version/-Build 时直接调它。
& (Join-Path $PSScriptRoot '..\components\build_installer.ps1') `
  -Channel dev -ReleaseDir $ReleaseDir -OutputDir $OutputDir
