[CmdletBinding()]
param(
  [Parameter(Mandatory = $true)][string]$AppRoot,
  [Parameter(Mandatory = $true)][ValidateSet('user', 'dev')][string]$Channel,
  [string]$AssetsRoot = '',
  [string]$ConfigRoot = '',
  [string]$CenterExe = '',
  [string]$ModelsSource = '',
  [switch]$KeepModelsSource
)

$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)

function Get-FullPath([string]$Path) {
  return [IO.Path]::GetFullPath($Path).TrimEnd('\', '/')
}
function Test-SamePath([string]$Left, [string]$Right) {
  return [string]::Equals((Get-FullPath $Left), (Get-FullPath $Right), [StringComparison]::OrdinalIgnoreCase)
}
function Get-Sha256([string]$Path) {
  return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant()
}
function Assert-OrdinaryTree([string]$Root) {
  foreach ($item in @(Get-ChildItem -LiteralPath $Root -Recurse -Force -ErrorAction Stop)) {
    if ($item.LinkType) { throw "Links are not accepted during resource migration: $($item.FullName)" }
  }
}
function Copy-TreeVerified([string]$Source, [string]$Target, [bool]$ExcludeHubManifest) {
  if (Test-SamePath $Source $Target) { return }
  $Source = Get-FullPath $Source
  $Target = Get-FullPath $Target
  Assert-OrdinaryTree $Source
  $sourceFiles = @(Get-ChildItem -LiteralPath $Source -Recurse -File -Force | Where-Object {
    -not ($ExcludeHubManifest -and $_.DirectoryName -ceq $Source -and @('manifest.json', 'manifest.json.bak') -ccontains $_.Name)
  } | Sort-Object FullName)
  if (Test-Path -LiteralPath $Target -PathType Container) {
    foreach ($file in $sourceFiles) {
      $relative = $file.FullName.Substring($Source.Length).TrimStart('\', '/')
      $targetFile = Join-Path $Target $relative
      if (-not (Test-Path -LiteralPath $targetFile -PathType Leaf)) {
        throw "Migration destination is incomplete: $targetFile"
      }
      if ((Get-Sha256 $file.FullName) -cne (Get-Sha256 $targetFile)) {
        throw "Migration destination conflicts with source: $targetFile"
      }
    }
    return
  }
  if (Test-Path -LiteralPath $Target) { throw "Migration destination is not a directory: $Target" }
  $staging = "$Target.migrating-$PID"
  if (Test-Path -LiteralPath $staging) { throw "Migration staging path already exists: $staging" }
  try {
    foreach ($file in $sourceFiles) {
      $relative = $file.FullName.Substring($Source.Length).TrimStart('\', '/')
      $targetFile = Join-Path $staging $relative
      New-Item -ItemType Directory -Force -Path (Split-Path -Parent $targetFile) | Out-Null
      Copy-Item -LiteralPath $file.FullName -Destination $targetFile
      if ((Get-Sha256 $file.FullName) -cne (Get-Sha256 $targetFile)) {
        throw "Copied file hash mismatch: $relative"
      }
    }
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $Target) | Out-Null
    Move-Item -LiteralPath $staging -Destination $Target
  } catch {
    if (Test-Path -LiteralPath $staging) { Remove-Item -LiteralPath $staging -Recurse -Force -ErrorAction SilentlyContinue }
    throw
  }
}
function Copy-FileVerified([string]$Source, [string]$Target) {
  if (Test-SamePath $Source $Target) { return }
  if (Test-Path -LiteralPath $Target -PathType Leaf) {
    if ((Get-Sha256 $Source) -cne (Get-Sha256 $Target)) { throw "Migration destination conflicts with source: $Target" }
    return
  }
  if (Test-Path -LiteralPath $Target) { throw "Migration destination is not a file: $Target" }
  $parent = Split-Path -Parent $Target
  New-Item -ItemType Directory -Force -Path $parent | Out-Null
  $staging = "$Target.migrating-$PID"
  Copy-Item -LiteralPath $Source -Destination $staging
  if ((Get-Sha256 $Source) -cne (Get-Sha256 $staging)) {
    Remove-Item -LiteralPath $staging -Force -ErrorAction SilentlyContinue
    throw "Copied file hash mismatch: $Target"
  }
  Move-Item -LiteralPath $staging -Destination $Target
}
function Assert-PidFileNotLive([string]$Path) {
  $raw = [IO.File]::ReadAllText($Path).Trim()
  $processId = 0
  if ([int]::TryParse($raw, [ref]$processId) -and $processId -gt 0) {
    $running = Get-Process -Id $processId -ErrorAction SilentlyContinue
    if ($null -ne $running) { throw "PID file still belongs to a running process: $Path ($processId)" }
  }
}
function Get-FreeLoopbackPort {
  $listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
  $listener.Start()
  $port = ([Net.IPEndPoint]$listener.LocalEndpoint).Port
  $listener.Stop()
  return $port
}
function Assert-CenterStarts([string]$Executable, [string]$RuntimeBins, [string]$StateDir, [string]$ChannelName, [string]$LogDir) {
  $port = Get-FreeLoopbackPort
  $stdout = Join-Path $LogDir "migration-center-$ChannelName.out.log"
  $stderr = Join-Path $LogDir "migration-center-$ChannelName.err.log"
  $arguments = '--listen 127.0.0.1:{0} --state-dir "{1}" --channel {2} --root "{3}" --root-kind installed --install-root "{3}"' -f $port, $StateDir, $ChannelName, $RuntimeBins
  $start = [Diagnostics.ProcessStartInfo]::new($Executable, $arguments)
  $start.UseShellExecute = $false
  $start.RedirectStandardOutput = $true
  $start.RedirectStandardError = $true
  $start.WorkingDirectory = Split-Path -Parent $Executable
  $process = [Diagnostics.Process]::Start($start)
  $stdoutTask = $process.StandardOutput.ReadToEndAsync()
  $stderrTask = $process.StandardError.ReadToEndAsync()
  try {
    $ready = $false
    for ($attempt = 0; $attempt -lt 60; $attempt++) {
      if ($process.HasExited) { break }
      try {
        $null = Invoke-RestMethod -Uri "http://127.0.0.1:$port/api/state" -TimeoutSec 2
        $ready = $true
        break
      } catch {
        Start-Sleep -Milliseconds 500
      }
    }
    if (-not $ready) {
      $err = ''
      if ($process.HasExited) { $err = $stderrTask.GetAwaiter().GetResult() }
      throw "Migrated model center did not become ready. $err"
    }
  } finally {
    if (-not $process.HasExited) {
      $process.Kill()
      $process.WaitForExit()
    }
    [IO.File]::WriteAllText($stdout, $stdoutTask.GetAwaiter().GetResult(), [Text.UTF8Encoding]::new($false))
    [IO.File]::WriteAllText($stderr, $stderrTask.GetAwaiter().GetResult(), [Text.UTF8Encoding]::new($false))
    $pidFile = if ($ChannelName -ceq 'user') {
      Join-Path $StateDir 'pids\model-center.pid'
    } else {
      Join-Path $StateDir "model-center-$ChannelName.pid"
    }
    if (Test-Path -LiteralPath $pidFile -PathType Leaf) {
      $owner = [IO.File]::ReadAllText($pidFile).Trim()
      if ($owner -ceq [string]$process.Id) { Remove-Item -LiteralPath $pidFile -Force }
    }
    $process.Dispose()
  }
}

$AppRoot = Get-FullPath $AppRoot
if ([string]::IsNullOrWhiteSpace($AssetsRoot)) {
  $AssetsRoot = Join-Path $env:USERPROFILE '.fengshen\slicer\assets'
}
$AssetsRoot = Get-FullPath $AssetsRoot
if ([string]::IsNullOrWhiteSpace($ConfigRoot)) {
  if (-not [string]::IsNullOrEmpty($env:FENGSHEN_DATA_DIR)) {
    $ConfigRoot = $env:FENGSHEN_DATA_DIR
  } else {
    $ConfigRoot = Join-Path $env:USERPROFILE ".fengshen\slicer\$Channel"
  }
}
$ConfigRoot = Get-FullPath $ConfigRoot
$logDir = Join-Path $ConfigRoot 'logs'
New-Item -ItemType Directory -Force -Path $logDir | Out-Null
$logPath = Join-Path $logDir "write_install_manifests-$Channel.log"
function Write-Log([string]$Message) {
  $line = '[{0}] {1}' -f [DateTime]::UtcNow.ToString('o'), $Message
  Write-Output $line
  [IO.File]::AppendAllText($logPath, $line + [Environment]::NewLine, [Text.UTF8Encoding]::new($false))
}

$oldManifest = Join-Path $ConfigRoot 'model_manifest.json'
$newModels = Join-Path $AssetsRoot 'models'
$oldModels = ''
if (-not [string]::IsNullOrWhiteSpace($ModelsSource)) {
  $candidate = Get-FullPath $ModelsSource
  if ((Test-Path -LiteralPath $candidate -PathType Container) -and -not (Test-SamePath $candidate $newModels)) {
    $oldModels = $candidate
  }
}
if ([string]::IsNullOrEmpty($oldModels) -and (Test-Path -LiteralPath $oldManifest -PathType Leaf)) {
  $legacy = [IO.File]::ReadAllText($oldManifest, [Text.Encoding]::UTF8) | ConvertFrom-Json
  if ([string]$legacy.root -and [IO.Path]::IsPathRooted([string]$legacy.root)) {
    $candidate = Get-FullPath ([string]$legacy.root)
    if ((Test-Path -LiteralPath $candidate -PathType Container) -and -not (Test-SamePath $candidate $newModels)) {
      $oldModels = $candidate
    }
  }
}
if ([string]::IsNullOrEmpty($oldModels)) {
  $candidate = Join-Path $AppRoot 'models'
  if ((Test-Path -LiteralPath $candidate -PathType Container) -and -not (Test-SamePath $candidate $newModels)) {
    $oldModels = Get-FullPath $candidate
  }
}

$cleanupDirectories = @()
$cleanupFiles = @()
$pidMigrations = @()
try {
  Write-Log "app=$AppRoot assets=$AssetsRoot channel=$Channel config=$ConfigRoot"
  if ($Channel -ceq 'user') {
    $pidDir = Join-Path $ConfigRoot 'pids'
    foreach ($oldPid in @(Get-ChildItem -LiteralPath $ConfigRoot -Filter '*.pid' -File -Force)) {
      Assert-PidFileNotLive $oldPid.FullName
      $newName = switch ($oldPid.Name) {
        'engine-user.pid' { 'engine.pid'; break }
        'model-center-user.pid' { 'model-center.pid'; break }
        'model-shim-user.pid' { 'model-shim.pid'; break }
        default { $oldPid.Name }
      }
      $newPid = Join-Path $pidDir $newName
      if (Test-Path -LiteralPath $newPid -PathType Leaf) {
        Assert-PidFileNotLive $newPid
        if ((Get-Sha256 $oldPid.FullName) -cne (Get-Sha256 $newPid)) { throw "PID migration destination conflicts: $newPid" }
      }
      $pidMigrations += [pscustomobject]@{ Source = $oldPid.FullName; Target = $newPid }
    }
  }
  if (-not [string]::IsNullOrEmpty($oldModels)) {
    Copy-TreeVerified $oldModels $newModels $true
    if (-not $KeepModelsSource) { $cleanupDirectories += $oldModels }
    Write-Log "models verified: $oldModels -> $newModels (preserve_source=$KeepModelsSource)"
  } elseif ($Channel -ne 'admin' -and -not (Test-Path -LiteralPath $newModels -PathType Container)) {
    throw "Installed models root is missing: $newModels"
  }

  foreach ($id in @('template_fusion_assets', 'template_fusion_metadata')) {
    $oldTemplate = Join-Path $AssetsRoot $id
    $newTemplate = Join-Path $AssetsRoot "templates\$id"
    if (Test-Path -LiteralPath $oldTemplate -PathType Container) {
      Copy-TreeVerified $oldTemplate $newTemplate $false
      $cleanupDirectories += $oldTemplate
      Write-Log "template verified: $oldTemplate -> $newTemplate"
    }
    if (-not (Test-Path -LiteralPath $newTemplate -PathType Container)) {
      throw "Installed template directory is missing: $newTemplate"
    }
  }

  $ffmpegDir = Join-Path $AssetsRoot 'runtime_bins\ffmpeg'
  foreach ($name in @('ffmpeg.exe', 'ffprobe.exe')) {
    $oldFile = Join-Path $AssetsRoot "runtime_bins\$name"
    $newFile = Join-Path $ffmpegDir $name
    if (Test-Path -LiteralPath $oldFile -PathType Leaf) {
      Copy-FileVerified $oldFile $newFile
      $cleanupFiles += $oldFile
    }
    if (-not (Test-Path -LiteralPath $newFile -PathType Leaf)) {
      throw "Installed media tool is missing: $newFile"
    }
  }

  if ([string]::IsNullOrWhiteSpace($CenterExe)) {
    $CenterExe = Join-Path $AssetsRoot 'runtime_bins\model-center\fengshen-model-center.exe'
  }
  $CenterExe = Get-FullPath $CenterExe
  if (-not (Test-Path -LiteralPath $CenterExe -PathType Leaf)) {
    throw "Packaged center binary is missing: $CenterExe"
  }
  $manifestPath = Join-Path $ConfigRoot 'assets_manifest.json'
  $previousOverride = $env:FENGSHEN_ASSETS_MANIFEST
  try {
    $env:FENGSHEN_ASSETS_MANIFEST = $manifestPath
    $previousErrorAction = $ErrorActionPreference
    try {
      $ErrorActionPreference = 'Continue'
      $generated = & $CenterExe --write-assets-manifest $AssetsRoot --state-dir $ConfigRoot --channel $Channel 2>&1
      $exitCode = $LASTEXITCODE
    } finally {
      $ErrorActionPreference = $previousErrorAction
    }
    foreach ($line in @($generated)) { Write-Log "center: $line" }
    if ($exitCode -ne 0) { throw "center --write-assets-manifest failed with exit code $exitCode" }
  } finally {
    $env:FENGSHEN_ASSETS_MANIFEST = $previousOverride
  }
  $document = [IO.File]::ReadAllText($manifestPath, [Text.Encoding]::UTF8) | ConvertFrom-Json
  if ([int]$document.schema -ne 1 -or -not (Test-SamePath ([string]$document.root) $AssetsRoot)) {
    throw "Unified assets manifest identity mismatch: $manifestPath"
  }
  $assetIds = @($document.entries | Where-Object { $_.role -ceq 'asset' } | ForEach-Object { [string]$_.asset_id } | Sort-Object -Unique)
  foreach ($id in @('voices', 'fonts', 'template_fusion_assets', 'template_fusion_metadata', 'runtime_bins')) {
    if ($assetIds -cnotcontains $id) { throw "Unified manifest is missing asset category $id" }
  }
  $weights = @($document.entries | Where-Object { $_.role -ceq 'weight' })
  if ($Channel -ne 'admin' -and $weights.Count -eq 0) { throw 'Unified manifest has no model weights' }

  Assert-CenterStarts $CenterExe (Join-Path $AssetsRoot 'runtime_bins') $ConfigRoot $Channel $logDir

  # New installers place the payload directly in the shared per-user assets
  # directory. Remove the former per-client copy only after the shared manifest
  # and model center have both been validated.
  $legacyAppAssets = Join-Path $AppRoot 'assets'
  if ((Test-Path -LiteralPath $legacyAppAssets -PathType Container) -and -not (Test-SamePath $legacyAppAssets $AssetsRoot)) {
    $cleanupDirectories += $legacyAppAssets
    Write-Log "legacy app assets verified for removal: $legacyAppAssets"
  }

  foreach ($file in @($cleanupFiles | Sort-Object -Unique)) {
    if (Test-Path -LiteralPath $file -PathType Leaf) { Remove-Item -LiteralPath $file -Force }
  }
  foreach ($dir in @($cleanupDirectories | Sort-Object -Unique)) {
    if ((Test-Path -LiteralPath $dir -PathType Container) -and -not (Test-SamePath $dir $newModels)) {
      Remove-Item -LiteralPath $dir -Recurse -Force
    }
  }

  if ($Channel -ceq 'user') {
    $pidDir = Join-Path $ConfigRoot 'pids'
    New-Item -ItemType Directory -Force -Path $pidDir | Out-Null
    foreach ($item in $pidMigrations) {
      Copy-FileVerified $item.Source $item.Target
      Remove-Item -LiteralPath $item.Source -Force
    }
  }
  if (Test-Path -LiteralPath $oldManifest -PathType Leaf) {
    Remove-Item -LiteralPath $oldManifest -Force
  }
  Write-Log "ASSETS_LAYOUT_MIGRATION_OK manifest=$manifestPath entries=$(@($document.entries).Count)"
} catch {
  Write-Log "MIGRATION_ABORTED: $($_.Exception.Message). Legacy payloads and model manifest are retained unless their verified replacement had already been validated."
  throw
}
