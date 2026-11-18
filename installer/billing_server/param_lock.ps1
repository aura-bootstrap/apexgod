<#
.SYNOPSIS
  断代发布前置门禁:为在网旧客户端版本建立参数锁定线(只读快照)。

.DESCRIPTION
  删除服务端下发字段(如「模型中心唯一入口」删 highlight.scoring 五字段与
  dedup.audio_timbre.stem_separation.device)会让在网旧客户端读到零值静默失效
  ——即 v2.12.13 断供事故。本脚本按 POST /admin/params/locks 冻结历史版本,
  使旧客户端经 pickLock 闭区间上界继续取得它发布时那套 schema。

  锁定线不可改、不可回滚,只能删掉重锁;建错阈值的补救成本高于事前核对。
  因此默认只预演:未给 -Apply 时不写任何东西,且 -BaseUrl 必须显式给出,避免误指线上。

  服务端两条硬规则(脚本先本地核一遍再提交):
    - 来源参数版本须 >= 1,且须**严格大于**每一条已锁定线的来源版本
      → 同一个来源版本只能建一条线,不能给多个阈值复用同一快照版本
    - 阈值须为点分非负整数、最多 4 段;规范化后重复 → CONFLICT

  路由是闭区间上界:客户端版本 V 命中「阈值 >= V」中阈值最小的一条。
  因此**一条阈值 = 在网最新旧客户端版本的线,即覆盖全部更旧客户端**,
  不需要逐个版本建线。只有不同版本区间需要不同 schema 时才建多条,
  且每条必须取自递增的参数历史版本(-Locks 显式给 阈值=来源版本)。

  在网客户端版本清单由运维提供(-VersionsFile 每行一个版本,或 -Versions 直接给)。
  服务端没有枚举在网版本的端点,脚本不臆造清单。

.EXAMPLE
  # 预演:按在网清单取最大版本作阈值,冻结当前参数版本
  powershell -File installer\billing_server\param_lock.ps1 -BaseUrl https://example.invalid -VersionsFile online_versions.txt

.EXAMPLE
  # 实际建立(影响线上共享状态,需当次明确授权)
  powershell -File installer\billing_server\param_lock.ps1 -BaseUrl https://example.invalid -VersionsFile online_versions.txt -Apply

.EXAMPLE
  # 多区间:两条线各取自递增的历史版本
  powershell -File installer\billing_server\param_lock.ps1 -BaseUrl https://example.invalid -Locks '2.12.13=5','2.14.4=6' -Apply
#>
[CmdletBinding()]
param(
  [Parameter(Mandatory = $true)][string]$BaseUrl,
  [string]$Username = 'root',
  [string]$Password = '',
  [ValidateSet('v2', 'v3')][string]$Track = 'v2',
  [string]$VersionsFile = '',
  [string[]]$Versions = @(),
  [string[]]$Locks = @(),
  [long]$SourceVersion = 0,
  [switch]$Apply,
  [string]$ReceiptPath = ''
)

$ErrorActionPreference = 'Stop'

# 中文提示经 GBK 控制台往返会变成乱码;宿主不支持时静默跳过。
try { [Console]::OutputEncoding = [System.Text.Encoding]::UTF8 } catch { }

function ConvertFrom-JsonArray {
  param([string]$Text)
  if ([string]::IsNullOrWhiteSpace($Text)) { return @() }
  $parsed = $Text | ConvertFrom-Json
  if ($null -eq $parsed) { return @() }
  # Windows PowerShell 5.1 的 ConvertFrom-Json 把空数组当单个对象输出,
  # 直接 @() 会套成一层嵌套数组(Count=1 但元素为空)。过一次管道强制枚举。
  return @($parsed | ForEach-Object { $_ })
}

function Expand-ArgList {
  param([string[]]$Items)
  # powershell -File 把 'a','b' 当单个字面串传入(不经 PowerShell 解析器),
  # 故同时支持逗号分隔,使 -File 与 -Command 两种调用写法都成立。
  $out = @()
  foreach ($item in $Items) {
    foreach ($piece in $item.Split(',')) {
      $t = $piece.Trim()
      if ($t -ne '') { $out += $t }
    }
  }
  return $out
}

