# card_server 部署(香港 ap-east-1,一键)

card_server 是 AWS Lambda(provided.al2023 + 单 `bootstrap` 二进制),不走 Inno 安装包。本目录提供 Windows 一键部署脚本 `deploy.ps1`,目标区 **香港 ap-east-1(全球账号)**,采用**最省成本**架构:

- **Lambda Function URL**(公网 HTTPS,AuthType NONE,应用层自行鉴权;无 API Gateway、无阶段前缀)
- **arm64 / Graviton**(比 x86 便宜约 20%)
- **DynamoDB 按需计费**(PAY_PER_REQUEST;三表均开 PITR 时间点恢复,卡密表带 TTL 自动回收失效卡密;审计表 IAM 层只追加不可改)
- **zip 直传**(不走容器镜像)

## 前置

- 已装 `aws` / `sam` / `go` / `python`(aws、sam 可 `choco install awscli awssamcli`)。
- **全球账号凭证**配到 `default`(或部署时 `-Profile <名字>`);中国区(aws-cn)账号无 Lambda Function URL,请用全球账号。
  - 校验:`aws sts get-caller-identity` 的 Arn 应为 `arn:aws:...`(非 `arn:aws-cn:...`)。

## 机密(私有仓管理)

`AdminRootPassword`(root 初始密码)、`SessionKey`(会话令牌 HMAC 签名密钥)与 `MasterKey`(param_key 信封加密主密钥)放在本目录 **`deploy.env`**(按仓库所有者决定纳入本**私有**仓库版本控制),或环境变量 `ADMIN_ROOT_PASSWORD` / `SESSION_KEY` / `MASTER_KEY`。读取优先级:环境变量 > `deploy.env` > `-First` 时交互输入(`SESSION_KEY` 缺失则自动生成 32 字节 base64 并提示存回)。

> ⚠️ **MasterKey 必须离线备份且保持稳定**:它加密库里所有 `param_key_enc`,丢失或改动会导致已激活机器取不到参数,且无法安全轮换。**SessionKey 泄露=可伪造会话**,轮换会使全部在线会话失效。**本仓库须保持私有;deploy.env 是机密文件,切勿让仓库转为公开。**

`deploy.env` 格式:
```
ADMIN_ROOT_PASSWORD=<至少8位>
SESSION_KEY=<32字节原文 或 base64(32字节)>
MASTER_KEY=<32字节原文 或 base64(32字节)>
```

## 用法

```powershell
# 首次:建三表(卡密/审计/管理员账户)+ 函数 + IAM 角色 + Function URL(会读机密);
#      部署后自动核验卡密表 TTL 已启用,未启用直接报错
powershell -File installer\card_server\deploy.ps1 -First

# 之后:仅更新代码(最快,不动机密/表;函数不存在会提示先 -First)
powershell -File installer\card_server\deploy.ps1

# 只编译打包自检,不碰云
powershell -File installer\card_server\deploy.ps1 -BuildOnly
```

常用参数:`-Region`(默认 ap-east-1)、`-Profile`(默认 default)、`-StackName` / `-FunctionName`(默认 fengshen-cardkey)、`-AdminWebOrigin`(CORS 源,默认 `*`)。

首次成功后脚本会打印 **Function URL 入口(FunctionUrl)**。管理端登录页只需 **用户名 + 密码**(服务地址由环境变量/默认决定,不再手填);`root` 由部署期 `AdminRootPassword` 幂等种入。
首次流程:用 `root` + 初始密码登录 → 在「账号管理」创建 `admin` 账号 → 各管理员用 `admin` 账号登录管业务(root 只管账号,admin 只管业务)。首次登录后请尽快改 root 密码。

## 说明

- 打包会强制 `bootstrap` 为 `0755`:Windows 默认打的 zip 不带 Unix 可执行位,Lambda 会 `Permission denied`,脚本已修正。
- 模板 `src/card_server/deploy/template.yaml` 的 `CodeUri` 指向 `../dist/function.zip`(仅含 bootstrap,包最小)。
- 首次用 `--resolve-s3` 让 SAM 自动建制品桶;`--no-confirm-changeset` 实现免交互(会创建 IAM 角色)。
- 类 Unix 环境另有 `src/card_server/deploy/deploy.sh`(语义相同:默认 ap-east-1,--first 走 sam deploy 并核验 TTL);Windows 日常部署以本目录 `deploy.ps1` 为准。
