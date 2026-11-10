# Compile the Inno Setup installer for one channel from an assembled release directory.
#
# This stage never builds a component. It expects assemble_channel.ps1 to have
# produced the release layout already, wipes runtime residue a live run may have
# left in that staging directory, reconciles the pre-seeded fonts, compiles
# setup.iss and asserts the artifact set the release contract expects.
[CmdletBinding()]
param(
  [Parameter(Mandatory = $true)][ValidateSet('user', 'dev', 'admin')][string]$Channel,
  # '' = release\<ReleaseSubdir> under the repository root.
  [string]$ReleaseDir = '',
  # '' = installer\<channel>_client\output under the repository root.
  [string]$OutputDir = '',
  # Resource-center part to take pre-seeded fonts from. Only valid for channels
  # that package resource_center; omit it when the release was assembled already.
  [string]$ResourceCenterPart = '',
  # '' / 0 = take the projection from version.json.
  [string]$Version = '',
  [int]$Build = 0
)

$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)

$repo = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\..'))
. (Join-Path $PSScriptRoot 'component_matrix.ps1')
. (Join-Path $PSScriptRoot 'component_manifest.ps1')
. (Join-Path $PSScriptRoot 'installer_packaging.ps1')
. (Join-Path $repo 'installer\version.ps1')

try {
  $definition = Get-ChannelDefinition -Root $repo -Channel $Channel
  $packaged = @(Get-ChannelPackagedComponents -Channel $Channel)
  if ($packaged -cnotcontains 'resource_center' -and -not [string]::IsNullOrEmpty($ResourceCenterPart)) {
    throw "Channel '$Channel' does not package resource_center; drop -ResourceCenterPart. Packaged: $($packaged -join ', ')."
  }

  if ([string]::IsNullOrEmpty($ReleaseDir)) {
    $ReleaseDir = Join-Path $repo ('release\' + ([string]$definition.ReleaseSubdir))
  }
  if ([string]::IsNullOrEmpty($OutputDir)) {
    $OutputDir = Join-Path (Split-Path -Parent $definition.SetupPath) 'output'
  }
  $ReleaseDir = [IO.Path]::GetFullPath($ReleaseDir)
  $OutputDir = [IO.Path]::GetFullPath($OutputDir)

  if (-not (Test-Path -LiteralPath $ReleaseDir -PathType Container)) {
    throw "Release directory does not exist: $ReleaseDir. Run assemble_channel.ps1 -Channel $Channel first."
  }
  $payload = @(Get-ChildItem -LiteralPath $ReleaseDir -Recurse -File -Force)
  if ($payload.Count -eq 0) {
    throw "Release directory is empty: $ReleaseDir. Run assemble_channel.ps1 -Channel $Channel first."
  }

  if ([string]::IsNullOrEmpty($Version) -or $Build -eq 0) {
    $truth = Read-VersionTruth -Root $repo
    if ([string]::IsNullOrEmpty($Version)) { $Version = [string]$truth.Version }
    if ($Build -eq 0) { $Build = [int]$truth.Build }
  }
  $baseName = Get-InstallerBaseName -SetupPath $definition.SetupPath -Version $Version -Build $Build
  # Resolved before anything is mutated so a missing compiler cannot leave the
  # staging directory half cleaned.
  $compiler = Get-InstallerCompiler

  Write-Output "Packaging $Channel v$Version+$Build -> $OutputDir"
  Write-Output "  release: $ReleaseDir ($($payload.Count) file(s))"
  Write-Output "  compiler: $compiler"

  Clear-InstallerReleaseResidue -ReleaseDir $ReleaseDir

  if ($packaged -ccontains 'resource_center') {
    $fallback = ''
    if ([string]::IsNullOrEmpty($ResourceCenterPart)) {
      $shared = Get-SharedComponentRoots -Root $repo
      $fallback = Join-Path $shared.ResourceCenter 'fonts'
    }
    Sync-InstallerFonts -ReleaseDir $ReleaseDir -ResourceCenterPart $ResourceCenterPart -FallbackSourceDir $fallback
  }

  New-Item -ItemType Directory -Path $OutputDir -Force | Out-Null
  # A previous run's artifacts would otherwise satisfy the volume assertion below
  # without having been produced by this compile.
  $stale = @(Get-ChildItem -LiteralPath $OutputDir -File -Force -ErrorAction SilentlyContinue |
    Where-Object { $_.Name -ceq "$baseName.exe" -or $_.Name -clike "$baseName-*.bin" })
  foreach ($file in $stale) {
    Remove-Item -LiteralPath $file.FullName -Force
    Write-Output "  [stale] removed $($file.Name)"
  }

  Invoke-NativeComponent -FilePath $compiler -WorkingDirectory $repo -Arguments @(
    "/DMyReleaseDir=$ReleaseDir",
    "/DMyOutputDir=$OutputDir",
    [string]$definition.SetupPath
  )

  $names = @(Get-ChildItem -LiteralPath $OutputDir -File -Force |
    Where-Object { $_.Name -ceq "$baseName.exe" -or $_.Name -clike "$baseName-*.bin" } |
    ForEach-Object { $_.Name })
  $set = Assert-InstallerArtifactNames -Channel $Channel -Names $names -BaseName $baseName `
    -RequiresVolumes ([bool]$definition.RequiresVolumes)
  $installerPath = Join-Path $OutputDir $set.installer
  $bytes = [long]((Get-Item -LiteralPath $installerPath).Length)
  Write-Output "  artifacts: $($set.installer) ($([math]::Round($bytes / 1MB, 1)) MB), $($set.volume_count) volume(s)"
  Write-Output 'BUILD_INSTALLER_OK'
} catch {
  Write-Output "BUILD_INSTALLER_FAILED: $($_.Exception.Message)"
  throw
}
