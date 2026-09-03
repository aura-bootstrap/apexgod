<#
.SYNOPSIS
  card_server 一键部署到 AWS 宁夏(cn-northwest-1),走最省成本路径:
  Lambda provided.al2023 / arm64 + Function URL(不经 API Gateway)+ DynamoDB 按需计费 + zip 直传。

.DESCRIPTION
  流程:交叉编译唯一静态二进制 bootstrap(linux/arm64)→ 打成只含 bootstrap 的 function.zip
        (强制 0755 可执行位,否则 Lambda 报 Permission denied)→ 部署。
    -First     首次:sam deploy 建双表 + 函数 + IAM 角色 + Function URL(需要机密参数)
    (默认)     日常:aws lambda update-function-code 仅换代码,最快,不动机密/表
    -BuildOnly 只编译打包自检,不碰云资源

  机密(AdminToken/MasterKey)不进 git:优先级 环境变量 > 本目录 deploy.env(已 gitignore) > -First 时交互输入。
  日常更新不需要机密(函数环境变量已存在云上)。

.EXAMPLE
  powershell -File installer\card_server\deploy.ps1 -First      # 首次部署
  powershell -File installer\card_server\deploy.ps1             # 之后只更新代码
#>
[CmdletBinding()]
param(
  [switch]$First,
  [switch]$BuildOnly,
  [string]$Region       = 'cn-northwest-1',
  [string]$Profile      = 'default',
  [string]$StackName    = 'fengshen-cardkey',
  [string]$FunctionName = 'fengshen-cardkey',
  [string]$AdminWebOrigin = '*'
)
$ErrorActionPreference = 'Stop'

# --- 路径解析(脚本在 installer\card_server\,上溯两级到仓根)---
$repoRoot     = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$cardServerDir = Join-Path $repoRoot 'src\card_server'
$distDir      = Join-Path $cardServerDir 'dist'
$templatePath = Join-Path $cardServerDir 'deploy\template.yaml'
$envFile      = Join-Path $PSScriptRoot 'deploy.env'
$samconfig    = Join-Path $PSScriptRoot 'samconfig.toml'

function Assert-Tool([string]$name, [string]$hint) {
  if (-not (Get-Command $name -ErrorAction SilentlyContinue)) { throw "未找到 $name。$hint" }
}