function Compare-ClientVersion {
  param([string]$A, [string]$B)
  $as = $A.Split('.'); $bs = $B.Split('.')
  $n = [Math]::Max($as.Count, $bs.Count)
  for ($i = 0; $i -lt $n; $i++) {
    $av = if ($i -lt $as.Count) { $as[$i] } else { '' }
    $bv = if ($i -lt $bs.Count) { $bs[$i] } else { '' }
    $an = 0; $bn = 0
    $aok = [int]::TryParse($av, [ref]$an) -and $av -ne ''
    $bok = [int]::TryParse($bv, [ref]$bn) -and $bv -ne ''
    if ($aok -and $bok) {
      if ($an -ne $bn) { return [Math]::Sign($an - $bn) }
      continue
    }
    $c = [string]::CompareOrdinal($av, $bv)
    if ($c -ne 0) { return [Math]::Sign($c) }
  }
  return 0
}

function Get-NormalizedVersion {
  param([Parameter(Mandatory = $true)][string]$Value)
  $s = $Value.Trim()
  if ($s -eq '') { throw '客户端版本阈值必填' }
  $segs = $s.Split('.')
  if ($segs.Count -gt 4) { throw "客户端版本阈值最多 4 段: $Value" }
  $out = @()
  foreach ($seg in $segs) {
    $n = 0
    if (-not [int]::TryParse($seg, [ref]$n) -or $n -lt 0) {
      throw "客户端版本阈值须为点分非负整数(如 2.12.16): $Value"
    }
    $out += [string]$n
  }
  return ($out -join '.')
}

function Invoke-AdminApi {
  param(
    [Parameter(Mandatory = $true)][string]$Method,
    [Parameter(Mandatory = $true)][string]$Path,
    [object]$Body = $null,
    [string]$Token = ''
  )
  $headers = @{}
  if ($Token -ne '') { $headers['Authorization'] = "Bearer $Token" }
  $uri = "$BaseUrl$Path"
  $args = @{ Method = $Method; Uri = $uri; Headers = $headers }
  if ($null -ne $Body) {
    # 显式 UTF-8 字节体:中文经控制台编码往返会被破坏成 U+FFFD。
    $json = $Body | ConvertTo-Json -Depth 12 -Compress
    $args['Body'] = [System.Text.Encoding]::UTF8.GetBytes($json)
    $args['ContentType'] = 'application/json; charset=utf-8'
  }
  try {
    return Invoke-RestMethod @args
  } catch {
    # 业务拒绝走 4xx + JSON 信封,不是传输故障。取出信封交给调用方按 code 判定,
    # 否则 CONFLICT/BAD_REQUEST 会变成不可读的 WebException。
    $text = ''
    if ($_.ErrorDetails -and $_.ErrorDetails.Message) { $text = $_.ErrorDetails.Message }
    elseif ($_.Exception.Response) {
      try {
        $stream = $_.Exception.Response.GetResponseStream()
        $reader = New-Object System.IO.StreamReader($stream, [System.Text.Encoding]::UTF8)
        $text = $reader.ReadToEnd()
      } catch { $text = '' }
    }
    if ([string]::IsNullOrWhiteSpace($text)) { throw }
    return ($text | ConvertFrom-Json)
  }
}

function Assert-ApiOk {
  param([object]$Response, [string]$What)
  if (-not $Response.ok) {
    throw "$What 失败: code=$($Response.code) message=$($Response.message)"
  }
  return $Response
}

$BaseUrl = $BaseUrl.TrimEnd('/')
if ($BaseUrl -notmatch '^https?://') { throw "BaseUrl 须为 http(s) 地址: $BaseUrl" }
if ([string]::IsNullOrWhiteSpace($Password)) {
  throw '缺管理员口令:给 -Password(线上 root 口令见 internal/runtime/config/runtime/prod/secrets.yaml)'
}
$Locks = @(Expand-ArgList -Items $Locks)
$Versions = @(Expand-ArgList -Items $Versions)
if ($Locks.Count -gt 0 -and ($VersionsFile -ne '' -or $Versions.Count -gt 0)) {
  throw '-Locks 与 -VersionsFile/-Versions 互斥:前者显式给多区间,后者按在网清单取单条覆盖线'
}

