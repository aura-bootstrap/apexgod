# Resource center component build (static resources).
#
# Stages the small tracked asset groups physically and records a bill of
# materials for the heavy ones. The fusion PNGs stay referenced: assembly copies
# them straight from their canonical location and verifies the recorded count.
#
# src/resource_center/manifest.json is the only source of truth for what ships.
[CmdletBinding()]
param(
  [Parameter(Mandatory = $true)][ValidateSet('user', 'dev')][string]$Channel,
  [Parameter(Mandatory = $true)][string]$Output,
  # '' = leave fusion resolution to the caller's environment; 'none' = slim part
  # (metadata only); any other value must be an existing directory holding
  # mode1/ and mode2/.
  [string]$FusionResourceDir = ''
)

$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)

$repo = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\..'))
. (Join-Path $PSScriptRoot 'component_matrix.ps1')
. (Join-Path $PSScriptRoot 'component_manifest.ps1')

$outputRoot = $null
try {
  $outputRoot = New-ComponentOutput -Root $repo -Output $Output

  Assert-ChannelSupportsComponents -Channel $Channel -Components @('resource_center')
  $sourceCommit = Get-ComponentSourceCommit -Root $repo
  $shared = Get-SharedComponentRoots -Root $repo

  $manifestPath = Join-Path $shared.ResourceCenter 'manifest.json'
  if (-not (Test-Path -LiteralPath $manifestPath -PathType Leaf)) {
    throw "Missing resource-center manifest: $manifestPath"
  }
  $resourceManifest = [IO.File]::ReadAllText($manifestPath, [Text.Encoding]::UTF8) | ConvertFrom-Json
  if ([int]$resourceManifest.schema -ne 1) {
    throw "Unsupported resource-center manifest schema: $($resourceManifest.schema)"
  }

  $partRoot = Join-Path $outputRoot 'resource-center'
  New-Item -ItemType Directory -Path $partRoot -Force | Out-Null

  $artifactPaths = @()
  $bomGroups = @()
  $stagedCount = 0
  $stagedBytes = [long]0

  foreach ($group in @($resourceManifest.groups)) {
    $groupId = [string]$group.id
    $dest = [string]$group.dest
    $required = [bool]$group.required
    $verification = [string]$group.verification

    # A group may be limited to specific channels. No group uses it today, but the
    # filter is kept and pinned by tests so a channel-specific asset stays a
    # declaration instead of a new branch in this loop.
    $groupChannels = @($group.channels | Where-Object { -not [string]::IsNullOrEmpty([string]$_) })
    if ($groupChannels.Count -gt 0 -and $groupChannels -cnotcontains $Channel) {
      $bomGroups += [pscustomobject]@{
        id = $groupId; dest = $dest; verification = $verification
        status = 'skipped'; source_root = ''; file_count = 0; bytes = 0
        files = @(); entries = @(); sampled = @()
      }
      Write-Output "  [$groupId] skipped (channels: $($groupChannels -join ','))"
      continue
    }

    # Resolve the source root for this group.
    $sourceRoot = $null
    $skipped = $false
    if ([string]$group.resolve -ceq 'repo_relative') {
      $relative = [string]$group.source
      $sourceRoot = Join-Path $repo $relative
      if (-not (Test-Path -LiteralPath $sourceRoot -PathType Container)) {
        if ($required) { throw "Resource group '$groupId' source is missing: $sourceRoot" }
        $skipped = $true
      }
    } elseif ([string]$group.resolve -ceq 'external') {
      $disableValue = [string]$group.disable_value
      if ($FusionResourceDir -ceq $disableValue) {
        $skipped = $true
      } elseif ([string]::IsNullOrEmpty($FusionResourceDir)) {
        if ($required) {
          throw "Resource group '$groupId' needs -$($group.external_key); pass a directory or '$disableValue' for a slim part."
        }
        $skipped = $true
      } else {
        $sourceRoot = [IO.Path]::GetFullPath($FusionResourceDir)
        if (-not (Test-Path -LiteralPath $sourceRoot -PathType Container)) {
          throw "Resource group '$groupId' external source is missing: $sourceRoot"
        }
      }
    } else {
      throw "Resource group '$groupId' has unknown resolve rule '$($group.resolve)'."
    }

    if ($skipped) {
      $bomGroups += [pscustomobject]@{
        id = $groupId; dest = $dest; verification = $verification
        status = 'skipped'; source_root = ''; file_count = 0; bytes = 0
        files = @(); entries = @(); sampled = @()
      }
      Write-Output "  [$groupId] skipped"
      continue
    }

    $destAbs = Join-Path $partRoot $dest

    if ($verification -ceq 'sha256') {
      New-Item -ItemType Directory -Path $destAbs -Force | Out-Null
      $files = @()
      foreach ($pattern in @($group.include)) {
        $files += @(Get-ChildItem -LiteralPath $sourceRoot -Filter ([string]$pattern) -File -Force -ErrorAction SilentlyContinue)
      }
      $files = @($files | Sort-Object -Property FullName -Unique)
      if ($files.Count -eq 0) {
        throw "Resource group '$groupId' matched no file under $sourceRoot (include: $(@($group.include) -join ', '))."
      }
      $records = @()
      $groupBytes = [long]0
      foreach ($file in $files) {
        $target = Join-Path $destAbs $file.Name
        Copy-Item -LiteralPath $file.FullName -Destination $target -Force
        $sha = Get-ComponentSha256 -Path $target
        $bytes = (Get-Item -LiteralPath $target).Length
        $stagedCount++
        $stagedBytes += $bytes
        $groupBytes += $bytes
        $relative = Get-RelativeComponentPath -Base $outputRoot -Target $target
        $artifactPaths += $relative
        $records += [pscustomobject]@{ path = $file.Name; sha256 = $sha; bytes = $bytes }
      }
      $bomGroups += [pscustomobject]@{
        id = $groupId; dest = $dest; verification = 'sha256'; status = 'staged'
        source_root = $sourceRoot; file_count = $files.Count; bytes = $groupBytes
        files = @($records); entries = @(); sampled = @()
      }
      Write-Output "  [$groupId] staged $($files.Count) file(s) -> $dest"
      continue
    }

    if ($verification -ceq 'count') {
      $entryRecords = @()
      $totalCount = 0
      foreach ($entry in @($group.entries)) {
        $rel = [string]$entry.rel
        $glob = [string]$entry.glob
        $expected = [int]$entry.expected_count
        $entryRoot = Join-Path $sourceRoot $rel
        if (-not (Test-Path -LiteralPath $entryRoot -PathType Container)) {
          throw "Resource group '$groupId' entry directory is missing: $entryRoot"
        }
        $found = @(Get-ChildItem -LiteralPath $entryRoot -Filter $glob -File -Force)
        if ($found.Count -ne $expected) {
          throw "Resource group '$groupId' entry '$rel' expected $expected $glob file(s), found $($found.Count) under $entryRoot."
        }
        $totalCount += $found.Count
        $entryRecords += [pscustomobject]@{
          rel = $rel; glob = $glob; expected_count = $expected; file_count = $found.Count
          source_root = $entryRoot; dest_rel = ($dest.TrimEnd('/') + '/' + $rel)
        }
      }
      $bomGroups += [pscustomobject]@{
        id = $groupId; dest = $dest; verification = 'count'; status = 'referenced'
        source_root = $sourceRoot; file_count = $totalCount; bytes = 0
        files = @(); entries = @($entryRecords); sampled = @()
      }
      Write-Output "  [$groupId] referenced $totalCount file(s) -> $dest"
      continue
    }

    if ($verification -ceq 'filecount') {
      $entryRecords = @()
      $sampled = @()
      $totalCount = 0
      foreach ($entry in @($group.entries)) {
        $rel = [string]$entry.rel
        $entryRoot = Join-Path $sourceRoot $rel
        if (-not (Test-Path -LiteralPath $entryRoot -PathType Container)) {
          if ($required) { throw "Resource group '$groupId' payload directory is missing: $entryRoot" }
          $entryRecords += [pscustomobject]@{ rel = $rel; source_root = $entryRoot; dest_rel = ($dest.TrimEnd('/') + '/' + $rel); file_count = 0; missing = $true }
          continue
        }
        $count = @(Get-ChildItem -LiteralPath $entryRoot -Recurse -File -Force).Count
        $totalCount += $count
        $entryRecords += [pscustomobject]@{
          rel = $rel; source_root = $entryRoot; dest_rel = ($dest.TrimEnd('/') + '/' + $rel)
          file_count = $count; missing = $false
        }
      }
      foreach ($sample in @($group.sample)) {
        $samplePath = Join-Path $sourceRoot ([string]$sample)
        if (Test-Path -LiteralPath $samplePath -PathType Leaf) {
          $sampled += [pscustomobject]@{ path = [string]$sample; sha256 = (Get-ComponentSha256 -Path $samplePath) }
        } elseif ($required) {
          throw "Resource group '$groupId' sample file is missing: $samplePath"
        }
      }
      if ($required -and $totalCount -eq 0) {
        throw "Resource group '$groupId' resolved to an empty payload under $sourceRoot."
      }
      $bomGroups += [pscustomobject]@{
        id = $groupId; dest = $dest; verification = 'filecount'; status = 'referenced'
        source_root = $sourceRoot; file_count = $totalCount; bytes = 0
        files = @(); entries = @($entryRecords); sampled = @($sampled)
      }
      Write-Output "  [$groupId] referenced $totalCount file(s) -> $dest"
      continue
    }

    throw "Resource group '$groupId' has unknown verification '$verification'."
  }

  $extra = [pscustomobject]@{
    manifest_path = $manifestPath
    fusion_resource_dir = $FusionResourceDir
    staged_file_count = $stagedCount
    staged_bytes = $stagedBytes
    groups = @($bomGroups)
  }

  $manifest = New-ComponentManifest -Component 'resource_center' -Channel $Channel -SourceCommit $sourceCommit `
    -PartRoot $outputRoot -PartDir 'resource-center' -ArtifactPaths $artifactPaths -Extra $extra
  Write-ComponentManifest -Output $outputRoot -Manifest $manifest | Out-Null

  Write-Output "Resource center part ready: $partRoot"
  Write-Output "  staged=$stagedCount files ($stagedBytes bytes), groups=$(@($bomGroups).Count)"
  Write-Output "  manifest=$(Get-ComponentManifestPath -Output $outputRoot)"
  Write-Output 'BUILD_RESOURCE_CENTER_OK'
} catch {
  if ($null -ne $outputRoot) { Write-ComponentFailure -Output $outputRoot -Reason $_.Exception.Message -Component 'resource_center' }
  throw
}
