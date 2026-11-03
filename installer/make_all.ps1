[CmdletBinding()]
param(
  [switch]$WithWeb,
  [switch]$WithAndroid
)

$ErrorActionPreference = 'Stop'
$script:MakeAllInstallerRoot = $PSScriptRoot
. (Join-Path $PSScriptRoot 'version.ps1')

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

function Copy-WhitelistedFlutter {
  param(
    [Parameter(Mandatory = $true)]$Definition,
    [Parameter(Mandatory = $true)][datetime]$StartedUtc,
    [switch]$V2
  )

  $source = if ($V2) { $Definition.V2FlutterReleaseDir } else { $Definition.FlutterReleaseDir }
  $destination = if ($V2) { Join-Path $Definition.ReleaseDir 'v2' } else { $Definition.ReleaseDir }
  $sourceUi = Join-Path $source $Definition.SourceUiName
  $sourceAppSo = Join-Path $source 'data/app.so'
  Assert-FreshFile -Path $sourceUi -NotBefore $StartedUtc
  Assert-FreshFile -Path $sourceAppSo -NotBefore $StartedUtc

  New-Item -ItemType Directory -Path $destination -Force | Out-Null
  Copy-Item -LiteralPath $sourceUi -Destination (Join-Path $destination $Definition.DeployedUiName)
  $dlls = @(Get-ChildItem -LiteralPath $source -Filter '*.dll' -File)
  if ($dlls.Count -eq 0 -or -not (Test-Path -LiteralPath (Join-Path $source 'flutter_windows.dll') -PathType Leaf)) {
    throw "Incomplete Flutter Windows runner in $source."
  }
  foreach ($dll in $dlls) {
    Copy-Item -LiteralPath $dll.FullName -Destination $destination
  }
  $nativeAssets = Join-Path $source 'native_assets.json'
  if (Test-Path -LiteralPath $nativeAssets -PathType Leaf) {
    Copy-Item -LiteralPath $nativeAssets -Destination $destination
  }
  Copy-Item -LiteralPath (Join-Path $source 'data') -Destination $destination -Recurse

  $sourceHash = Get-Sha256 -Path $sourceAppSo
  $deployedHash = Get-Sha256 -Path (Join-Path $destination 'data/app.so')
  if ($sourceHash -cne $deployedHash) {
    throw "data/app.so deployment hash mismatch for $($Definition.Channel)."
  }
  return $sourceHash
}

function Copy-RuntimeAssets {
  param(
    [Parameter(Mandatory = $true)][string]$Root,
    [Parameter(Mandatory = $true)][string]$ReleaseDir
  )

  $binDestination = Join-Path $ReleaseDir 'bin'
  New-Item -ItemType Directory -Path $binDestination -Force | Out-Null
  foreach ($name in @('ffmpeg.exe', 'ffprobe.exe')) {
    $source = Join-Path $Root "src/user_client/backend/bin/$name"
    if (-not (Test-Path -LiteralPath $source -PathType Leaf)) {
      throw "Missing canonical runtime tool: $source"
    }
    Copy-Item -LiteralPath $source -Destination $binDestination
  }

  $voiceSource = Join-Path $Root 'resources/voices'
  $voiceDestination = Join-Path $ReleaseDir 'voices'
  New-Item -ItemType Directory -Path $voiceDestination -Force | Out-Null
  $voiceManifest = Join-Path $voiceSource 'manifest.json'
  if (-not (Test-Path -LiteralPath $voiceManifest -PathType Leaf)) {
    throw "Missing voice manifest: $voiceManifest"
  }
  Copy-Item -LiteralPath $voiceManifest -Destination $voiceDestination
  foreach ($voice in @(Get-ChildItem -LiteralPath $voiceSource -Filter '*.wav' -File)) {
    Copy-Item -LiteralPath $voice.FullName -Destination $voiceDestination
  }

  $sidecarSource = Join-Path $Root 'sidecar'
  $sidecarDestination = Join-Path $ReleaseDir 'sidecar'
  New-Item -ItemType Directory -Path $sidecarDestination -Force | Out-Null
  foreach ($name in @('run_demucs.py', 'run_seedvc.py')) {
    $source = Join-Path $sidecarSource $name
    if (-not (Test-Path -LiteralPath $source -PathType Leaf)) {
      throw "Missing sidecar launcher: $source"
    }
    Copy-Item -LiteralPath $source -Destination $sidecarDestination
  }
  foreach ($name in @('venv', 'seed-vc')) {
    $source = Join-Path $sidecarSource $name
    if (Test-Path -LiteralPath $source -PathType Container) {
      Copy-Item -LiteralPath $source -Destination $sidecarDestination -Recurse
    }
  }
}

