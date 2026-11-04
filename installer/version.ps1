[CmdletBinding()]
param(
  [switch]$Check,
  [string]$Root = ''
)

$ErrorActionPreference = 'Stop'
if ([string]::IsNullOrEmpty($Root)) {
  $Root = Split-Path -Parent $PSScriptRoot
}

function Assert-V3Version {
  param([Parameter(Mandatory = $true)][string]$Version)

  if ($Version -notmatch '^3\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$') {
    throw "Invalid V3 version '$Version'; expected numeric 3.x.y without a prefix or suffix."
  }
  $parsed = [version]$Version
  if ($parsed.Minor -gt 65535 -or $parsed.Build -gt 65535) {
    throw "Version '$Version' does not fit Windows version fields."
  }
}

function Read-VersionTruth {
  param([Parameter(Mandatory = $true)][string]$Root)

  $path = Join-Path $Root 'version.json'
  if (-not (Test-Path -LiteralPath $path -PathType Leaf)) {
    throw "Missing version truth: $path"
  }
  $truth = Get-Content -LiteralPath $path -Raw | ConvertFrom-Json
  $names = @($truth.PSObject.Properties.Name)
  if ($names.Count -ne 2 -or $names -notcontains 'version' -or $names -notcontains 'build') {
    throw 'version.json must contain exactly version and build.'
  }
  if ($truth.version -isnot [string]) {
    throw 'version.json version must be a string.'
  }
  Assert-V3Version -Version $truth.version
  if (($truth.build -isnot [int] -and $truth.build -isnot [long]) -or
      [long]$truth.build -lt 1 -or [long]$truth.build -gt 65535) {
    throw 'version.json build must be an integer from 1 through 65535.'
  }
  return [pscustomobject]@{
    Version = $truth.version
    Build = [int]$truth.build
  }
}

function Get-VersionProjections {
  param([Parameter(Mandatory = $true)][string]$Root)

  return @(
    [pscustomobject]@{ Name = 'user pubspec'; Kind = 'Pubspec'; Path = (Join-Path $Root 'src/user_client/frontend/pubspec.yaml') },
    [pscustomobject]@{ Name = 'user AI app'; Kind = 'App'; Path = (Join-Path $Root 'src/user_client/frontend/lib/modes/ai/app_shell.dart') },
    [pscustomobject]@{ Name = 'user traditional app'; Kind = 'App'; Path = (Join-Path $Root 'src/user_client/frontend/lib/modes/traditional/app_shell.dart') },
    [pscustomobject]@{ Name = 'user Inno'; Kind = 'Inno'; Path = (Join-Path $Root 'installer/user_client/setup.iss') },
    [pscustomobject]@{ Name = 'dev pubspec'; Kind = 'Pubspec'; Path = (Join-Path $Root 'src/dev_client/frontend/pubspec.yaml') },
    [pscustomobject]@{ Name = 'dev AI app'; Kind = 'App'; Path = (Join-Path $Root 'src/dev_client/frontend/lib/modes/ai/app_shell.dart') },
    [pscustomobject]@{ Name = 'dev traditional app'; Kind = 'App'; Path = (Join-Path $Root 'src/dev_client/frontend/lib/modes/traditional/app_shell.dart') },
    [pscustomobject]@{ Name = 'dev Inno'; Kind = 'Inno'; Path = (Join-Path $Root 'installer/dev_client/setup.iss') },
    [pscustomobject]@{ Name = 'admin pubspec'; Kind = 'Pubspec'; Path = (Join-Path $Root 'src/admin_client/pubspec.yaml') },
    [pscustomobject]@{ Name = 'admin app'; Kind = 'App'; Path = (Join-Path $Root 'src/admin_client/lib/main.dart') },
    [pscustomobject]@{ Name = 'admin Inno'; Kind = 'Inno'; Path = (Join-Path $Root 'installer/admin_client/setup.iss') }
  )
}

function Get-ProjectionPattern {
  param([Parameter(Mandatory = $true)][string]$Kind)

  switch ($Kind) {
    'Pubspec' { return '(?m)^version:[ \t]*(?<value>[^#\s]+)[ \t]*(?:#.*)?\r?$' }
    'App' { return "(?m)^const kAppVersion = '(?<value>[^']+)';[ \t]*\r?$" }
    'InnoVersion' { return '(?m)^#define MyAppVersion "(?<value>[^"]+)"[ \t]*\r?$' }
    'InnoBuild' { return '(?m)^#define MyAppBuild "(?<value>[^"]+)"[ \t]*\r?$' }
    default { throw "Unknown projection kind '$Kind'." }
  }
}

function Get-ProjectionValue {
  param(
    [Parameter(Mandatory = $true)][string]$Text,
    [Parameter(Mandatory = $true)][string]$Kind,
    [Parameter(Mandatory = $true)][string]$Path
  )

  $pattern = Get-ProjectionPattern -Kind $Kind
  $matches = [regex]::Matches($Text, $pattern)
  if ($matches.Count -ne 1) {
    throw "Expected exactly one $Kind projection in $Path; found $($matches.Count)."
  }
  return $matches[0].Groups['value'].Value
}

