[CmdletBinding()]
param(
  [switch]$WithWeb,
  [switch]$WithAndroid,
  # '' = FENGSHEN_FUSION_RESOURCE_DIR, else the sibling
  # fengshen-slicer-assets/template_fusion; 'none' = slim part.
  [string]$FusionResourceDir = '',
  # Component names whose build is skipped in favour of the part already under the
  # commit-keyed parts root. Assembly still re-hashes every declared artifact and
  # rejects any part whose source_commit is not this HEAD, so reuse cannot smuggle
  # in a stale or foreign part.
  [ValidateSet('ui', 'engine', 'resource_center', 'dev_server')]
  [string[]]$SkipComponents = @()
)

$ErrorActionPreference = 'Stop'
$script:MakeAllInstallerRoot = $PSScriptRoot
$script:MakeAllComponentsRoot = Join-Path $PSScriptRoot 'components'
. (Join-Path $PSScriptRoot 'version.ps1')
. (Join-Path $script:MakeAllComponentsRoot 'component_matrix.ps1')
. (Join-Path $script:MakeAllComponentsRoot 'component_manifest.ps1')
. (Join-Path $script:MakeAllComponentsRoot 'component_flavor.ps1')
. (Join-Path $script:MakeAllComponentsRoot 'installer_packaging.ps1')

function Write-Utf8NoBom {
  param([string]$Path, [string]$Text)
  $encoding = New-Object System.Text.UTF8Encoding($false)
  [IO.File]::WriteAllText($Path, $Text, $encoding)
}

function Get-Sha256 {
  param([Parameter(Mandatory = $true)][string]$Path)
  return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant()
}

function Read-ReleaseSecretCanaries {
  $path = $env:FENGSHEN_RELEASE_SECRET_CANARY_FILE
  if ([string]::IsNullOrWhiteSpace($path)) {
    return @()
  }
  if (-not (Test-Path -LiteralPath $path -PathType Leaf)) {
    throw 'Release secret canary file does not exist.'
  }
  return @([IO.File]::ReadAllLines($path, [Text.Encoding]::UTF8) | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
}

function Assert-TextWithoutSecretCanaries {
  param(
    [Parameter(Mandatory = $true)][string]$Text,
    [Parameter(Mandatory = $true)][string[]]$Canaries,
    [Parameter(Mandatory = $true)][string]$Label
  )

  foreach ($canary in $Canaries) {
    if (-not [string]::IsNullOrEmpty($canary) -and $Text.IndexOf($canary, [StringComparison]::Ordinal) -ge 0) {
      throw "Provider secret canary found in $Label."
    }
  }
}

function Assert-FilesWithoutSecretCanaries {
  param(
    [Parameter(Mandatory = $true)][string[]]$Paths,
    [Parameter(Mandatory = $true)][string[]]$Canaries
  )

  $needles = @($Canaries | Where-Object { -not [string]::IsNullOrEmpty($_) })
  if ($needles.Count -eq 0) {
    return
  }
  $overlap = ($needles | ForEach-Object { $_.Length } | Measure-Object -Maximum).Maximum - 1
  foreach ($path in $Paths) {
    $stream = [IO.File]::OpenRead($path)
    $reader = New-Object IO.StreamReader($stream, [Text.Encoding]::ASCII, $false, 1048576)
    try {
      $buffer = New-Object 'char[]' 1048576
      $tail = ''
      while (($count = $reader.Read($buffer, 0, $buffer.Length)) -gt 0) {
        $text = $tail + [string]::new($buffer, 0, $count)
        Assert-TextWithoutSecretCanaries -Text $text -Canaries $needles -Label $path
        if ($overlap -gt 0) {
          $keep = [Math]::Min($overlap, $text.Length)
          $tail = $text.Substring($text.Length - $keep)
        }
      }
    } finally {
      $reader.Dispose()
      $stream.Dispose()
    }
  }
}

function Invoke-Native {
  param(
    [Parameter(Mandatory = $true)][string]$FilePath,
    [Parameter(Mandatory = $true)][string]$WorkingDirectory,
    [string[]]$Arguments = @()
  )

  Push-Location $WorkingDirectory
  try {
    & $FilePath @Arguments
    $exitCode = $LASTEXITCODE
  } finally {
    Pop-Location
  }
  if ($exitCode -ne 0) {
    throw "$FilePath failed with exit code $exitCode in $WorkingDirectory."
  }
}

function Get-GitOutput {
  param(
    [Parameter(Mandatory = $true)][string]$Root,
    [Parameter(Mandatory = $true)][string[]]$Arguments
  )

  $lines = @(& git -C $Root @Arguments)
  if ($LASTEXITCODE -ne 0) {
    throw "git $($Arguments -join ' ') failed with exit code $LASTEXITCODE."
  }
  return $lines
}

function Get-CurrentHead {
  param([Parameter(Mandatory = $true)][string]$Root)
  $lines = @(Get-GitOutput -Root $Root -Arguments @('rev-parse', 'HEAD'))
  if ($lines.Count -ne 1) {
    throw 'Could not resolve exactly one HEAD commit.'
  }
  return ([string]$lines[0]).Trim()
}

function Assert-HeadUnchanged {
  param(
    [Parameter(Mandatory = $true)][string]$Expected,
    [Parameter(Mandatory = $true)][string]$Actual
  )
  if ($Expected -ine $Actual) {
    throw "HEAD changed during release: expected $Expected, found $Actual."
  }
}

function Get-LatestFormalV3Tag {
  param([string[]]$Tags = @())

  $latestTag = $null
  $latestVersion = $null
  foreach ($tag in $Tags) {
    $text = ([string]$tag).Trim()
    if ($text -notmatch '^v(?<version>3\.[0-9]+\.[0-9]+)$') {
      continue
    }
    $candidate = $Matches.version
    try {
      Assert-V3Version -Version $candidate
    } catch {
      continue
    }
    $parsed = [version]$candidate
    if ($null -eq $latestVersion -or $parsed -gt $latestVersion) {
      $latestVersion = $parsed
      $latestTag = $text
    }
  }
  return $latestTag
}

function Assert-ReleaseSource {
  param(
    [Parameter(Mandatory = $true)][string]$Version,
    [Parameter(Mandatory = $true)][string]$Branch,
    [string[]]$StatusLines = @(),
    [Parameter(Mandatory = $true)][string]$Head,
    [string[]]$Tags = @()
  )

  Assert-V3Version -Version $Version
  if ($Branch -cne 'r3') {
    throw "V3 release requires branch r3; current branch is '$Branch'."
  }
  foreach ($line in $StatusLines) {
    if (-not [string]::IsNullOrWhiteSpace([string]$line)) {
      throw 'V3 release requires a clean source worktree, including no untracked files.'
    }
  }
  if ($Head -notmatch '^[0-9a-fA-F]{40}$') {
    throw "Invalid source HEAD '$Head'."
  }
  $latestTag = Get-LatestFormalV3Tag -Tags $Tags
  if ($null -ne $latestTag) {
    $latestVersion = $latestTag.Substring(1)
    if ([version]$Version -le [version]$latestVersion) {
      throw "Version $Version must be higher than latest formal tag $latestTag."
    }
  }
}

function Assert-WorkspaceClean {
  param([Parameter(Mandatory = $true)][string]$Root)
  $status = @(Get-GitOutput -Root $Root -Arguments @('status', '--porcelain=v1', '--untracked-files=normal'))
  if ($status.Count -ne 0) {
    throw "Source worktree changed during release: $($status -join '; ')"
  }
}

function Assert-FreshFile {
  param(
    [Parameter(Mandatory = $true)][string]$Path,
    [Parameter(Mandatory = $true)][datetime]$NotBefore
  )

  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
    throw "Missing required artifact: $Path"
  }
  $item = Get-Item -LiteralPath $Path
  if ($item.LastWriteTimeUtc -lt $NotBefore.AddSeconds(-2)) {
    throw "Stale artifact: $Path"
  }
}

