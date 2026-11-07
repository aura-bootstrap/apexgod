<#
.SYNOPSIS
  billing_server 一键部署到 AWS 香港(ap-east-1,全球账号),仅 Lambda + DynamoDB:
  Lambda provided.al2023 / arm64 + Lambda Function URL(公网 HTTPS,无 API Gateway)+ DynamoDB 单表 redimo(PROVISIONED 25/25)+ zip 直传。

.DESCRIPTION
  流程:交叉编译 billingserver/generationauth 两个静态二进制(linux/arm64)→ 各打成只含 bootstrap
        的 function.zip / generationauth.zip(强制 0755 可执行位,否则 Lambda 报 Permission denied)→ 部署。
    -First     首次:sam deploy 建 redimo 单表 + 两个函数 + IAM 角色 + Function URL(需要机密参数)
    -PreviewChangeset 与 -First 同用:只创建 changeset 不执行,动线上前先审阅差异
    (默认)     日常:aws lambda update-function-code 换两个函数的代码,最快,不动机密/表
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
  [switch]$PreviewChangeset,
  [string]$Region       = 'ap-east-1',
  [string]$Profile      = 'default',
  [string]$StackName    = 'fengshen-cardkey',
  [string]$FunctionName = 'fengshen-cardkey',
  [string]$GenerationAuthFunctionName = 'fengshen-generation-auth',
  [string]$AdminWebOrigin = '*',
  [string]$SsmPrefix = '/fengshen-cardkey',
  [string]$GenerationApiRoleArn = $env:GENERATION_API_ROLE_ARN,
  [string]$DeepSeekSecretArn = $env:DEEPSEEK_SECRET_ARN,
  [string]$MiniMaxSecretArn = $env:MINIMAX_SECRET_ARN
)
$ErrorActionPreference = 'Stop'
$runtimeEnvironment = if ([string]::IsNullOrWhiteSpace($env:FENGSHEN_SLICER_RUNTIME)) { 'prod' } else { $env:FENGSHEN_SLICER_RUNTIME.Trim().ToLowerInvariant() }
if ($runtimeEnvironment -notin @('test', 'prod')) { throw "FENGSHEN_SLICER_RUNTIME 仅支持 test/prod,实际: $runtimeEnvironment" }

# --- 路径解析(脚本在 installer\billing_server\,上溯两级到仓根)---
$repoRoot     = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$billingServerDir = Join-Path $repoRoot 'src\billing_server'
$distDir      = Join-Path $billingServerDir 'dist'
$templatePath = Join-Path $billingServerDir 'deploy\template.yaml'
$samconfig    = Join-Path $PSScriptRoot 'samconfig.toml'

if ($runtimeEnvironment -eq 'test') {
  if ([string]::IsNullOrWhiteSpace($env:DDB_ENDPOINT)) { $env:DDB_ENDPOINT = 'http://127.0.0.1:8000' }
  if ([string]::IsNullOrWhiteSpace($env:CARDKEY_ADDR)) { $env:CARDKEY_ADDR = '127.0.0.1:18090' }
  if ([string]::IsNullOrWhiteSpace($env:ADMIN_ROOT_PASSWORD)) { $env:ADMIN_ROOT_PASSWORD = 'qweasdzx' }
  if ([string]::IsNullOrWhiteSpace($env:SESSION_KEY)) { $env:SESSION_KEY = 'fedcba9876543210fedcba9876543210' }
  if ([string]::IsNullOrWhiteSpace($env:MASTER_KEY)) { $env:MASTER_KEY = '0123456789abcdef0123456789abcdef' }
  if ([string]::IsNullOrWhiteSpace($env:DEVELOPMENT_KEY)) { $env:DEVELOPMENT_KEY = '00112233445566778899aabbccddeeff' }
  if ([string]::IsNullOrWhiteSpace($env:DEEPSEEK_SECRET_ARN)) { $env:DEEPSEEK_SECRET_ARN = 'sandbox:deepseek' }
  if ([string]::IsNullOrWhiteSpace($env:MINIMAX_SECRET_ARN)) { $env:MINIMAX_SECRET_ARN = 'sandbox:minimax' }
  Push-Location $billingServerDir
  try {
    if ($BuildOnly) {
      & go test -run '^$' ./cmd/devlocal ./cmd/mktables ./cmd/backfillcardindex
      if ($LASTEXITCODE -ne 0) { throw '本地 billing 构建失败' }
      return
    }
    & go run ./cmd/mktables
    if ($LASTEXITCODE -ne 0) { throw '本地 billing 建表失败' }
    & go run ./cmd/backfillcardindex --apply
    if ($LASTEXITCODE -ne 0) { throw '本地授权码索引初始化失败' }
    & go run ./cmd/devlocal
    if ($LASTEXITCODE -ne 0) { throw '本地 billing 服务退出' }
  } finally {
    Pop-Location
  }
  return
}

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

