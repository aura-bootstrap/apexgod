<#
.SYNOPSIS
  V3 generation 数据面(api + worker)部署到 AWS ap-east-1,独立于 V2 billing 存储。

.DESCRIPTION
  流程:交叉编译 generationapi/generationworker(linux/arm64)→ 各打成只含 bootstrap 的
        generationapi.zip / generationworker.zip(强制 0755,否则 Lambda 报 Permission denied)→ 部署。
    -First     首次:sam deploy 建 DDB 表 + SQS(含 DLQ)+ S3 私有桶 + 两个 Secret + 两个 Lambda
               + Function URL + Scheduler 恢复调度 + CloudWatch 告警(需要两个 Provider Key)
    (默认)     日常:aws lambda update-function-code 换两个函数代码,不动表/桶/机密
    -BuildOnly 只编译打包自检,不碰云资源

  两栈 bootstrap 顺序(GenerationAuthFunctionArn 与 GenerationApiRoleArn 互为前置):
    1) installer\billing_server\deploy.ps1 -First
       三个 ARN 参数留空 → 先建 fengshen-generation-auth(无公网入口,仅 IAM 调用)
    2) installer\generation_server\deploy.ps1 -First -GenerationAuthFunctionArn <步骤1输出的 ARN>
       -DeepSeekKeyFile <文件> -MiniMaxKeyFile <文件>
    3) installer\billing_server\deploy.ps1 -First -GenerationApiRoleArn <步骤2输出>
       -DeepSeekSecretArn <步骤2输出> -MiniMaxSecretArn <步骤2输出>
       → 回填 generation_auth 的调用授权与 Secret ARN 环境变量

  凭据纪律:两个 Key 只从 -KeyFile 指定的文件读取(不从环境变量取,避免留在会话环境),
  经 NoEcho 参数进 Secrets Manager,绝不写入 git、config JSON 或客户端;后续轮换走管理端
  write-only 接口 PUT /admin/params/provider-key?track=v3。sam 输出先落临时日志再按 Key
  字节过滤后才打印,日志用完即删。

.EXAMPLE
  powershell -File installer\generation_server\deploy.ps1 -BuildOnly
  powershell -File installer\generation_server\deploy.ps1 -First `
    -GenerationAuthFunctionArn arn:aws:lambda:ap-east-1:123456789012:function:fengshen-generation-auth `
    -DeepSeekKeyFile W:\keys\deepseek.txt -MiniMaxKeyFile W:\keys\minimax.txt
#>
[CmdletBinding()]
param(
  [switch]$First,
  [switch]$BuildOnly,
  [string]$Region = 'ap-east-1',
  [string]$Profile = 'default',
  [string]$StackName = 'fengshen-v3-generation',
  [string]$ApiFunctionName = 'fengshen-v3-generation-api',
  [string]$WorkerFunctionName = 'fengshen-v3-generation-worker',
  [string]$GenerationAuthFunctionArn = $env:GENERATION_AUTH_FUNCTION_ARN,
  [string]$DeepSeekKeyFile,
  [string]$MiniMaxKeyFile
)
$ErrorActionPreference = 'Stop'
$runtimeEnvironment = if ([string]::IsNullOrWhiteSpace($env:FENGSHEN_SLICER_RUNTIME)) { 'prod' } else { $env:FENGSHEN_SLICER_RUNTIME.Trim().ToLowerInvariant() }
if ($runtimeEnvironment -notin @('test', 'prod')) { throw "FENGSHEN_SLICER_RUNTIME 仅支持 test/prod,实际: $runtimeEnvironment" }

$repoRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$generationDir = Join-Path $repoRoot 'src\generation_server'
$distDir = Join-Path $generationDir 'dist'
$templatePath = Join-Path $generationDir 'deploy\template.yaml'