function Get-WindowsVersionInfo {
  param([Parameter(Mandatory = $true)][string]$Path)
  $info = (Get-Item -LiteralPath $Path).VersionInfo
  return [pscustomobject]@{
    FileVersion = [string]$info.FileVersion
    ProductVersion = [string]$info.ProductVersion
  }
}

function Assert-WindowsVersion {
  param(
    [Parameter(Mandatory = $true)][string]$Path,
    [Parameter(Mandatory = $true)][string]$Expected,
    [scriptblock]$Reader = $null
  )

  if ($null -eq $Reader) {
    $actual = Get-WindowsVersionInfo -Path $Path
  } else {
    $actual = & $Reader $Path
  }
  # Inno Setup pads the version strings it embeds in the installer resource table,
  # so the raw values carry trailing spaces that are not part of the version.
  $fileVersion = ([string]$actual.FileVersion).Trim()
  $productVersion = ([string]$actual.ProductVersion).Trim()
  if ($fileVersion -cne $Expected -or $productVersion -cne $Expected) {
    throw "Windows version mismatch for ${Path}: expected $Expected, found FileVersion=$($actual.FileVersion), ProductVersion=$($actual.ProductVersion)."
  }
}

function Copy-DirectoryContents {
  param([string]$Source, [string]$Destination)
  if (-not (Test-Path -LiteralPath $Source -PathType Container)) {
    throw "Missing directory: $Source"
  }
  New-Item -ItemType Directory -Path $Destination -Force | Out-Null
  foreach ($item in @(Get-ChildItem -LiteralPath $Source -Force)) {
    Copy-Item -LiteralPath $item.FullName -Destination $Destination -Recurse -Force
  }
}

# The fusion PNGs reach the release through the resource-center part. '' keeps the
# documented resolution order (environment, then the sibling assets checkout);
# 'none' stages a part without them.
function Resolve-FusionResourceDir {
  param(
    [Parameter(Mandatory = $true)][string]$Root,
    [string]$Explicit = ''
  )

  if ($Explicit -ceq 'none') { return 'none' }
  if (-not [string]::IsNullOrEmpty($Explicit)) {
    $resolved = [IO.Path]::GetFullPath($Explicit)
    if (-not (Test-Path -LiteralPath $resolved -PathType Container)) {
      throw "Fusion resource directory does not exist: $resolved"
    }
    return $resolved
  }
  $fromEnvironment = [string]$env:FENGSHEN_FUSION_RESOURCE_DIR
  if (-not [string]::IsNullOrEmpty($fromEnvironment)) {
    return [IO.Path]::GetFullPath($fromEnvironment)
  }
  return [IO.Path]::GetFullPath((Join-Path $Root '..\fengshen-slicer-assets\template_fusion'))
}

# Parts live outside the ephemeral workRoot, keyed by the commit they were built
# from, because -SkipComponents promises reuse for single-channel repackaging.
# workRoot still holds release/, output/ and package/ and is always removed, so a
# failed run cannot leave a half-staged 8.5GB payload behind. Reuse stays safe:
# assemble_channel.ps1 re-hashes every declared artifact and rejects any part whose
# source_commit is not this HEAD. Keep the nesting shallow: long resource paths plus
# a deep part root would otherwise exceed the 260-char MAX_PATH budget.
function Get-ComponentPartsRoot {
  param([Parameter(Mandatory = $true)][string]$SourceCommit)

  return (Join-Path $env:TEMP ('fsv3p-' + $SourceCommit.Substring(0, 12)))
}

# Component scripts refuse to write into an existing part directory, so a rebuild
# has to clear it first. The parts root is ours (TEMP, keyed by this commit), and
# clearing one part we are about to rebuild is exactly the "no stale evidence
# survives a rebuild" rule the component enforces.
function Clear-ComponentPart {
  param(
    [Parameter(Mandatory = $true)][string]$Component,
    [Parameter(Mandatory = $true)][string]$PartOutput
  )

  if (Test-Path -LiteralPath $PartOutput) {
    Write-Host "  clearing previous $Component part: $PartOutput"
    Remove-Item -LiteralPath $PartOutput -Recurse -Force
  }
  if (Test-Path -LiteralPath $PartOutput) {
    throw "Could not clear the previous $Component part: $PartOutput"
  }
}

