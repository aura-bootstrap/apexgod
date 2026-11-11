param(
  [string]$Exe = (Join-Path $PSScriptRoot '..\bin\engine.exe')
)
$ErrorActionPreference = 'Stop'
if (-not (Test-Path -LiteralPath $Exe -PathType Leaf)) {
  throw "missing engine executable: $Exe"
}
$Exe = (Resolve-Path -LiteralPath $Exe).Path
$root = Split-Path -Parent $Exe

function Start-Engine([string]$channel, [string]$extra = '') {
  $psi = New-Object System.Diagnostics.ProcessStartInfo
  $psi.FileName = $Exe
  $psi.Arguments = "-channel $channel -serve -port 0 -standalone $extra"
  $psi.WorkingDirectory = $root
  $psi.RedirectStandardInput = $true
  $psi.RedirectStandardOutput = $true
  $psi.RedirectStandardError = $true
  $psi.UseShellExecute = $false
  $process = [System.Diagnostics.Process]::Start($psi)
  $port = ''
  $token = ''
  for ($i = 0; $i -lt 300; $i++) {
    if ($process.HasExited) { break }
    $line = $process.StandardOutput.ReadLine()
    if ($null -eq $line) { Start-Sleep -Milliseconds 50; continue }
    if ($line -match '^PORT=(\d+)') { $port = $Matches[1] }
    if ($line -match '^TOKEN=([0-9a-fA-F]+)') { $token = $Matches[1] }
    if ($port -ne '' -and $token -ne '') { break }
  }
  if ($port -eq '' -or $token -eq '') {
    $err = if ($process.HasExited) { $process.StandardError.ReadToEnd() } else { '' }
    if (-not $process.HasExited) { $process.Kill() }
    throw "$channel handshake failed exited=$($process.HasExited) err=$err"
  }
  return @{ Process = $process; Port = $port; Token = $token }
}

function Get-Status($engine, [string]$path) {
  try {
    $response = Invoke-WebRequest -Uri ("http://127.0.0.1:{0}{1}" -f $engine.Port, $path) -Headers @{ 'X-Fengshen-Token' = $engine.Token } -UseBasicParsing -TimeoutSec 10
    return [int]$response.StatusCode
  } catch {
    if ($null -ne $_.Exception.Response) { return [int]$_.Exception.Response.StatusCode }
    throw
  }
}

function Send-Status($engine, [string]$method, [string]$path, [string]$body = '') {
  try {
    $response = Invoke-WebRequest -Method $method -Uri ("http://127.0.0.1:{0}{1}" -f $engine.Port, $path) -Headers @{ 'X-Fengshen-Token' = $engine.Token } -Body $body -ContentType 'application/json' -UseBasicParsing -TimeoutSec 10
    return [int]$response.StatusCode
  } catch {
    if ($null -ne $_.Exception.Response) { return [int]$_.Exception.Response.StatusCode }
    throw
  }
}

function Stop-Engine($engine, [string]$channel) {
  if (-not $engine.Process.HasExited) { $engine.Process.Kill() }
  $engine.Process.WaitForExit(5000) | Out-Null
  Write-Output ("{0}: stopped" -f $channel)
}

$user = Start-Engine 'user'
$fonts = Get-Status $user '/api/fonts'
$scan = Get-Status $user '/api/model-center/scan'
$modeSwitch = Send-Status $user 'POST' '/api/mode' '{"mode":"ai"}'
$v3Config = Get-Status $user '/api/v3/config'
Stop-Engine $user 'user'
if ($fonts -ne 200) { throw "user /api/fonts = $fonts" }
if ($scan -ne 404) { throw "user accessed admin scan route: $scan" }
if ($modeSwitch -ne 410) { throw "user ai mode switch = $modeSwitch" }
if ($v3Config -ne 410) { throw "user v3 config = $v3Config" }
Write-Output 'user: fonts=200 admin-scan=404 ai-switch=410 v3=410'

$dev = Start-Engine 'dev' '-mode traditional'
$devFonts = Get-Status $dev '/api/fonts'
$devScan = Get-Status $dev '/api/model-center/scan'
$genPut = Send-Status $dev 'PUT' '/api/generation-config' '{}'
$templates = Get-Status $dev '/api/templates'
Stop-Engine $dev 'dev'
if ($devFonts -ne 200) { throw "dev /api/fonts = $devFonts" }
if ($devScan -ne 404) { throw "dev accessed admin scan route: $devScan" }
if ($genPut -ne 410) { throw "dev generation-config PUT = $genPut" }
if ($templates -ne 410) { throw "dev templates = $templates" }
Write-Output 'dev: fonts=200 admin-scan=404 generation-config=410 templates=410'

$admin = Start-Engine 'admin'
$health = Get-Status $admin '/api/health'
$adminFonts = Get-Status $admin '/api/fonts'
Stop-Engine $admin 'admin'
if ($health -ne 200) { throw "admin /api/health = $health" }
if ($adminFonts -ne 404) { throw "admin accessed fonts route: $adminFonts" }
Write-Output 'admin: health=200 fonts=404'

Write-Output 'ENGINE_SMOKE_OK'