# --- 登录 ---
$login = Invoke-AdminApi -Method 'POST' -Path '/admin/login' -Body @{ username = $Username; password = $Password }
Assert-ApiOk -Response $login -What '管理员登录' | Out-Null
$token = ($login.message | ConvertFrom-Json).token
if ([string]::IsNullOrWhiteSpace($token)) { throw '登录响应缺 token' }
Write-Host "已登录 $Username → $BaseUrl (track=$Track)"

$trackQuery = "?track=$Track"
$auditKey = if ($Track -eq 'v3') { '__params__:v3' } else { '__params__' }

# --- 既有锁定线 ---
$locksResp = Assert-ApiOk -Response (Invoke-AdminApi -Method 'GET' -Path "/admin/params/locks$trackQuery" -Token $token) -What '读锁定线列表'
$existing = @(ConvertFrom-JsonArray -Text $locksResp.message)
Write-Host "既有锁定线 $($existing.Count) 条:"
foreach ($l in $existing) {
  Write-Host ("  id={0} 阈值<={1} 快照自 v{2} actor={3}" -f $l.id, $l.max_client_version, $l.version, $l.actor)
}

# --- 来源版本 ---
$currentVersion = 0
if ($SourceVersion -lt 1 -or $Locks.Count -eq 0) {
  $cur = Invoke-AdminApi -Method 'GET' -Path "/admin/params$trackQuery" -Token $token
  if ($cur.ok) { $currentVersion = [long]$cur.param_version }
}
if ($SourceVersion -lt 1) {
  if ($currentVersion -lt 1) { throw '参数库未配置,无法取当前版本;请显式给 -SourceVersion' }
  $SourceVersion = $currentVersion
  Write-Host "未指定 -SourceVersion,取当前参数版本 v$SourceVersion"
}

# --- 组装计划 ---
$requested = @()   # 每项: @{ threshold; source }
$inventory = @()
if ($Locks.Count -gt 0) {
  foreach ($pair in $Locks) {
    $parts = $pair.Split('=')
    if ($parts.Count -ne 2) { throw "-Locks 每项须为 阈值=来源版本,实得: $pair" }
    $sv = 0
    if (-not [long]::TryParse($parts[1].Trim(), [ref]$sv)) { throw "-Locks 来源版本须为整数: $pair" }
    $requested += @{ threshold = (Get-NormalizedVersion -Value $parts[0]); source = $sv }
  }
} else {
  if ($VersionsFile -ne '') {
    if (-not (Test-Path -LiteralPath $VersionsFile -PathType Leaf)) { throw "版本清单文件不存在: $VersionsFile" }
    foreach ($line in Get-Content -LiteralPath $VersionsFile -Encoding UTF8) {
      $t = $line.Trim()
      if ($t -eq '' -or $t.StartsWith('#')) { continue }
      $inventory += $t
    }
  }
  $inventory += $Versions
  if ($inventory.Count -eq 0) { throw '未给任何客户端版本:-VersionsFile/-Versions 或 -Locks 至少给一个' }
  $normInv = @()
  foreach ($v in $inventory) {
    $nv = Get-NormalizedVersion -Value $v
    if ($normInv -contains $nv) { throw "在网清单内版本重复(规范化后): $nv" }
    $normInv += $nv
  }
  # 闭区间上界:取最大版本作阈值即覆盖全部更旧客户端,一条线足够。
  $max = $normInv[0]
  foreach ($v in $normInv) { if ((Compare-ClientVersion -A $v -B $max) -gt 0) { $max = $v } }
  Write-Host "在网清单 $($normInv.Count) 个版本 → 单条覆盖线阈值 <= $max(更旧版本一并命中)"
  $requested += @{ threshold = $max; source = $SourceVersion }
}