# Reads a part manifest this run did not produce. The caller states why an older
# part is allowed, so the two reuse paths (explicit -SkipComponents and the shared
# model center) cannot be confused in a failure message.
function Read-ComponentPartManifest {
  param(
    [Parameter(Mandatory = $true)][string]$Component,
    [Parameter(Mandatory = $true)][string]$PartOutput,
    [Parameter(Mandatory = $true)][string]$MissingHint
  )

  $manifestPath = Get-ComponentManifestPath -Output $PartOutput
  if (-not (Test-Path -LiteralPath $manifestPath -PathType Leaf)) {
    throw "No '$Component' part manifest at $manifestPath. $MissingHint"
  }
  $manifest = Read-ComponentManifest -Path $manifestPath
  if ([string]$manifest.component -cne $Component) {
    throw "Part at $PartOutput declares component '$($manifest.component)', expected '$Component'."
  }
  return $manifest
}

# Runs one component stage, streaming its progress to the host. A child script
# signals failure by throwing, which propagates straight through the pipeline into
# make_all's try/finally; the sentinel check catches the other failure mode, a stage
# that ends quietly without completing its contract.
function Invoke-ComponentStage {
  param(
    [Parameter(Mandatory = $true)][string]$Script,
    [Parameter(Mandatory = $true)][string]$Sentinel,
    [hashtable]$Arguments = @{}
  )

  if (-not (Test-Path -LiteralPath $Script -PathType Leaf)) {
    throw "Missing component script: $Script"
  }
  $lines = @()
  # Tee-Object passes the child's output through, so it must end at Write-Host:
  # anything left on the success stream would become this function's return value.
  & $Script @Arguments | Tee-Object -Variable lines | ForEach-Object { Write-Host $_ }
  if (@($lines) -cnotcontains $Sentinel) {
    throw "Component stage did not report '$Sentinel': $Script"
  }
}

# A component build is a stage that must also have written its part manifest.
function Invoke-ComponentBuild {
  param(
    [Parameter(Mandatory = $true)][string]$Script,
    [Parameter(Mandatory = $true)][string]$Sentinel,
    [Parameter(Mandatory = $true)][string]$Output,
    [hashtable]$Arguments = @{}
  )

  Invoke-ComponentStage -Script $Script -Sentinel $Sentinel -Arguments $Arguments
  $manifestPath = Get-ComponentManifestPath -Output $Output
  if (-not (Test-Path -LiteralPath $manifestPath -PathType Leaf)) {
    throw "Component build reported success but wrote no manifest: $manifestPath"
  }
  return (Read-ComponentManifest -Path $manifestPath)
}

# A reused part predates this run, so the freshness floor has to reach back to when
# that part started being produced; otherwise -SkipComponents could never satisfy
# Assert-FreshFile. The part directory is created before any artifact is written
# into it, while built_at_utc is stamped after the last one, so the directory's
# creation time is the anchor that actually precedes every file in the part.
#
# Only the ui and engine parts feed freshness-gated release files (data/app.so, the
# deployed UI, fengshen-engine.exe). Model-center, resource-center and dev-server
# files are digest-verified instead and are never freshness-checked, so reusing them
# must not lower the floor and quietly weaken the gate for the rest of the channel.
function Get-ComponentPartFloor {
  param(
    [Parameter(Mandatory = $true)][datetime]$Current,
    [Parameter(Mandatory = $true)][string]$PartOutput,
    [Parameter(Mandatory = $true)]$Manifest
  )

  $earliest = $Current
  $created = (Get-Item -LiteralPath $PartOutput).CreationTimeUtc
  if ($created -lt $earliest) { $earliest = $created }
  $built = [datetime]::Parse([string]$Manifest.built_at_utc, [Globalization.CultureInfo]::InvariantCulture).ToUniversalTime()
  if ($built -lt $earliest) { $earliest = $built }
  return $earliest
}

# The receipt's per-component evidence. The manifest digest commits to every
# artifact digest inside it, so one hash pins the whole part.
function New-ComponentPartRecord {
  param(
    [Parameter(Mandatory = $true)][string]$Component,
    [Parameter(Mandatory = $true)][string]$PartOutput,
    [Parameter(Mandatory = $true)]$Manifest
  )

  return [pscustomobject][ordered]@{
    component = $Component
    part_dir = $PartOutput
    manifest_sha256 = (Get-Sha256 -Path (Get-ComponentManifestPath -Output $PartOutput))
    artifacts = @($Manifest.artifacts | ForEach-Object {
        [pscustomobject][ordered]@{
          path = [string]$_.path
          sha256 = [string]$_.sha256
          bytes = [long]$_.bytes
        }
      })
  }
}

# Channel geometry comes from component_matrix.ps1; this only adds the per-run
# locations. Restating the matrix here would let the orchestrator and the component
# scripts disagree about what a channel contains.
function Get-ChannelDefinitions {
  param(
    [Parameter(Mandatory = $true)][string]$Root,
    [Parameter(Mandatory = $true)][string]$WorkRoot,
    [Parameter(Mandatory = $true)][string]$PartsRoot,
    [Parameter(Mandatory = $true)][string]$Version,
    [Parameter(Mandatory = $true)][int]$Build
  )

  $definitions = @()
  foreach ($entry in @(Get-ComponentMatrix -Root $Root)) {
    $components = @($entry.Components)
    $definitions += [pscustomobject]@{
      Channel = $entry.Channel
      Components = $components
      PackagedComponents = @(Get-ChannelPackagedComponents -Channel $entry.Channel)
      FrontendDir = $entry.FrontendDir
      BackendDir = $entry.BackendDir
      SetupPath = $entry.SetupPath
      DeployedUiName = $entry.DeployedUiName
      IncludeEngine = ($components -ccontains 'engine')
      IncludeRuntimeAssets = ($components -ccontains 'resource_center')
      RequiresVolumes = [bool]$entry.RequiresVolumes
      ReleaseDir = Join-Path $WorkRoot ('release/' + $entry.ReleaseSubdir)
      OutputDir = Join-Path $WorkRoot ('output/' + $entry.OutputSubdir)
      PartsDir = Join-Path $PartsRoot $entry.Channel
      ExtraArtifacts = @()
      InstallerBaseName = (Get-InstallerBaseName -SetupPath $entry.SetupPath -Version $Version -Build $Build)
    }
  }
  return $definitions
}

