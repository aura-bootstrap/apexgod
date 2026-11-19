# Model center component build (center binary + shim + component library).
#
# The center's official build.ps1 owns compilation and its own test/vet gates;
# this script only pins its source commit, collects the delivered tree and adds
# the three native components carried by the committed per-file sha256 lock.
# Nothing here recompiles a native binary: a lock mismatch fails the build.
#
# Stage layout mirrors the installed runtime layout exactly: the payload under
# assets/runtime_bins/model-center/ is what centerproc.ResolveBin walks into
# (bin -> installRoot two levels up -> model-center/components below it).
[CmdletBinding()]
param(
  [Parameter(Mandatory = $true)][ValidateSet('user', 'dev')][string]$Channel,
  [Parameter(Mandatory = $true)][string]$Output,
  [string]$Version = '3.13.3',
  [string]$CenterRepo = 'W:\github.com\aura-bootstrap\fengshen_model_center',
  [string]$CenterCommit = 'e9ec569c0aa62195cc0c04bd887553ba8fe416cd',
  [string]$NativeComponentsRoot = ''
)

$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)

$repo = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\..'))
. (Join-Path $PSScriptRoot 'component_matrix.ps1')
. (Join-Path $PSScriptRoot 'component_manifest.ps1')
. (Join-Path $PSScriptRoot 'manifest_roots.ps1')