# --- 本地先核服务端两条规则(含本轮已计划的线,避免同来源版本复用) ---
$plan = @()
$skipped = @()
$known = @($existing)
foreach ($item in $requested) {
  $threshold = $item.threshold
  $sv = [long]$item.source
  if ($sv -lt 1) {
    $skipped += [pscustomobject]@{ threshold = $threshold; source = $sv; reason = 'BAD_REQUEST: 来源参数版本须 >= 1' }
    continue
  }
  $dup = @($known | Where-Object { $_.max_client_version -eq $threshold })
  if ($dup.Count -gt 0) {
    $skipped += [pscustomobject]@{ threshold = $threshold; source = $sv; reason = 'CONFLICT: 阈值已存在;须先删旧线或改用其他阈值' }
    continue
  }
  $tooOld = @($known | Where-Object { [long]$_.version -ge $sv })
  if ($tooOld.Count -gt 0) {
    $skipped += [pscustomobject]@{ threshold = $threshold; source = $sv; reason = "BAD_REQUEST: 来源 v$sv 须严格大于已锁定的 v$($tooOld[0].version)" }
    continue
  }
  $plan += [pscustomobject]@{ threshold = $threshold; source = $sv }
  $known += [pscustomobject]@{ max_client_version = $threshold; version = $sv }
}

Write-Host ''
Write-Host "计划建立 $($plan.Count) 条:"
foreach ($p in $plan) { Write-Host "  阈值 <= $($p.threshold)  快照自 v$($p.source)" }
foreach ($s in $skipped) { Write-Host "  跳过 $($s.threshold): $($s.reason)" }

$created = @()
if (-not $Apply) {
  Write-Host ''
  Write-Host '预演模式:未给 -Apply,不写线上。核对无误后加 -Apply 重跑。'
} else {
  foreach ($p in $plan) {
    $resp = Invoke-AdminApi -Method 'POST' -Path "/admin/params/locks$trackQuery" -Token $token `
      -Body @{ version = $p.source; max_client_version = $p.threshold }
    if (-not $resp.ok) {
      # 服务端规则是最终判据:本地预核通过但服务端拒(并发建线/版本推进)时停下,
      # 不继续后续阈值,避免在错误前提上叠加只读快照。
      throw "建立锁定线 阈值=$($p.threshold) 被拒: code=$($resp.code) message=$($resp.message)"
    }
    $entry = $resp.message | ConvertFrom-Json
    $created += $entry
    Write-Host ("  已建立 id={0} 阈值<={1} 快照自 v{2}" -f $entry.id, $entry.max_client_version, $entry.version)
  }

  if ($created.Count -gt 0) {
    # --- 审计回执:每条新线都须留下 params_lock ---
    $audit = Assert-ApiOk -Response (Invoke-AdminApi -Method 'GET' -Path "/admin/audit?card_key=$auditKey" -Token $token) -What '读参数审计'
    $auditText = $audit.message
    if ($auditText -notmatch 'params_lock') { throw '审计缺 params_lock 动作' }
    foreach ($entry in $created) {
      $needle = "lock_id=$($entry.id)"
      if ($auditText -notmatch [regex]::Escape($needle)) { throw "审计缺 params_lock 回执: $needle" }
    }
    Write-Host "审计已含 $($created.Count) 条 params_lock 回执"

    # --- 建后复核:列表须含全部新线,且快照来源版本正确 ---
    $after = @(ConvertFrom-JsonArray -Text (Assert-ApiOk -Response (Invoke-AdminApi -Method 'GET' -Path "/admin/params/locks$trackQuery" -Token $token) -What '复核锁定线列表').message)
    foreach ($entry in $created) {
      $found = @($after | Where-Object { $_.id -eq $entry.id })
      if ($found.Count -ne 1) { throw "建后复核缺 id=$($entry.id)" }
      if ([long]$found[0].version -ne [long]$entry.version) { throw "id=$($entry.id) 快照来源版本漂移" }
    }
    Write-Host "建后复核通过:锁定线共 $($after.Count) 条"
  }
}

$receipt = [pscustomobject]@{
  base_url        = $BaseUrl
  track           = $Track
  source_version  = $SourceVersion
  applied         = [bool]$Apply
  inventory       = $inventory
  requested       = @($requested | ForEach-Object { [pscustomobject]$_ })
  existing_before = $existing
  planned         = $plan
  skipped         = $skipped
  created         = $created
  generated_at    = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
}
if ($ReceiptPath -ne '') {
  $dir = Split-Path -Parent $ReceiptPath
  if ($dir -ne '' -and -not (Test-Path -LiteralPath $dir)) { New-Item -ItemType Directory -Path $dir -Force | Out-Null }
  $receipt | ConvertTo-Json -Depth 12 | Set-Content -LiteralPath $ReceiptPath -Encoding UTF8
  Write-Host "回执已写入 $ReceiptPath"
}
return $receipt
