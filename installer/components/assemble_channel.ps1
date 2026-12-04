# Channel assembly: verify component parts and compose the release layout.
#
# This stage never compiles anything. It re-hashes every declared artifact, checks
# that all parts came from the same commit, reconciles the template-fusion payload
# across the UI and resource-center parts, and writes assembly-manifest.json next
# to (not inside) the release directory so ISCC does not pack the receipt.
#
# Every check that can be answered from the manifests runs before the first byte
# is copied: a rejected assembly must fail in seconds, not after staging hundreds
# of megabytes of resources that then have to be thrown away.
#
# The release directory must be empty: assembly is evidence, and stale evidence
# must not survive a rebuild.
[CmdletBinding()]
param(
  [Parameter(Mandatory = $true)][ValidateSet('user', 'dev', 'admin')][string]$Channel,
  [Parameter(Mandatory = $true)][string]$ReleaseDir,
  # Each part is the -Output root handed to the matching build script, i.e. the
  # directory holding component-manifest.json.
  [Parameter(Mandatory = $true)][string]$UiPart,
  [Parameter(Mandatory = $true)][string]$EnginePart,
  [string]$ResourceCenterPart = '',
  [string]$DevServerPart = '',
  [string]$ModelCenterPart = '',
  [string]$ModelWeightsPart = '',
  [string]$Version = '',
  [int]$Build = 0,
  [string]$AssemblyManifest = ''
)

$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)

$repo = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\..'))
. (Join-Path $PSScriptRoot 'component_matrix.ps1')
. (Join-Path $PSScriptRoot 'component_manifest.ps1')

$started = [DateTime]::UtcNow

function Read-VerifiedPart {
  param(
    [Parameter(Mandatory = $true)][string]$Part,
    [Parameter(Mandatory = $true)][string]$ExpectedComponent,
    [Parameter(Mandatory = $true)][string[]]$ExpectedChannels,
    [Parameter(Mandatory = $true)][string]$HeadCommit
  )

  $manifest = Read-ComponentManifest -Path (Get-ComponentManifestPath -Output $Part)
  if ([string]$manifest.component -cne $ExpectedComponent) {
    throw "Part '$Part' holds component '$($manifest.component)'; expected '$ExpectedComponent'."
  }
  if ($ExpectedChannels -cnotcontains [string]$manifest.channel) {
    throw "Part '$($manifest.component)' has channel '$($manifest.channel)'; expected one of: $($ExpectedChannels -join ', ')."
  }
  $commit = Assert-ComponentSourceCommit -Manifest $manifest -Expected $HeadCommit
  $partRoot = Join-Path $Part ([string]$manifest.part_dir)
  if (-not (Test-Path -LiteralPath $partRoot -PathType Container)) {
    throw "Part '$($manifest.component)' payload directory is missing: $partRoot"
  }
  Assert-ComponentManifestArtifacts -Manifest $manifest -BaseRoot $Part
  return [pscustomobject]@{ Manifest = $manifest; Root = $partRoot; Output = $Part }
}

# Overlapping files are legal only when both sides agree byte for byte. The UI
# part always carries the template-fusion metadata (cmake installs it even in slim
# mode) and the resource center pins the same two files, so an identical digest
# means "already placed" while a different one means two components disagree.
function Copy-VerifiedFile {
  param(
    [Parameter(Mandatory = $true)][string]$Source,
    [Parameter(Mandatory = $true)][string]$Target,
    [string]$ExpectedSha256 = '',
    # A [ref] parameter cannot default to $null: the binder rejects the conversion
    # on every call site that does not count. Default to a throwaway counter.
    [ref]$Copied = [ref]0,
    [ref]$Skipped = [ref]0
  )

  if (-not [string]::IsNullOrEmpty($ExpectedSha256)) {
    $actual = Get-ComponentSha256 -Path $Source
    if ($actual -cne $ExpectedSha256.ToLowerInvariant()) {
      throw "Source digest mismatch for ${Source}: expected $ExpectedSha256, found $actual."
    }
  }
  if (Test-Path -LiteralPath $Target -PathType Leaf) {
    $existing = Get-ComponentSha256 -Path $Target
    $incoming = if ([string]::IsNullOrEmpty($ExpectedSha256)) { Get-ComponentSha256 -Path $Source } else { $ExpectedSha256.ToLowerInvariant() }
    if ($existing -cne $incoming) {
      throw "Conflicting file from two components: $Target (already $existing, incoming $incoming)."
    }
    if ($null -ne $Skipped) { $Skipped.Value = $Skipped.Value + 1 }
    return
  }
  $targetDir = Split-Path -Parent $Target
  if (-not (Test-Path -LiteralPath $targetDir -PathType Container)) {
    New-Item -ItemType Directory -Path $targetDir -Force | Out-Null
  }
  Copy-Item -LiteralPath $Source -Destination $Target
  if ($null -ne $Copied) { $Copied.Value = $Copied.Value + 1 }
}

