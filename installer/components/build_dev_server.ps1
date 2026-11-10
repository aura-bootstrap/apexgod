# Development local server component build (Go HTTP services).
#
# Produces the binaries used to bring up an isolated local stack for the
# development client. This part is built and receipted but never packaged into
# an installer.
#
# Environment wiring (FENGSHEN_SLICER_RUNTIME, CARDKEY_ADDR, MASTER_KEY,
# SESSION_KEY, ADMIN_ROOT_PASSWORD, TABLE_REDIMO, DDB_ENDPOINT) belongs to the
# launch script, not here.
[CmdletBinding()]
param(
  [Parameter(Mandatory = $true)][string]$Output,
  # Also build the local bring-up tools: mktables, backfillcardindex, keytool.
  [switch]$IncludeTools,
  [switch]$RequireFresh
)

$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)

$repo = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\..'))
. (Join-Path $PSScriptRoot 'component_matrix.ps1')
. (Join-Path $PSScriptRoot 'component_manifest.ps1')

$started = [DateTime]::UtcNow
$outputRoot = $null
try {
  $outputRoot = New-ComponentOutput -Root $repo -Output $Output
  $transcript = Join-Path $outputRoot 'build-transcript.log'

  Assert-ChannelSupportsComponents -Channel 'dev' -Components @('dev_server')
  $sourceCommit = Get-ComponentSourceCommit -Root $repo
  $shared = Get-SharedComponentRoots -Root $repo

  $partRoot = Join-Path $outputRoot 'dev-server'
  New-Item -ItemType Directory -Path $partRoot -Force | Out-Null

  $targets = @(
    [pscustomobject]@{ Module = $shared.BillingServer; Package = './cmd/devlocal'; Binary = 'billing-devlocal.exe' },
    [pscustomobject]@{ Module = $shared.GenerationServer; Package = './cmd/devlocal'; Binary = 'generation-devlocal.exe' }
  )
  if ($IncludeTools) {
    foreach ($tool in @('mktables', 'backfillcardindex', 'keytool')) {
      $targets += [pscustomobject]@{ Module = $shared.BillingServer; Package = "./cmd/$tool"; Binary = "$tool.exe" }
    }
  }

  $artifactPaths = @()
  $built = @()
  foreach ($target in $targets) {
    if (-not (Test-Path -LiteralPath $target.Module -PathType Container)) {
      throw "Missing server module directory: $($target.Module)"
    }
    $binaryPath = Join-Path $partRoot $target.Binary
    Invoke-NativeComponent -FilePath 'go' -WorkingDirectory $target.Module `
      -Arguments @('build', '-trimpath', '-o', $binaryPath, $target.Package) -Transcript $transcript
    if (-not (Test-Path -LiteralPath $binaryPath -PathType Leaf)) {
      throw "Server build produced no binary: $binaryPath"
    }
    if ($RequireFresh) { Assert-ComponentFreshFile -Path $binaryPath -NotBefore $started }
    $sha = Get-ComponentSha256 -Path $binaryPath
    $artifactPaths += "dev-server/$($target.Binary)"
    $built += [pscustomobject]@{
      binary = $target.Binary; package = $target.Package; module = $target.Module
      sha256 = $sha; bytes = (Get-Item -LiteralPath $binaryPath).Length
    }
    Write-Output "  built $($target.Binary) sha256=$sha"
  }

  $extra = [pscustomobject]@{
    in_package = $false
    include_tools = [bool]$IncludeTools
    require_fresh = [bool]$RequireFresh
    binaries = @($built)
  }

  $manifest = New-ComponentManifest -Component 'dev_server' -Channel 'dev' -SourceCommit $sourceCommit `
    -PartRoot $outputRoot -PartDir 'dev-server' -ArtifactPaths $artifactPaths -Extra $extra
  Write-ComponentManifest -Output $outputRoot -Manifest $manifest | Out-Null

  Write-Output "Dev server part ready: $partRoot"
  Write-Output "  binaries=$($built.Count) in_package=false"
  Write-Output "  manifest=$(Get-ComponentManifestPath -Output $outputRoot)"
  Write-Output 'BUILD_DEV_SERVER_OK'
} catch {
  if ($null -ne $outputRoot) { Write-ComponentFailure -Output $outputRoot -Reason $_.Exception.Message -Component 'dev_server' }
  throw
}
