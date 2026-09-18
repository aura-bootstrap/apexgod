<#
.SYNOPSIS
  billing_server 生产机密迁入同区 AWS SSM Parameter Store(SecureString)——一次性迁移/轮换工具。

.DESCRIPTION
  写入三个 SecureString 参数(默认前缀 /fengshen-cardkey,可用 -SsmPrefix 改):
    admin-root-password  超级管理员 root 初始密码(部署期幂等种入;首次登录后请改密)
    session-key          会话令牌 HMAC 签名密钥(32 字节 base64;轮换=全部会话失效)
    master-key           param_key 信封加密主密钥(丢失=已激活机器参数解不开,务必离线备份!)

  取值优先级:环境变量(ADMIN_ROOT_PASSWORD/SESSION_KEY/MASTER_KEY)> 同目录 deploy.env(若还在)> 交互输入。
  写后立即读回核验。需要 aws cli 凭证具备 ssm:PutParameter + ssm:GetParameter(同区,默认 ap-east-1)。

  迁移完成后请删除 deploy.env(仓库已不再读取它);历史提交中的旧值建议轮换。

.EXAMPLE
  powershell -File installer\billing_server\ssm_seed.ps1                 # 从 deploy.env/环境变量迁入 ap-east-1
  powershell -File installer\billing_server\ssm_seed.ps1 -Region ap-east-1 -Profile default
#>
[CmdletBinding()]
param(
  [string]$Region    = 'ap-east-1',
  [string]$Profile   = 'default',
  [string]$SsmPrefix = '/fengshen-cardkey'
)
$ErrorActionPreference = 'Stop'

if (-not (Get-Command aws -ErrorAction SilentlyContinue)) { throw '未找到 aws cli(choco install awscli)' }
$awsBase = @('--region', $Region)
if ($Profile) { $awsBase += @('--profile', $Profile) }

$envFile = Join-Path $PSScriptRoot 'deploy.env'

function Get-Candidate([string]$name) {
  $v = [Environment]::GetEnvironmentVariable($name)
  if ($v) { return $v }
  if (Test-Path -LiteralPath $envFile) {
    foreach ($line in Get-Content -LiteralPath $envFile) {
      if ($line -match "^\s*$([regex]::Escape($name))\s*=\s*(.+?)\s*$") {
        $val = $Matches[1].Trim().Trim('"').Trim("'")
        if ($val) { return $val }
      }
    }
  }
  return $null
}

function Test-Key32([string]$k) {
  if ([string]::IsNullOrEmpty($k)) { return $false }
  try { if ([Convert]::FromBase64String($k).Length -eq 32) { return $true } } catch {}
  return ($k.Length -eq 32)   # 32 字节原文
}

function Write-SsmSecure([string]$key, [string]$value) {
  $name = "$SsmPrefix/$key"
  & aws ssm put-parameter --name $name --value $value --type SecureString --overwrite @awsBase | Out-Null
  if ($LASTEXITCODE -ne 0) { throw "写入 $name 失败(需要 ssm:PutParameter)" }
  # 读回核验
  $back = & aws ssm get-parameter --name $name --with-decryption --query 'Parameter.Value' --output text @awsBase
  if ($LASTEXITCODE -ne 0 -or $back.Trim() -ne $value) { throw "读回核验失败: $name" }
  Write-Host "   ok $name(SecureString,已读回核验)" -ForegroundColor Green
}

# --- 收集三项 ---
$rootPw     = Get-Candidate 'ADMIN_ROOT_PASSWORD'
$sessionKey = Get-Candidate 'SESSION_KEY'
$masterKey  = Get-Candidate 'MASTER_KEY'
if (-not $rootPw)     { $rootPw     = Read-Host 'AdminRootPassword (>=8 位,root 初始密码)' }
if (-not $masterKey)  { $masterKey  = Read-Host 'MasterKey (32 字节原文或 base64(32字节);务必离线备份!)' }
if (-not $sessionKey) { $sessionKey = Read-Host 'SessionKey (32 字节原文或 base64(32字节))' }

if ($rootPw.Length -lt 8)    { throw 'AdminRootPassword 至少 8 位' }
if (-not (Test-Key32 $sessionKey)) { throw 'SessionKey 须为 32 字节原文或 base64(32字节)' }
if (-not (Test-Key32 $masterKey))  { throw 'MasterKey 须为 32 字节原文或 base64(32字节)' }

Write-Host "== 写入 SSM SecureString → $Region ($SsmPrefix)" -ForegroundColor Cyan
Write-SsmSecure 'admin-root-password' $rootPw
Write-SsmSecure 'session-key'         $sessionKey
Write-SsmSecure 'master-key'          $masterKey
Write-Host "== 完成。deploy.ps1 此后从 SSM 读取;deploy.env 可删除。" -ForegroundColor Green