# Fusion PNGs are the one resource group verified by count instead of digest, so
# the declared total is what the reconciliation compares before anything is copied.
function Get-DeclaredFusionFileCount {
  param([Parameter(Mandatory = $true)]$Manifest)

  $total = 0
  foreach ($group in @($Manifest.extra.groups)) {
    if (-not [bool]$group.fusion) { continue }
    if ([string]$group.status -cne 'referenced') { continue }
    foreach ($entry in @($group.entries)) { $total += [int]$entry.file_count }
  }
  return $total
}

# Artifact-driven placement for parts whose payload already mirrors the installed
# layout (model_center, model_weights). Every manifest artifact is copied to the
# release tree with its part_dir prefix stripped, digest-checked on the way.
function Copy-PartArtifacts {
  param(
    [Parameter(Mandatory = $true)]$Part,
    [Parameter(Mandatory = $true)][string]$ReleaseDir,
    [Parameter(Mandatory = $true)][ref]$Copied,
    [Parameter(Mandatory = $true)][ref]$Skipped
  )

  $prefix = ([string]$Part.Manifest.part_dir).TrimEnd('/\') + '/'
  foreach ($artifact in @($Part.Manifest.artifacts)) {
    $relative = ([string]$artifact.path) -replace '\\', '/'
    if (-not $relative.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase)) {
      throw "Artifact '$relative' does not start with part_dir prefix '$prefix'."
    }
    $targetRel = $relative.Substring($prefix.Length)
    if ([string]::IsNullOrEmpty($targetRel)) { throw "Artifact '$relative' has no payload-relative remainder." }
    Copy-VerifiedFile -Source (Join-Path $Part.Output ([string]$artifact.path)) `
      -Target (Join-Path $ReleaseDir ($targetRel -replace '/', '\')) `
      -ExpectedSha256 ([string]$artifact.sha256) -Copied $Copied -Skipped $Skipped
  }
}

