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
$script:InstallerResidueDirectories = @('logs', 'workspace', 'output', 'work', 'cache', '.cache', 'v3-data', 'v3', 'highlight-secrets')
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

function Read-InstallerFontManifest {
  param([Parameter(Mandatory = $true)][string]$Path)

  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
    throw "Font manifest is missing: $Path"
  }
  try {
    $document = [IO.File]::ReadAllText($Path, [Text.Encoding]::UTF8) | ConvertFrom-Json
  } catch {
    throw "Font manifest is not valid JSON: $Path ($($_.Exception.Message))"
  }
  $fonts = @($document.fonts)
  if ($fonts.Count -eq 0) { throw "Font manifest has no fonts: $Path" }
  $seen = New-Object 'System.Collections.Generic.HashSet[string]' ([StringComparer]::OrdinalIgnoreCase)
  $files = @('manifest.json')
  foreach ($font in $fonts) {
    $file = [string]$font.file
    if ([string]::IsNullOrEmpty($file) -or [IO.Path]::GetFileName($file) -cne $file) {
      throw "Font manifest entry must be a plain filename, found '$file'."
    }
    if (@(Get-InstallerFontExtensions) -cnotcontains [IO.Path]::GetExtension($file)) {
      throw "Font manifest entry has an unsupported extension: $file"
    }
    if (-not $seen.Add($file)) { throw "Font manifest contains duplicate file '$file'." }
    if ([long]$font.size -le 0) { throw "Font manifest entry '$file' has invalid size '$($font.size)'." }
    Assert-Sha256Hex -Value ([string]$font.sha256) -Label "font manifest entry '$file' sha256"
    $files += $file
  }
  return [pscustomobject]@{ Document = $document; Files = @($files) }
}

function Assert-InstallerFontNames {
  param(
    [Parameter(Mandatory = $true)][AllowEmptyCollection()][string[]]$Expected,
    [Parameter(Mandatory = $true)][AllowEmptyCollection()][string[]]$Actual,
    [Parameter(Mandatory = $true)][string]$Label
  )

  $expectedSorted = @($Expected | Sort-Object -CaseSensitive)
  $actualSorted = @($Actual | Sort-Object -CaseSensitive)
  if (($expectedSorted -join "`n") -cne ($actualSorted -join "`n")) {
    throw "$Label differs from the font manifest. Expected: $($expectedSorted -join ', '); actual: $($actualSorted -join ', ')."
  }
}

function Get-InstallerFontPayloadNames {
  param([Parameter(Mandatory = $true)][string]$Directory)

  if (-not (Test-Path -LiteralPath $Directory -PathType Container)) { return @() }
  $extensions = @(Get-InstallerFontExtensions)
  return @(@(Get-ChildItem -LiteralPath $Directory -File -Force) | Where-Object {
    $_.Name -ceq 'manifest.json' -or $extensions -ccontains $_.Extension
  } | ForEach-Object { $_.Name })
}

function Assert-InstallerFontSet {
  param(
    [Parameter(Mandatory = $true)][string]$Directory,
    [Parameter(Mandatory = $true)]$FontManifest
  )

  Assert-InstallerFontNames -Expected @($FontManifest.Files) -Actual @(Get-InstallerFontPayloadNames -Directory $Directory) -Label "Font payload $Directory"
  foreach ($font in @($FontManifest.Document.fonts)) {
    $path = Join-Path $Directory ([string]$font.file)
    $bytes = (Get-Item -LiteralPath $path).Length
    if ($bytes -ne [long]$font.size) {
      throw "Font size mismatch for '$($font.file)': expected $($font.size), found $bytes."
    }
    $actual = Get-ComponentSha256 -Path $path
    if ($actual -cne [string]$font.sha256) {
      throw "Font digest mismatch for '$($font.file)': expected $($font.sha256), found $actual."
    }
  }
}

