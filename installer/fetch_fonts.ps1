# 下载预植字体到 assets\fonts\(清单: assets\fonts\manifest.json,色带标题/滚动字幕可选)。
# 用法: powershell -File installer\fetch_fonts.ps1 [-Force]
# 已存在且大小/SHA256 匹配的跳过;下载链: jsDelivr CDN 直连 → CDN 走代理 → raw.githubusercontent 走代理。
# 下载先写临时文件，失败只清临时文件，不破坏已有字体。
[CmdletBinding()]
param([switch]$Force)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue' # PS5.1 下 Invoke-WebRequest 进度条极慢

$root = Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)
$fontsDir = Join-Path $root 'assets\fonts'
$manifestPath = Join-Path $fontsDir 'manifest.json'
$m = Get-Content $manifestPath -Raw -Encoding UTF8 | ConvertFrom-Json
$proxy = 'http://127.0.0.1:7897'

function Encode-RelPath([string]$p) {
  ($p -split '/' | ForEach-Object { [uri]::EscapeDataString($_) }) -join '/'
}

function Test-FontFile($path, $size, $sha256) {
  if (-not (Test-Path -LiteralPath $path -PathType Leaf)) { return $false }
  if ((Get-Item -LiteralPath $path).Length -ne $size) { return $false }
  if ([string]::IsNullOrEmpty([string]$sha256)) { return $false }
  return (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash -ieq [string]$sha256
}

function Get-FontFile($rel, $dest, $size, $sha256) {
  $enc = Encode-RelPath $rel
  $urls = @("$($m.source.cdn)/$enc", "$($m.source.raw)/$enc")
  $temp = "$dest.download"
  foreach ($u in $urls) {
    foreach ($useProxy in @($false, $true)) {
      $req = @{ Uri = $u; OutFile = $temp; UseBasicParsing = $true; TimeoutSec = 180 }
      if ($useProxy) { $req.Proxy = $proxy }
      try {
        Invoke-WebRequest @req
        if (Test-FontFile $temp $size $sha256) {
          Move-Item -LiteralPath $temp -Destination $dest -Force
          return $true
        }
        Remove-Item -LiteralPath $temp -Force -ErrorAction SilentlyContinue
      } catch {
        Remove-Item -LiteralPath $temp -Force -ErrorAction SilentlyContinue
      }
    }
  }
  return $false
}

$fail = @()
foreach ($f in $m.fonts) {
  $dest = Join-Path $fontsDir $f.file
  if (-not $Force -and (Test-FontFile $dest $f.size $f.sha256)) {
    Write-Host "skip $($f.file)"
    continue
  }
  Write-Host "fetch $($f.file) ..."
  if (Get-FontFile $f.path $dest $f.size $f.sha256) {
    Write-Host "  ok $((Get-Item $dest).Length) bytes" -ForegroundColor Green
  } else {
    $fail += $f.file
    Write-Host "  FAILED" -ForegroundColor Red
  }
}
if ($fail.Count) { throw "下载失败: $($fail -join ', ')" }
Write-Host "全部 $($m.fonts.Count) 款字体就绪: $fontsDir" -ForegroundColor Green
