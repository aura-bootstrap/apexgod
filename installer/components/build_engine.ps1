# Engine layer component build (Go HTTP service).
#
# Only `go build`. No resource copying, no installer work. Produces
# <Output>/engine/fengshen-engine.exe plus component-manifest.json.
[CmdletBinding()]
param(
  [Parameter(Mandatory = $true)][ValidateSet('user', 'dev', 'admin')][string]$Channel,
  [Parameter(Mandatory = $true)][string]$Output,
  [switch]$RequireFresh
)

$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)

$repo = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\..'))
. (Join-Path $PSScriptRoot 'component_matrix.ps1')
. (Join-Path $PSScriptRoot 'component_manifest.ps1')
. (Join-Path $PSScriptRoot 'component_flavor.ps1')

$started = [DateTime]::UtcNow
$outputRoot = $null
try {
  $outputRoot = New-ComponentOutput -Root $repo -Output $Output
  $transcript = Join-Path $outputRoot 'build-transcript.log'

  $definition = Get-ChannelDefinition -Root $repo -Channel $Channel
  Assert-ChannelSupportsComponents -Channel $Channel -Components @('engine')
  $sourceCommit = Get-ComponentSourceCommit -Root $repo

  if (-not (Test-Path -LiteralPath $definition.BackendDir -PathType Container)) {
    throw "Missing engine source directory: $($definition.BackendDir)"
  }

  # The model center is an external service: the engine no longer embeds or
  # verifies any center delivery digest.
  $ldflags = @()
  if ($definition.InternalFlavor) { $ldflags += Get-DevelopmentFlavorLdflags }

  $partRoot = Join-Path $outputRoot 'engine'
  New-Item -ItemType Directory -Path $partRoot -Force | Out-Null
  $enginePath = Join-Path $partRoot 'fengshen-engine.exe'

  $arguments = @('build', '-trimpath')
  if ($ldflags.Count -gt 0) { $arguments += @('-ldflags', ($ldflags -join ' ')) }
  $arguments += @('-o', $enginePath, './cmd/fengshen-engine')
  Invoke-NativeComponent -FilePath 'go' -WorkingDirectory $definition.BackendDir -Arguments $arguments -Transcript $transcript

  if (-not (Test-Path -LiteralPath $enginePath -PathType Leaf)) { throw "Engine build produced no binary: $enginePath" }
  if ($RequireFresh) { Assert-ComponentFreshFile -Path $enginePath -NotBefore $started }

  $engineHash = Get-ComponentSha256 -Path $enginePath
  $extra = [pscustomobject]@{
    internal_flavor = [bool]$definition.InternalFlavor
    injected_ldflags = @($ldflags)
    engine_sha256 = $engineHash
    engine_bytes = (Get-Item -LiteralPath $enginePath).Length
    require_fresh = [bool]$RequireFresh
  }

  $manifest = New-ComponentManifest -Component 'engine' -Channel $Channel -SourceCommit $sourceCommit `
    -PartRoot $outputRoot -PartDir 'engine' -ArtifactPaths @('engine/fengshen-engine.exe') -Extra $extra
  Write-ComponentManifest -Output $outputRoot -Manifest $manifest | Out-Null

  Write-Output "Engine part ready: $enginePath"
  Write-Output "  sha256=$engineHash internal=$($definition.InternalFlavor)"
  Write-Output "  manifest=$(Get-ComponentManifestPath -Output $outputRoot)"
  Write-Output 'BUILD_ENGINE_OK'
} catch {
  if ($null -ne $outputRoot) { Write-ComponentFailure -Output $outputRoot -Reason $_.Exception.Message -Component 'engine' }
  throw
}
