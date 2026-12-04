# Shared component-manifest contract and build guards.
#
# Dot-source this file. It defines pure helpers only; parsing or dot-sourcing it
# must never build, copy or delete anything.
#
# Every component build script writes exactly one component-manifest.json into
# its own output directory. Assembly trusts those manifests and nothing else:
# digests embedded into other components (engine ldflags) and digests verified
# during assembly both come from here, never from hand-typed parameters.

if ($null -eq (Get-Command Get-ComponentMatrixComponents -ErrorAction SilentlyContinue)) {
  . (Join-Path $PSScriptRoot 'component_matrix.ps1')
}

$script:ComponentManifestSchema = 1
$script:ComponentManifestFile = 'component-manifest.json'
$script:ComponentFailureFile = 'build-failure.json'
$script:ComponentSha256Pattern = '^[0-9a-f]{64}$'
$script:ComponentManifestChannels = @('user', 'dev', 'admin', 'shared')

function Get-ComponentManifestFileName { return $script:ComponentManifestFile }
function Get-ComponentFailureFileName { return $script:ComponentFailureFile }

# Subtitle files are runtime task products, not installer payloads. Engine parts
# carry this contract so assembly receipts describe the report and atomic output
# group while setup.iss excludes the corresponding caches and generated videos.
function Get-SubtitleDeliveryContract {
  return [pscustomobject][ordered]@{
    final_video_suffix = '.mp4'
    subtitle_suffixes = @('.srt', '.ass')
    report_suffix = '.subtitle-report.json'
    cache_root = 'work/subtitle'
    task_outputs_packaged = $false
  }
}

function Assert-SubtitleDeliveryContract {
  param([Parameter(Mandatory = $true)]$Contract)

  if ($null -eq $Contract) { throw 'Subtitle delivery contract is missing.' }
  if ([string]$Contract.final_video_suffix -cne '.mp4') { throw 'Subtitle final video suffix must be .mp4.' }
  if ((@($Contract.subtitle_suffixes) -join ',') -cne '.srt,.ass') { throw 'Subtitle sidecar suffixes must be .srt,.ass.' }
  if ([string]$Contract.report_suffix -cne '.subtitle-report.json') { throw 'Subtitle report suffix is missing or incorrect.' }
  if ([string]$Contract.cache_root -cne 'work/subtitle') { throw 'Subtitle cache root must be work/subtitle.' }
  if ([bool]$Contract.task_outputs_packaged) { throw 'Generated subtitle task outputs must never be packaged.' }
}

function Write-Utf8NoBomText {
  param(
    [Parameter(Mandatory = $true)][string]$Path,
    [Parameter(Mandatory = $true)][string]$Text
  )
  [IO.File]::WriteAllText($Path, $Text, (New-Object System.Text.UTF8Encoding($false)))
}

function Get-ComponentSha256 {
  param([Parameter(Mandatory = $true)][string]$Path)
  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
    throw "Cannot hash missing file: $Path"
  }
  return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant()
}

function Assert-Sha256Hex {
  param(
    [Parameter(Mandatory = $true)][AllowEmptyString()][string]$Value,
    [Parameter(Mandatory = $true)][string]$Label
  )
  if ($Value -notmatch $script:ComponentSha256Pattern) {
    throw "$Label must be 64 lowercase hex characters, found '$Value'."
  }
}