function Sync-InstallerFontSet {
  param(
    [Parameter(Mandatory = $true)][string]$SourceDir,
    [Parameter(Mandatory = $true)][string]$TargetDir,
    [Parameter(Mandatory = $true)]$FontManifest
  )

  Assert-InstallerFontSet -Directory $SourceDir -FontManifest $FontManifest
  if (Test-Path -LiteralPath $TargetDir -PathType Container) {
    $unexpected = @(Get-InstallerFontPayloadNames -Directory $TargetDir | Where-Object { @($FontManifest.Files) -cnotcontains $_ })
    if ($unexpected.Count -gt 0) {
      throw "Release contains undeclared font payload(s): $($unexpected -join ', '). Refusing to delete or package them."
    }
  }
  New-Item -ItemType Directory -Path $TargetDir -Force | Out-Null
  $placed = 0
  foreach ($relative in @($FontManifest.Files)) {
    $source = Join-Path $SourceDir $relative
    $destination = Join-Path $TargetDir $relative
    $expected = Get-ComponentSha256 -Path $source
    if (Test-Path -LiteralPath $destination -PathType Leaf) {
      $existing = Get-ComponentSha256 -Path $destination
      if ($existing -cne $expected) {
        throw "Font already in the release disagrees with the manifest: $destination expected $expected, found $existing."
      }
      continue
    }
    Copy-Item -LiteralPath $source -Destination $destination
    $placed++
  }
  Assert-InstallerFontSet -Directory $TargetDir -FontManifest $FontManifest
  return $placed
}

# Fonts the engine resolves from the assets manifest (assets/fonts under the
# installed app root). Both resource-center and fallback paths use exactly the
# files and digests declared by that directory's manifest. Extra fonts fail the
# contract and are left untouched; incomplete font sets can no longer ship.
function Sync-InstallerFonts {
  param(
    [Parameter(Mandatory = $true)][string]$ReleaseDir,
    [string]$ResourceCenterPart = '',
    [string]$FallbackSourceDir = ''
  )

  $target = Join-Path $ReleaseDir 'assets\fonts'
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
    $sourceDir = Join-Path $partRoot ([string]$group[0].dest)
    $fontManifest = Read-InstallerFontManifest -Path (Join-Path $sourceDir 'manifest.json')
    Assert-InstallerFontNames -Expected @($fontManifest.Files) -Actual @($group[0].files | ForEach-Object { [string]$_.path }) -Label 'Resource-center font records'
    foreach ($record in @($group[0].files)) {
      $source = Join-Path $sourceDir ([string]$record.path)
      Assert-Sha256Hex -Value ([string]$record.sha256) -Label "resource-center font '$($record.path)' sha256"
      if (-not (Test-Path -LiteralPath $source -PathType Leaf)) { throw "Resource-center part is missing the declared font: $source" }
      $actual = Get-ComponentSha256 -Path $source
      if ($actual -cne [string]$record.sha256) { throw "Resource-center font digest mismatch: $source" }
      if ((Get-Item -LiteralPath $source).Length -ne [long]$record.bytes) { throw "Resource-center font size mismatch: $source" }
    }
    $placed = Sync-InstallerFontSet -SourceDir $sourceDir -TargetDir $target -FontManifest $fontManifest
    Write-Output "  [fonts] $($fontManifest.Files.Count) manifest entries verified, $placed placed in $target"
    return
  }

  if ([string]::IsNullOrEmpty($FallbackSourceDir)) {
    throw "No resource-center part or fallback font source was supplied; refusing to ship incomplete fonts."
  }
  $fontManifest = Read-InstallerFontManifest -Path (Join-Path $FallbackSourceDir 'manifest.json')
  $placed = Sync-InstallerFontSet -SourceDir $FallbackSourceDir -TargetDir $target -FontManifest $fontManifest
  Write-Output "  [fonts] $($fontManifest.Files.Count) manifest entries verified, $placed placed from $FallbackSourceDir"
}
