# Installs the repository assets/ tree to a machine-wide root and writes the
# manifest the clients read at runtime. Mirrors setup of ~/.fengshen/model_manifest.json.
#
# Usage: powershell -File installer\setup_assets_root.ps1 [-Root W:\assets_root] [-Manifest <path>]
[CmdletBinding()]
param(
  [string]$Source = '',
  [string]$Root = 'W:\assets_root',
  [string]$Manifest = '',
  [switch]$NoClean
)

$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)

$repo = Split-Path -Parent $PSScriptRoot
if ([string]::IsNullOrEmpty($Source)) { $Source = Join-Path $repo 'assets' }
if ([string]::IsNullOrEmpty($Manifest)) { $Manifest = Join-Path $env:USERPROFILE '.fengshen\assets_manifest.json' }
$Source = [IO.Path]::GetFullPath($Source)
$Root = [IO.Path]::GetFullPath($Root)
$Manifest = [IO.Path]::GetFullPath($Manifest)

$categories = @('voices', 'fonts', 'template_fusion_metadata', 'template_fusion_assets', 'runtime_bins')
New-Item -ItemType Directory -Force -Path $Root, (Split-Path -Parent $Manifest) | Out-Null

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
[IO.File]::WriteAllText($Manifest, (ConvertTo-Json -InputObject $document -Depth 5), (New-Object System.Text.UTF8Encoding($false)))
Write-Output "MANIFEST $Manifest entries=$($entries.Count) root=$Root"
Write-Output 'ASSETS_INSTALL_OK'