# One channel, expressed entirely as component parts. Nothing here compiles: the
# five build scripts own compilation, assemble_channel.ps1 owns the release layout
# and build_installer.ps1 owns ISCC. Order follows the design's sequence so the
# engine is always linked after the center part it has to trust exists.
function Build-WindowsChannel {
  param(
    [Parameter(Mandatory = $true)][string]$Root,
    [Parameter(Mandatory = $true)]$Definition,
    [Parameter(Mandatory = $true)][string]$Version,
    [Parameter(Mandatory = $true)][int]$Build,
    [Parameter(Mandatory = $true)][string]$SourceCommit,
    [string]$FusionResourceDir = '',
    [string[]]$SkipComponents = @()
  )

  $started = [DateTime]::UtcNow
  $channel = $Definition.Channel
  $components = @($Definition.Components)
  $skip = @($SkipComponents)
  $scripts = $script:MakeAllComponentsRoot
  Assert-HeadUnchanged -Expected $SourceCommit -Actual (Get-CurrentHead -Root $Root)
  New-Item -ItemType Directory -Path $Definition.PartsDir -Force | Out-Null

  $uiPart = Join-Path $Definition.PartsDir 'ui'
  $enginePart = Join-Path $Definition.PartsDir 'engine'
  $resourcePart = Join-Path $Definition.PartsDir 'resource_center'
  $devServerPart = Join-Path $Definition.PartsDir 'dev_server'
  $partRecords = @()

  Write-Host "== ${channel}: $($components -join ', ')"

  # ui -----------------------------------------------------------------------
  # Release UI parts are always slim: the fusion PNGs reach the installer through
  # the resource-center part instead, so 213MB is staged once, not twice.
  if ($skip -ccontains 'ui') {
    $uiManifest = Read-ComponentPartManifest -Component 'ui' -PartOutput $uiPart `
      -MissingHint "Drop 'ui' from -SkipComponents to build it."
    $started = Get-ComponentPartFloor -Current $started -PartOutput $uiPart -Manifest $uiManifest
  } else {
    Clear-ComponentPart -Component 'ui' -PartOutput $uiPart
    $uiManifest = Invoke-ComponentBuild -Script (Join-Path $scripts 'build_ui.ps1') -Sentinel 'BUILD_UI_OK' -Output $uiPart -Arguments @{
      Channel = $channel; Version = $Version; Build = $Build; Output = $uiPart
      Clean = $true; RequireFresh = $true
    }
  }
  $partRecords += New-ComponentPartRecord -Component 'ui' -PartOutput $uiPart -Manifest $uiManifest

  # engine -------------------------------------------------------------------
  if ($skip -ccontains 'engine') {
    $engineManifest = Read-ComponentPartManifest -Component 'engine' -PartOutput $enginePart `
      -MissingHint "Drop 'engine' from -SkipComponents to build it."
    $started = Get-ComponentPartFloor -Current $started -PartOutput $enginePart -Manifest $engineManifest
  } else {
    Clear-ComponentPart -Component 'engine' -PartOutput $enginePart
    $engineArguments = @{ Channel = $channel; Output = $enginePart; RequireFresh = $true }
    $engineManifest = Invoke-ComponentBuild -Script (Join-Path $scripts 'build_engine.ps1') -Sentinel 'BUILD_ENGINE_OK' -Output $enginePart -Arguments $engineArguments
  }
  $partRecords += New-ComponentPartRecord -Component 'engine' -PartOutput $enginePart -Manifest $engineManifest

  # resource_center ----------------------------------------------------------
  if ($components -ccontains 'resource_center') {
    if ($skip -ccontains 'resource_center') {
      $resourceManifest = Read-ComponentPartManifest -Component 'resource_center' -PartOutput $resourcePart `
        -MissingHint "Drop 'resource_center' from -SkipComponents to build it."
    } else {
      Clear-ComponentPart -Component 'resource_center' -PartOutput $resourcePart
      $resourceManifest = Invoke-ComponentBuild -Script (Join-Path $scripts 'build_resource_center.ps1') -Sentinel 'BUILD_RESOURCE_CENTER_OK' -Output $resourcePart -Arguments @{
        Channel = $channel; Output = $resourcePart; FusionResourceDir = $FusionResourceDir
      }
    }
    $partRecords += New-ComponentPartRecord -Component 'resource_center' -PartOutput $resourcePart -Manifest $resourceManifest
  }

  # dev_server ---------------------------------------------------------------
  # Built and receipted, never packaged: assembly refuses a part that claims
  # in_package=true and the installer never sees this directory.
  if ($components -ccontains 'dev_server') {
    if ($skip -ccontains 'dev_server') {
      $devServerManifest = Read-ComponentPartManifest -Component 'dev_server' -PartOutput $devServerPart `
        -MissingHint "Drop 'dev_server' from -SkipComponents to build it."
    } else {
      Clear-ComponentPart -Component 'dev_server' -PartOutput $devServerPart
      $devServerManifest = Invoke-ComponentBuild -Script (Join-Path $scripts 'build_dev_server.ps1') -Sentinel 'BUILD_DEV_SERVER_OK' -Output $devServerPart -Arguments @{
        Output = $devServerPart; RequireFresh = $true; IncludeTools = $true
      }
    }
    $partRecords += New-ComponentPartRecord -Component 'dev_server' -PartOutput $devServerPart -Manifest $devServerManifest
  }

  # assembly -----------------------------------------------------------------
  $assembleArguments = @{
    Channel = $channel
    ReleaseDir = $Definition.ReleaseDir
    UiPart = $uiPart
    EnginePart = $enginePart
    Version = $Version
    Build = $Build
    AssemblyManifest = (Join-Path $Definition.PartsDir "assembly-manifest-$channel.json")
  }
  if ($components -ccontains 'resource_center') { $assembleArguments['ResourceCenterPart'] = $resourcePart }
  if ($components -ccontains 'dev_server') { $assembleArguments['DevServerPart'] = $devServerPart }
  Invoke-ComponentStage -Script (Join-Path $scripts 'assemble_channel.ps1') -Sentinel 'ASSEMBLE_CHANNEL_OK' -Arguments $assembleArguments

  # installer ----------------------------------------------------------------
  $installerArguments = @{
    Channel = $channel
    ReleaseDir = $Definition.ReleaseDir
    OutputDir = $Definition.OutputDir
    Version = $Version
    Build = $Build
  }
  if ($components -ccontains 'resource_center') { $installerArguments['ResourceCenterPart'] = $resourcePart }
  Invoke-ComponentStage -Script (Join-Path $scripts 'build_installer.ps1') -Sentinel 'BUILD_INSTALLER_OK' -Arguments $installerArguments

  Assert-HeadUnchanged -Expected $SourceCommit -Actual (Get-CurrentHead -Root $Root)
  # Requirement 6.3: a component that produced no part record would otherwise look
  # like a smaller release instead of a broken build.
  $recorded = @($partRecords | ForEach-Object { $_.component })
  $unrecorded = @($components | Where-Object { $recorded -cnotcontains $_ })
  if ($unrecorded.Count -gt 0) {
    throw "Channel $channel has no part record for: $($unrecorded -join ', ')."
  }
  return [pscustomobject]@{
    StartedUtc = $started
    AppSoSha256 = [string]$uiManifest.extra.app_so_sha256
    SourceCommit = Get-CurrentHead -Root $Root
    ComponentParts = $partRecords
  }
}

