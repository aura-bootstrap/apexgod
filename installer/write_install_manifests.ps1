[CmdletBinding()]
param(
  [Parameter(Mandatory = $true)][string]$AppRoot,
  [Parameter(Mandatory = $true)][ValidateSet('user', 'dev')][string]$Channel,
  [string]$AssetsRoot = ''
)

$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)

$AppRoot = [IO.Path]::GetFullPath($AppRoot)
if ([string]::IsNullOrWhiteSpace($AssetsRoot)) {
  $AssetsRoot = Join-Path $env:USERPROFILE '.fengshen\slicer\assets'
}
$assetsRoot = [IO.Path]::GetFullPath($AssetsRoot)
$modelsRoot = Join-Path $assetsRoot 'models'
if (-not (Test-Path -LiteralPath $assetsRoot -PathType Container)) { throw "Installed assets root is missing: $assetsRoot" }
if (-not (Test-Path -LiteralPath $modelsRoot -PathType Container)) { throw "Installed models root is missing: $modelsRoot" }
if (-not [string]::IsNullOrEmpty($env:FENGSHEN_DATA_DIR)) {
  $configRoot = [IO.Path]::GetFullPath($env:FENGSHEN_DATA_DIR)
} else {
  $configRoot = Join-Path $env:USERPROFILE ".fengshen\slicer\$Channel"
}
$logDir = Join-Path $configRoot 'logs'
New-Item -ItemType Directory -Force -Path $logDir | Out-Null
$logPath = Join-Path $logDir "write_install_manifests-$Channel.log"
function Write-Log([string]$Message) {
  $line = '[{0}] {1}' -f [DateTime]::UtcNow.ToString('o'), $Message
  Write-Output $line
  [IO.File]::AppendAllText($logPath, $line + [Environment]::NewLine, [Text.UTF8Encoding]::new($false))
}

$centerExe = Join-Path $assetsRoot 'runtime_bins\model-center\fengshen-model-center.exe'
if (-not (Test-Path -LiteralPath $centerExe -PathType Leaf)) { throw "Packaged center binary is missing: $centerExe" }
$manifestPath = Join-Path $configRoot 'assets_manifest.json'
$previousOverride = $env:FENGSHEN_ASSETS_MANIFEST
try {
  Write-Log "app=$AppRoot assets=$assetsRoot models=$modelsRoot channel=$Channel"
  $env:FENGSHEN_ASSETS_MANIFEST = $manifestPath
  $previousErrorAction = $ErrorActionPreference
  try {
    $ErrorActionPreference = 'Continue'
    $output = & $centerExe --write-assets-manifest $assetsRoot --state-dir $configRoot --channel $Channel 2>&1
    $exitCode = $LASTEXITCODE
  } finally {
    $ErrorActionPreference = $previousErrorAction
  }
  foreach ($line in @($output)) { Write-Log "center: $line" }
  if ($exitCode -ne 0) { throw "center --write-assets-manifest failed with exit code $exitCode" }
} finally {
  $env:FENGSHEN_ASSETS_MANIFEST = $previousOverride
}

$document = [IO.File]::ReadAllText($manifestPath, [Text.Encoding]::UTF8) | ConvertFrom-Json
if ([int]$document.schema -ne 1 -or [string]$document.root -cne $assetsRoot) {
  throw "Unified manifest identity mismatch: $manifestPath"
}
foreach ($category in @('voices', 'fonts', 'template_fusion_metadata', 'template_fusion_assets', 'runtime_bins')) {
  $matches = @($document.entries | Where-Object { $_.role -ceq 'asset' -and $_.asset_id -ceq $category })
  if ($matches.Count -eq 0) { throw "Unified manifest category '$category' has no entries" }
}
if (@($document.entries | Where-Object { $_.role -ceq 'weight' }).Count -eq 0) {
  throw 'Unified manifest has no model weights'
}
Write-Log "assets_manifest.json entries=$(@($document.entries).Count) root=$assetsRoot"
Write-Log 'WRITE_INSTALL_MANIFESTS_OK'
Write-Output 'WRITE_INSTALL_MANIFESTS_OK'