function Get-Secret([string]$name) {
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

function Test-MasterKey([string]$k) {
  if ([string]::IsNullOrEmpty($k)) { return $false }
  try { if ([Convert]::FromBase64String($k).Length -eq 32) { return $true } } catch {}
  return ($k.Length -eq 32)   # 32 字节原文
}

# --- 1. 交叉编译 arm64 bootstrap ---
Assert-Tool 'go' 'go build 需要 Go 工具链(https://go.dev/dl/)'
Assert-Tool 'python' '打 zip 需要 python'
Write-Host "== 交叉编译 GOOS=linux GOARCH=arm64 CGO_ENABLED=0" -ForegroundColor Cyan
Push-Location $cardServerDir
try {
  $env:CGO_ENABLED = '0'; $env:GOOS = 'linux'; $env:GOARCH = 'arm64'
  & go build -trimpath -ldflags '-s -w' -o dist/bootstrap ./cmd/cardserver
  if ($LASTEXITCODE -ne 0) { throw 'go build 失败' }

  # --- 2. 打包 function.zip(仅 bootstrap,强制 0755 可执行位)---
  Write-Host "== 打包 dist/function.zip(bootstrap 0755)" -ForegroundColor Cyan
  $py = @'
import zipfile
with zipfile.ZipFile('dist/function.zip', 'w', zipfile.ZIP_DEFLATED) as z:
    zi = zipfile.ZipInfo('bootstrap')
    zi.compress_type = zipfile.ZIP_DEFLATED
    zi.external_attr = 0o100755 << 16   # 常规文件 + rwxr-xr-x,Lambda 才能执行
    with open('dist/bootstrap', 'rb') as f:
        z.writestr(zi, f.read())
print('function.zip 就绪')
'@
  $py | & python -
  if ($LASTEXITCODE -ne 0) { throw 'zip 打包失败' }
} finally {
  Pop-Location
}

$boot = Get-Item (Join-Path $distDir 'bootstrap')
$zip  = Get-Item (Join-Path $distDir 'function.zip')
Write-Host ("== 产物: bootstrap {0:N0}B, function.zip {1:N0}B" -f $boot.Length, $zip.Length) -ForegroundColor Green

if ($BuildOnly) {
  Write-Host "BuildOnly:未部署。" -ForegroundColor Yellow
  return
}

# --- 部署需要 sam/aws ---
Assert-Tool 'aws' 'aws cli 缺失(choco install awscli)'
$awsBase = @('--region', $Region)
if ($Profile) { $awsBase += @('--profile', $Profile) }

if ($First) {
  Assert-Tool 'sam' 'sam cli 缺失(choco install awssamcli)'
  $env:PYTHONUTF8 = '1'   # 中文 Windows 下强制 sam(Python)以 UTF-8 读取含中文注释的 template.yaml,否则报 gbk 解码错
  $adminToken = Get-Secret 'ADMIN_TOKEN'
  $masterKey  = Get-Secret 'MASTER_KEY'
  if (-not $adminToken) { $adminToken = Read-Host 'AdminToken (>=16 位,/admin/* 管理端登录口令)' }
  if (-not $masterKey)  { $masterKey  = Read-Host 'MasterKey (32 字节原文或 base64(32字节);务必离线备份!)' }
  if ($adminToken.Length -lt 16) { throw 'AdminToken 至少 16 位' }
  if (-not (Test-MasterKey $masterKey)) { throw 'MasterKey 须为 32 字节原文或 base64(32字节)' }

  Write-Host "== sam deploy(首次:建双表 + 函数 + IAM 角色 + Function URL)→ $Region" -ForegroundColor Cyan
  $samArgs = @(
    'deploy',
    '--template-file', $templatePath,
    '--stack-name', $StackName,
    '--capabilities', 'CAPABILITY_IAM',
    '--resolve-s3',
    '--no-confirm-changeset',
    '--no-fail-on-empty-changeset',
    '--parameter-overrides', "AdminToken=$adminToken", "MasterKey=$masterKey", "AdminWebOrigin=$AdminWebOrigin"
  ) + $awsBase
  if (Test-Path -LiteralPath $samconfig) { $samArgs += @('--config-file', $samconfig) }
  & sam @samArgs
  if ($LASTEXITCODE -ne 0) { throw 'sam deploy 失败' }

  $url = & aws cloudformation describe-stacks --stack-name $StackName @awsBase `
        --query "Stacks[0].Outputs[?OutputKey=='ApiEndpoint'].OutputValue" --output text
  Write-Host "== 部署完成。HTTP API 入口: $url" -ForegroundColor Green
  Write-Host "   管理端登录:服务地址填上面的 URL(结尾不要加斜杠),口令填 AdminToken。" -ForegroundColor Green
} else {
  Write-Host "== update-function-code(仅换代码)→ $FunctionName @ $Region" -ForegroundColor Cyan
  & aws lambda get-function --function-name $FunctionName @awsBase --query 'Configuration.FunctionName' --output text 2>$null | Out-Null
  if ($LASTEXITCODE -ne 0) { throw "函数 $FunctionName 不存在于 $Region;请先跑 .\deploy.ps1 -First" }

  $zipPath = ($zip.FullName) -replace '\\', '/'
  & aws lambda update-function-code --function-name $FunctionName @awsBase --zip-file "fileb://$zipPath" --publish | Out-Null
  if ($LASTEXITCODE -ne 0) { throw 'update-function-code 失败' }

  & aws lambda wait function-updated --function-name $FunctionName @awsBase
  $info = & aws lambda get-function --function-name $FunctionName @awsBase `
          --query 'Configuration.[LastModified,CodeSize,State]' --output text
  Write-Host "== 更新完成: $info" -ForegroundColor Green
}