# --- 1. 交叉编译 arm64 bootstrap(billingserver + generationauth 两个函数)---
Assert-Tool 'go' 'go build 需要 Go 工具链(https://go.dev/dl/)'
Assert-Tool 'python' '打 zip 需要 python'
Write-Host "== 交叉编译 GOOS=linux GOARCH=arm64 CGO_ENABLED=0" -ForegroundColor Cyan
Push-Location $billingServerDir
try {
  $env:CGO_ENABLED = '0'; $env:GOOS = 'linux'; $env:GOARCH = 'arm64'
  & go build -trimpath -ldflags '-s -w' -o dist/bootstrap ./cmd/billingserver
  if ($LASTEXITCODE -ne 0) { throw 'go build billingserver 失败' }
  # template.yaml 的 GenerationAuthFunction CodeUri 指向 dist/generationauth.zip,
  # 漏建会让 sam deploy 打包失败;日常更新也必须同步换它的代码。
  & go build -trimpath -ldflags '-s -w' -o dist/generationauth-bootstrap ./cmd/generationauth
  if ($LASTEXITCODE -ne 0) { throw 'go build generationauth 失败' }

  # --- 2. 打包 function.zip 与 generationauth.zip(各仅含 bootstrap,强制 0755 可执行位)---
  Write-Host "== 打包 dist/function.zip 与 dist/generationauth.zip(bootstrap 0755)" -ForegroundColor Cyan
  $py = @'
import zipfile
for source, target in (
    ('dist/bootstrap', 'dist/function.zip'),
    ('dist/generationauth-bootstrap', 'dist/generationauth.zip'),
):
    with zipfile.ZipFile(target, 'w', zipfile.ZIP_DEFLATED) as z:
        zi = zipfile.ZipInfo('bootstrap')
        zi.compress_type = zipfile.ZIP_DEFLATED
        zi.external_attr = 0o100755 << 16   # 常规文件 + rwxr-xr-x,Lambda 才能执行
        with open(source, 'rb') as f:
            z.writestr(zi, f.read())
    print(f'{target} 就绪')
'@
  $py | & python -
  if ($LASTEXITCODE -ne 0) { throw 'zip 打包失败' }
} finally {
  Pop-Location
}

$boot = Get-Item (Join-Path $distDir 'bootstrap')
$zip  = Get-Item (Join-Path $distDir 'function.zip')
$authBoot = Get-Item (Join-Path $distDir 'generationauth-bootstrap')
$authZip  = Get-Item (Join-Path $distDir 'generationauth.zip')
Write-Host ("== 产物: bootstrap {0:N0}B, function.zip {1:N0}B" -f $boot.Length, $zip.Length) -ForegroundColor Green
Write-Host ("== 产物: generationauth-bootstrap {0:N0}B, generationauth.zip {1:N0}B" -f $authBoot.Length, $authZip.Length) -ForegroundColor Green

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
  $rootPw         = Get-Secret 'ADMIN_ROOT_PASSWORD' 'admin-root-password'
  $sessionKey     = Get-Secret 'SESSION_KEY' 'session-key'
  $masterKey      = Get-Secret 'MASTER_KEY' 'master-key'
  $developmentKey = Get-Secret 'DEVELOPMENT_KEY' 'development-key'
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
  if ($developmentKey -and -not (Test-Key32 $developmentKey)) { throw 'DevelopmentKey 须为 32 字节原文或 base64(32字节)' }

  Write-Host "== sam deploy(建/更新 redimo 单表 + 函数 + IAM 角色 + Function URL)→ $Region" -ForegroundColor Cyan
  # sam 拒绝 "Key=" 形式的空值 override;模板对三项 ARN 已有 Default '',
  # 故 bootstrap 阶段省略不传,回填阶段才追加。
  $overrides = @("AdminRootPassword=$rootPw", "SessionKey=$sessionKey", "MasterKey=$masterKey", "AdminWebOrigin=$AdminWebOrigin")
  foreach ($pair in @(
    @{ K = 'GenerationApiRoleArn'; V = $GenerationApiRoleArn },
    @{ K = 'DeepSeekSecretArn';    V = $DeepSeekSecretArn },
    @{ K = 'MiniMaxSecretArn';     V = $MiniMaxSecretArn },
    @{ K = 'DevelopmentKey';       V = $developmentKey }
  )) {
    if ($pair.V) { $overrides += "$($pair.K)=$($pair.V)" }
  }
  $samArgs = @(
    'deploy',
    '--template-file', $templatePath,
    '--stack-name', $StackName,
    '--capabilities', 'CAPABILITY_IAM',
    '--resolve-s3',
    '--no-confirm-changeset',
    '--no-fail-on-empty-changeset',
    '--parameter-overrides'
  ) + $overrides + $awsBase
  if (Test-Path -LiteralPath $samconfig) { $samArgs += @('--config-file', $samconfig) }
  if ($PreviewChangeset) { $samArgs += '--no-execute-changeset' }
  & sam @samArgs
  if ($LASTEXITCODE -ne 0) { throw 'sam deploy 失败' }

  if ($PreviewChangeset) {
    Write-Host "== 仅预览:changeset 已创建但未执行,线上资源未改动。" -ForegroundColor Yellow
    Write-Host "   审阅:aws cloudformation describe-change-set --stack-name $StackName --change-set-name <sam 输出的名称> @ $Region" -ForegroundColor Yellow
    return
  }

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
  $targets = @(
    @{ Name = $FunctionName; Zip = $zip },
    @{ Name = $GenerationAuthFunctionName; Zip = $authZip }
  )
  foreach ($t in $targets) {
    Write-Host "== update-function-code(仅换代码)→ $($t.Name) @ $Region" -ForegroundColor Cyan
    & aws lambda get-function --function-name $t.Name @awsBase --query 'Configuration.FunctionName' --output text 2>$null | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "函数 $($t.Name) 不存在于 $Region;请先跑 .\deploy.ps1 -First" }

    $zipPath = ($t.Zip.FullName) -replace '\\', '/'
    & aws lambda update-function-code --function-name $t.Name @awsBase --zip-file "fileb://$zipPath" --publish | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "update-function-code 失败: $($t.Name)" }

    & aws lambda wait function-updated --function-name $t.Name @awsBase
    $info = & aws lambda get-function --function-name $t.Name @awsBase `
            --query 'Configuration.[LastModified,CodeSize,State]' --output text
    Write-Host "== 更新完成: $($t.Name) $info" -ForegroundColor Green
  }
}
