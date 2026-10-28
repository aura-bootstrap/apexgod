<#
.SYNOPSIS
  billing_server 一键部署到 AWS 香港(ap-east-1,全球账号),仅 Lambda + DynamoDB:
  Lambda provided.al2023 / arm64 + Lambda Function URL(公网 HTTPS,无 API Gateway)+ DynamoDB 单表 redimo(PROVISIONED 25/25)+ zip 直传。

.DESCRIPTION
  流程:交叉编译唯一静态二进制 bootstrap(linux/arm64)→ 打成只含 bootstrap 的 function.zip
        (强制 0755 可执行位,否则 Lambda 报 Permission denied)→ 部署。
    -First     首次:sam deploy 建 redimo 单表 + 函数 + IAM 角色 + Function URL(需要机密参数)
    (默认)     日常:aws lambda update-function-code 仅换代码,最快,不动机密/表
    -BuildOnly 只编译打包自检,不碰云资源

  机密(AdminRootPassword/SessionKey/MasterKey)读取优先级:环境变量 > 同区 SSM Parameter Store
  (SecureString,默认前缀 /fengshen-cardkey,见 ssm_seed.ps1) > -First 时交互输入。
  SESSION_KEY 缺失时自动生成 32 字节 base64 并写回 SSM(轮换会使全部会话失效)。
  日常更新不需要机密(函数环境变量已存在云上)。部署凭证需 ssm:GetParameter(迁入/轮换用 ssm_seed.ps1 另需 ssm:PutParameter)。

.EXAMPLE
  powershell -File installer\billing_server\deploy.ps1 -First      # 首次部署
  powershell -File installer\billing_server\deploy.ps1             # 之后只更新代码
#>
[CmdletBinding()]
param(
  [switch]$First,
  [switch]$BuildOnly,
  [string]$Region       = 'ap-east-1',
  [string]$Profile      = 'default',
  [string]$StackName    = 'fengshen-cardkey',
  [string]$FunctionName = 'fengshen-cardkey',
  [string]$AdminWebOrigin = '*',
  [string]$SsmPrefix = '/fengshen-cardkey',
  [string]$GenerationApiRoleArn = $env:GENERATION_API_ROLE_ARN,
  [string]$DeepSeekSecretArn = $env:DEEPSEEK_SECRET_ARN,
  [string]$MiniMaxSecretArn = $env:MINIMAX_SECRET_ARN
)
$ErrorActionPreference = 'Stop'

# --- 路径解析(脚本在 installer\billing_server\,上溯两级到仓根)---
$repoRoot     = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$billingServerDir = Join-Path $repoRoot 'src\billing_server'
$distDir      = Join-Path $billingServerDir 'dist'
$templatePath = Join-Path $billingServerDir 'deploy\template.yaml'
$samconfig    = Join-Path $PSScriptRoot 'samconfig.toml'

function Assert-Tool([string]$name, [string]$hint) {
  if (-not (Get-Command $name -ErrorAction SilentlyContinue)) { throw "未找到 $name。$hint" }
}

