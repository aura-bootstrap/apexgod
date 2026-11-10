# UI layer component build (Flutter).
#
# Lightweight by design: incremental by default, no resource copying, no
# installer work. Produces <Output>/ui/ plus component-manifest.json.
#
# Never touches a running `flutter run` / `flutter attach` session.
[CmdletBinding()]
param(
  [Parameter(Mandatory = $true)][ValidateSet('user', 'dev', 'admin')][string]$Channel,
  [Parameter(Mandatory = $true)][string]$Version,
  [Parameter(Mandatory = $true)][int]$Build,
  [Parameter(Mandatory = $true)][string]$Output,
  [switch]$Clean,
  # Only meaningful together with -Clean: an incremental Flutter build leaves
  # data/app.so untouched when no Dart source changed, so its mtime proves
  # nothing. The release path passes both; the fast iteration path passes
  # neither.
  [switch]$RequireFresh
)

$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)

$repo = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\..'))
. (Join-Path $PSScriptRoot 'component_matrix.ps1')
. (Join-Path $PSScriptRoot 'component_manifest.ps1')

if ($RequireFresh -and -not $Clean) {
  throw '-RequireFresh needs -Clean for the UI component: an incremental Flutter build does not rewrite data/app.so when no Dart source changed.'
}

$started = [DateTime]::UtcNow
$outputRoot = $null
try {
  $outputRoot = New-ComponentOutput -Root $repo -Output $Output
  $transcript = Join-Path $outputRoot 'build-transcript.log'

  $definition = Get-ChannelDefinition -Root $repo -Channel $Channel
  Assert-ChannelSupportsComponents -Channel $Channel -Components @('ui')
  $sourceCommit = Get-ComponentSourceCommit -Root $repo

  if (-not (Test-Path -LiteralPath $definition.FrontendDir -PathType Container)) {
    throw "Missing UI source directory: $($definition.FrontendDir)"
  }

  # The UI part never embeds fusion templates: the resource-center
  # template_fusion_assets group is the single source for them.
  $env:FENGSHEN_FUSION_RESOURCE_DIR = 'none'
  $fusionMode = 'slim'

  if ($Clean) {
    Invoke-NativeComponent -FilePath 'flutter' -WorkingDirectory $definition.FrontendDir -Arguments @('clean') -Transcript $transcript
  }
  Invoke-NativeComponent -FilePath 'flutter' -WorkingDirectory $definition.FrontendDir -Arguments @(
    'build', 'windows', '--release', '--build-name', $Version, '--build-number', [string]$Build
  ) -Transcript $transcript

  $runnerDir = $definition.FlutterReleaseDir
  $sourceUi = Join-Path $runnerDir $definition.SourceUiName
  $sourceAppSo = Join-Path $runnerDir 'data/app.so'
  if (-not (Test-Path -LiteralPath $sourceUi -PathType Leaf)) { throw "Missing Flutter runner executable: $sourceUi" }
  if (-not (Test-Path -LiteralPath $sourceAppSo -PathType Leaf)) { throw "Missing Flutter AOT library: $sourceAppSo" }
  if ($RequireFresh) {
    Assert-ComponentFreshFile -Path $sourceUi -NotBefore $started
    Assert-ComponentFreshFile -Path $sourceAppSo -NotBefore $started
  }
  Assert-ComponentWindowsVersion -Path $sourceUi -Expected "$Version+$Build" | Out-Null

  $partRoot = Join-Path $outputRoot 'ui'
  New-Item -ItemType Directory -Path $partRoot -Force | Out-Null
  Copy-Item -LiteralPath $sourceUi -Destination (Join-Path $partRoot $definition.DeployedUiName)

  $dlls = @(Get-ChildItem -LiteralPath $runnerDir -Filter '*.dll' -File)
  if ($dlls.Count -eq 0 -or -not (Test-Path -LiteralPath (Join-Path $runnerDir 'flutter_windows.dll') -PathType Leaf)) {
    throw "Incomplete Flutter Windows runner in $runnerDir."
  }
  foreach ($dll in $dlls) { Copy-Item -LiteralPath $dll.FullName -Destination $partRoot }

  $nativeAssets = Join-Path $runnerDir 'native_assets.json'
  $hasNativeAssets = Test-Path -LiteralPath $nativeAssets -PathType Leaf
  if ($hasNativeAssets) { Copy-Item -LiteralPath $nativeAssets -Destination $partRoot }

  Copy-Item -LiteralPath (Join-Path $runnerDir 'data') -Destination $partRoot -Recurse

  $deployedAppSo = Join-Path $partRoot 'data/app.so'
  $sourceHash = Get-ComponentSha256 -Path $sourceAppSo
  $deployedHash = Get-ComponentSha256 -Path $deployedAppSo
  if ($sourceHash -cne $deployedHash) {
    throw "data/app.so copy hash mismatch for ${Channel}: source $sourceHash, deployed $deployedHash."
  }

  $artifactPaths = @("ui/$($definition.DeployedUiName)", 'ui/data/app.so')
  foreach ($dll in $dlls) { $artifactPaths += "ui/$($dll.Name)" }
  if ($hasNativeAssets) { $artifactPaths += 'ui/native_assets.json' }
  $icudtl = Join-Path $partRoot 'data/icudtl.dat'
  if (Test-Path -LiteralPath $icudtl -PathType Leaf) { $artifactPaths += 'ui/data/icudtl.dat' }

  $allFiles = @(Get-ChildItem -LiteralPath $partRoot -Recurse -File -Force)
  $appSoItem = Get-Item -LiteralPath $deployedAppSo
  $fusionPng = @(Get-ChildItem -LiteralPath (Join-Path $partRoot 'data/template_fusion') -Recurse -Filter '*.png' -File -Force -ErrorAction SilentlyContinue)

  $extra = [pscustomobject]@{
    deployed_ui_name = $definition.DeployedUiName
    source_ui_name = $definition.SourceUiName
    app_so_sha256 = $deployedHash
    app_so_bytes = $appSoItem.Length
    app_so_modified_utc = $appSoItem.LastWriteTimeUtc.ToString('o')
    file_version = "$Version+$Build"
    incremental = (-not $Clean)
    require_fresh = [bool]$RequireFresh
    fusion_mode = $fusionMode
    fusion_png_count = $fusionPng.Count
    dll_count = $dlls.Count
    part_file_count = $allFiles.Count
  }

  $manifest = New-ComponentManifest -Component 'ui' -Channel $Channel -Version $Version -Build $Build `
    -SourceCommit $sourceCommit -PartRoot $outputRoot -PartDir 'ui' -ArtifactPaths $artifactPaths -Extra $extra
  Write-ComponentManifest -Output $outputRoot -Manifest $manifest | Out-Null

  Write-Output "UI part ready: $partRoot"
  Write-Output "  app.so sha256=$deployedHash bytes=$($appSoItem.Length) modified=$($extra.app_so_modified_utc)"
  Write-Output "  fusion_mode=$fusionMode png=$($fusionPng.Count) files=$($allFiles.Count) dlls=$($dlls.Count)"
  Write-Output "  manifest=$(Get-ComponentManifestPath -Output $outputRoot)"
  Write-Output 'BUILD_UI_OK'
} catch {
  if ($null -ne $outputRoot) { Write-ComponentFailure -Output $outputRoot -Reason $_.Exception.Message -Component 'ui' }
  throw
}
