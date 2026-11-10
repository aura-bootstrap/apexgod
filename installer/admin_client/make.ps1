# Compile the Inno installer for admin_client from release\admin_client\windows\ (assemble the release folder first).
param(
  [string]$ReleaseDir = 'release\admin_client\windows',
  [string]$OutputDir = 'installer\admin_client\output'
)
$ErrorActionPreference = 'Stop'
$repo = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)   # installer\admin_client → 仓根
if (-not [IO.Path]::IsPathRooted($ReleaseDir)) { $ReleaseDir = Join-Path $repo $ReleaseDir }
if (-not [IO.Path]::IsPathRooted($OutputDir)) { $OutputDir = Join-Path $repo $OutputDir }

# 清场与 ISCC 定位、单 exe(无分卷)断言收敛在 components\installer_packaging.ps1,
# 由 build_installer.ps1 统一驱动。管理版不引用资源中心,因此不预植字体。
& (Join-Path $PSScriptRoot '..\components\build_installer.ps1') `
  -Channel admin -ReleaseDir $ReleaseDir -OutputDir $OutputDir