function Assert-InstallerSet {
  param(
    [Parameter(Mandatory = $true)]$Definition,
    [Parameter(Mandatory = $true)][AllowEmptyCollection()][string[]]$Names
  )

  [void](Assert-InstallerArtifactNames -Channel $Definition.Channel -Names $Names `
      -BaseName $Definition.InstallerBaseName -RequiresVolumes ([bool]$Definition.RequiresVolumes) `
      -ExtraArtifacts $Definition.ExtraArtifacts)
}

function New-ArtifactSnapshot {
  param(
    [Parameter(Mandatory = $true)][string]$Channel,
    [Parameter(Mandatory = $true)][string]$Path,
    [Parameter(Mandatory = $true)][datetime]$StartedUtc
  )

  Assert-FreshFile -Path $Path -NotBefore $StartedUtc
  $item = Get-Item -LiteralPath $Path
  return [pscustomobject][ordered]@{
    path = "output/$Channel/$($item.Name)"
    name = $item.Name
    full_path = $item.FullName
    size_bytes = [long]$item.Length
    sha256 = Get-Sha256 -Path $item.FullName
  }
}

function New-ChannelReceipt {
  param(
    [Parameter(Mandatory = $true)]$Definition,
    [Parameter(Mandatory = $true)]$Evidence,
    [Parameter(Mandatory = $true)][string]$Version,
    [Parameter(Mandatory = $true)][int]$Build,
    [Parameter(Mandatory = $true)][string]$SourceCommit
  )

  Assert-HeadUnchanged -Expected $SourceCommit -Actual $Evidence.SourceCommit
  $appSoPath = Join-Path $Definition.ReleaseDir 'data/app.so'
  Assert-FreshFile -Path $appSoPath -NotBefore $Evidence.StartedUtc
  $appSoHash = Get-Sha256 -Path $appSoPath
  if ($appSoHash -cne $Evidence.AppSoSha256) {
    throw "data/app.so changed during $($Definition.Channel) assembly."
  }
  $files = @(Get-ChildItem -LiteralPath $Definition.OutputDir -File)
  $names = @($files | ForEach-Object { $_.Name })
  Assert-InstallerSet -Definition $Definition -Names $names
  $artifacts = @()
  foreach ($file in @($files | Sort-Object Name)) {
    $artifacts += New-ArtifactSnapshot -Channel $Definition.Channel -Path $file.FullName -StartedUtc $Evidence.StartedUtc
  }
  return [pscustomobject]@{
    Definition = $Definition
    Version = $Version
    Build = $Build
    SourceCommit = $SourceCommit
    StartedUtc = $Evidence.StartedUtc
    AppSoSha256 = $appSoHash
    Artifacts = $artifacts
    # Requirement 6.3: the receipt carries every component part the release was
    # composed from. Test fixtures may predate this field, hence the tolerant cast.
    ComponentParts = @($Evidence.ComponentParts)
  }
}

function Add-ChannelExtraArtifact {
  param(
    [Parameter(Mandatory = $true)]$Receipt,
    [Parameter(Mandatory = $true)][string]$Name
  )

  $path = Join-Path $Receipt.Definition.OutputDir $Name
  $snapshot = New-ArtifactSnapshot -Channel $Receipt.Definition.Channel -Path $path -StartedUtc $Receipt.StartedUtc
  $Receipt.Definition.ExtraArtifacts = @($Receipt.Definition.ExtraArtifacts) + $Name
  $Receipt.Artifacts = @($Receipt.Artifacts) + $snapshot
}

