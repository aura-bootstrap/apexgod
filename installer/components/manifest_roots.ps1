function Get-FengshenManifestRoot {
  [CmdletBinding()]
  param(
    [Parameter(Mandatory = $true)][ValidateSet('assets', 'model')][string]$Kind,
    [string]$Manifest = ''
  )

  $fileName = if ($Kind -eq 'assets') { 'assets_manifest.json' } else { 'model_manifest.json' }
  $path = ''
  if (-not [string]::IsNullOrWhiteSpace($Manifest)) {
    $path = [IO.Path]::GetFullPath($Manifest)
    if (-not (Test-Path -LiteralPath $path -PathType Leaf)) { throw "Manifest does not exist: $path" }
  } elseif ($Kind -eq 'assets' -and -not [string]::IsNullOrWhiteSpace($env:FENGSHEN_ASSETS_MANIFEST)) {
    $path = [IO.Path]::GetFullPath($env:FENGSHEN_ASSETS_MANIFEST)
    if (-not (Test-Path -LiteralPath $path -PathType Leaf)) { throw "Manifest does not exist: $path" }
  } elseif (-not [string]::IsNullOrWhiteSpace($env:FENGSHEN_DATA_DIR)) {
    $path = Join-Path $env:FENGSHEN_DATA_DIR $fileName
    if (-not (Test-Path -LiteralPath $path -PathType Leaf)) { throw "Manifest does not exist under FENGSHEN_DATA_DIR: $path" }
  } else {
    foreach ($channel in @('user', 'dev', 'admin')) {
      $candidate = Join-Path $env:USERPROFILE ".fengshen\slicer\$channel\$fileName"
      if (Test-Path -LiteralPath $candidate -PathType Leaf) { $path = $candidate; break }
    }
    if ([string]::IsNullOrEmpty($path)) { return $null }
  }

  $document = [IO.File]::ReadAllText($path, [Text.Encoding]::UTF8) | ConvertFrom-Json
  if ([int]$document.schema -ne 1) { throw "Unsupported manifest schema in $path" }
  $root = [string]$document.root
  if ([string]::IsNullOrWhiteSpace($root) -or -not [IO.Path]::IsPathRooted($root)) {
    throw "Manifest root must be an absolute path: $path"
  }
  return [IO.Path]::GetFullPath($root)
}