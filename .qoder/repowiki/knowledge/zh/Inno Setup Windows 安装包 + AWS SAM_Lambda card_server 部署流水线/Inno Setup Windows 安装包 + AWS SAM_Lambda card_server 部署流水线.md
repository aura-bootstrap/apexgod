---
kind: build_system
name: Inno Setup Windows 安装包 + AWS SAM/Lambda card_server 部署流水线
category: build_system
scope:
    - '**'
source_files:
    - installer/admin_client/setup.iss
    - installer/admin_client/make.ps1
    - installer/user_client/make.ps1
    - installer/dev_client/make.ps1
    - installer/card_server/deploy.ps1
    - installer/card_server/ssm_seed.ps1
    - src/card_server/deploy/deploy.sh
    - src/card_server/deploy/template.yaml
    - src/card_server/go.mod
---

## 1. 构建/打包系统总览

本项目采用**多语言、多产物**的构建方式：
- **Windows 桌面客户端**（管理端 admin_client、用户版 user_client、内部版 dev_client）统一使用 **Inno Setup 6** 生成 `.exe` 安装包，由 `installer/<product>/make.ps1` 调用 ISCC 编译。
- **card_server**（Go 后端）以 **AWS Lambda provided.al2023 / arm64** 形式部署，通过 `deploy.sh`（类 Unix）与 `installer/card_server/deploy.ps1`（Windows）完成交叉编译、zip 打包、SAM 首次部署与日常代码更新。
- 仓库未包含 CI/CD 配置文件（无 GitHub Actions、Jenkinsfile 等），构建脚本以本地可执行 PowerShell/Bash 脚本形式存在。

## 2. 关键文件与职责

| 文件 | 作用 |
|---|---|
| `installer/admin_client/setup.iss` | Inno Setup 安装脚本：定义 AppId、版本、源目录 `release\admin_client\windows\*`、输出路径 `installer\admin_client\output\峰神授权码管理端-Setup-{version}.exe`、桌面快捷方式、最小权限安装 |
| `installer/admin_client/make.ps1` | 查找 `ISCC.exe`（优先硬编码路径 `W:\localhost\tools\InnoSetup6\ISCC.exe`，其次 PATH），编译 setup.iss |
| `installer/user_client/make.ps1` | 同 admin_client，但额外在打包前清理 `release\user_client` 下的运行时残留（`app.lock`、`config.json`、`*.db*`、`logs`、`workspace`、`output`），防止把运行态数据打入安装包 |
| `installer/dev_client/make.ps1` | 内部版开发客户端的 Inno 构建脚本 |
| `src/card_server/deploy/deploy.sh` | Linux/macOS 侧的一键部署脚本：`CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w'` → Python 打 `dist/function.zip`（仅含 bootstrap）→ `sam deploy --first` 或 `aws lambda update-function-code` |
| `installer/card_server/deploy.ps1` | Windows 侧等价脚本：参数 `-First` / `-BuildOnly` / `-Region` / `-Profile` / `-StackName fengshen-cardkey` / `-FunctionName fengshen-cardkey`；同样交叉编译、Python 写 zip 并设置外部属性 `0o100755 << 16`（确保 Lambda 可执行位） |
| `installer/card_server/ssm_seed.ps1` | 一次性工具：将三项机密写入 AWS SSM Parameter Store（SecureString，默认前缀 `/fengshen-cardkey`），取值优先级：环境变量 > `deploy.env` > 交互输入 |
| `src/card_server/deploy/template.yaml` | AWS SAM 模板：定义 DynamoDB 三表（`dynamo_fengshen_cardkey`、`dynamo_fengshen_cardkey_audit`、`dynamo_admin_user`，均 PAY_PER_REQUEST + PITR）、Lambda Function（`provided.al2023`、`arm64`、Handler=`bootstrap`、内存 256MB、超时 10s）、Function URL（AuthType NONE，CORS AllowOrigins=`AdminWebOrigin`）、IAM 策略（DynamoDB CRUD + TransactWriteAllTables + AuditAppendOnly） |
| `src/card_server/go.mod` | Go module `fengshen-slicer/cardserver`，依赖 `aws-lambda-go`、`aws-sdk-go-v2`（DynamoDB） |

## 3. 架构与约定