# 机密读取:环境变量 > 同区 SSM SecureString。ssmKey 为 SSM 参数名末段(小写连字符)。
# 函数在 $awsBase 组装之后才被调用,直接引用脚本级 $awsBase。
function Get-Secret([string]$name, [string]$ssmKey) {
  $v = [Environment]::GetEnvironmentVariable($name)
  if ($v) { return $v }
  $v = & aws ssm get-parameter --name "$SsmPrefix/$ssmKey" --with-decryption `
        --query 'Parameter.Value' --output text @awsBase 2>$null
  if ($LASTEXITCODE -eq 0 -and $v -and $v.Trim() -ne 'None') { return $v.Trim() }
  return $null
}

# 机密写回 SSM(SESSION_KEY 自动生成时)
function Set-SecretSsm([string]$ssmKey, [string]$value) {
  & aws ssm put-parameter --name "$SsmPrefix/$ssmKey" --value $value --type SecureString --overwrite @awsBase | Out-Null
  if ($LASTEXITCODE -ne 0) { throw "写回 SSM $SsmPrefix/$ssmKey 失败(需要 ssm:PutParameter)" }
}

function Test-Key32([string]$k) {
  if ([string]::IsNullOrEmpty($k)) { return $false }
  try { if ([Convert]::FromBase64String($k).Length -eq 32) { return $true } } catch {}
  return ($k.Length -eq 32)   # 32 字节原文
}

function New-Key32Base64 {
  $b = New-Object byte[] 32
  [System.Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b)
  return [Convert]::ToBase64String($b)
}

# --- 1. 交叉编译 arm64 bootstrap ---
Assert-Tool 'go' 'go build 需要 Go 工具链(https://go.dev/dl/)'
Assert-Tool 'python' '打 zip 需要 python'
Write-Host "== 交叉编译 GOOS=linux GOARCH=arm64 CGO_ENABLED=0" -ForegroundColor Cyan
Push-Location $billingServerDir
try {
  $env:CGO_ENABLED = '0'; $env:GOOS = 'linux'; $env:GOARCH = 'arm64'
  & go build -trimpath -ldflags '-s -w' -o dist/bootstrap ./cmd/billingserver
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
  $rootPw     = Get-Secret 'ADMIN_ROOT_PASSWORD' 'admin-root-password'
  $sessionKey = Get-Secret 'SESSION_KEY' 'session-key'
  $masterKey  = Get-Secret 'MASTER_KEY' 'master-key'
  if (-not $rootPw) { $rootPw = Read-Host 'AdminRootPassword (>=8 位,超级管理员 root 初始密码;首次登录后请改密;或用 ssm_seed.ps1 预先种入 SSM)' }
  if (-not $masterKey) { $masterKey = Read-Host 'MasterKey (32 字节原文或 base64(32字节);务必离线备份;或用 ssm_seed.ps1 预先种入 SSM)' }
  if (-not $sessionKey) {
    $sessionKey = New-Key32Base64
    Set-SecretSsm 'session-key' $sessionKey
    Write-Host "!! SESSION_KEY 未配置,已自动生成并写回 SSM $SsmPrefix/session-key(轮换会使全部会话失效)。" -ForegroundColor Yellow
  }
  if ($rootPw.Length -lt 8) { throw 'AdminRootPassword 至少 8 位' }
  if (-not (Test-Key32 $sessionKey)) { throw 'SessionKey 须为 32 字节原文或 base64(32字节)' }
  if (-not (Test-Key32 $masterKey)) { throw 'MasterKey 须为 32 字节原文或 base64(32字节)' }

  Write-Host "== sam deploy(建/更新 redimo 单表 + 函数 + IAM 角色 + Function URL)→ $Region" -ForegroundColor Cyan
  $samArgs = @(
    'deploy',
    '--template-file', $templatePath,
    '--stack-name', $StackName,
    '--capabilities', 'CAPABILITY_IAM',
    '--resolve-s3',
    '--no-confirm-changeset',
    '--no-fail-on-empty-changeset',
    '--parameter-overrides', "AdminRootPassword=$rootPw", "SessionKey=$sessionKey", "MasterKey=$masterKey", "AdminWebOrigin=$AdminWebOrigin",
    "GenerationApiRoleArn=$GenerationApiRoleArn", "DeepSeekSecretArn=$DeepSeekSecretArn", "MiniMaxSecretArn=$MiniMaxSecretArn"
  ) + $awsBase
  if (Test-Path -LiteralPath $samconfig) { $samArgs += @('--config-file', $samconfig) }
  & sam @samArgs
  if ($LASTEXITCODE -ne 0) { throw 'sam deploy 失败' }

  # 部署后核验:redimo 表 TTL 必须为 ENABLED(nonce/限频/历史靠 exp 回收;漏配会无限堆积)
  $ttl = & aws dynamodb describe-time-to-live --table-name redimo @awsBase `
        --query 'TimeToLiveDescription.[AttributeName,TimeToLiveStatus]' --output text
  if ($ttl -notmatch 'ENABLED') { throw "redimo 表 TTL 未生效(实际: $ttl);检查 deploy\template.yaml 的 TimeToLiveSpecification" }
  Write-Host "== TTL 核验通过: $ttl" -ForegroundColor Green

  $url = & aws cloudformation describe-stacks --stack-name $StackName @awsBase `
        --query "Stacks[0].Outputs[?OutputKey=='FunctionUrl'].OutputValue" --output text
  Write-Host "== 部署完成。Function URL 入口: $url" -ForegroundColor Green
  Write-Host "   客户端 baseUrl 用此值(结尾斜杠可去):更新进 user_client(guard.go)与 admin_client(state.dart)默认地址后重建。" -ForegroundColor Green
  Write-Host "   首次:用 root / 上面的初始密码登录 → 在「账号管理」建 admin 账号 → 各管理员用 admin 账号登录管业务。" -ForegroundColor Green
  Write-Host "   root 只管账号,不碰业务;admin 只管业务,不能开账号。" -ForegroundColor Green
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