function Get-InstallerBaseName {
  param(
    [Parameter(Mandatory = $true)][string]$SetupPath,
    [Parameter(Mandatory = $true)][string]$Version,
    [Parameter(Mandatory = $true)][int]$Build
  )

  $text = [IO.File]::ReadAllText($SetupPath)
  $matches = [regex]::Matches($text, '(?m)^OutputBaseFilename=(?<value>[^\r\n]+)\r?$')
  if ($matches.Count -ne 1) {
    throw "Expected one OutputBaseFilename in $SetupPath."
  }
  $base = $matches[0].Groups['value'].Value
  $base = $base.Replace('{#MyAppVersion}', $Version).Replace('{#MyAppBuild}', [string]$Build)
  if ($base.Contains('{#') -or -not $base.EndsWith("v$Version-installer", [StringComparison]::Ordinal)) {
    throw "Installer filename does not project v$Version in $SetupPath."
  }
  return $base
}

function Read-PubspecVersion {
  param([Parameter(Mandatory = $true)][string]$FrontendDir)

  $path = Join-Path $FrontendDir 'pubspec.yaml'
  $text = [IO.File]::ReadAllText($path)
  $matches = [regex]::Matches($text, '(?m)^version:[ \t]*(?<version>[^+\s]+)\+(?<build>[0-9]+)[ \t]*(?:#.*)?\r?$')
  if ($matches.Count -ne 1) {
    throw "Expected exactly one pubspec version in $path."
  }
  return [pscustomobject]@{
    Version = $matches[0].Groups['version'].Value
    Build = [int]$matches[0].Groups['build'].Value
  }
}