### 3.1 Windows 安装包构建流程
```
release/<product>/windows/*  ← 预先由 Flutter/Go 构建产物组装到此处
    ↓
installer/<product>/setup.iss  ← Inno Setup 脚本读取 SourceDir=..\.. (仓根)
    ↓
make.ps1 调用 ISCC.exe
    ↓
installer/<product>\output\<产品名>-Setup-<版本号>.exe
```
- 每个客户端独立 `AppId`，允许管理端与用户版并存安装。
- 管理端安装到 `{localappdata}\Programs\FengshenCardAdmin`，权限 `PrivilegesRequired=lowest`。
- 版本信息集中在 `setup.iss` 的 `#define MyAppVersion`，当前为 `1.1.0`。

### 3.2 card_server 部署流程
```
源码 ./cmd/cardserver
    ↓
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags '-s -w'
    ↓
Python zipfile 写入 dist/bootstrap，external_attr=0755
    ↓
dist/function.zip（仅含 bootstrap）
    ↓
首次: sam deploy --template deploy/template.yaml --stack-name fengshen-cardkey
日常: aws lambda update-function-code --function-name fengshen-cardkey --zip-file fileb://dist/function.zip --publish
```
- 区域固定默认 `ap-east-1`（香港），可通过 `-Region` 覆盖。
- 首次部署自动校验 DynamoDB TTL 状态必须为 `ENABLED`，否则报错退出。
- 日常更新先 `get-function` 探测函数是否存在，不存在则提示先跑 `-First`。

### 3.3 机密管理约定
- 三个参数：`admin-root-password`、`session-key`、`master-key`，存放于 SSM SecureString，默认前缀 `/fengshen-cardkey`。
- 读取优先级：**环境变量** > **SSM SecureString** > **交互式输入**（首次时）。
- `SESSION_KEY` 缺失时自动生成 32 字节 base64 并写回 SSM；轮换会导致全部会话失效。
- `ADMIN_ROOT_PASSWORD` 至少 8 位；`SESSION_KEY`/`MASTER_KEY` 必须为 32 字节原文或 base64(32 字节)。
- `deploy.env` 作为历史遗留兼容，新流程应删除该文件。

### 3.4 产物与暂存区约定
- `release/` 是各客户端发布包的**组装暂存区**，不在 git 中提交（见 `.gitignore`）。
- `src/card_server/dist/` 是 Lambda 构建产物暂存区（`bootstrap`、`function.zip`）。
- `warehouse/` 存放已发布的 `.exe` 安装包版本归档。

## 4. 约束与规则

- **Inno Setup 6 必需**：`make.ps1` 找不到 `ISCC.exe` 会直接抛错终止。
- **Windows 客户端构建前必须清理运行时残留**：`user_client/make.ps1` 显式删除 `app.lock`、`config.json`、`ui_settings.json`、`cardkey.json`、`license.json`、`*.db*`、`logs/`、`workspace/`、`output/`，避免污染安装包。
- **Lambda 二进制必须可执行**：Python zip 写入时强制 `zi.external_attr = 0o100755 << 16`，否则 Lambda 报 Permission denied。
- **DynamoDB TTL 必须启用**：首次部署后脚本用 `describe-time-to-live` 校验，未 ENABLED 即失败。
- **跨平台构建隔离**：Windows 用 `deploy.ps1`，类 Unix 用 `deploy.sh`，两者逻辑一致但实现不同。
- **SAM 模板最小化 IAM**：仅授予三张表的 CRUD + 审计表追加权限 + 跨表 `TransactWriteItems`，不引入 API Gateway，通过 Lambda Function URL 暴露 HTTPS。
- **Go 构建禁用 CGO**：`CGO_ENABLED=0` 确保产出静态二进制，适配 Lambda 环境。
- **版本编号**：客户端安装包版本来自 `setup.iss` 中的 `MyAppVersion`；服务端无集中版本号，通过 Lambda `LastModified` 标识。

## 5. 适用性说明

本仓库属于典型的“多产物桌面应用 + 云函数后端”项目，构建系统围绕 Inno Setup 与 AWS SAM/Lambda 两条主线组织，没有统一的 Makefile 或 CI 编排，所有构建/部署入口均为独立的 PowerShell/Bash 脚本。