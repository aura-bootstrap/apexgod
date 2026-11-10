# 下载预植字体到 src\resource_center\fonts\(清单: src\resource_center\fonts\manifest.json,色带标题/滚动字幕可选)。
# 用法: powershell -File installer\fetch_fonts.ps1 [-Force]
# 已存在且大小匹配的跳过;下载链: jsDelivr CDN 直连 → CDN 走代理 → raw.githubusercontent 走代理。
[CmdletBinding()]
param([switch]$Force)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue' # PS5.1 下 Invoke-WebRequest 进度条极慢

$root = Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)
$fontsDir = Join-Path $root 'src\resource_center\fonts'
$manifestPath = Join-Path $fontsDir 'manifest.json'
$m = Get-Content $manifestPath -Raw -Encoding UTF8 | ConvertFrom-Json
$proxy = 'http://127.0.0.1:7897'

function Encode-RelPath([string]$p) {
  ($p -split '/' | ForEach-Object { [uri]::EscapeDataString($_) }) -join '/'
}

function Get-FontFile($rel, $dest, $size) {
  $enc = Encode-RelPath $rel
  $urls = @("$($m.source.cdn)/$enc", "$($m.source.raw)/$enc")
  foreach ($u in $urls) {
    foreach ($useProxy in @($false, $true)) {
      $req = @{ Uri = $u; OutFile = $dest; UseBasicParsing = $true; TimeoutSec = 180 }
      if ($useProxy) { $req.Proxy = $proxy }
      try {
        Invoke-WebRequest @req
        if ((Get-Item $dest).Length -eq $size) { return $true }
        Remove-Item $dest -Force -ErrorAction SilentlyContinue
      } catch {
        Remove-Item $dest -Force -ErrorAction SilentlyContinue
      }
    }
  }
  return $false
}

$fail = @()
foreach ($f in $m.fonts) {
  $dest = Join-Path $fontsDir $f.file
  if (-not $Force -and (Test-Path $dest) -and (Get-Item $dest).Length -eq $f.size) {
    Write-Host "skip $($f.file)"
    continue
  }
  Write-Host "fetch $($f.file) ..."
  if (Get-FontFile $f.path $dest $f.size) {
    Write-Host "  ok $((Get-Item $dest).Length) bytes" -ForegroundColor Green
  } else {
    $fail += $f.file
    Write-Host "  FAILED" -ForegroundColor Red
  }
}
if ($fail.Count) { throw "下载失败: $($fail -join ', ')" }
Write-Host "全部 $($m.fonts.Count) 款字体就绪: $fontsDir" -ForegroundColor Green
