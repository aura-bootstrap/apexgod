[CmdletBinding()]
param(
  [Parameter(Mandatory = $true)][string]$CenterExe,
  [string]$Output = ''
)

$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)
$CenterExe = [IO.Path]::GetFullPath($CenterExe)
if (-not (Test-Path -LiteralPath $CenterExe -PathType Leaf)) { throw "Center executable not found: $CenterExe" }
if ([string]::IsNullOrWhiteSpace($Output)) {
  $Output = Join-Path 'W:\QoderCN' ('assets-migration-test-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
}
$Output = [IO.Path]::GetFullPath($Output)
if (Test-Path -LiteralPath $Output) { throw "Use a fresh test output directory: $Output" }
$migration = Join-Path $PSScriptRoot 'migrate_assets_layout.ps1'

function Write-FixtureFile([string]$Path, [string]$Text) {
  New-Item -ItemType Directory -Force -Path (Split-Path -Parent $Path) | Out-Null
  [IO.File]::WriteAllText($Path, $Text, [Text.UTF8Encoding]::new($false))
}
function New-Fixture([string]$Root, [bool]$Conflict) {
  $app = Join-Path $Root 'app'
  $legacyAssets = Join-Path $app 'assets'
  $assets = Join-Path $Root 'home\.fengshen\slicer\assets'
  $config = Join-Path $Root 'config-user'
  $models = Join-Path $app 'models'
  Write-FixtureFile (Join-Path $models 'whisper-asr\ggml-small.bin') 'synthetic-whisper-weight'
  Write-FixtureFile (Join-Path $config 'model_manifest.json') (([ordered]@{ schema = 1; root = $models; entries = @() } | ConvertTo-Json -Depth 4))
  Write-FixtureFile (Join-Path $legacyAssets 'voices\stale.wav') 'stale-per-client-copy'
  Write-FixtureFile (Join-Path $assets 'voices\voice.wav') 'voice'
  Write-FixtureFile (Join-Path $assets 'fonts\font.ttf') 'font'
  Write-FixtureFile (Join-Path $assets 'template_fusion_assets\mode1\a.png') 'mode1'
  Write-FixtureFile (Join-Path $assets 'template_fusion_assets\mode2\b.png') 'mode2'
  Write-FixtureFile (Join-Path $assets 'template_fusion_metadata\manifest.json') '{"schema":1}'
  Write-FixtureFile (Join-Path $assets 'templates\template_fusion_assets\mode1\a.png') 'mode1'
  Write-FixtureFile (Join-Path $assets 'templates\template_fusion_assets\mode2\b.png') 'mode2'
  Write-FixtureFile (Join-Path $assets 'templates\template_fusion_metadata\manifest.json') '{"schema":1}'
  Write-FixtureFile (Join-Path $assets 'runtime_bins\ffmpeg.exe') 'ffmpeg'
  Write-FixtureFile (Join-Path $assets 'runtime_bins\ffprobe.exe') 'ffprobe'
  Write-FixtureFile (Join-Path $assets 'runtime_bins\ffmpeg\ffmpeg.exe') 'ffmpeg'
  Write-FixtureFile (Join-Path $assets 'runtime_bins\ffmpeg\ffprobe.exe') 'ffprobe'
  Write-FixtureFile (Join-Path $config 'engine-user.pid') '999999'
  Write-FixtureFile (Join-Path $config 'component-whisper-stream-999999.pid') '999999'
  $centerTarget = Join-Path $assets 'runtime_bins\model-center\fengshen-model-center.exe'
  New-Item -ItemType Directory -Force -Path (Split-Path -Parent $centerTarget) | Out-Null
  Copy-Item -LiteralPath $CenterExe -Destination $centerTarget
  $shim = Join-Path (Split-Path -Parent $CenterExe) 'fengshen-shim.exe'
  if (Test-Path -LiteralPath $shim -PathType Leaf) {
    Copy-Item -LiteralPath $shim -Destination (Join-Path $assets 'runtime_bins\model-center\fengshen-shim.exe')
  }
  if ($Conflict) {
    Write-FixtureFile (Join-Path $assets 'models\whisper-asr\ggml-small.bin') 'different-target-weight'
  }
  return [pscustomobject]@{ App = $app; Assets = $assets; LegacyAssets = $legacyAssets; Config = $config; Models = $models }
}
function Assert-True([bool]$Condition, [string]$Message) {
  if (-not $Condition) { throw $Message }
}

$successRoot = Join-Path $Output '成功 共享 😀'
$fixture = New-Fixture $successRoot $false
$savedUserProfile = $env:USERPROFILE
try {
  $env:USERPROFILE = Join-Path $successRoot 'home'
  & $migration -AppRoot $fixture.App -Channel user -AssetsRoot $fixture.Assets -ConfigRoot $fixture.Config
} finally {
  $env:USERPROFILE = $savedUserProfile
}
Assert-True (-not (Test-Path -LiteralPath $fixture.Models)) 'Old models directory was not removed after verified migration'
Assert-True (-not (Test-Path -LiteralPath $fixture.LegacyAssets)) 'Old per-client assets directory was not removed after shared manifest validation'
Assert-True (-not (Test-Path -LiteralPath (Join-Path $fixture.Config 'model_manifest.json'))) 'Legacy model manifest survived successful migration'
Assert-True (-not (Test-Path -LiteralPath (Join-Path $fixture.Assets 'template_fusion_assets'))) 'Old flat template directory survived migration'
Assert-True (-not (Test-Path -LiteralPath (Join-Path $fixture.Assets 'runtime_bins\ffmpeg.exe'))) 'Old flat ffmpeg survived migration'
Assert-True (Test-Path -LiteralPath (Join-Path $fixture.Assets 'models\whisper-asr\ggml-small.bin') -PathType Leaf) 'Migrated weight is missing'
Assert-True (Test-Path -LiteralPath (Join-Path $fixture.Assets 'templates\template_fusion_assets\mode1\a.png') -PathType Leaf) 'Nested mode1 template is missing'
Assert-True (Test-Path -LiteralPath (Join-Path $fixture.Assets 'templates\template_fusion_assets\mode2\b.png') -PathType Leaf) 'Nested mode2 template is missing'
Assert-True (Test-Path -LiteralPath (Join-Path $fixture.Assets 'runtime_bins\ffmpeg\ffmpeg.exe') -PathType Leaf) 'Nested ffmpeg is missing'
Assert-True (Test-Path -LiteralPath (Join-Path $fixture.Config 'pids\engine.pid') -PathType Leaf) 'Suffix-free engine PID is missing'
Assert-True (Test-Path -LiteralPath (Join-Path $fixture.Config 'pids\component-whisper-stream-999999.pid') -PathType Leaf) 'Component PID was not preserved'
$manifest = [IO.File]::ReadAllText((Join-Path $fixture.Config 'assets_manifest.json'), [Text.Encoding]::UTF8) | ConvertFrom-Json
Assert-True ([string]::Equals([IO.Path]::GetFullPath([string]$manifest.root), [IO.Path]::GetFullPath($fixture.Assets), [StringComparison]::Ordinal)) 'Explicit legacy shared-root migration did not use the supplied assets directory'
Assert-True (@($manifest.entries | Where-Object { $_.role -ceq 'weight' }).Count -gt 0) 'Unified manifest has no weight entries'
Assert-True (@($manifest.entries | Where-Object { $_.asset_id -ceq 'runtime_bins' -and $_.path -like '*\runtime_bins\ffmpeg\ffmpeg.exe' }).Count -eq 1) 'Unified manifest has the wrong ffmpeg path'

# A second run must require no legacy input and must preserve the new layout.
& $migration -AppRoot $fixture.App -Channel user -AssetsRoot $fixture.Assets -ConfigRoot $fixture.Config
Assert-True (Test-Path -LiteralPath (Join-Path $fixture.Assets 'models\whisper-asr\ggml-small.bin') -PathType Leaf) 'Idempotent rerun removed the new weight'
Write-Output 'MIGRATION_SUCCESS_AND_IDEMPOTENT_OK'

# With no AssetsRoot override, a new install follows the selected program directory.
$installDirRoot = Join-Path $Output '自选 安装 😀'
$install = New-Fixture $installDirRoot $false
$selectedAssets = Join-Path $install.App 'assets'
New-Item -ItemType Directory -Force -Path $selectedAssets | Out-Null
Copy-Item -Path (Join-Path $install.Assets '*') -Destination $selectedAssets -Recurse -Force
& $migration -AppRoot $install.App -Channel user -ConfigRoot $install.Config
$installManifest = [IO.File]::ReadAllText((Join-Path $install.Config 'assets_manifest.json'), [Text.Encoding]::UTF8) | ConvertFrom-Json
Assert-True ([string]::Equals([IO.Path]::GetFullPath([string]$installManifest.root), [IO.Path]::GetFullPath($selectedAssets), [StringComparison]::Ordinal)) 'Default migration did not follow the selected install directory'
Assert-True (Test-Path -LiteralPath (Join-Path $selectedAssets 'models\whisper-asr\ggml-small.bin') -PathType Leaf) 'Install-directory migration lost its weight'
Write-Output 'INSTALL_DIRECTORY_ASSETS_DEFAULT_OK'

$conflictRoot = Join-Path $Output '冲突 保留 😀'
$conflict = New-Fixture $conflictRoot $true
$failed = $false
try {
  & $migration -AppRoot $conflict.App -Channel user -AssetsRoot $conflict.Assets -ConfigRoot $conflict.Config
} catch {
  $failed = $true
}
Assert-True $failed 'Conflicting target was not rejected'
Assert-True (Test-Path -LiteralPath $conflict.Models -PathType Container) 'Conflict removed the old models'
Assert-True (Test-Path -LiteralPath (Join-Path $conflict.Config 'model_manifest.json') -PathType Leaf) 'Conflict removed the old model manifest'
Assert-True ((Get-Content -LiteralPath (Join-Path $conflict.Models 'whisper-asr\ggml-small.bin') -Raw) -ceq 'synthetic-whisper-weight') 'Conflict changed the source weight'
Write-Output 'MIGRATION_CONFLICT_PRESERVES_SOURCE_OK'
Write-Output "ASSETS_MIGRATION_TEST_OK evidence=$Output"