function Get-ChannelDefinitions {
  param(
    [Parameter(Mandatory = $true)][string]$Root,
    [Parameter(Mandatory = $true)][string]$WorkRoot,
    [Parameter(Mandatory = $true)][string]$Version,
    [Parameter(Mandatory = $true)][int]$Build
  )

  $definitions = @(
    [pscustomobject]@{
      Channel = 'user'
      FrontendDir = Join-Path $Root 'src/user_client/frontend'
      BackendDir = Join-Path $Root 'src/user_client/backend'
      FlutterReleaseDir = Join-Path $Root 'src/user_client/frontend/build/windows/x64/runner/Release'
      IncludeV2 = $true
      V2FrontendDir = Join-Path $Root 'src/user_client/frontend_v2'
      V2BackendDir = Join-Path $Root 'src/user_client/backend_v2'
      V2FlutterReleaseDir = Join-Path $Root 'src/user_client/frontend_v2/build/windows/x64/runner/Release'
      ReleaseDir = Join-Path $WorkRoot 'release/user_client'
      OutputDir = Join-Path $WorkRoot 'output/user'
      SetupPath = Join-Path $Root 'installer/user_client/setup.iss'
      MakeScript = Join-Path $Root 'installer/user_client/make.ps1'
      SourceUiName = 'fengshen_ui.exe'
      DeployedUiName = 'fengshen-slicer-ui.exe'
      IncludeEngine = $true
      InternalFlavor = $false
      RequiresVolumes = $true
      ExtraArtifacts = @()
    },
    [pscustomobject]@{
      Channel = 'dev'
      FrontendDir = Join-Path $Root 'src/dev_client/frontend'
      BackendDir = Join-Path $Root 'src/dev_client/backend'
      FlutterReleaseDir = Join-Path $Root 'src/dev_client/frontend/build/windows/x64/runner/Release'
      IncludeV2 = $true
      V2FrontendDir = Join-Path $Root 'src/dev_client/frontend_v2'
      V2BackendDir = Join-Path $Root 'src/dev_client/backend_v2'
      V2FlutterReleaseDir = Join-Path $Root 'src/dev_client/frontend_v2/build/windows/x64/runner/Release'
      ReleaseDir = Join-Path $WorkRoot 'release/dev_client'
      OutputDir = Join-Path $WorkRoot 'output/dev'
      SetupPath = Join-Path $Root 'installer/dev_client/setup.iss'
      MakeScript = Join-Path $Root 'installer/dev_client/make.ps1'
      SourceUiName = 'fengshen_ui.exe'
      DeployedUiName = 'fengshen-slicer-ui.exe'
      IncludeEngine = $true
      InternalFlavor = $true
      RequiresVolumes = $true
      ExtraArtifacts = @()
    },
    [pscustomobject]@{
      Channel = 'admin'
      FrontendDir = Join-Path $Root 'src/admin_client'
      BackendDir = $null
      FlutterReleaseDir = Join-Path $Root 'src/admin_client/build/windows/x64/runner/Release'
      IncludeV2 = $false
      V2FrontendDir = $null
      V2BackendDir = $null
      V2FlutterReleaseDir = $null
      ReleaseDir = Join-Path $WorkRoot 'release/admin_client/windows'
      OutputDir = Join-Path $WorkRoot 'output/admin'
      SetupPath = Join-Path $Root 'installer/admin_client/setup.iss'
      MakeScript = Join-Path $Root 'installer/admin_client/make.ps1'
      SourceUiName = 'fengshen_card_admin.exe'
      DeployedUiName = 'fengshen_card_admin.exe'
      IncludeEngine = $false
      InternalFlavor = $false
      RequiresVolumes = $false
      ExtraArtifacts = @()
    }
  )
  foreach ($definition in $definitions) {
    if ($definition.IncludeV2) {
      $v2 = Read-PubspecVersion -FrontendDir $definition.V2FrontendDir
      $definition | Add-Member -NotePropertyName V2Version -NotePropertyValue $v2.Version
      $definition | Add-Member -NotePropertyName V2Build -NotePropertyValue $v2.Build
    } else {
      $definition | Add-Member -NotePropertyName V2Version -NotePropertyValue $null
      $definition | Add-Member -NotePropertyName V2Build -NotePropertyValue 0
    }
    $definition | Add-Member -NotePropertyName InstallerBaseName -NotePropertyValue (Get-InstallerBaseName -SetupPath $definition.SetupPath -Version $Version -Build $Build)
  }
  return $definitions
}

function ConvertTo-DevelopmentKeyBase64 {
  param([string]$Key)
  $normalized = if ($null -eq $Key) { '' } else { $Key.Trim() }
  if ($normalized) {
    try {
      $decoded = [Convert]::FromBase64String($normalized)
      if ($decoded.Length -eq 32) {
        return [Convert]::ToBase64String($decoded)
      }
    } catch {
    }
  }
  $raw = [Text.Encoding]::UTF8.GetBytes($normalized)
  if ($raw.Length -ne 32) {
    throw '开发版构建密钥须为 32 字节原文或 base64(32 字节)'
  }
  return [Convert]::ToBase64String($raw)
}

