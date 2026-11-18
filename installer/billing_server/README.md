# billing_server 部署(香港 ap-east-1,一键)

billing_server 是 AWS Lambda(provided.al2023 + 单 `bootstrap` 二进制),不走 Inno 安装包。本目录提供 Windows 一键部署脚本 `deploy.ps1`,目标区 **香港 ap-east-1(全球账号)**,采用**最省成本**架构:

- **Lambda Function URL**(公网 HTTPS,AuthType NONE,应用层自行鉴权;无 API Gateway、无阶段前缀)
- **arm64 / Graviton**(比 x86 便宜约 20%)
- **DynamoDB 按需计费**(PAY_PER_REQUEST;三表均开 PITR 时间点恢复,授权码表带 TTL 自动回收失效授权码;审计表 IAM 层只追加不可改)
- **zip 直传**(不走容器镜像)

## 前置

- 已装 `aws` / `sam` / `go` / `python`(aws、sam 可 `choco install awscli awssamcli`)。
- **全球账号凭证**配到 `default`(或部署时 `-Profile <名字>`);中国区(aws-cn)账号无 Lambda Function URL,请用全球账号。
  - 校验:`aws sts get-caller-identity` 的 Arn 应为 `arn:aws:...`(非 `arn:aws-cn:...`)。

## 机密(内嵌在代码配置里)

`rootPassword`(root 初始密码)、`sessionKey`(会话令牌 HMAC 签名密钥)与 `masterKey`(param_key 信封加密主密钥)**不再走环境变量或 SSM**,而是内嵌在运行环境 profile 里(仓库 private):

```
src/billing_server/internal/runtime/config/runtime/prod/secrets.yaml   # 线上真值
src/billing_server/internal/runtime/config/runtime/test/secrets.yaml   # 本地固定值
```

由 `FENGSHEN_SLICER_RUNTIME` 选中哪一份就用哪一份;Lambda 函数环境变量只剩 `FENGSHEN_SLICER_RUNTIME=prod`,SAM 模板已无机密 Parameter。

- **prod 拒绝一切 `FENGSHEN_SLICER_*` 覆盖键**(改端点/表名/密钥都会让线上流量或解密能力改道)。
- **test 可用覆盖键沿用沙盒既有密钥**:`FENGSHEN_SLICER_SECRETS_MASTERKEY` / `_SESSIONKEY` / `_ROOTPASSWORD`。沙盒若已用随机密钥落过库,重启必须沿用原值,否则存量卡的 `param_key_enc` 解不开。
- 轮换 = 改对应 `secrets.yaml` 后重新部署,后果见下方警告。

> ⚠️ **masterKey 必须保持稳定**:它加密库里所有 `param_key_enc`,改动会导致已激活机器取不到参数(verify-task 返回 SERVER_BUSY),等于全体用户重新激活。**sessionKey 泄露=可伪造会话**,轮换会使全部在线会话失效。**rootPassword 只在 root 行不存在时种入**(EnsureRoot 幂等),改它不影响已有 root 口令;恢复 root = 删账户表 `root` 行后重部署。

部署凭证 IAM 需求:不再需要 `ssm:GetParameter` / `ssm:PutParameter`。历史 SSM 参数 `/fengshen-cardkey/*` 与本目录遗留 `deploy.env` 都已无人读取,可另行清理。

## 用法

```powershell
# 首次:建 redimo 单表 + 函数 + IAM 角色 + Function URL(机密已内嵌,免交互输入);
#      部署后自动核验 redimo 表 TTL 已启用,未启用直接报错
powershell -File installer\billing_server\deploy.ps1 -First

# 之后:仅更新代码(最快,不动表;函数不存在会提示先 -First)
powershell -File installer\billing_server\deploy.ps1

# 只编译打包自检,不碰云
powershell -File installer\billing_server\deploy.ps1 -BuildOnly
```

常用参数:`-Region`(默认 ap-east-1)、`-Profile`(默认 default)、`-StackName` / `-FunctionName`(默认 fengshen-cardkey)、`-AdminWebOrigin`(CORS 源,默认 `*`)。

首次成功后脚本会打印 **Function URL 入口(FunctionUrl)**。管理端登录页只需 **用户名 + 密码**(服务地址由环境变量/默认决定,不再手填);`root` 由 profile 的 `secrets.rootPassword` 幂等种入。
首次流程:用 `root` + 初始密码登录 → 在「账号管理」创建 `admin` 账号 → 各管理员用 `admin` 账号登录管业务(root 只管账号,admin 只管业务)。首次登录后请尽快改 root 密码。

## 说明

- 打包会强制 `bootstrap` 为 `0755`:Windows 默认打的 zip 不带 Unix 可执行位,Lambda 会 `Permission denied`,脚本已修正。
- 模板 `src/billing_server/deploy/template.yaml` 的 `CodeUri` 指向 `../dist/function.zip`(仅含 bootstrap,包最小)。
- 首次用 `--resolve-s3` 让 SAM 自动建制品桶;`--no-confirm-changeset` 实现免交互(会创建 IAM 角色)。
- 类 Unix 环境另有 `src/billing_server/deploy/deploy.sh`(语义相同:默认 ap-east-1,--first 走 sam deploy 并核验 TTL);Windows 日常部署以本目录 `deploy.ps1` 为准。