function Assert-ChannelRelease {
  param(
    [Parameter(Mandatory = $true)]$Receipt,
    [Parameter(Mandatory = $true)][string]$Version,
    [Parameter(Mandatory = $true)][int]$Build,
    [Parameter(Mandatory = $true)][string]$SourceCommit,
    [scriptblock]$WindowsInfoReader = $null
  )

  $definition = $Receipt.Definition
  if ($Receipt.Version -cne $Version -or $Receipt.Build -ne $Build) {
    throw "Channel $($definition.Channel) version/build receipt drift."
  }
  Assert-HeadUnchanged -Expected $SourceCommit -Actual $Receipt.SourceCommit
  $uiPath = Join-Path $definition.ReleaseDir $definition.DeployedUiName
  Assert-FreshFile -Path $uiPath -NotBefore $Receipt.StartedUtc
  Assert-WindowsVersion -Path $uiPath -Expected "$Version+$Build" -Reader $WindowsInfoReader
  if ($definition.IncludeEngine) {
    Assert-FreshFile -Path (Join-Path $definition.ReleaseDir 'fengshen-engine.exe') -NotBefore $Receipt.StartedUtc
  }
  $appSoPath = Join-Path $definition.ReleaseDir 'data/app.so'
  Assert-FreshFile -Path $appSoPath -NotBefore $Receipt.StartedUtc
  if ((Get-Sha256 -Path $appSoPath) -cne $Receipt.AppSoSha256) {
    throw "data/app.so hash mismatch for $($definition.Channel)."
  }
  foreach ($relative in @('fengshen-engine-v2.exe', 'v2')) {
    if (Test-Path -LiteralPath (Join-Path $definition.ReleaseDir $relative)) {
      throw "Legacy V2 payload is not allowed in $($definition.Channel) release: $relative"
    }
  }

  $actualFiles = @(Get-ChildItem -LiteralPath $definition.OutputDir -File)
  $actualNames = @($actualFiles | ForEach-Object { $_.Name })
  Assert-InstallerSet -Definition $definition -Names $actualNames
  $expectedNames = @($Receipt.Artifacts | ForEach-Object { $_.name } | Sort-Object)
  $actualNames = @($actualNames | Sort-Object)
  if ($expectedNames.Count -ne $actualNames.Count) {
    throw "Channel $($definition.Channel) artifact count changed; a package or volume is missing or unexpected."
  }
  for ($index = 0; $index -lt $expectedNames.Count; $index++) {
    if ($expectedNames[$index] -cne $actualNames[$index]) {
      throw "Channel $($definition.Channel) artifact set changed; expected $($expectedNames[$index]), found $($actualNames[$index])."
    }
  }
  foreach ($expected in $Receipt.Artifacts) {
    $path = Join-Path $definition.OutputDir $expected.name
    Assert-FreshFile -Path $path -NotBefore $Receipt.StartedUtc
    $item = Get-Item -LiteralPath $path
    if ([long]$item.Length -ne [long]$expected.size_bytes -or
        (Get-Sha256 -Path $path) -cne $expected.sha256) {
      throw "Artifact hash/size mismatch: $path"
    }
  }
  $installerPath = Join-Path $definition.OutputDir ($definition.InstallerBaseName + '.exe')
  Assert-WindowsVersion -Path $installerPath -Expected "$Version.$Build" -Reader $WindowsInfoReader
}

function Assert-ReleaseGroup {
  param(
    [Parameter(Mandatory = $true)][array]$Receipts,
    [Parameter(Mandatory = $true)][string]$Version,
    [Parameter(Mandatory = $true)][int]$Build,
    [Parameter(Mandatory = $true)][string]$SourceCommit,
    [scriptblock]$WindowsInfoReader = $null,
    [string[]]$SecretCanaries = @()
  )

  if ($Receipts.Count -ne 3) {
    throw 'A formal V3 group requires user, dev and admin receipts.'
  }
  $channels = @()
  foreach ($channel in @('user', 'dev', 'admin')) {
    $selected = @($Receipts | Where-Object { $_.Definition.Channel -ceq $channel })
    if ($selected.Count -ne 1) {
      throw "Expected exactly one $channel receipt; found $($selected.Count)."
    }
    $receipt = $selected[0]
    Assert-ChannelRelease -Receipt $receipt -Version $Version -Build $Build -SourceCommit $SourceCommit -WindowsInfoReader $WindowsInfoReader
    $artifacts = @()
    foreach ($artifact in @($receipt.Artifacts | Sort-Object path)) {
      $artifacts += [pscustomobject][ordered]@{
        path = $artifact.path
        size_bytes = [long]$artifact.size_bytes
        sha256 = $artifact.sha256
      }
    }
    $channels += [pscustomobject][ordered]@{
      channel = $channel
      source_commit = $receipt.SourceCommit
      components = @($receipt.ComponentParts)
      artifacts = $artifacts
    }
  }
  $manifest = [pscustomobject][ordered]@{
    version = $Version
    build = $Build
    source_commit = $SourceCommit
    channels = $channels
  }
  if (@($SecretCanaries | Where-Object { -not [string]::IsNullOrEmpty($_) }).Count -gt 0) {
    foreach ($receipt in $Receipts) {
      $paths = @(
        Get-ChildItem -LiteralPath $receipt.Definition.ReleaseDir -Recurse -File
        Get-ChildItem -LiteralPath $receipt.Definition.OutputDir -File
      ) | ForEach-Object { $_.FullName }
      Assert-FilesWithoutSecretCanaries -Paths $paths -Canaries $SecretCanaries
    }
    Assert-TextWithoutSecretCanaries -Text ($manifest | ConvertTo-Json -Depth 8) -Canaries $SecretCanaries -Label 'release manifest'
  }
  return $manifest
}

function Assert-WebVersionMetadata {
  param(
    [Parameter(Mandatory = $true)][string]$WebDirectory,
    [Parameter(Mandatory = $true)][string]$Version,
    [Parameter(Mandatory = $true)][int]$Build
  )

  $path = Join-Path $WebDirectory 'version.json'
  if (-not (Test-Path -LiteralPath $path -PathType Leaf)) {
    throw "Missing generated Web version metadata: $path"
  }
  $metadata = Get-Content -LiteralPath $path -Raw | ConvertFrom-Json
  if ([string]$metadata.version -cne $Version -or
      [string]$metadata.build_number -cne [string]$Build) {
    throw "Web version drift: expected $Version+$Build, found $($metadata.version)+$($metadata.build_number)."
  }
}

function Assert-AndroidVersionMetadata {
  param(
    [Parameter(Mandatory = $true)][string]$BadgingText,
    [Parameter(Mandatory = $true)][string]$Version,
    [Parameter(Mandatory = $true)][int]$Build
  )

  $code = [regex]::Match($BadgingText, "versionCode='(?<value>[0-9]+)'")
  $name = [regex]::Match($BadgingText, "versionName='(?<value>[^']+)'")
  if (-not $code.Success -or -not $name.Success -or
      $code.Groups['value'].Value -cne [string]$Build -or
      $name.Groups['value'].Value -cne $Version) {
    throw "Android version drift: expected versionCode=$Build and versionName=$Version."
  }
}

function New-ZipFromDirectory {
  param([string]$SourceDirectory, [string]$DestinationPath)
  Add-Type -AssemblyName System.IO.Compression.FileSystem
  [IO.Compression.ZipFile]::CreateFromDirectory(
    $SourceDirectory,
    $DestinationPath,
    [IO.Compression.CompressionLevel]::Optimal,
    $false
  )
}

