[CmdletBinding()]
param(
  [string]$Source = '',
  [string]$Root = '',
  [string]$Manifest = '',
  [string]$CenterExe = '',
  [ValidateSet('user', 'dev', 'admin')][string]$Channel = 'user',
  [switch]$NoClean
)

$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)

$repo = Split-Path -Parent $PSScriptRoot
. (Join-Path $PSScriptRoot 'components\manifest_roots.ps1')
if ([string]::IsNullOrEmpty($Source)) { $Source = Join-Path $repo 'assets' }
$Source = [IO.Path]::GetFullPath($Source)
if ([string]::IsNullOrWhiteSpace($Root)) {
  $Root = Get-FengshenManifestRoot -Manifest $Manifest
  if ([string]::IsNullOrWhiteSpace($Root)) {
    throw 'No assets_manifest.json found under ~/.fengshen/slicer; specify -Root for the first install.'
  }
}
$Root = [IO.Path]::GetFullPath($Root)
if ([string]::IsNullOrEmpty($Manifest)) {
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
      $manifests += [pscustomobject]@{
        Path = Join-Path $configRoot 'assets_manifest.json'
        Channel = [string]$channelByClient[$dir]
      }
    }
  }
  if ($manifests.Count -eq 0) {
    if (-not [string]::IsNullOrEmpty($env:FENGSHEN_DATA_DIR)) {
      $manifests = @([pscustomobject]@{ Path = (Join-Path $env:FENGSHEN_DATA_DIR 'assets_manifest.json'); Channel = $Channel })
    } else {
      $manifests = @([pscustomobject]@{ Path = (Join-Path $env:USERPROFILE '.fengshen\slicer\user\assets_manifest.json'); Channel = 'user' })
    }
  }
} else {
  $manifests = @([pscustomobject]@{ Path = [IO.Path]::GetFullPath($Manifest); Channel = $Channel })
}

# Logical IDs stay stable while physical paths may be nested. runtime_bins only
# owns the ffmpeg child here; model-center and its components are never cleaned.
$categories = @(
  [pscustomobject]@{ id = 'voices'; relative = 'voices' },
  [pscustomobject]@{ id = 'fonts'; relative = 'fonts' },
  [pscustomobject]@{ id = 'template_fusion_metadata'; relative = 'templates\template_fusion_metadata' },
  [pscustomobject]@{ id = 'template_fusion_assets'; relative = 'templates\template_fusion_assets' },
  [pscustomobject]@{ id = 'runtime_bins'; relative = 'runtime_bins\ffmpeg' }
)
New-Item -ItemType Directory -Force -Path $Root | Out-Null

foreach ($category in $categories) {
  $sourceDir = Join-Path $Source $category.relative
  if (-not (Test-Path -LiteralPath $sourceDir -PathType Container)) {
    throw "Missing assets category: $sourceDir"
  }
  $targetDir = Join-Path $Root $category.relative
  if (-not $NoClean -and (Test-Path -LiteralPath $targetDir)) {
    Remove-Item -LiteralPath $targetDir -Recurse -Force
  }
  New-Item -ItemType Directory -Force -Path $targetDir | Out-Null
  Copy-Item -Path (Join-Path $sourceDir '*') -Destination $targetDir -Recurse -Force
  $count = @(Get-ChildItem -LiteralPath $targetDir -Recurse -File -Force | Where-Object { -not $_.Name.StartsWith('.') }).Count
  Write-Output ("{0}: {1} file(s)" -f $category.id, $count)
}

if ([string]::IsNullOrWhiteSpace($CenterExe)) {
  $CenterExe = Join-Path $Root 'runtime_bins\model-center\fengshen-model-center.exe'
}
$CenterExe = [IO.Path]::GetFullPath($CenterExe)
if (-not (Test-Path -LiteralPath $CenterExe -PathType Leaf)) {
  throw "Model center executable is required to generate the unified manifest: $CenterExe"
}

$previousOverride = $env:FENGSHEN_ASSETS_MANIFEST
try {
  foreach ($item in $manifests) {
    $manifestPath = [IO.Path]::GetFullPath([string]$item.Path)
    $stateDir = Split-Path -Parent $manifestPath
    New-Item -ItemType Directory -Force -Path $stateDir | Out-Null
    $env:FENGSHEN_ASSETS_MANIFEST = $manifestPath
    & $CenterExe --write-assets-manifest $Root --state-dir $stateDir --channel $item.Channel
    if ($LASTEXITCODE -ne 0) { throw "Unified assets manifest generation failed with exit code $LASTEXITCODE" }
    $document = [IO.File]::ReadAllText($manifestPath, [Text.Encoding]::UTF8) | ConvertFrom-Json
    if ([int]$document.schema -ne 1 -or [string]$document.root -cne $Root) {
      throw "Generated assets manifest identity mismatch: $manifestPath"
    }
    Write-Output "MANIFEST $manifestPath entries=$(@($document.entries).Count) root=$Root"
  }
} finally {
  $env:FENGSHEN_ASSETS_MANIFEST = $previousOverride
}
Write-Output 'ASSETS_INSTALL_OK'
