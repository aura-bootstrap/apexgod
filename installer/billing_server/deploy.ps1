<#
.SYNOPSIS
  billing_server 一键部署到 AWS 香港(ap-east-1,全球账号),仅 Lambda + DynamoDB:
  Lambda provided.al2023 / arm64 + Lambda Function URL(公网 HTTPS,无 API Gateway)+ DynamoDB 单表 redimo(PROVISIONED 25/25)+ zip 直传。

.DESCRIPTION
  流程:交叉编译 billingserver 静态二进制(linux/arm64)→ 打成只含 bootstrap
        的 function.zip(强制 0755 可执行位,否则 Lambda 报 Permission denied)→ 部署。
    -First     首次:sam deploy 建 redimo 单表 + 函数 + IAM 角色 + Function URL(机密已内嵌,免交互)
    -PreviewChangeset 与 -First 同用:只创建 changeset 不执行,动线上前先审阅差异
    (默认)     日常:aws lambda update-function-code 换函数代码,最快,不动表
    -BuildOnly 只编译打包自检,不碰云资源

  三密钥(rootPassword/sessionKey/masterKey)内嵌在 src\billing_server\internal\runtime\config\
  runtime\<环境>\secrets.yaml(仓库 private),由 FENGSHEN_SLICER_RUNTIME 选中;部署期不读环境变量、
  不读 SSM、模板也没有机密 Parameter。轮换=改该文件后重新部署(后果见 README)。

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
  [string]$AdminWebOrigin = '*'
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
  # 选库只认 FENGSHEN_SLICER_RUNTIME;端点/表名/三密钥默认取内嵌 test profile,
  # 换沙盒用 FENGSHEN_SLICER_DDB_ENDPOINT_URL / FENGSHEN_SLICER_DDB_TABLE 覆盖,
  # 沿用沙盒既有随机密钥用 FENGSHEN_SLICER_SECRETS_MASTERKEY / _SESSIONKEY / _ROOTPASSWORD。
  $env:FENGSHEN_SLICER_RUNTIME = 'test'
  if ([string]::IsNullOrWhiteSpace($env:CARDKEY_ADDR)) { $env:CARDKEY_ADDR = '127.0.0.1:18090' }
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

# --- 1. 交叉编译 arm64 bootstrap(billingserver 单函数)---
Assert-Tool 'go' 'go build 需要 Go 工具链(https://go.dev/dl/)'
Assert-Tool 'python' '打 zip 需要 python'
Write-Host "== 交叉编译 GOOS=linux GOARCH=arm64 CGO_ENABLED=0" -ForegroundColor Cyan
Push-Location $billingServerDir
try {
  $env:CGO_ENABLED = '0'; $env:GOOS = 'linux'; $env:GOARCH = 'arm64'
  & go build -trimpath -ldflags '-s -w' -o dist/bootstrap ./cmd/billingserver
  if ($LASTEXITCODE -ne 0) { throw 'go build billingserver 失败' }

  # --- 2. 打包 function.zip(仅含 bootstrap,强制 0755 可执行位)---
  Write-Host "== 打包 dist/function.zip(bootstrap 0755)" -ForegroundColor Cyan
  $py = @'
import zipfile
for source, target in (
    ('dist/bootstrap', 'dist/function.zip'),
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

  Write-Host "== sam deploy(建/更新 redimo 单表 + 函数 + IAM 角色 + Function URL)→ $Region" -ForegroundColor Cyan
  # 机密已内嵌在 prod profile,模板只剩 CORS 源一个参数。
  $overrides = @("AdminWebOrigin=$AdminWebOrigin")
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
  # 旧 samconfig.toml 里若还留着 AdminRootPassword/SessionKey/MasterKey 覆盖,模板已无这些 Parameter,
  # sam 会带上去被 CFN 拒;先删掉那几项再部署。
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
  Write-Host "   首次:用 root / prod profile 里的 secrets.rootPassword 登录 → 在「账号管理」建 admin 账号 → 各管理员用 admin 账号登录管业务。" -ForegroundColor Green
  Write-Host "   root 只管账号,不碰业务;admin 只管业务,不能开账号。" -ForegroundColor Green
} else {
  $targets = @(
    @{ Name = $FunctionName; Zip = $zip }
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