$outputRoot = $null
try {
  $definition = Get-ChannelDefinition -Root $repo -Channel $Channel
  $headCommit = Get-ComponentSourceCommit -Root $repo
  # Owned, not packaged: dev_server belongs to the dev channel and must be
  # supplied and receipted even though it never enters the installer.
  $owned = @(Get-ChannelComponents -Channel $Channel)
  $packaged = @(Get-ChannelPackagedComponents -Channel $Channel)

  $supplied = [ordered]@{
    ui = $UiPart; engine = $EnginePart
    resource_center = $ResourceCenterPart; dev_server = $DevServerPart
    model_center = $ModelCenterPart; model_weights = $ModelWeightsPart
  }

  $missing = @()
  $unexpected = @()
  foreach ($component in $owned) {
    if ([string]::IsNullOrEmpty([string]$supplied[$component])) { $missing += $component }
  }
  foreach ($component in @($supplied.Keys)) {
    if ($owned -cnotcontains $component -and -not [string]::IsNullOrEmpty([string]$supplied[$component])) {
      $unexpected += $component
    }
  }
  if ($missing.Count -gt 0) {
    throw "Channel '$Channel' is missing component part(s): $($missing -join ', '). Build them first."
  }
  if ($unexpected.Count -gt 0) {
    throw "Channel '$Channel' does not own component(s): $($unexpected -join ', '). Owned: $($owned -join ', ')."
  }

  $ReleaseDir = [IO.Path]::GetFullPath($ReleaseDir)
  # Failure and receipt records live beside the release directory, never inside it:
  # ISCC packs everything under ReleaseDir, and a record left inside would also
  # trip the empty-directory guard on the next attempt.
  $outputRoot = Split-Path -Parent $ReleaseDir
  if (Test-Path -LiteralPath $ReleaseDir) {
    $existing = @(Get-ChildItem -LiteralPath $ReleaseDir -Recurse -Force -ErrorAction SilentlyContinue)
    if ($existing.Count -gt 0) {
      throw "Release directory must be empty before assembly: $ReleaseDir ($($existing.Count) existing item(s))."
    }
  }

  Write-Output "Assembling $Channel from $($owned.Count) component part(s) -> $ReleaseDir"

  # --- Phase 1: manifest-level validation, nothing is copied yet --------------
  $ui = Read-VerifiedPart -Part $UiPart -ExpectedComponent 'ui' -ExpectedChannels @($Channel) -HeadCommit $headCommit
  $engine = Read-VerifiedPart -Part $EnginePart -ExpectedComponent 'engine' -ExpectedChannels @($Channel) -HeadCommit $headCommit
  Assert-SubtitleDeliveryContract -Contract (Get-ComponentManifestExtra -Manifest $engine.Manifest -Name 'subtitle_delivery')

  if (-not [string]::IsNullOrEmpty($Version) -and [string]$ui.Manifest.version -cne $Version) {
    throw "UI part version '$($ui.Manifest.version)' does not match the requested '$Version'."
  }
  if ($Build -ne 0 -and [int]$ui.Manifest.build -ne $Build) {
    throw "UI part build '$($ui.Manifest.build)' does not match the requested '$Build'."
  }

  $resource = $null
  if ($packaged -ccontains 'resource_center') {
    $resource = Read-VerifiedPart -Part $ResourceCenterPart -ExpectedComponent 'resource_center' -ExpectedChannels @($Channel) -HeadCommit $headCommit
  }

  $devServer = $null
  if ($owned -ccontains 'dev_server') {
    $devServer = Read-VerifiedPart -Part $DevServerPart -ExpectedComponent 'dev_server' -ExpectedChannels @('dev') -HeadCommit $headCommit
    if ([bool]$devServer.Manifest.extra.in_package) {
      throw "Dev server part claims in_package=true; it must never be packaged."
    }
  }

  $modelCenter = $null
  if ($packaged -ccontains 'model_center') {
    $modelCenter = Read-VerifiedPart -Part $ModelCenterPart -ExpectedComponent 'model_center' -ExpectedChannels @($Channel) -HeadCommit $headCommit
  }
  $modelWeights = $null
  if ($packaged -ccontains 'model_weights') {
    $modelWeights = Read-VerifiedPart -Part $ModelWeightsPart -ExpectedComponent 'model_weights' -ExpectedChannels @($Channel) -HeadCommit $headCommit
  }

  # Exactly one side must ship the fusion PNGs. Both means 213MB duplicated into
  # the installer; neither means the packaged client has no templates to fuse with.
  $uiFusionPng = [int]$ui.Manifest.extra.fusion_png_count
  $resourceFusionDeclared = 0
  if ($null -ne $resource) {
    $resourceFusionDeclared = Get-DeclaredFusionFileCount -Manifest $resource.Manifest
    if ($uiFusionPng -gt 0 -and $resourceFusionDeclared -gt 0) {
      throw "Template fusion is supplied twice: the UI part embeds $uiFusionPng PNG(s) and the resource center declares $resourceFusionDeclared."
    }
    if ($uiFusionPng -eq 0 -and $resourceFusionDeclared -eq 0) {
      throw "Template fusion is missing: the UI part embeds no PNG and the resource center declares none."
    }
  }
  $fusionTotal = if ($uiFusionPng -gt 0) { $uiFusionPng } else { $resourceFusionDeclared }
  $fusionSource = if ($uiFusionPng -gt 0) { 'ui' } elseif ($resourceFusionDeclared -gt 0) { 'resource_center' } else { 'none' }
  Write-Output "  [fusion] $fusionTotal PNG(s) declared by $fusionSource"

  # --- Phase 2: compose the release layout -----------------------------------
  if (-not (Test-Path -LiteralPath $ReleaseDir -PathType Container)) {
    New-Item -ItemType Directory -Path $ReleaseDir -Force | Out-Null
  }

  $copied = 0
  $skipped = 0
  foreach ($item in @(Get-ChildItem -LiteralPath $ui.Root -Force)) {
    if ($item.PSIsContainer) {
      Copy-Item -LiteralPath $item.FullName -Destination $ReleaseDir -Recurse -Force
    } else {
      Copy-VerifiedFile -Source $item.FullName -Target (Join-Path $ReleaseDir $item.Name) -Copied ([ref]$copied) -Skipped ([ref]$skipped)
    }
  }
  $deployedUi = Join-Path $ReleaseDir ([string]$ui.Manifest.extra.deployed_ui_name)
  if (-not (Test-Path -LiteralPath $deployedUi -PathType Leaf)) {
    throw "Assembled release is missing the UI executable: $deployedUi"
  }
  $appSo = Join-Path $ReleaseDir 'data/app.so'
  if (-not (Test-Path -LiteralPath $appSo -PathType Leaf)) {
    throw "Assembled release is missing data/app.so: $appSo"
  }
  $appSoSha = Get-ComponentSha256 -Path $appSo
  if ($appSoSha -cne [string]$ui.Manifest.extra.app_so_sha256) {
    throw "data/app.so digest changed during assembly: expected $($ui.Manifest.extra.app_so_sha256), found $appSoSha."
  }
  $uiResult = [pscustomobject]@{
    component = 'ui'; part = $UiPart; source_commit = $headCommit
    version = [string]$ui.Manifest.version; build = [string]$ui.Manifest.build
    artifact_count = @($ui.Manifest.artifacts).Count; app_so_sha256 = $appSoSha
    fusion_png_count = $uiFusionPng
    file_version = [string]$ui.Manifest.extra.file_version
  }
  Write-Output "  [ui] placed, app.so sha256=$appSoSha"

  # --- Engine ---------------------------------------------------------------
  $engineTarget = Join-Path $ReleaseDir 'engine.exe'
  Copy-VerifiedFile -Source (Join-Path $engine.Root 'engine.exe') -Target $engineTarget `
    -ExpectedSha256 ([string]$engine.Manifest.extra.engine_sha256)
  $engineSha = Get-ComponentSha256 -Path $engineTarget
  if ($engineSha -cne [string]$engine.Manifest.extra.engine_sha256) {
    throw "engine.exe digest changed during assembly: expected $($engine.Manifest.extra.engine_sha256), found $engineSha."
  }
  $engineResult = [pscustomobject]@{
    component = 'engine'; part = $EnginePart; source_commit = $headCommit
    sha256 = $engineSha; internal_flavor = [bool]$engine.Manifest.extra.internal_flavor
    subtitle_delivery = $engine.Manifest.extra.subtitle_delivery
  }
  Write-Output "  [engine] placed, sha256=$engineSha internal=$($engineResult.internal_flavor)"

  # --- Resource center ------------------------------------------------------
  $resourceResult = $null
  $resourceFusionPlaced = 0
  if ($null -ne $resource) {
    $groupResults = @()
    foreach ($group in @($resource.Manifest.extra.groups)) {
      $groupId = [string]$group.id
      $status = [string]$group.status
      if ($status -ceq 'skipped') {
        $groupResults += [pscustomobject]@{ id = $groupId; status = 'skipped'; file_count = 0; dest = [string]$group.dest }
        Write-Output "  [resource_center:$groupId] skipped"
        continue
      }

      if ($status -ceq 'staged') {
        $stagedRoot = Join-Path $resource.Root ([string]$group.dest)
        if (-not (Test-Path -LiteralPath $stagedRoot -PathType Container)) {
          throw "Resource group '$groupId' is staged in the manifest but missing from the part: $stagedRoot"
        }
        $placed = 0
        # Files the UI part already placed with an identical digest are accounted
        # for, not re-copied: cmake installs the fusion metadata unconditionally,
        # so this group legitimately overlaps it. A differing digest throws inside
        # Copy-VerifiedFile instead of being counted here.
        $reused = 0
        foreach ($record in @($group.files)) {
          Copy-VerifiedFile -Source (Join-Path $stagedRoot ([string]$record.path)) `
            -Target (Join-Path $ReleaseDir (([string]$group.dest).TrimEnd('/') + '/' + [string]$record.path)) `
            -ExpectedSha256 ([string]$record.sha256) -Copied ([ref]$placed) -Skipped ([ref]$reused)
        }
        $accounted = $placed + $reused
        if ($accounted -ne @($group.files).Count) {
          throw "Resource group '$groupId' accounted for $accounted file(s) but declares $(@($group.files).Count)."
        }
        $groupResults += [pscustomobject]@{
          id = $groupId; status = 'placed'; file_count = $accounted
          reused_from_ui = $reused; dest = [string]$group.dest
        }
        Write-Output "  [resource_center:$groupId] placed $placed file(s), reused $reused -> $($group.dest)"
        continue
      }

      if ($status -ceq 'referenced') {
        $placed = 0
        foreach ($entry in @($group.entries)) {
          $sourceRoot = [string]$entry.source_root
          $destRel = [string]$entry.dest_rel
          $expected = [int]$entry.file_count
          if (-not (Test-Path -LiteralPath $sourceRoot)) {
            throw "Resource group '$groupId' references a missing source: $sourceRoot"
          }
          $target = Join-Path $ReleaseDir ($destRel -replace '/', '\')
          $leaf = Split-Path -Leaf $sourceRoot
          if ($leaf -cne [string]$entry.rel) {
            throw "Resource group '$groupId' entry source '$sourceRoot' does not end in '$($entry.rel)'."
          }
          $parent = Split-Path -Parent $target
          if (-not (Test-Path -LiteralPath $parent -PathType Container)) {
            New-Item -ItemType Directory -Path $parent -Force | Out-Null
          }
          if (Test-Path -LiteralPath $target) {
            throw "Resource group '$groupId' payload is already present: $target"
          }
          Copy-Item -LiteralPath $sourceRoot -Destination $parent -Recurse
          $found = @(Get-ChildItem -LiteralPath $target -Recurse -File -Force).Count
          if ($found -ne $expected) {
            throw "Resource group '$groupId' payload '$($entry.rel)' declared $expected file(s) but $found were placed."
          }
          $placed += $found
          if ([bool]$group.fusion) { $resourceFusionPlaced += $found }
        }
        foreach ($sample in @($group.sampled)) {
          $sampleTarget = Join-Path $ReleaseDir ((([string]$group.dest).TrimEnd('/') + '/' + [string]$sample.path) -replace '/', '\')
          if (-not (Test-Path -LiteralPath $sampleTarget -PathType Leaf)) {
            throw "Resource group '$groupId' sample is missing from the release: $sampleTarget"
          }
          $actual = Get-ComponentSha256 -Path $sampleTarget
          if ($actual -cne [string]$sample.sha256) {
            throw "Resource group '$groupId' sample digest mismatch: $($sample.path) expected $($sample.sha256), found $actual."
          }
        }
        $groupResults += [pscustomobject]@{ id = $groupId; status = 'placed'; file_count = $placed; dest = [string]$group.dest }
        Write-Output "  [resource_center:$groupId] placed $placed file(s) -> $($group.dest)"
        continue
      }

      throw "Resource group '$groupId' has unknown status '$status'."
    }
    # Phase 1 compared declared counts; this proves the copy actually agreed.
    if ($resourceFusionPlaced -ne $resourceFusionDeclared) {
      throw "Template fusion placed $resourceFusionPlaced PNG(s) but the resource center declared $resourceFusionDeclared."
    }
    foreach ($legacyPath in @('assets\template_fusion_assets', 'assets\template_fusion_metadata')) {
      $legacyTarget = Join-Path $ReleaseDir $legacyPath
      if (Test-Path -LiteralPath $legacyTarget) {
        throw "Assembled release contains the legacy flat template directory: $legacyTarget"
      }
    }
    foreach ($toolName in @('ffmpeg.exe', 'ffprobe.exe')) {
      $legacyTool = Join-Path $ReleaseDir ('assets\runtime_bins\' + $toolName)
      if (Test-Path -LiteralPath $legacyTool) {
        throw "Assembled release contains the legacy flat media tool: $legacyTool"
      }
    }
    # The install-time writer and migration are part artifacts outside the five
    # groups, so place them explicitly; setup.iss installs them under the shared
    # per-user assets directory and runs the migration from there.
    $writerRel = 'assets\write_install_manifests.ps1'
    Copy-VerifiedFile -Source (Join-Path $resource.Root $writerRel) -Target (Join-Path $ReleaseDir $writerRel) `
      -ExpectedSha256 ([string]$resource.Manifest.extra.install_writer_sha256) -Copied ([ref]$copied) -Skipped ([ref]$skipped)
    Write-Output '  [resource_center:install_writer] placed write_install_manifests.ps1 -> assets/'
    $migrationRel = 'assets\migrate_assets_layout.ps1'
    Copy-VerifiedFile -Source (Join-Path $resource.Root $migrationRel) -Target (Join-Path $ReleaseDir $migrationRel) `
      -ExpectedSha256 ([string]$resource.Manifest.extra.layout_migration_sha256) -Copied ([ref]$copied) -Skipped ([ref]$skipped)
    Write-Output '  [resource_center:layout_migration] placed migrate_assets_layout.ps1 -> assets/'
    $resourceResult = [pscustomobject]@{
      component = 'resource_center'; part = $ResourceCenterPart
      source_commit = $headCommit
      groups = @($groupResults)
    }
  }

  # --- Model center (exe/shim/delivery + component library) --------------------
  $modelCenterResult = $null
  if ($null -ne $modelCenter) {
    $placed = 0
    $reused = 0
    Copy-PartArtifacts -Part $modelCenter -ReleaseDir $ReleaseDir -Copied ([ref]$placed) -Skipped ([ref]$reused)
    $declared = @($modelCenter.Manifest.artifacts).Count
    if (($placed + $reused) -ne $declared) {
      throw "Model center accounted for $($placed + $reused) artifact(s) but declares $declared."
    }
    $centerExe = Join-Path $ReleaseDir 'assets\runtime_bins\model-center\fengshen-model-center.exe'
    if (-not (Test-Path -LiteralPath $centerExe -PathType Leaf)) {
      throw "Assembled release is missing the packaged center binary: $centerExe"
    }
    $modelCenterResult = [pscustomobject]@{
      component = 'model_center'; part = $ModelCenterPart; source_commit = $headCommit
      artifact_count = $declared
      center_commit = [string]$modelCenter.Manifest.extra.center_commit
      center_version = [string]$modelCenter.Manifest.extra.center_version
      center_exe_sha256 = [string]$modelCenter.Manifest.extra.center_exe_sha256
      delivery_sha256 = [string]$modelCenter.Manifest.extra.delivery_sha256
      native_lock_sha256 = [string]$modelCenter.Manifest.extra.native_lock_sha256
    }
    Write-Output "  [model_center] placed $placed artifact(s), reused $reused -> assets/runtime_bins/model-center/"
  }

  # --- Model weights -----------------------------------------------------------
  $modelWeightsResult = $null
  if ($null -ne $modelWeights) {
    $placed = 0
    $reused = 0
    Copy-PartArtifacts -Part $modelWeights -ReleaseDir $ReleaseDir -Copied ([ref]$placed) -Skipped ([ref]$reused)
    $declared = @($modelWeights.Manifest.artifacts).Count
    if (($placed + $reused) -ne $declared) {
      throw "Model weights accounted for $($placed + $reused) artifact(s) but declares $declared."
    }
    if ($placed + $reused -ne [int]$modelWeights.Manifest.extra.total_file_count) {
      throw "Model weights placed $($placed + $reused) file(s) but extra.total_file_count declares $($modelWeights.Manifest.extra.total_file_count)."
    }
    $modelsRoot = Join-Path $ReleaseDir 'assets\models'
    if (-not (Test-Path -LiteralPath $modelsRoot -PathType Container)) {
      throw "Assembled release is missing the model weights root: $modelsRoot"
    }
    $legacyModelsRoot = Join-Path $ReleaseDir 'models'
    if (Test-Path -LiteralPath $legacyModelsRoot) {
      throw "Assembled release contains the legacy root-level models directory: $legacyModelsRoot"
    }
    $modelWeightsResult = [pscustomobject]@{
      component = 'model_weights'; part = $ModelWeightsPart; source_commit = $headCommit
      artifact_count = $declared
      weights_root = [string]$modelWeights.Manifest.extra.weights_root
      total_file_count = [int]$modelWeights.Manifest.extra.total_file_count
      total_bytes = [long]$modelWeights.Manifest.extra.total_bytes
    }
    Write-Output "  [model_weights] placed $placed file(s), reused $reused -> assets/models/ ($($modelWeightsResult.total_bytes) bytes)"
  }

  # --- Dev server (receipted, never packaged) --------------------------------
  $devServerResult = $null
  if ($null -ne $devServer) {
    $devServerResult = [pscustomobject]@{
      component = 'dev_server'; part = $DevServerPart; in_package = $false
      binaries = @($devServer.Manifest.extra.binaries | ForEach-Object { [pscustomobject]@{ binary = [string]$_.binary; sha256 = [string]$_.sha256 } })
    }
    Write-Output "  [dev_server] receipted only, $(@($devServerResult.binaries).Count) binary(ies), not packaged"
  }

  # --- Receipt ---------------------------------------------------------------
  $releaseFiles = @(Get-ChildItem -LiteralPath $ReleaseDir -Recurse -File -Force)
  if ($releaseFiles.Count -eq 0) { throw "Assembly produced an empty release directory: $ReleaseDir" }

  $components = @($uiResult, $engineResult)
  if ($null -ne $resourceResult) { $components += $resourceResult }
  if ($null -ne $modelCenterResult) { $components += $modelCenterResult }
  if ($null -ne $modelWeightsResult) { $components += $modelWeightsResult }
  if ($null -ne $devServerResult) { $components += $devServerResult }

  $receipt = [ordered]@{
    schema = 1
    kind = 'assembly-manifest'
    channel = $Channel
    version = [string]$ui.Manifest.version
    build = [string]$ui.Manifest.build
    source_commit = $headCommit
    assembled_at_utc = $started.ToString('o')
    release_dir = $ReleaseDir
    owned_components = @($owned)
    packaged_components = @($packaged)
    release_file_count = $releaseFiles.Count
    release_bytes = [long]($releaseFiles | Measure-Object -Property Length -Sum).Sum
    fusion_png_count = $fusionTotal
    fusion_source = $fusionSource
    components = @($components)
  }

  if ([string]::IsNullOrEmpty($AssemblyManifest)) {
    $AssemblyManifest = Join-Path (Split-Path -Parent $ReleaseDir) "assembly-manifest-$Channel.json"
  }
  $AssemblyManifest = [IO.Path]::GetFullPath($AssemblyManifest)
  if ($AssemblyManifest.StartsWith($ReleaseDir + [IO.Path]::DirectorySeparatorChar, [StringComparison]::OrdinalIgnoreCase)) {
    throw "Assembly manifest must live outside the release directory or ISCC will pack it: $AssemblyManifest"
  }
  Write-Utf8NoBomText -Path $AssemblyManifest -Text (ConvertTo-Json -InputObject $receipt -Depth 30)

  Write-Output "Release layout ready: $ReleaseDir"
  Write-Output "  files=$($releaseFiles.Count) bytes=$($receipt.release_bytes) fusion=$fusionTotal($fusionSource)"
  Write-Output "  manifest=$AssemblyManifest"
  Write-Output 'ASSEMBLE_CHANNEL_OK'
} catch {
  if ($null -ne $outputRoot) {
    if (-not (Test-Path -LiteralPath $outputRoot -PathType Container)) {
      New-Item -ItemType Directory -Path $outputRoot -Force | Out-Null
    }
    $failurePath = Join-Path $outputRoot "assembly-failure-$Channel.json"
    Write-Utf8NoBomText -Path $failurePath -Text (ConvertTo-Json -InputObject ([ordered]@{
      schema = 1
      kind = 'assembly-failure'
      channel = $Channel
      reason = $_.Exception.Message
      failed_at_utc = [DateTime]::UtcNow.ToString('o')
    }) -Depth 10)
    Write-Output "Assembly failure record: $failurePath"
  }
  throw
}
