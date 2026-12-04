# Resource center component build (static resources).
#
# The repository assets/ tree is the single source of truth. Each group below
# maps a logical resource category to its explicit source and release destination,
# matching the category layout assetclient.Load derives from the manifest root.
# The heavy fusion PNGs are referenced, not staged: assembly copies them
# straight from assets/ and checks the recorded file count. The install-time
# manifest writer and safe layout migration are staged for post-copy execution.
[CmdletBinding()]
param(
  [Parameter(Mandatory = $true)][ValidateSet('user', 'dev')][string]$Channel,
  [Parameter(Mandatory = $true)][string]$Output
)

$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)

$repo = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\..'))
. (Join-Path $PSScriptRoot 'component_matrix.ps1')
. (Join-Path $PSScriptRoot 'component_manifest.ps1')
. (Join-Path $PSScriptRoot 'installer_packaging.ps1')

$outputRoot = $null
try {
  $outputRoot = New-ComponentOutput -Root $repo -Output $Output

  Assert-ChannelSupportsComponents -Channel $Channel -Components @('resource_center')
  $sourceCommit = Get-ComponentSourceCommit -Root $repo
  $assetsRoot = Join-Path $repo 'assets'
  $fontSource = Join-Path $assetsRoot 'fonts'
  $fontManifest = Read-InstallerFontManifest -Path (Join-Path $fontSource 'manifest.json')
  Assert-InstallerFontSet -Directory $fontSource -FontManifest $fontManifest

  $groups = @(
    [pscustomobject]@{
      id = 'voices'; source = 'voices'; dest = 'assets/voices'; verification = 'sha256'
      include = @('manifest.json', '*.wav')
    },
    [pscustomobject]@{
      id = 'fonts'; source = 'fonts'; dest = 'assets/fonts'; verification = 'sha256'
      files = @($fontManifest.Files)
    },
    [pscustomobject]@{
      id = 'template_fusion_metadata'; source = 'templates/template_fusion_metadata'; dest = 'assets/templates/template_fusion_metadata'
      verification = 'sha256'; include = @('README.md', 'manifest.json')
    },
    [pscustomobject]@{
      id = 'template_fusion_assets'; source = 'templates/template_fusion_assets'; dest = 'assets/templates/template_fusion_assets'
      verification = 'filecount'; fusion = $true
    },
    [pscustomobject]@{
      id = 'runtime_bins'; source = 'runtime_bins/ffmpeg'; dest = 'assets/runtime_bins/ffmpeg'; verification = 'sha256'
      include = @('ffmpeg.exe', 'ffprobe.exe')
    }
  )

  $partRoot = Join-Path $outputRoot 'resource-center'
  New-Item -ItemType Directory -Path $partRoot -Force | Out-Null

  $artifactPaths = @()
  $bomGroups = @()
  $stagedCount = 0
  $stagedBytes = [long]0

  foreach ($group in $groups) {
    $groupId = [string]$group.id
    $dest = [string]$group.dest
    $verification = [string]$group.verification
    $sourceRoot = Join-Path $assetsRoot ([string]$group.source)
    if (-not (Test-Path -LiteralPath $sourceRoot -PathType Container)) {
      throw "Resource group '$groupId' source is missing: $sourceRoot"
    }
    $destAbs = Join-Path $partRoot $dest

    if ($verification -ceq 'sha256') {
      New-Item -ItemType Directory -Path $destAbs -Force | Out-Null
      $files = @()
      if ($group.PSObject.Properties['files']) {
        foreach ($name in @($group.files)) {
          $path = Join-Path $sourceRoot ([string]$name)
          if (-not (Test-Path -LiteralPath $path -PathType Leaf)) {
            throw "Resource group '$groupId' declared file is missing: $path"
          }
          $files += Get-Item -LiteralPath $path -Force
        }
      } else {
        foreach ($pattern in @($group.include)) {
          $files += @(Get-ChildItem -LiteralPath $sourceRoot -Filter ([string]$pattern) -File -Force -ErrorAction SilentlyContinue)
        }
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

    if ($verification -ceq 'filecount') {
      $entryRecords = @()
      $totalCount = 0
      foreach ($directory in @(Get-ChildItem -LiteralPath $sourceRoot -Directory -Force | Sort-Object Name)) {
        $count = @(Get-ChildItem -LiteralPath $directory.FullName -Recurse -File -Force).Count
        if ($count -eq 0) {
          throw "Resource group '$groupId' entry '$($directory.Name)' is empty: $($directory.FullName)"
        }
        $totalCount += $count
        $entryRecords += [pscustomobject]@{
          rel = $directory.Name; source_root = $directory.FullName
          dest_rel = ($dest.TrimEnd('/') + '/' + $directory.Name); file_count = $count; missing = $false
        }
      }
      if ($totalCount -eq 0) {
        throw "Resource group '$groupId' resolved to an empty payload under $sourceRoot."
      }
      $bomGroups += [pscustomobject]@{
        id = $groupId; dest = $dest; verification = 'filecount'; status = 'referenced'; fusion = [bool]$group.fusion
        source_root = $sourceRoot; file_count = $totalCount; bytes = 0
        files = @(); entries = @($entryRecords); sampled = @()
      }
      Write-Output "  [$groupId] referenced $totalCount file(s) -> $dest"
      continue
    }

    throw "Resource group '$groupId' has unknown verification '$verification'."
  }

  # Stage the install-time manifest writer beside the asset categories so the
  # installer can run it from the shared per-user assets directory at ssPostInstall.
  $writerSource = Join-Path $repo 'installer\write_install_manifests.ps1'
  if (-not (Test-Path -LiteralPath $writerSource -PathType Leaf)) {
    throw "Install manifest writer is missing: $writerSource"
  }
  $writerTarget = Join-Path $partRoot 'assets\write_install_manifests.ps1'
  New-Item -ItemType Directory -Path (Split-Path -Parent $writerTarget) -Force | Out-Null
  Copy-Item -LiteralPath $writerSource -Destination $writerTarget -Force
  $writerSha = Get-ComponentSha256 -Path $writerTarget
  $artifactPaths += Get-RelativeComponentPath -Base $outputRoot -Target $writerTarget
  $stagedCount++
  $stagedBytes += (Get-Item -LiteralPath $writerTarget).Length
  Write-Output "  [install_writer] staged write_install_manifests.ps1 -> assets/"

  $migrationSource = Join-Path $repo 'installer\migrate_assets_layout.ps1'
  if (-not (Test-Path -LiteralPath $migrationSource -PathType Leaf)) {
    throw "Asset layout migration is missing: $migrationSource"
  }
  $migrationTarget = Join-Path $partRoot 'assets\migrate_assets_layout.ps1'
  Copy-Item -LiteralPath $migrationSource -Destination $migrationTarget -Force
  $migrationSha = Get-ComponentSha256 -Path $migrationTarget
  $artifactPaths += Get-RelativeComponentPath -Base $outputRoot -Target $migrationTarget
  $stagedCount++
  $stagedBytes += (Get-Item -LiteralPath $migrationTarget).Length
  Write-Output "  [layout_migration] staged migrate_assets_layout.ps1 -> assets/"

  $extra = [pscustomobject]@{
    assets_root = $assetsRoot
    staged_file_count = $stagedCount
    staged_bytes = $stagedBytes
    install_writer_sha256 = $writerSha
    layout_migration_sha256 = $migrationSha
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