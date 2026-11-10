# Component matrix for the componentized three-client pipeline.
#
# Dot-source this file. It defines data and pure lookup functions only; parsing
# or dot-sourcing it must never build, copy or delete anything.
#
# Channel -> component ownership is the single source of truth here. Build and
# assembly scripts must ask this file instead of hardcoding channel branches.

$script:ComponentMatrixChannels = @('user', 'dev', 'admin')
$script:ComponentMatrixComponents = @('ui', 'engine', 'resource_center', 'dev_server')

# Components shared by every channel. The model center is an external service
# started by its own repository, so it is not a component any more.
$script:ComponentMatrixSharedComponents = @()

function Get-ComponentMatrixChannels {
  return @($script:ComponentMatrixChannels)
}

function Get-ComponentMatrixComponents {
  return @($script:ComponentMatrixComponents)
}

function Get-ChannelComponents {
  param([Parameter(Mandatory = $true)][string]$Channel)

  switch ($Channel) {
    'user' { return @('ui', 'engine', 'resource_center') }
    'dev' { return @('ui', 'engine', 'resource_center', 'dev_server') }
    'admin' { return @('ui', 'engine') }
    default { throw "Unknown channel: $Channel" }
  }
}

# Components whose artifact directory is shipped inside the installer. dev_server
# is a local bring-up part only: it is built and receipted, never packaged.
function Get-ChannelPackagedComponents {
  param([Parameter(Mandatory = $true)][string]$Channel)

  return @(Get-ChannelComponents -Channel $Channel | Where-Object { $_ -cne 'dev_server' })
}

function Assert-ChannelSupportsComponents {
  param(
    [Parameter(Mandatory = $true)][string]$Channel,
    [Parameter(Mandatory = $true)][string[]]$Components
  )

  $supported = @(Get-ChannelComponents -Channel $Channel)
  $rejected = @()
  foreach ($component in $Components) {
    if ($supported -cnotcontains $component) { $rejected += $component }
  }
  if ($rejected.Count -gt 0) {
    throw "Channel '$Channel' does not support component(s): $($rejected -join ', '). Supported: $($supported -join ', ')."
  }
}

function Get-ComponentMatrix {
  param([Parameter(Mandatory = $true)][string]$Root)

  $repo = [IO.Path]::GetFullPath($Root)
  if (-not (Test-Path -LiteralPath $repo -PathType Container)) {
    throw "Repository root does not exist: $repo"
  }

  $definitions = @(
    [pscustomobject]@{
      Channel = 'user'
      Components = @(Get-ChannelComponents -Channel 'user')
      FrontendDir = Join-Path $repo 'src/user_client/frontend'
      BackendDir = Join-Path $repo 'src/user_client/backend'
      FlutterReleaseDir = Join-Path $repo 'src/user_client/frontend/build/windows/x64/runner/Release'
      SourceUiName = 'fengshen_ui.exe'
      DeployedUiName = 'fengshen-slicer-ui.exe'
      InternalFlavor = $false
      RequiresVolumes = $true
      ReleaseSubdir = 'user_client'
      OutputSubdir = 'user'
      SetupPath = Join-Path $repo 'installer/user_client/setup.iss'
      MakeScript = Join-Path $repo 'installer/user_client/make.ps1'
    },
    [pscustomobject]@{
      Channel = 'dev'
      Components = @(Get-ChannelComponents -Channel 'dev')
      FrontendDir = Join-Path $repo 'src/dev_client/frontend'
      BackendDir = Join-Path $repo 'src/dev_client/backend'
      FlutterReleaseDir = Join-Path $repo 'src/dev_client/frontend/build/windows/x64/runner/Release'
      SourceUiName = 'fengshen_ui.exe'
      DeployedUiName = 'fengshen-slicer-ui.exe'
      InternalFlavor = $true
      RequiresVolumes = $true
      ReleaseSubdir = 'dev_client'
      OutputSubdir = 'dev'
      SetupPath = Join-Path $repo 'installer/dev_client/setup.iss'
      MakeScript = Join-Path $repo 'installer/dev_client/make.ps1'
    },
    [pscustomobject]@{
      Channel = 'admin'
      Components = @(Get-ChannelComponents -Channel 'admin')
      FrontendDir = Join-Path $repo 'src/admin_client'
      BackendDir = Join-Path $repo 'src/admin_client/backend'
      FlutterReleaseDir = Join-Path $repo 'src/admin_client/build/windows/x64/runner/Release'
      SourceUiName = 'fengshen_card_admin.exe'
      DeployedUiName = 'fengshen_card_admin.exe'
      InternalFlavor = $false
      RequiresVolumes = $false
      ReleaseSubdir = 'admin_client/windows'
      OutputSubdir = 'admin'
      SetupPath = Join-Path $repo 'installer/admin_client/setup.iss'
      MakeScript = Join-Path $repo 'installer/admin_client/make.ps1'
    }
  )

  foreach ($definition in $definitions) {
    Assert-ChannelSupportsComponents -Channel $definition.Channel -Components $definition.Components
    foreach ($component in $definition.Components) {
      if ($script:ComponentMatrixComponents -cnotcontains $component) {
        throw "Matrix declares unknown component '$component' for channel '$($definition.Channel)'."
      }
    }
  }
  return $definitions
}

function Get-ChannelDefinition {
  param(
    [Parameter(Mandatory = $true)][string]$Root,
    [Parameter(Mandatory = $true)][string]$Channel
  )

  $match = @(Get-ComponentMatrix -Root $Root | Where-Object { $_.Channel -ceq $Channel })
  if ($match.Count -ne 1) {
    throw "Expected exactly one matrix entry for channel '$Channel', found $($match.Count)."
  }
  return $match[0]
}

# Source directories of the two shared public components under src/.
function Get-SharedComponentRoots {
  param([Parameter(Mandatory = $true)][string]$Root)

  $repo = [IO.Path]::GetFullPath($Root)
  return [pscustomobject]@{
    ResourceCenter = Join-Path $repo 'src/resource_center'
    BillingServer = Join-Path $repo 'src/billing_server'
    GenerationServer = Join-Path $repo 'src/generation_server'
  }
}