function Build-WindowsChannel {
  param(
    [Parameter(Mandatory = $true)][string]$Root,
    [Parameter(Mandatory = $true)]$Definition,
    [Parameter(Mandatory = $true)][string]$Version,
    [Parameter(Mandatory = $true)][int]$Build,
    [Parameter(Mandatory = $true)][string]$SourceCommit
  )

  $started = [DateTime]::UtcNow
  New-Item -ItemType Directory -Path $Definition.ReleaseDir -Force | Out-Null
  New-Item -ItemType Directory -Path $Definition.OutputDir -Force | Out-Null
  Assert-HeadUnchanged -Expected $SourceCommit -Actual (Get-CurrentHead -Root $Root)

  if ($Definition.IncludeEngine) {
    $enginePath = Join-Path $Definition.ReleaseDir 'fengshen-engine.exe'
    $arguments = @('build', '-trimpath')
    if ($Definition.InternalFlavor) {
      $developmentKey = ConvertTo-DevelopmentKeyBase64 -Key '3FvuHMfyKWwFeoukeOK3ra2EeRVeQoIXn2jEC9ZLvgk='
      $arguments += @('-ldflags', "-X fengshen-slicer/internal/build.Flavor=internal -X fengshen-slicer/internal/build.DevelopmentKey=$developmentKey")
    }
    $arguments += @('-o', $enginePath, './cmd/fengshen-engine')
    Invoke-Native -FilePath 'go' -WorkingDirectory $Definition.BackendDir -Arguments $arguments
    Assert-FreshFile -Path $enginePath -NotBefore $started
  }
  if ($Definition.IncludeV2) {
    $engineV2Path = Join-Path $Definition.ReleaseDir 'fengshen-engine-v2.exe'
    $v2Arguments = @('build', '-trimpath')
    if ($Definition.InternalFlavor) {
      $v2Arguments += @('-ldflags', '-X fengshen-slicer/internal/build.Flavor=internal')
    }
    $v2Arguments += @('-o', $engineV2Path, './cmd/fengshen-engine')
    Invoke-Native -FilePath 'go' -WorkingDirectory $Definition.V2BackendDir -Arguments $v2Arguments
    Assert-FreshFile -Path $engineV2Path -NotBefore $started
  }

  Invoke-Native -FilePath 'flutter' -WorkingDirectory $Definition.FrontendDir -Arguments @('clean')
  Invoke-Native -FilePath 'flutter' -WorkingDirectory $Definition.FrontendDir -Arguments @(
    'build', 'windows', '--release', '--build-name', $Version, '--build-number', [string]$Build
  )
  $sourceUi = Join-Path $Definition.FlutterReleaseDir $Definition.SourceUiName
  Assert-WindowsVersion -Path $sourceUi -Expected "$Version+$Build"
  $appSoHash = Copy-WhitelistedFlutter -Definition $Definition -StartedUtc $started
  $v2AppSoHash = $null
  if ($Definition.IncludeV2) {
    Invoke-Native -FilePath 'flutter' -WorkingDirectory $Definition.V2FrontendDir -Arguments @('clean')
    Invoke-Native -FilePath 'flutter' -WorkingDirectory $Definition.V2FrontendDir -Arguments @(
      'build', 'windows', '--release', '--build-name', $Definition.V2Version, '--build-number', [string]$Definition.V2Build
    )
    $sourceV2Ui = Join-Path $Definition.V2FlutterReleaseDir $Definition.SourceUiName
    Assert-WindowsVersion -Path $sourceV2Ui -Expected "$($Definition.V2Version)+$($Definition.V2Build)"
    $v2AppSoHash = Copy-WhitelistedFlutter -Definition $Definition -StartedUtc $started -V2
  }
  if ($Definition.IncludeEngine) {
    Copy-RuntimeAssets -Root $Root -ReleaseDir $Definition.ReleaseDir
  }

  & $Definition.MakeScript -ReleaseDir $Definition.ReleaseDir -OutputDir $Definition.OutputDir
  Assert-HeadUnchanged -Expected $SourceCommit -Actual (Get-CurrentHead -Root $Root)
  return [pscustomobject]@{
    StartedUtc = $started
    AppSoSha256 = $appSoHash
    V2AppSoSha256 = $v2AppSoHash
    SourceCommit = Get-CurrentHead -Root $Root
  }
}

