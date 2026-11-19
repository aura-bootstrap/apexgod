# Installs the repository assets/ tree to a machine-wide root and writes the
# manifest into each installed client's user-dir config root (~/.fengshen/slicer/<channel>,
# matching the engine's dataroot.ConfigRoot), or to the single -Manifest override for sandboxes.
#
# Usage: powershell -File installer\setup_assets_root.ps1 [-Root <path>] [-Manifest <path>]
# Without -Root, the target is read from the existing user-dir assets manifest.
[CmdletBinding()]
param(
  [string]$Source = '',
  [string]$Root = '',
  [string]$Manifest = '',
  [switch]$NoClean
)

$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)

$repo = Split-Path -Parent $PSScriptRoot
. (Join-Path $PSScriptRoot 'components\manifest_roots.ps1')
if ([string]::IsNullOrEmpty($Source)) { $Source = Join-Path $repo 'assets' }
$Source = [IO.Path]::GetFullPath($Source)
if ([string]::IsNullOrWhiteSpace($Root)) {
  $Root = Get-FengshenManifestRoot -Kind assets -Manifest $Manifest
  if ([string]::IsNullOrWhiteSpace($Root)) {
    throw 'No assets_manifest.json found under ~/.fengshen/slicer; specify -Root for the first install.'
  }
}
$Root = [IO.Path]::GetFullPath($Root)
if ([string]::IsNullOrEmpty($Manifest)) {
  # The asset index is config: write it to the user-dir config root ~/.fengshen/slicer/<channel>
  # (matching the engine's dataroot.ConfigRoot), not beside the engine exe.
  $channelByClient = [ordered]@{
    'FengshenSlicerUser'     = 'user'
    'FengshenSlicerV3'       = 'user'
    'FengShenSlicerDev'      = 'dev'
    'FengshenSlicerInternal' = 'dev'
    'FengShenSlicerAdmin'    = 'admin'
    'FengshenCardAdmin'      = 'admin'
  }
  $manifests = @()
  foreach ($dir in $channelByClient.Keys) {
    $client = Join-Path $env:LOCALAPPDATA "Programs\$dir"
    if (Test-Path -LiteralPath $client -PathType Container) {
      $configRoot = Join-Path $env:USERPROFILE ".fengshen\slicer\$($channelByClient[$dir])"
      $manifests += Join-Path $configRoot 'assets_manifest.json'
    }
  }
  if ($manifests.Count -eq 0) {
    if (-not [string]::IsNullOrEmpty($env:FENGSHEN_DATA_DIR)) {
      $manifests = @(Join-Path $env:FENGSHEN_DATA_DIR 'assets_manifest.json')
    } else {
      $manifests = @(Join-Path $env:USERPROFILE '.fengshen\slicer\user\assets_manifest.json')
    }
  }
} else {
  $manifests = @([IO.Path]::GetFullPath($Manifest))
}

$categories = @('voices', 'fonts', 'template_fusion_metadata', 'template_fusion_assets', 'runtime_bins')
New-Item -ItemType Directory -Force -Path $Root | Out-Null

$entries = @()
foreach ($category in $categories) {
  $sourceDir = Join-Path $Source $category
  if (-not (Test-Path -LiteralPath $sourceDir -PathType Container)) {
    throw "Missing assets category: $sourceDir"
  }
  $targetDir = Join-Path $Root $category
  if (-not $NoClean -and (Test-Path -LiteralPath $targetDir)) {
    Remove-Item -LiteralPath $targetDir -Recurse -Force
  }
  New-Item -ItemType Directory -Force -Path $targetDir | Out-Null
  Copy-Item -Path (Join-Path $sourceDir '*') -Destination $targetDir -Recurse -Force
  foreach ($file in Get-ChildItem -LiteralPath $targetDir -Recurse -File -Force | Sort-Object FullName) {
    if ($file.Name.StartsWith('.')) { continue }
    $entries += [ordered]@{
      asset_id = $category
      role     = 'asset'
      path     = $file.FullName
      bytes    = $file.Length
    }
  }
  Write-Output ("{0}: {1} file(s)" -f $category, @($entries | Where-Object { $_.asset_id -eq $category }).Count)
}

$document = [ordered]@{
  schema       = 1
  generated_at = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
  root         = $Root
  entries      = @($entries)
}
$json = ConvertTo-Json -InputObject $document -Depth 5
foreach ($m in $manifests) {
  New-Item -ItemType Directory -Force -Path (Split-Path -Parent $m) | Out-Null
  [IO.File]::WriteAllText($m, $json, (New-Object System.Text.UTF8Encoding($false)))
  Write-Output "MANIFEST $m entries=$($entries.Count) root=$Root"
}
Write-Output 'ASSETS_INSTALL_OK'