if ($runtimeEnvironment -eq 'test') {
  if ([string]::IsNullOrWhiteSpace($env:DDB_ENDPOINT)) { $env:DDB_ENDPOINT = 'http://127.0.0.1:8000' }
  if ([string]::IsNullOrWhiteSpace($env:FENGSHEN_CARDKEY_URL)) { $env:FENGSHEN_CARDKEY_URL = 'http://127.0.0.1:18090' }
  if ([string]::IsNullOrWhiteSpace($env:ADMIN_ROOT_PASSWORD)) { $env:ADMIN_ROOT_PASSWORD = 'qweasdzx' }
  if ([string]::IsNullOrWhiteSpace($env:DEEPSEEK_SECRET_ARN)) { $env:DEEPSEEK_SECRET_ARN = 'sandbox:deepseek' }
  if ([string]::IsNullOrWhiteSpace($env:MINIMAX_SECRET_ARN)) { $env:MINIMAX_SECRET_ARN = 'sandbox:minimax' }
  Push-Location $generationDir
  try {
    if ($BuildOnly) {
      & go test -run '^$' ./cmd/devlocal
      if ($LASTEXITCODE -ne 0) { throw '本地 generation 构建失败' }
      return
    }
    & go run ./cmd/devlocal
    if ($LASTEXITCODE -ne 0) { throw '本地 generation 服务退出' }
  } finally {
    Pop-Location
  }
  return
}

function Assert-Tool([string]$name, [string]$hint) {
  if (-not (Get-Command $name -ErrorAction SilentlyContinue)) { throw "未找到 $name。$hint" }
}