function Build-AdminWeb {
  param(
    [Parameter(Mandatory = $true)]$Definition,
    [Parameter(Mandatory = $true)][string]$WorkRoot,
    [Parameter(Mandatory = $true)][string]$Version,
    [Parameter(Mandatory = $true)][int]$Build
  )

  $started = [DateTime]::UtcNow
  Invoke-Native -FilePath 'flutter' -WorkingDirectory $Definition.FrontendDir -Arguments @('clean')
  Invoke-Native -FilePath 'flutter' -WorkingDirectory $Definition.FrontendDir -Arguments @(
    'build', 'web', '--release', '--build-name', $Version, '--build-number', [string]$Build
  )
  $source = Join-Path $Definition.FrontendDir 'build/web'
  $versionPath = Join-Path $source 'version.json'
  Assert-FreshFile -Path $versionPath -NotBefore $started
  Assert-WebVersionMetadata -WebDirectory $source -Version $Version -Build $Build
  $stage = Join-Path $WorkRoot 'admin-web'
  Copy-DirectoryContents -Source $source -Destination $stage
  Assert-WebVersionMetadata -WebDirectory $stage -Version $Version -Build $Build
  $name = "fengshen-admin-web-v$Version+$Build.zip"
  New-ZipFromDirectory -SourceDirectory $stage -DestinationPath (Join-Path $Definition.OutputDir $name)
  return $name
}

function Resolve-Aapt {
  $command = Get-Command aapt -ErrorAction SilentlyContinue
  if ($null -ne $command) {
    return $command.Source
  }
  foreach ($sdk in @($env:ANDROID_HOME, $env:ANDROID_SDK_ROOT)) {
    if ([string]::IsNullOrWhiteSpace($sdk)) {
      continue
    }
    $buildTools = Join-Path $sdk 'build-tools'
    if (-not (Test-Path -LiteralPath $buildTools -PathType Container)) {
      continue
    }
    foreach ($directory in @(Get-ChildItem -LiteralPath $buildTools -Directory | Sort-Object Name -Descending)) {
      $candidate = Join-Path $directory.FullName 'aapt.exe'
      if (Test-Path -LiteralPath $candidate -PathType Leaf) {
        return $candidate
      }
    }
  }
  throw 'Android packaging requires aapt from the existing Android SDK.'
}

function Build-AdminAndroid {
  param(
    [Parameter(Mandatory = $true)]$Definition,
    [Parameter(Mandatory = $true)][string]$Version,
    [Parameter(Mandatory = $true)][int]$Build
  )

  $started = [DateTime]::UtcNow
  Invoke-Native -FilePath 'flutter' -WorkingDirectory $Definition.FrontendDir -Arguments @('clean')
  Invoke-Native -FilePath 'flutter' -WorkingDirectory $Definition.FrontendDir -Arguments @(
    'build', 'apk', '--release', '--build-name', $Version, '--build-number', [string]$Build
  )
  $apk = Join-Path $Definition.FrontendDir 'build/app/outputs/flutter-apk/app-release.apk'
  Assert-FreshFile -Path $apk -NotBefore $started
  $aapt = Resolve-Aapt
  $badging = @(& $aapt dump badging $apk)
  if ($LASTEXITCODE -ne 0) {
    throw "aapt failed with exit code $LASTEXITCODE."
  }
  Assert-AndroidVersionMetadata -BadgingText ($badging -join "`n") -Version $Version -Build $Build
  $name = "fengshen-admin-android-v$Version+$Build.apk"
  $destination = Join-Path $Definition.OutputDir $name
  Copy-Item -LiteralPath $apk -Destination $destination
  if ((Get-Sha256 -Path $apk) -cne (Get-Sha256 -Path $destination)) {
    throw 'Android APK deployment hash mismatch.'
  }
  return $name
}

