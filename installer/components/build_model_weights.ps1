# Model weights component build (static weight files, no compilation).
#
# The weights root is the verified machine-wide model store. Every file is
# staged into the part and pinned by sha256 in the component manifest, so
# assembly re-hashes the full ~11GB before anything reaches the installer.
#
# The root-level manifest.json / manifest.json.bak are deliberately excluded:
# their new_path fields point at a deleted hub directory and would ship a dead
# index. The installed assets_manifest.json is generated at install time by
# write_install_manifests.ps1 from the unified assets tree instead.
[CmdletBinding()]
param(
  [Parameter(Mandatory = $true)][ValidateSet('user', 'dev')][string]$Channel,
  [Parameter(Mandatory = $true)][string]$Output,
  [string]$WeightsRoot = '',
  [string]$Version = ''
)

$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)

$repo = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\..'))
. (Join-Path $PSScriptRoot 'component_matrix.ps1')
. (Join-Path $PSScriptRoot 'component_manifest.ps1')
. (Join-Path $PSScriptRoot 'manifest_roots.ps1')

# The delivered model set is fixed; a drifted weights root fails the build
# instead of silently shipping a different model library.
$expectedModels = @('bigvgan', 'campplus', 'demucs', 'demucs-ft', 'haar', 'local-text', 'local-vision', 'pp-ocrv5-mobile', 'pp-ocrv5-server', 'seed-vc', 'seed-whisper', 'vsr-lama', 'vsr-propainter', 'vsr-sttn-auto', 'vsr-sttn-det', 'whisper-asr', 'whisper-vad')
$allowedRootFiles = @('manifest.json', 'manifest.json.bak')

$outputRoot = $null
try {
  $outputRoot = New-ComponentOutput -Root $repo -Output $Output

  Assert-ChannelSupportsComponents -Channel $Channel -Components @('model_weights')
  $sourceCommit = Get-ComponentSourceCommit -Root $repo
  if ([string]::IsNullOrWhiteSpace($WeightsRoot)) {
    $assetsRoot = Get-FengshenManifestRoot
    if ([string]::IsNullOrWhiteSpace($assetsRoot)) {
      throw 'No assets_manifest.json found under ~/.fengshen/slicer; specify -WeightsRoot.'
    }
    $WeightsRoot = Join-Path $assetsRoot 'models'
  }
  $WeightsRoot = [IO.Path]::GetFullPath($WeightsRoot)
  if (-not (Test-Path -LiteralPath $WeightsRoot -PathType Container)) { throw "Weights root does not exist: $WeightsRoot" }

  $rootDirs = @(Get-ChildItem -LiteralPath $WeightsRoot -Directory -Force | Sort-Object Name)
  $actualNames = @($rootDirs | ForEach-Object { $_.Name })
  $missing = @($expectedModels | Where-Object { $actualNames -cnotcontains $_ })
  $unexpected = @($actualNames | Where-Object { $expectedModels -cnotcontains $_ })
  if ($missing.Count -gt 0) { throw "Weights root is missing model directory(ies): $($missing -join ', ')" }
  if ($unexpected.Count -gt 0) { throw "Weights root has unexpected directory(ies): $($unexpected -join ', ')" }
  $excludedRootFiles = @()
  foreach ($file in @(Get-ChildItem -LiteralPath $WeightsRoot -File -Force)) {
    if ($allowedRootFiles -cnotcontains $file.Name) { throw "Unexpected root file in weights root: $($file.FullName)" }
    $excludedRootFiles += $file.Name
  }

  $partRoot = Join-Path $outputRoot 'model-weights'
  $payload = Join-Path $partRoot 'assets\models'
  New-Item -ItemType Directory -Path $payload -Force | Out-Null

  $artifactPaths = @()
  $modelSummary = @()
  $excludedInstallerTempFiles = @()
  $totalBytes = [long]0
  $totalCount = 0
  foreach ($dir in $rootDirs) {
    if ($dir.LinkType) { throw "Symlinked model directory: $($dir.FullName)" }
    $allFiles = @(Get-ChildItem -LiteralPath $dir.FullName -Recurse -File -Force | Sort-Object FullName)
    $files = @($allFiles | Where-Object { $_.Name -notlike 'is-*.tmp' })
    $excludedInstallerTempFiles += @($allFiles | Where-Object { $_.Name -like 'is-*.tmp' } | ForEach-Object {
      $dir.Name + '/' + $_.FullName.Substring($dir.FullName.Length + 1).Replace('\', '/')
    })
    if ($files.Count -eq 0) { throw "Model directory '$($dir.Name)' is empty: $($dir.FullName)" }
    $modelBytes = [long]0
    foreach ($file in $files) {
      if ($file.LinkType) { throw "Symlink in model weights: $($file.FullName)" }
      $rel = $file.FullName.Substring($dir.FullName.Length + 1)
      $target = Join-Path (Join-Path $payload $dir.Name) $rel
      $targetDir = Split-Path -Parent $target
      if (-not (Test-Path -LiteralPath $targetDir -PathType Container)) {
        New-Item -ItemType Directory -Path $targetDir -Force | Out-Null
      }
      Copy-Item -LiteralPath $file.FullName -Destination $target
      $bytes = (Get-Item -LiteralPath $target).Length
      if ($bytes -ne [long]$file.Length) { throw "Copy size mismatch for $($file.FullName)" }
      $artifactPaths += Get-RelativeComponentPath -Base $outputRoot -Target $target
      $modelBytes += $bytes
      $totalCount++
    }
    $totalBytes += $modelBytes
    $modelSummary += [pscustomobject]@{ id = $dir.Name; file_count = $files.Count; bytes = $modelBytes }
    Write-Output "  [$($dir.Name)] staged $($files.Count) file(s), $modelBytes bytes"
  }

  $extra = [pscustomobject]@{
    weights_root = $WeightsRoot
    excluded_root_files = @($excludedRootFiles)
    excluded_installer_temp_files = @($excludedInstallerTempFiles)
    models = @($modelSummary)
    total_file_count = $totalCount
    total_bytes = $totalBytes
  }
  $manifest = New-ComponentManifest -Component 'model_weights' -Channel $Channel -Version $Version -SourceCommit $sourceCommit `
    -PartRoot $outputRoot -PartDir 'model-weights' -ArtifactPaths $artifactPaths -Extra $extra
  Write-ComponentManifest -Output $outputRoot -Manifest $manifest | Out-Null

  Write-Output "Model weights part ready: $partRoot"
  Write-Output "  models=$($modelSummary.Count) files=$totalCount bytes=$totalBytes"
  Write-Output "  manifest=$(Get-ComponentManifestPath -Output $outputRoot)"
  Write-Output 'BUILD_MODEL_WEIGHTS_OK'
} catch {
  if ($null -ne $outputRoot) { Write-ComponentFailure -Output $outputRoot -Reason $_.Exception.Message -Component 'model_weights' }
  throw
}