function Assert-InnoProjection {
  param(
    [Parameter(Mandatory = $true)][string]$Text,
    [Parameter(Mandatory = $true)][string]$Path
  )

  foreach ($line in @(
      'VersionInfoVersion={#MyAppVersion}.{#MyAppBuild}',
      'VersionInfoProductVersion={#MyAppVersion}.{#MyAppBuild}')) {
    if (-not $Text.Contains($line)) {
      throw "Missing Windows version projection '$line' in $Path."
    }
  }
  if ([regex]::Matches($Text, '(?m)^OutputBaseFilename=.*v\{#MyAppVersion\}-installer[ \t]*\r?$').Count -ne 1) {
    throw "Installer filename must use v{#MyAppVersion} in $Path."
  }
}

function Test-VersionProjections {
  param(
    [Parameter(Mandatory = $true)][string]$Root,
    [Parameter(Mandatory = $true)][string]$Version,
    [Parameter(Mandatory = $true)][int]$Build
  )

  foreach ($projection in (Get-VersionProjections -Root $Root)) {
    if (-not (Test-Path -LiteralPath $projection.Path -PathType Leaf)) {
      throw "Missing $($projection.Name) projection: $($projection.Path)"
    }
    $text = [IO.File]::ReadAllText($projection.Path)
    switch ($projection.Kind) {
      'Pubspec' {
        $value = Get-ProjectionValue -Text $text -Kind 'Pubspec' -Path $projection.Path
        if ($value -notmatch '^(?<version>[^+]+)\+(?<build>[0-9]+)$') {
          throw "Invalid pubspec version '$value' in $($projection.Path)."
        }
        if ($Matches.version -cne $Version -or $Matches.build -cne [string]$Build) {
          throw "$($projection.Name) drift: expected $Version+$Build, found $value."
        }
      }
      'App' {
        $value = Get-ProjectionValue -Text $text -Kind 'App' -Path $projection.Path
        if ($value -cne $Version) {
          throw "$($projection.Name) drift: expected $Version, found $value."
        }
        if (-not $text.Contains('v$kAppVersion')) {
          throw "$($projection.Name) must keep v3.x.y display through v`$kAppVersion."
        }
      }
      'Inno' {
        $actualVersion = Get-ProjectionValue -Text $text -Kind 'InnoVersion' -Path $projection.Path
        $actualBuild = Get-ProjectionValue -Text $text -Kind 'InnoBuild' -Path $projection.Path
        if ($actualVersion -cne $Version -or $actualBuild -cne [string]$Build) {
          throw "$($projection.Name) drift: expected $Version+$Build, found $actualVersion+$actualBuild."
        }
        Assert-InnoProjection -Text $text -Path $projection.Path
      }
    }
  }
}

function Update-SingleProjection {
  param(
    [Parameter(Mandatory = $true)][string]$Text,
    [Parameter(Mandatory = $true)][string]$Kind,
    [Parameter(Mandatory = $true)][string]$Replacement,
    [Parameter(Mandatory = $true)][string]$Path
  )

  $pattern = Get-ProjectionPattern -Kind $Kind
  if ([regex]::Matches($Text, $pattern).Count -ne 1) {
    throw "Cannot synchronize ambiguous $Kind projection in $Path."
  }
  $evaluator = [System.Text.RegularExpressions.MatchEvaluator] {
    param($match)
    return $Replacement
  }
  return [regex]::Replace($Text, $pattern, $evaluator)
}

function Sync-VersionProjections {
  param(
    [Parameter(Mandatory = $true)][string]$Root,
    [Parameter(Mandatory = $true)][string]$Version,
    [Parameter(Mandatory = $true)][int]$Build
  )

  $utf8NoBom = New-Object System.Text.UTF8Encoding($false)
  foreach ($projection in (Get-VersionProjections -Root $Root)) {
    if (-not (Test-Path -LiteralPath $projection.Path -PathType Leaf)) {
      throw "Missing $($projection.Name) projection: $($projection.Path)"
    }
    $text = [IO.File]::ReadAllText($projection.Path)
    $updated = $text
    switch ($projection.Kind) {
      'Pubspec' {
        $updated = Update-SingleProjection -Text $updated -Kind 'Pubspec' -Replacement "version: $Version+$Build" -Path $projection.Path
      }
      'App' {
        $updated = Update-SingleProjection -Text $updated -Kind 'App' -Replacement "const kAppVersion = '$Version';" -Path $projection.Path
      }
      'Inno' {
        $updated = Update-SingleProjection -Text $updated -Kind 'InnoVersion' -Replacement "#define MyAppVersion `"$Version`"" -Path $projection.Path
        $updated = Update-SingleProjection -Text $updated -Kind 'InnoBuild' -Replacement "#define MyAppBuild `"$Build`"" -Path $projection.Path
      }
    }
    if ($updated -cne $text) {
      [IO.File]::WriteAllText($projection.Path, $updated, $utf8NoBom)
      Write-Host "Synchronized $($projection.Name) to $Version+$Build."
    }
  }
  Test-VersionProjections -Root $Root -Version $Version -Build $Build
}

if ($MyInvocation.InvocationName -ne '.') {
  $truth = Read-VersionTruth -Root $Root
  if ($Check) {
    Test-VersionProjections -Root $Root -Version $truth.Version -Build $truth.Build
    Write-Host "Version projections OK: v$($truth.Version)+$($truth.Build)"
  } else {
    Sync-VersionProjections -Root $Root -Version $truth.Version -Build $truth.Build
    Write-Host "Version projections synchronized: v$($truth.Version)+$($truth.Build)"
  }
}