# Component output must live outside the repository so a rebuild can never leave
# build evidence inside the source tree or trip the clean-workspace release gate.
function Assert-ComponentOutputOutsideRepo {
  param(
    [Parameter(Mandatory = $true)][string]$Root,
    [Parameter(Mandatory = $true)][string]$Output
  )

  $repo = [IO.Path]::GetFullPath($Root).TrimEnd('\', '/')
  $target = [IO.Path]::GetFullPath($Output)
  $prefix = $repo + [IO.Path]::DirectorySeparatorChar
  if ($target.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase) -or
      $target.TrimEnd('\', '/').Equals($repo, [StringComparison]::OrdinalIgnoreCase)) {
    throw "Component output must be outside the repository: $target"
  }
  return $target
}

function New-ComponentOutput {
  param(
    [Parameter(Mandatory = $true)][string]$Root,
    [Parameter(Mandatory = $true)][string]$Output
  )

  $target = Assert-ComponentOutputOutsideRepo -Root $Root -Output $Output
  if (Test-Path -LiteralPath $target) {
    throw "Use a fresh component output directory; stale evidence must not survive a rebuild: $target"
  }
  New-Item -ItemType Directory -Path $target -Force | Out-Null
  return $target
}

function Write-ComponentFailure {
  param(
    [Parameter(Mandatory = $true)][string]$Output,
    [Parameter(Mandatory = $true)][string]$Reason,
    [string]$Component = ''
  )

  if (-not (Test-Path -LiteralPath $Output -PathType Container)) { return }
  $payload = [ordered]@{
    schema = $script:ComponentManifestSchema
    build = 'failed'
    component = $Component
    reason = $Reason
    failed_at_utc = [DateTime]::UtcNow.ToString('o')
  }
  Write-Utf8NoBomText -Path (Join-Path $Output $script:ComponentFailureFile) -Text (ConvertTo-Json -InputObject $payload -Depth 10)
}

function Invoke-NativeComponent {
  param(
    [Parameter(Mandatory = $true)][string]$FilePath,
    [Parameter(Mandatory = $true)][string]$WorkingDirectory,
    [string[]]$Arguments = @(),
    [string]$Transcript = ''
  )

  if (-not (Test-Path -LiteralPath $WorkingDirectory -PathType Container)) {
    throw "Native working directory does not exist: $WorkingDirectory"
  }
  Push-Location $WorkingDirectory
  try {
    if ([string]::IsNullOrEmpty($Transcript)) {
      & $FilePath @Arguments
    } else {
      $previous = $ErrorActionPreference
      $ErrorActionPreference = 'Continue'
      try {
        & $FilePath @Arguments 2>&1 | ForEach-Object {
          $line = [string]$_
          [IO.File]::AppendAllText($Transcript, ($line + [Environment]::NewLine), (New-Object System.Text.UTF8Encoding($false)))
          Write-Output $line
        }
      } finally {
        $ErrorActionPreference = $previous
      }
    }
    $exitCode = $LASTEXITCODE
  } finally {
    Pop-Location
  }
  if ($exitCode -ne 0) {
    throw "$FilePath $($Arguments -join ' ') failed with exit code $exitCode in $WorkingDirectory."
  }
}

function Get-RelativeComponentPath {
  param(
    [Parameter(Mandatory = $true)][string]$Base,
    [Parameter(Mandatory = $true)][string]$Target
  )

  $baseUri = [Uri]::new([IO.Path]::GetFullPath($Base).TrimEnd('\', '/') + [IO.Path]::DirectorySeparatorChar)
  $targetUri = [Uri]::new([IO.Path]::GetFullPath($Target))
  $relative = [Uri]::UnescapeDataString($baseUri.MakeRelativeUri($targetUri).ToString())
  # Manifest paths are stored POSIX-style so the JSON stays canonical and
  # diff-friendly; Join-Path on the consumer side accepts them unchanged.
  return $relative.Replace('\', '/')
}

function New-ComponentArtifact {
  param(
    [Parameter(Mandatory = $true)][string]$PartRoot,
    [Parameter(Mandatory = $true)][string]$Path
  )

  $absolute = if ([IO.Path]::IsPathRooted($Path)) { $Path } else { Join-Path $PartRoot $Path }
  if (-not (Test-Path -LiteralPath $absolute -PathType Leaf)) {
    throw "Declared component artifact is missing: $absolute"
  }
  return [pscustomobject]@{
    path = Get-RelativeComponentPath -Base $PartRoot -Target $absolute
    sha256 = Get-ComponentSha256 -Path $absolute
    bytes = (Get-Item -LiteralPath $absolute).Length
  }
}

function New-ComponentManifest {
  param(
    [Parameter(Mandatory = $true)][string]$Component,
    [Parameter(Mandatory = $true)][string]$Channel,
    [string]$Version = '',
    [int]$Build = 0,
    [string]$SourceCommit = '',
    [Parameter(Mandatory = $true)][string]$PartRoot,
    [string]$PartDir = '',
    [string[]]$ArtifactPaths = @(),
    $Extra = $null
  )

  if ($script:ComponentManifestChannels -cnotcontains $Channel) {
    throw "Unknown manifest channel '$Channel'; expected one of: $($script:ComponentManifestChannels -join ', ')."
  }
  if ([string]::IsNullOrEmpty($PartDir)) { $PartDir = $Component }
  $artifacts = @()
  foreach ($artifactPath in $ArtifactPaths) {
    $artifacts += New-ComponentArtifact -PartRoot $PartRoot -Path $artifactPath
  }
  $manifest = [ordered]@{
    schema = $script:ComponentManifestSchema
    component = $Component
    channel = $Channel
    version = $Version
    build = $Build
    source_commit = $SourceCommit
    built_at_utc = [DateTime]::UtcNow.ToString('o')
    part_dir = $PartDir
    artifacts = @($artifacts)
  }
  if ($null -ne $Extra) { $manifest.extra = $Extra }
  return [pscustomobject]$manifest
}

function Get-ComponentManifestPath {
  param([Parameter(Mandatory = $true)][string]$Output)
  return Join-Path $Output $script:ComponentManifestFile
}

function Write-ComponentManifest {
  param(
    [Parameter(Mandatory = $true)][string]$Output,
    [Parameter(Mandatory = $true)]$Manifest
  )

  Assert-ComponentManifest -Manifest $Manifest
  $path = Get-ComponentManifestPath -Output $Output
  Write-Utf8NoBomText -Path $path -Text (ConvertTo-Json -InputObject $Manifest -Depth 30)
  return $path
}

function Read-ComponentManifest {
  param([Parameter(Mandatory = $true)][string]$Path)

  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
    throw "Missing component manifest: $Path"
  }
  $raw = [IO.File]::ReadAllText($Path, [Text.Encoding]::UTF8)
  try {
    $manifest = $raw | ConvertFrom-Json
  } catch {
    throw "Component manifest is not valid JSON: $Path"
  }
  Assert-ComponentManifest -Manifest $Manifest -Path $Path
  return $manifest
}

function Assert-ComponentManifest {
  param(
    [Parameter(Mandatory = $true)]$Manifest,
    [string]$Path = ''
  )

  $label = if ([string]::IsNullOrEmpty($Path)) { 'component manifest' } else { "component manifest $Path" }
  if ($null -eq $Manifest) { throw "$label is empty." }
  foreach ($property in @('schema', 'component', 'channel', 'part_dir', 'artifacts')) {
    if (-not $Manifest.PSObject.Properties[$property]) { throw "$label is missing '$property'." }
  }
  if ([int]$Manifest.schema -ne $script:ComponentManifestSchema) {
    throw "$label has unsupported schema $($Manifest.schema); expected $($script:ComponentManifestSchema)."
  }
  if ($script:ComponentManifestChannels -cnotcontains [string]$Manifest.channel) {
    throw "$label has unknown channel '$($Manifest.channel)'."
  }
  $known = @(Get-ComponentMatrixComponents)
  if ($known -cnotcontains [string]$Manifest.component) {
    throw "$label has unknown component '$($Manifest.component)'; expected one of: $($known -join ', ')."
  }
  $artifacts = @($Manifest.artifacts)
  foreach ($artifact in $artifacts) {
    foreach ($property in @('path', 'sha256', 'bytes')) {
      if (-not $artifact.PSObject.Properties[$property]) { throw "$label artifact is missing '$property'." }
    }
    if ([IO.Path]::IsPathRooted([string]$artifact.path)) {
      throw "$label artifact path must be relative: $($artifact.path)"
    }
    Assert-Sha256Hex -Value ([string]$artifact.sha256) -Label "$label artifact '$($artifact.path)' sha256"
  }
  if ($Manifest.PSObject.Properties['source_commit'] -and -not [string]::IsNullOrEmpty([string]$Manifest.source_commit)) {
    $commit = [string]$Manifest.source_commit
    if ($commit -notmatch '^[0-9a-f]{40}$') { throw "$label source_commit must be 40 lowercase hex characters, found '$commit'." }
  }
}

# Re-hash every artifact listed in a manifest. Assembly calls this before it
# copies anything, so a tampered or partially written part fails here.
# Manifest paths are relative to the component's -Output root (the directory
# holding component-manifest.json), which already includes part_dir.
function Assert-ComponentManifestArtifacts {
  param(
    [Parameter(Mandatory = $true)]$Manifest,
    [Parameter(Mandatory = $true)][string]$BaseRoot
  )

  foreach ($artifact in @($Manifest.artifacts)) {
    $absolute = Join-Path $BaseRoot ([string]$artifact.path)
    if (-not (Test-Path -LiteralPath $absolute -PathType Leaf)) {
      throw "Component artifact is missing: $absolute"
    }
    $actual = Get-ComponentSha256 -Path $absolute
    if ($actual -cne [string]$artifact.sha256) {
      throw "Component artifact digest mismatch: $absolute expected $($artifact.sha256), found $actual."
    }
    $bytes = (Get-Item -LiteralPath $absolute).Length
    if ($bytes -ne [long]$artifact.bytes) {
      throw "Component artifact size mismatch: $absolute expected $($artifact.bytes), found $bytes."
    }
  }
}

function Get-ComponentManifestExtra {
  param(
    [Parameter(Mandatory = $true)]$Manifest,
    [Parameter(Mandatory = $true)][string]$Name
  )

  if (-not $Manifest.PSObject.Properties['extra']) {
    throw "Component manifest for '$($Manifest.component)' has no extra section; '$Name' is required."
  }
  if (-not $Manifest.extra.PSObject.Properties[$Name]) {
    throw "Component manifest for '$($Manifest.component)' is missing extra.$Name."
  }
  return $Manifest.extra.$Name
}

function Get-ComponentSourceCommit {
  param([Parameter(Mandatory = $true)][string]$Root)

  $lines = @(& git -C $Root rev-parse HEAD)
  if ($LASTEXITCODE -ne 0) { throw "git rev-parse HEAD failed with exit code $LASTEXITCODE in $Root." }
  if ($lines.Count -ne 1) { throw 'Could not resolve exactly one HEAD commit.' }
  return ([string]$lines[0]).Trim()
}

# A part built from a different commit than the one being packaged is stale
# evidence, even when its digests are internally consistent.
function Assert-ComponentSourceCommit {
  param(
    [Parameter(Mandatory = $true)]$Manifest,
    [Parameter(Mandatory = $true)][string]$Expected
  )

  $actual = [string]$Manifest.source_commit
  if ([string]::IsNullOrEmpty($actual)) {
    throw "Component manifest for '$($Manifest.component)' does not record source_commit."
  }
  if ($actual -cne $Expected) {
    throw "Component '$($Manifest.component)' was built from commit $actual but the repository is at $Expected. Rebuild it."
  }
  return $actual
}

function Assert-ComponentFreshFile {
  param(
    [Parameter(Mandatory = $true)][string]$Path,
    [Parameter(Mandatory = $true)][datetime]$NotBefore
  )

  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
    throw "Missing required artifact: $Path"
  }
  if ((Get-Item -LiteralPath $Path).LastWriteTimeUtc -lt $NotBefore.AddSeconds(-2)) {
    throw "Stale artifact: $Path"
  }
}

function Get-ComponentWindowsVersion {
  param([Parameter(Mandatory = $true)][string]$Path)
  $info = (Get-Item -LiteralPath $Path).VersionInfo
  return [pscustomobject]@{
    FileVersion = ([string]$info.FileVersion).Trim()
    ProductVersion = ([string]$info.ProductVersion).Trim()
  }
}

function Assert-ComponentWindowsVersion {
  param(
    [Parameter(Mandatory = $true)][string]$Path,
    [Parameter(Mandatory = $true)][string]$Expected,
    [scriptblock]$Reader = $null
  )

  $actual = if ($null -eq $Reader) { Get-ComponentWindowsVersion -Path $Path } else { & $Reader $Path }
  # Inno Setup pads the version strings it embeds in the installer resource
  # table, so trailing spaces are not part of the version.
  $fileVersion = ([string]$actual.FileVersion).Trim()
  $productVersion = ([string]$actual.ProductVersion).Trim()
  if ($fileVersion -cne $Expected -or $productVersion -cne $Expected) {
    throw "Windows version mismatch for ${Path}: expected $Expected, found FileVersion=$($actual.FileVersion), ProductVersion=$($actual.ProductVersion)."
  }
  return [pscustomobject]@{ FileVersion = $fileVersion; ProductVersion = $productVersion }
}
