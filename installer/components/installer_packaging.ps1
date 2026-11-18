# Shared installer-packaging helpers for the componentized three-client pipeline.
#
# Dot-source this file. Defining these helpers must never compile an installer or
# copy and delete anything; only calling the two mutating routines does.
#
# Channel make.ps1 scripts and build_installer.ps1 both go through here so that
# residue cleanup, compiler discovery, font pre-seeding and artifact projection
# exist exactly once instead of once per channel.

if ($null -eq (Get-Command Get-ComponentManifestFileName -ErrorAction SilentlyContinue)) {
  . (Join-Path $PSScriptRoot 'component_manifest.ps1')
}

# setup.iss uses ArchitecturesAllowed=x64compatible, which Inno Setup only accepts
# from 6.4.3 on. ISCC.exe carries no usable file version and its banner omits one
# too, so the requirement is documented here rather than probed at runtime.
$script:InstallerCompilerCandidates = @(
  'W:\QoderCN\tools\InnoSetup6\ISCC.exe',
  'W:\localhost\tools\InnoSetup6\ISCC.exe'
)
# Leftovers of running a client inside the staging directory. setup.iss Excludes is
# the first gate; wiping them here is the second, so a live-run artifact can never
# reach an installer even if the exclude list drifts.
$script:InstallerResidueFiles = @(
  'app.lock', 'config.json', 'ui_settings.json',
  'cardkey.json', 'device_identity.json', 'license.json',
  'generation-config.json', 'repository.json', 'development.key',
  'remember.json', 'remember-sandbox.json', 'assets_manifest.json',
  'highlight-config.json'
)
$script:InstallerResidueDirectories = @('logs', 'workspace', 'output', 'v3-data', 'v3', 'highlight-secrets')
$script:InstallerFontExtensions = @('.ttf', '.otf', '.ttc')

function Get-InstallerResidueFiles { return @($script:InstallerResidueFiles) }
function Get-InstallerResidueDirectories { return @($script:InstallerResidueDirectories) }
function Get-InstallerFontExtensions { return @($script:InstallerFontExtensions) }

function Get-InstallerCompiler {
  foreach ($candidate in $script:InstallerCompilerCandidates) {
    if (Test-Path -LiteralPath $candidate -PathType Leaf) { return $candidate }
  }
  $onPath = (Get-Command iscc -ErrorAction SilentlyContinue).Source
  if ([string]::IsNullOrEmpty($onPath)) {
    throw "ISCC.exe not found; looked in $($script:InstallerCompilerCandidates -join ', ') and on PATH."
  }
  return $onPath
}

# Logs one line per removed item. No return value: progress and a count would be
# indistinguishable on the output stream.
function Clear-InstallerReleaseResidue {
  param([Parameter(Mandatory = $true)][string]$ReleaseDir)

  if (-not (Test-Path -LiteralPath $ReleaseDir -PathType Container)) { return }
  $removed = 0
  $files = @(Get-InstallerResidueFiles)
  foreach ($dbFile in @(Get-ChildItem -LiteralPath $ReleaseDir -Filter '*.db*' -File -Force -ErrorAction SilentlyContinue)) {
    $files += $dbFile.Name
  }
  foreach ($name in $files) {
    if ([string]::IsNullOrEmpty($name)) { continue }
    $path = Join-Path $ReleaseDir $name
    if (Test-Path -LiteralPath $path -PathType Leaf) {
      Remove-Item -LiteralPath $path -Force
      Write-Output "  [residue] removed $name"
      $removed++
    }
  }
  foreach ($name in @(Get-InstallerResidueDirectories)) {
    $path = Join-Path $ReleaseDir $name
    if (Test-Path -LiteralPath $path -PathType Container) {
      Remove-Item -LiteralPath $path -Recurse -Force
      Write-Output "  [residue] removed $name\"
      $removed++
    }
  }
  Write-Output "  [residue] $removed item(s) cleaned from $ReleaseDir"
}

function Get-InstallerBaseName {
  param(
    [Parameter(Mandatory = $true)][string]$SetupPath,
    [Parameter(Mandatory = $true)][string]$Version,
    [Parameter(Mandatory = $true)][int]$Build
  )

  if (-not (Test-Path -LiteralPath $SetupPath -PathType Leaf)) {
    throw "Missing Inno Setup script: $SetupPath"
  }
  $text = [IO.File]::ReadAllText($SetupPath)
  $found = [regex]::Matches($text, '(?m)^OutputBaseFilename=(?<value>[^\r\n]+)\r?$')
  if ($found.Count -ne 1) {
    throw "Expected one OutputBaseFilename in $SetupPath."
  }
  $base = $found[0].Groups['value'].Value
  $base = $base.Replace('{#MyAppVersion}', $Version).Replace('{#MyAppBuild}', [string]$Build)
  if ($base.Contains('{#') -or -not $base.EndsWith("v$Version-installer", [StringComparison]::Ordinal)) {
    throw "Installer filename does not project v$Version in $SetupPath."
  }
  return $base
}