$outputRoot = $null
try {
  $outputRoot = New-ComponentOutput -Root $repo -Output $Output

  Assert-ChannelSupportsComponents -Channel $Channel -Components @('model_center')
  $sourceCommit = Get-ComponentSourceCommit -Root $repo
  if ([string]::IsNullOrWhiteSpace($NativeComponentsRoot)) {
    $assetsRoot = Get-FengshenManifestRoot -Kind assets
    if ([string]::IsNullOrWhiteSpace($assetsRoot)) {
      throw 'No assets_manifest.json found under ~/.fengshen/slicer; specify -NativeComponentsRoot.'
    }
    $NativeComponentsRoot = Join-Path $assetsRoot 'runtime_bins\model-center\components'
  }
  if ($Version -notmatch '^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$') { throw "Invalid center version: $Version" }

  # --- Pin the center source tree -------------------------------------------
  $CenterRepo = [IO.Path]::GetFullPath($CenterRepo)
  if (-not (Test-Path -LiteralPath (Join-Path $CenterRepo 'external\model-center\build.ps1') -PathType Leaf)) {
    throw "Center repository is missing its official build script: $CenterRepo"
  }
  $centerHead = Get-ComponentSourceCommit -Root $CenterRepo
  if ($centerHead -cne $CenterCommit) {
    throw "Center repository HEAD $centerHead does not match the pinned commit $CenterCommit."
  }
  $dirty = @(& git -C $CenterRepo status --porcelain)
  if ($LASTEXITCODE -ne 0) { throw 'git status failed in the center repository.' }
  if ($dirty.Count -gt 0) { throw "Center repository has uncommitted changes; release evidence requires a clean tree." }

  # --- Official center build (its own test/vet gates run inside) -------------
  # The official gate only accepts outputs under <center>/build or outside the
  # repo, and its relative-path probe misjudges cross-drive paths (TEMP on C:
  # vs the center repo on W:), so build inside the center's ignored build/.
  $officialOut = Join-Path $CenterRepo ('build\slicer-' + $Channel + '-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
  $officialScript = Join-Path $CenterRepo 'external\model-center\build.ps1'
  Write-Output "Running official center build: $officialScript -> $officialOut"
  Invoke-NativeComponent -FilePath 'powershell.exe' -WorkingDirectory $CenterRepo -Arguments @(
    '-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $officialScript,
    '-Output', $officialOut, '-Version', $Version
  ) -Transcript (Join-Path $outputRoot 'official-build.log')

  $resultsPath = Join-Path $officialOut 'build-results.json'
  if (-not (Test-Path -LiteralPath $resultsPath -PathType Leaf)) { throw "Official build produced no build-results.json: $resultsPath" }
  # PS 5.1 ConvertFrom-Json emits a JSON array as ONE pipeline object, so
  # @(ConvertFrom-Json ...) nests it. Assign first, then @() enumerates.
  $parsedResults = ConvertFrom-Json -InputObject (Get-Content -LiteralPath $resultsPath -Raw)
  $officialResults = @($parsedResults)
  foreach ($id in @('model-center', 'haar-consumer')) {
    $entry = @($officialResults | Where-Object { $_.component_id -ceq $id })
    if ($entry.Count -ne 1 -or [string]$entry[0].build -cne 'built' -or [string]$entry[0].startup_test -cne 'passed') {
      throw "Official build result for '$id' is not built/passed."
    }
  }
  foreach ($id in @('whisper-batch', 'whisper-stream', 'llama-runtime')) {
    $entry = @($officialResults | Where-Object { $_.component_id -ceq $id })
    if ($entry.Count -ne 1 -or [string]$entry[0].build -cne 'pending_build') {
      throw "Native component '$id' must stay pending_build in the official run; it is carried by the committed lock."
    }
  }

  # --- Stage the delivered center tree ---------------------------------------
  $partRoot = Join-Path $outputRoot 'model-center'
  $payload = Join-Path $partRoot 'assets\runtime_bins\model-center'
  New-Item -ItemType Directory -Path $payload -Force | Out-Null
  $delivered = Join-Path $officialOut 'model-center'
  foreach ($name in @('fengshen-model-center.exe', 'fengshen-shim.exe', 'delivery.json')) {
    if (-not (Test-Path -LiteralPath (Join-Path $delivered $name) -PathType Leaf)) {
      throw "Official delivery is missing $name under $delivered"
    }
  }
  # Copy the delivery CONTENTS into the pre-created payload dir: PS 5.1
  # Copy-Item refuses to merge a directory into an existing same-named child.
  Copy-Item -Path (Join-Path $delivered '*') -Destination $payload -Recurse -Force
  foreach ($id in @('model-center', 'haar-consumer')) {
    $componentDir = Join-Path $payload ('components\' + $id + '\' + $Version)
    $manifestPath = Join-Path $componentDir 'manifest.json'
    if (-not (Test-Path -LiteralPath $manifestPath -PathType Leaf)) { throw "Staged component is missing manifest.json: $componentDir" }
    $m = Get-Content -LiteralPath $manifestPath -Raw | ConvertFrom-Json
    if ([string]$m.component_id -cne $id -or [string]$m.version -cne $Version) {
      throw "Staged component identity mismatch in $componentDir"
    }
  }
  $centerExeSha = Get-ComponentSha256 -Path (Join-Path $payload 'fengshen-model-center.exe')
  $shimSha = Get-ComponentSha256 -Path (Join-Path $payload 'fengshen-shim.exe')
  $deliverySha = Get-ComponentSha256 -Path (Join-Path $payload 'delivery.json')
  Write-Output "  [center] staged exe/shim/delivery + model-center/haar-consumer $Version"

  # --- Native components: verify against the committed lock, then carry ------
  $lockPath = Join-Path $PSScriptRoot 'model_center_native_lock.json'
  if (-not (Test-Path -LiteralPath $lockPath -PathType Leaf)) { throw "Missing native lock: $lockPath" }
  $lockSha = Get-ComponentSha256 -Path $lockPath
  $lock = Get-Content -LiteralPath $lockPath -Raw | ConvertFrom-Json
  if ([int]$lock.schema -ne 1) { throw "Unsupported native lock schema: $($lock.schema)" }
  $nativeSummary = @()
  foreach ($component in @($lock.components)) {
    $id = [string]$component.id
    $version = [string]$component.version
    $srcDir = Join-Path (Join-Path $NativeComponentsRoot $id) $version
    if (-not (Test-Path -LiteralPath $srcDir -PathType Container)) {
      throw "Locked native component source is missing: $srcDir"
    }
    $locked = @{}
    foreach ($record in @($component.files)) {
      Assert-Sha256Hex -Value ([string]$record.sha256) -Label "native lock $id/$version '$($record.path)' sha256"
      $locked[[string]$record.path] = $record
    }
    $actual = @(Get-ChildItem -LiteralPath $srcDir -Recurse -File -Force)
    if ($actual.Count -ne $locked.Count) {
      throw "Native component $id/$version has $($actual.Count) file(s) but the lock pins $($locked.Count)."
    }
    foreach ($file in $actual) {
      if ($file.LinkType) { throw "Symlink in native component source: $($file.FullName)" }
      $rel = $file.FullName.Substring($srcDir.Length + 1).Replace('\', '/')
      if (-not $locked.ContainsKey($rel)) { throw "Unpinned file in native component $id/${version}: $rel" }
      $record = $locked[$rel]
      $sha = Get-ComponentSha256 -Path $file.FullName
      if ($sha -cne [string]$record.sha256) {
        throw "Native lock digest mismatch for $id/${version}:$rel expected $($record.sha256), found $sha."
      }
      if ([long]$file.Length -ne [long]$record.bytes) {
        throw "Native lock size mismatch for $id/${version}:$rel expected $($record.bytes), found $($file.Length)."
      }
    }
    $destParent = Join-Path $payload ('components\' + $id)
    New-Item -ItemType Directory -Path $destParent -Force | Out-Null
    Copy-Item -LiteralPath $srcDir -Destination $destParent -Recurse
    $nativeSummary += [pscustomobject]@{ id = $id; version = $version; file_count = $actual.Count }
    Write-Output "  [native:$id] carried $version ($($actual.Count) file(s), lock-verified)"
  }

  # --- Manifest ---------------------------------------------------------------
  $artifactPaths = @()
  foreach ($file in @(Get-ChildItem -LiteralPath $partRoot -Recurse -File -Force | Sort-Object FullName)) {
    $artifactPaths += Get-RelativeComponentPath -Base $outputRoot -Target $file.FullName
  }
  $extra = [pscustomobject]@{
    center_repo = $CenterRepo
    center_commit = $centerHead
    center_version = $Version
    center_exe_sha256 = $centerExeSha
    shim_sha256 = $shimSha
    delivery_sha256 = $deliverySha
    native_lock_sha256 = $lockSha
    native_components = @($nativeSummary)
    official_results = @($officialResults | ForEach-Object {
      [pscustomobject]@{ component_id = [string]$_.component_id; build = [string]$_.build; startup_test = [string]$_.startup_test }
    })
  }
  $manifest = New-ComponentManifest -Component 'model_center' -Channel $Channel -Version $Version -SourceCommit $sourceCommit `
    -PartRoot $outputRoot -PartDir 'model-center' -ArtifactPaths $artifactPaths -Extra $extra
  Write-ComponentManifest -Output $outputRoot -Manifest $manifest | Out-Null

  Write-Output "Model center part ready: $partRoot"
  Write-Output "  artifacts=$($artifactPaths.Count) center=$centerHead delivery=$deliverySha"
  Write-Output "  manifest=$(Get-ComponentManifestPath -Output $outputRoot)"
  Write-Output 'BUILD_MODEL_CENTER_OK'
} catch {
  if ($null -ne $outputRoot) { Write-ComponentFailure -Output $outputRoot -Reason $_.Exception.Message -Component 'model_center' }
  throw
}