# --- 1. 交叉编译两个 arm64 bootstrap ---
Assert-Tool 'go' 'go build 需要 Go 工具链(https://go.dev/dl/)'
Assert-Tool 'python' '打 zip 需要 python'
Write-Host "== 交叉编译 GOOS=linux GOARCH=arm64 CGO_ENABLED=0" -ForegroundColor Cyan
New-Item -ItemType Directory -Force $distDir | Out-Null
Push-Location $generationDir
try {
  $env:CGO_ENABLED = '0'; $env:GOOS = 'linux'; $env:GOARCH = 'arm64'
  & go build -trimpath -ldflags '-s -w' -o dist/generationapi-bootstrap ./cmd/generationapi
  if ($LASTEXITCODE -ne 0) { throw 'go build generationapi 失败' }
  & go build -trimpath -ldflags '-s -w' -o dist/generationworker-bootstrap ./cmd/generationworker
  if ($LASTEXITCODE -ne 0) { throw 'go build generationworker 失败' }

  # --- 2. 打包两个 zip(各仅含 bootstrap,强制 0755)---
  Write-Host "== 打包 dist/generationapi.zip 与 dist/generationworker.zip(bootstrap 0755)" -ForegroundColor Cyan
  $py = @'
import zipfile
for source, target in (
    ('dist/generationapi-bootstrap', 'dist/generationapi.zip'),
    ('dist/generationworker-bootstrap', 'dist/generationworker.zip'),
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

$apiZip = Get-Item (Join-Path $distDir 'generationapi.zip')
$workerZip = Get-Item (Join-Path $distDir 'generationworker.zip')
Write-Host ("== 产物: generationapi.zip {0:N0}B, generationworker.zip {1:N0}B" -f $apiZip.Length, $workerZip.Length) -ForegroundColor Green

if ($BuildOnly) {
  Write-Host "BuildOnly:未部署。" -ForegroundColor Yellow
  return
}

Assert-Tool 'aws' 'aws cli 缺失(choco install awscli)'
$awsBase = @('--region', $Region)
if ($Profile) { $awsBase += @('--profile', $Profile) }

# 打印前按 Key 字节过滤,避免 sam/CFN 回显把凭据带进会话日志。
$script:RedactKeys = @()
function Write-Safe([string]$line) {
  foreach ($k in $script:RedactKeys) {
    if ($k -and $line.Contains($k)) { $line = $line.Replace($k, '***') }
  }
  Write-Host $line
}

if ($First) {
  Assert-Tool 'sam' 'sam cli 缺失(choco install awssamcli)'
  $env:PYTHONUTF8 = '1'   # 中文 Windows 下强制 sam(Python)以 UTF-8 读模板
  if (-not $GenerationAuthFunctionArn) {
    throw '缺少 -GenerationAuthFunctionArn;先跑 installer\billing_server\deploy.ps1 -First 建 fengshen-generation-auth'
  }
  if ($GenerationAuthFunctionArn -notmatch '^arn:[^:]+:lambda:[^:]+:[0-9]{12}:function:.+$') {
    throw "GenerationAuthFunctionArn 不是合法 Lambda ARN: $GenerationAuthFunctionArn"
  }
  foreach ($pair in @(@{ N = 'DeepSeek'; P = $DeepSeekKeyFile }, @{ N = 'MiniMax'; P = $MiniMaxKeyFile })) {
    if (-not $pair.P) { throw "缺少 -$($pair.N)KeyFile;Provider Key 只从文件读取,不进环境变量/config JSON" }
    if (-not (Test-Path -LiteralPath $pair.P -PathType Leaf)) { throw "Key 文件不存在: $($pair.P)" }
  }
  $deepSeekKey = ([IO.File]::ReadAllText($DeepSeekKeyFile)).Trim()
  $miniMaxKey = ([IO.File]::ReadAllText($MiniMaxKeyFile)).Trim()
  if (-not $deepSeekKey -or -not $miniMaxKey) { throw 'Key 文件内容为空' }
  $script:RedactKeys = @($deepSeekKey, $miniMaxKey)

  Write-Host "== sam deploy(建数据面:表/队列/私有桶/两个 Secret/两个 Lambda/Function URL)→ $Region" -ForegroundColor Cyan
  $samArgs = @(
    'deploy',
    '--template-file', $templatePath,
    '--stack-name', $StackName,
    '--capabilities', 'CAPABILITY_IAM',
    '--resolve-s3',
    '--no-confirm-changeset',
    '--no-fail-on-empty-changeset',
    '--parameter-overrides',
    "GenerationAuthFunctionArn=$GenerationAuthFunctionArn",
    "DeepSeekAPIKey=$deepSeekKey",
    "MiniMaxAPIKey=$miniMaxKey"
  ) + $awsBase
  $log = Join-Path $env:TEMP ("fengshen-generation-deploy-" + [guid]::NewGuid().ToString('N') + '.log')
  try {
    & sam @samArgs > $log 2>&1
    $code = $LASTEXITCODE
    foreach ($line in @(Get-Content -LiteralPath $log)) { Write-Safe $line }
  } finally {
    if (Test-Path -LiteralPath $log) { Remove-Item -LiteralPath $log -Force }
  }
  if ($code -ne 0) { throw "sam deploy 失败(EXIT=$code)" }

  # 部署后核验: settled_ttl 必须 ENABLED(终态任务靠它回收;漏配会无限堆积)
  $table = & aws cloudformation describe-stacks --stack-name $StackName @awsBase `
        --query "Stacks[0].Outputs[?OutputKey=='GenerationTableName'].OutputValue" --output text
  $ttl = & aws dynamodb describe-time-to-live --table-name $table @awsBase `
        --query 'TimeToLiveDescription.[AttributeName,TimeToLiveStatus]' --output text
  if ($ttl -notmatch 'ENABLED') { throw "generation 表 TTL 未生效(实际: $ttl)" }
  Write-Host "== TTL 核验通过: $ttl" -ForegroundColor Green

  $outputs = & aws cloudformation describe-stacks --stack-name $StackName @awsBase `
        --query 'Stacks[0].Outputs[].[OutputKey,OutputValue]' --output text
  Write-Host "== 数据面栈输出:" -ForegroundColor Green
  foreach ($line in @($outputs)) { Write-Safe $line }
  $apiUrl = & aws cloudformation describe-stacks --stack-name $StackName @awsBase `
        --query "Stacks[0].Outputs[?OutputKey=='GenerationApiUrl'].OutputValue" --output text
  $roleArn = & aws cloudformation describe-stacks --stack-name $StackName @awsBase `
        --query "Stacks[0].Outputs[?OutputKey=='GenerationApiRoleArn'].OutputValue" --output text
  $dsArn = & aws cloudformation describe-stacks --stack-name $StackName @awsBase `
        --query "Stacks[0].Outputs[?OutputKey=='DeepSeekSecretArn'].OutputValue" --output text
  $mmArn = & aws cloudformation describe-stacks --stack-name $StackName @awsBase `
        --query "Stacks[0].Outputs[?OutputKey=='MiniMaxSecretArn'].OutputValue" --output text
  Write-Host "== 下一步(必须做,否则 generation_auth 拒绝调用且 worker 读不到 Secret):" -ForegroundColor Yellow
  Write-Host "   installer\billing_server\deploy.ps1 -First -GenerationApiRoleArn $roleArn -DeepSeekSecretArn $dsArn -MiniMaxSecretArn $mmArn" -ForegroundColor Yellow
  Write-Host "   用户版 generation 入口(FENGSHEN_GENERATION_URL / 客户端默认端点): $apiUrl" -ForegroundColor Yellow
} else {
  $targets = @(
    @{ Name = $ApiFunctionName; Zip = $apiZip },
    @{ Name = $WorkerFunctionName; Zip = $workerZip }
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