function Assert-InstallerSet {
  param(
    [Parameter(Mandatory = $true)]$Definition,
    [Parameter(Mandatory = $true)][AllowEmptyCollection()][string[]]$Names
  )

  $installerName = $Definition.InstallerBaseName + '.exe'
  $installerCount = 0
  $volumes = @()
  $escapedBase = [regex]::Escape($Definition.InstallerBaseName)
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
    if ($Definition.ExtraArtifacts -ccontains $name) {
      continue
    }
    throw "Unexpected artifact in $($Definition.Channel) output: $name"
  }
  if ($installerCount -ne 1) {
    throw "Channel $($Definition.Channel) must contain exactly one $installerName."
  }
  if ($Definition.RequiresVolumes -and $volumes.Count -eq 0) {
    throw "Channel $($Definition.Channel) is missing installer volumes."
  }
  if (-not $Definition.RequiresVolumes -and $volumes.Count -ne 0) {
    throw "Channel $($Definition.Channel) unexpectedly contains installer volumes."
  }
  $volumes = @($volumes | Sort-Object)
  for ($index = 0; $index -lt $volumes.Count; $index++) {
    if ($volumes[$index] -ne $index + 1) {
      throw "Channel $($Definition.Channel) has a missing or duplicate installer volume."
    }
  }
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
  $v2AppSoHash = $null
  if ($Definition.IncludeV2) {
    $v2AppSoPath = Join-Path $Definition.ReleaseDir 'v2/data/app.so'
    Assert-FreshFile -Path $v2AppSoPath -NotBefore $Evidence.StartedUtc
    $v2AppSoHash = Get-Sha256 -Path $v2AppSoPath
    if ($v2AppSoHash -cne $Evidence.V2AppSoSha256) {
      throw "v2/data/app.so changed during $($Definition.Channel) assembly."
    }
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
    V2AppSoSha256 = $v2AppSoHash
    Artifacts = $artifacts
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
  if ($definition.IncludeV2) {
    $v2UiPath = Join-Path $definition.ReleaseDir "v2/$($definition.DeployedUiName)"
    Assert-FreshFile -Path $v2UiPath -NotBefore $Receipt.StartedUtc
    Assert-WindowsVersion -Path $v2UiPath -Expected "$($definition.V2Version)+$($definition.V2Build)" -Reader $WindowsInfoReader
    Assert-FreshFile -Path (Join-Path $definition.ReleaseDir 'fengshen-engine-v2.exe') -NotBefore $Receipt.StartedUtc
    $v2AppSoPath = Join-Path $definition.ReleaseDir 'v2/data/app.so'
    Assert-FreshFile -Path $v2AppSoPath -NotBefore $Receipt.StartedUtc
    if ((Get-Sha256 -Path $v2AppSoPath) -cne $Receipt.V2AppSoSha256) {
      throw "v2/data/app.so hash mismatch for $($definition.Channel)."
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
  param([switch]$IncludeWeb, [switch]$IncludeAndroid)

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
  # Scratch must stay short. The sidecar payload's longest relative path is 161
  # chars; under release/v3/.work/<32-char guid>/release/<channel>/ the total hits
  # 276 and blows Windows MAX_PATH (260), failing Copy-Item, ISCC and the cleanup
  # Remove-Item alike. TEMP + an 8-char guid keeps the worst case at 228.
  $workRoot = Join-Path $env:TEMP ('fsv3-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
  $finalCreated = $false
  $succeeded = $false
  New-Item -ItemType Directory -Path $workRoot -Force | Out-Null
  try {
    $definitions = Get-ChannelDefinitions -Root $root -WorkRoot $workRoot -Version $truth.Version -Build $truth.Build
    $receipts = @()
    foreach ($definition in $definitions) {
      $evidence = Build-WindowsChannel -Root $root -Definition $definition -Version $truth.Version -Build $truth.Build -SourceCommit $head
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
  Invoke-MakeAll -IncludeWeb:$WithWeb -IncludeAndroid:$WithAndroid
}