function Assert-InstallerArtifactNames {
  param(
    [Parameter(Mandatory = $true)][string]$Channel,
    [Parameter(Mandatory = $true)][AllowEmptyCollection()][string[]]$Names,
    [Parameter(Mandatory = $true)][string]$BaseName,
    [Parameter(Mandatory = $true)][bool]$RequiresVolumes,
    [AllowEmptyCollection()][string[]]$ExtraArtifacts = @()
  )

  $installerName = $BaseName + '.exe'
  $installerCount = 0
  $volumes = @()
  $escapedBase = [regex]::Escape($BaseName)
  foreach ($name in $Names) {
    if ($name -ceq $installerName) {
      $installerCount++
      continue
    }
    $match = [regex]::Match($name, "^$escapedBase-(?<number>[0-9]+)\.bin$")
    if ($match.Success) {
      $volumes += [int]$match.Groups['number'].Value
      continue
    }
    if (@($ExtraArtifacts) -ccontains $name) {
      continue
    }
    throw "Unexpected artifact in $Channel output: $name"
  }
  if ($installerCount -ne 1) {
    throw "Channel $Channel must contain exactly one $installerName."
  }
  if ($RequiresVolumes -and $volumes.Count -eq 0) {
    throw "Channel $Channel is missing installer volumes."
  }
  if (-not $RequiresVolumes -and $volumes.Count -ne 0) {
    throw "Channel $Channel unexpectedly contains installer volumes."
  }
  $volumes = @($volumes | Sort-Object)
  for ($index = 0; $index -lt $volumes.Count; $index++) {
    if ($volumes[$index] -ne $index + 1) {
      throw "Channel $Channel has a missing or duplicate installer volume."
    }
  }
  return [pscustomobject]@{
    installer = $installerName
    volume_count = $volumes.Count
    extra_count = @($ExtraArtifacts).Count
  }
}

# Fonts the engine resolves from the assets manifest (assets/fonts under the
# installed app root). Assembly normally places them from the resource-center
# part already; when a part is handed in directly the digests recorded in its
# manifest decide, so a stale or hand-edited font cannot slip in.
# Logs its progress and returns nothing, like Clear-InstallerReleaseResidue.
function Sync-InstallerFonts {
  param(
    [Parameter(Mandatory = $true)][string]$ReleaseDir,
    [string]$ResourceCenterPart = '',
    [string]$FallbackSourceDir = ''
  )

  $target = Join-Path $ReleaseDir 'assets\fonts'
  $extensions = @(Get-InstallerFontExtensions)

  if (-not [string]::IsNullOrEmpty($ResourceCenterPart)) {
    $manifest = Read-ComponentManifest -Path (Get-ComponentManifestPath -Output $ResourceCenterPart)
    if ([string]$manifest.component -cne 'resource_center') {
      throw "Part '$ResourceCenterPart' holds component '$($manifest.component)'; expected 'resource_center'."
    }
    $partRoot = Join-Path $ResourceCenterPart ([string]$manifest.part_dir)
    $group = @($manifest.extra.groups | Where-Object { [string]$_.id -ceq 'fonts' })
    if ($group.Count -ne 1) {
      throw "Resource-center part declares $($group.Count) 'fonts' groups; expected exactly one."
    }
    if ([string]$group[0].status -cne 'staged') {
      throw "Resource-center part has no staged fonts (status '$($group[0].status)'); cannot pre-seed $target."
    }
    if (-not (Test-Path -LiteralPath $partRoot -PathType Container)) {
      throw "Resource-center payload directory is missing: $partRoot"
    }
    $placed = 0
    foreach ($record in @($group[0].files)) {
      $relative = [string]$record.path
      $source = Join-Path (Join-Path $partRoot ([string]$group[0].dest)) $relative
      $destination = Join-Path $target $relative
      $expected = [string]$record.sha256
      Assert-Sha256Hex -Value $expected -Label "resource-center font '$relative' sha256"
      if (-not (Test-Path -LiteralPath $source -PathType Leaf)) {
        throw "Resource-center part is missing the declared font: $source"
      }
      if (Test-Path -LiteralPath $destination -PathType Leaf) {
        $existing = Get-ComponentSha256 -Path $destination
        if ($existing -cne $expected.ToLowerInvariant()) {
          throw "Font already in the release disagrees with the resource-center part: $destination expected $expected, found $existing."
        }
        continue
      }
      $actual = Get-ComponentSha256 -Path $source
      if ($actual -cne $expected.ToLowerInvariant()) {
        throw "Resource-center font digest mismatch: $source expected $expected, found $actual."
      }
      $destinationDir = Split-Path -Parent $destination
      if (-not (Test-Path -LiteralPath $destinationDir -PathType Container)) {
        New-Item -ItemType Directory -Path $destinationDir -Force | Out-Null
      }
      Copy-Item -LiteralPath $source -Destination $destination
      $placed++
    }
    $total = @(Get-ChildItem -LiteralPath $target -File -Force -ErrorAction SilentlyContinue |
      Where-Object { $extensions -ccontains $_.Extension }).Count
    Write-Output "  [fonts] $($group[0].files.Count) verified against the resource-center part, $placed placed, $total in $target"
    return
  }

  $existing = @(Get-ChildItem -LiteralPath $target -File -Force -ErrorAction SilentlyContinue |
    Where-Object { $extensions -ccontains $_.Extension })
  if ($existing.Count -gt 0) {
    Write-Output "  [fonts] $($existing.Count) already present in $target"
    return
  }
  if ([string]::IsNullOrEmpty($FallbackSourceDir)) {
    Write-Warning "No fonts in $target and no resource-center part; the installer ships without pre-seeded fonts."
    return
  }
  $sources = @(Get-ChildItem -LiteralPath $FallbackSourceDir -File -Force -ErrorAction SilentlyContinue |
    Where-Object { $extensions -ccontains $_.Extension })
  if ($sources.Count -eq 0) {
    Write-Warning "No fonts under $FallbackSourceDir; the installer ships without pre-seeded fonts (run installer\fetch_fonts.ps1)."
    return
  }
  New-Item -ItemType Directory -Path $target -Force | Out-Null
  foreach ($font in $sources) {
    Copy-Item -LiteralPath $font.FullName -Destination $target -Force
  }
  Write-Output "  [fonts] $($sources.Count) pre-seeded from $FallbackSourceDir"
}
