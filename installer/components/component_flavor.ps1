# Development-flavor build credentials shared by the engine component and the
# release orchestrator. Dot-source only; no side effects.
#
# ASCII on purpose: Windows PowerShell 5.1 decodes BOM-less .ps1 as ANSI, which
# silently corrupts non-ASCII string literals and the paths built from them.

$script:DevelopmentBuildKey = '3FvuHMfyKWwFeoukeOK3ra2EeRVeQoIXn2jEC9ZLvgk='

function Get-DevelopmentBuildKey { return $script:DevelopmentBuildKey }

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
    throw 'Development build key must be 32 raw bytes or base64 of 32 bytes.'
  }
  return [Convert]::ToBase64String($raw)
}

# Link-time variables that mark an engine as the internal (development) flavor.
function Get-DevelopmentFlavorLdflags {
  param([string]$Key = '')
  if ([string]::IsNullOrEmpty($Key)) { $Key = $script:DevelopmentBuildKey }
  $encoded = ConvertTo-DevelopmentKeyBase64 -Key $Key
  return @(
    '-X fengshen-slicer/internal/build.Flavor=internal',
    "-X fengshen-slicer/internal/build.DevelopmentKey=$encoded"
  )
}