function Assert-ZipArtifacts {
  param(
    [Parameter(Mandatory = $true)][string]$ZipPath,
    [Parameter(Mandatory = $true)]$Manifest
  )

  Add-Type -AssemblyName System.IO.Compression.FileSystem
  $archive = [IO.Compression.ZipFile]::OpenRead($ZipPath)
  try {
    $entries = @{}
    foreach ($entry in $archive.Entries) {
      if (-not [string]::IsNullOrEmpty($entry.Name)) {
        $entries[$entry.FullName.Replace('\', '/')] = $entry
      }
    }
    $expectedCount = 1
    foreach ($channel in $Manifest.channels) {
      foreach ($artifact in $channel.artifacts) {
        $expectedCount++
        $path = [string]$artifact.path
        if (-not $entries.ContainsKey($path)) {
          throw "Formal zip is missing $path."
        }
        $entry = $entries[$path]
        if ([long]$entry.Length -ne [long]$artifact.size_bytes) {
          throw "Formal zip size mismatch for $path."
        }
        $stream = $entry.Open()
        $sha = [Security.Cryptography.SHA256]::Create()
        try {
          $hash = ([BitConverter]::ToString($sha.ComputeHash($stream))).Replace('-', '').ToLowerInvariant()
        } finally {
          $sha.Dispose()
          $stream.Dispose()
        }
        if ($hash -cne $artifact.sha256) {
          throw "Formal zip hash mismatch for $path."
        }
      }
    }
    if (-not $entries.ContainsKey('manifest.json')) {
      throw 'Formal zip is missing manifest.json.'
    }
    if ($entries.Count -ne $expectedCount) {
      throw 'Formal zip contains unexpected files.'
    }
  } finally {
    $archive.Dispose()
  }
}

function Invoke-MakeAll {
  param(
    [switch]$IncludeWeb,
    [switch]$IncludeAndroid,
    [string]$FusionResourceDir = '',
    [string[]]$SkipComponents = @()
  )

  $root = Split-Path -Parent $script:MakeAllInstallerRoot
  foreach ($tool in @('git', 'go', 'flutter')) {
    if ($null -eq (Get-Command $tool -ErrorAction SilentlyContinue)) {
      throw "Required build tool not found: $tool"
    }
  }
  $truth = Read-VersionTruth -Root $root
  $branchLines = @(Get-GitOutput -Root $root -Arguments @('branch', '--show-current'))
  $branch = if ($branchLines.Count -eq 1) { [string]$branchLines[0] } else { '' }
  $status = @(Get-GitOutput -Root $root -Arguments @('status', '--porcelain=v1', '--untracked-files=normal'))
  $head = Get-CurrentHead -Root $root
  $tags = @(Get-GitOutput -Root $root -Arguments @('tag', '--list', 'v3.*'))
  Assert-ReleaseSource -Version $truth.Version -Branch $branch -StatusLines $status -Head $head -Tags $tags
  & (Join-Path $script:MakeAllInstallerRoot 'version.ps1') -Check -Root $root

  $releaseRoot = Join-Path $root 'release/v3'
  $finalDirectory = Join-Path $releaseRoot "v$($truth.Version)+$($truth.Build)-$($head.Substring(0, 12))"
  if (Test-Path -LiteralPath $finalDirectory) {
    throw "Release destination already exists: $finalDirectory"
  }
  # Scratch must stay short: long resource paths under a deep work root blow
  # Windows MAX_PATH (260) and fail Copy-Item, ISCC and Remove-Item alike.
  # TEMP + an 8-char guid keeps the worst case bounded.
  $workRoot = Join-Path $env:TEMP ('fsv3-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
  # Component parts are the reuse cache, so they deliberately outlive the run and
  # are NOT removed by the finally block below. They are keyed by the commit they
  # were built from, and both the early check here and assemble_channel.ps1 refuse
  # a part whose source_commit is not this HEAD.
  $partsRoot = Get-ComponentPartsRoot -SourceCommit $head
  $finalCreated = $false
  $succeeded = $false
  New-Item -ItemType Directory -Path $workRoot -Force | Out-Null
  try {
    $fusionResourceDir = Resolve-FusionResourceDir -Root $root -Explicit $FusionResourceDir
    Write-Host "Fusion resources: $fusionResourceDir"
    Write-Host "Component parts: $partsRoot"

    $definitions = Get-ChannelDefinitions -Root $root -WorkRoot $workRoot -PartsRoot $partsRoot -Version $truth.Version -Build $truth.Build
    $receipts = @()
    foreach ($definition in $definitions) {
      $evidence = Build-WindowsChannel -Root $root -Definition $definition -Version $truth.Version -Build $truth.Build `
        -SourceCommit $head -FusionResourceDir $fusionResourceDir -SkipComponents $SkipComponents
      $receipts += New-ChannelReceipt -Definition $definition -Evidence $evidence -Version $truth.Version -Build $truth.Build -SourceCommit $head
    }

    if ($IncludeWeb -or $IncludeAndroid) {
      $adminDefinition = @($definitions | Where-Object { $_.Channel -ceq 'admin' })[0]
      $adminReceipt = @($receipts | Where-Object { $_.Definition.Channel -ceq 'admin' })[0]
      if ($IncludeWeb) {
        $webName = Build-AdminWeb -Definition $adminDefinition -WorkRoot $workRoot -Version $truth.Version -Build $truth.Build
        Add-ChannelExtraArtifact -Receipt $adminReceipt -Name $webName
        Assert-HeadUnchanged -Expected $head -Actual (Get-CurrentHead -Root $root)
      }
      if ($IncludeAndroid) {
        $androidName = Build-AdminAndroid -Definition $adminDefinition -Version $truth.Version -Build $truth.Build
        Add-ChannelExtraArtifact -Receipt $adminReceipt -Name $androidName
        Assert-HeadUnchanged -Expected $head -Actual (Get-CurrentHead -Root $root)
      }
    }

    $manifest = Assert-ReleaseGroup -Receipts $receipts -Version $truth.Version -Build $truth.Build -SourceCommit $head -SecretCanaries @(Read-ReleaseSecretCanaries)
    Assert-HeadUnchanged -Expected $head -Actual (Get-CurrentHead -Root $root)
    Assert-WorkspaceClean -Root $root
    & (Join-Path $script:MakeAllInstallerRoot 'version.ps1') -Check -Root $root

    $packageDirectory = Join-Path $workRoot 'package'
    New-Item -ItemType Directory -Path $packageDirectory | Out-Null
    Move-Item -LiteralPath (Join-Path $workRoot 'output') -Destination (Join-Path $packageDirectory 'output')
    $manifestInPackage = Join-Path $packageDirectory 'manifest.json'
    Write-Utf8NoBom -Path $manifestInPackage -Text ($manifest | ConvertTo-Json -Depth 8)
    $zipName = "fengshen-three-client-v$($truth.Version)+$($truth.Build).zip"
    $temporaryZip = Join-Path $workRoot $zipName
    New-ZipFromDirectory -SourceDirectory $packageDirectory -DestinationPath $temporaryZip
    Assert-ZipArtifacts -ZipPath $temporaryZip -Manifest $manifest
    Assert-HeadUnchanged -Expected $head -Actual (Get-CurrentHead -Root $root)
    Assert-WorkspaceClean -Root $root
    & (Join-Path $script:MakeAllInstallerRoot 'version.ps1') -Check -Root $root

    New-Item -ItemType Directory -Path $finalDirectory | Out-Null
    $finalCreated = $true
    Move-Item -LiteralPath $manifestInPackage -Destination (Join-Path $finalDirectory 'manifest.json')
    Move-Item -LiteralPath $temporaryZip -Destination (Join-Path $finalDirectory $zipName)
    $succeeded = $true
    Write-Host "V3 release group ready: $finalDirectory"
  } finally {
    if (-not $succeeded -and $finalCreated -and (Test-Path -LiteralPath $finalDirectory)) {
      Remove-Item -LiteralPath $finalDirectory -Recurse -Force
    }
    if (Test-Path -LiteralPath $workRoot) {
      Remove-Item -LiteralPath $workRoot -Recurse -Force
    }
  }
}

if ($MyInvocation.InvocationName -ne '.') {
  Invoke-MakeAll -IncludeWeb:$WithWeb -IncludeAndroid:$WithAndroid `
    -FusionResourceDir $FusionResourceDir -SkipComponents $SkipComponents
}
