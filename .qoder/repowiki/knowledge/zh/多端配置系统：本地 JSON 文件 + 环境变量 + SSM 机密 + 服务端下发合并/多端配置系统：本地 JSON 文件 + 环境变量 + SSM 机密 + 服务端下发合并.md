---
kind: configuration_system
name: 多端配置系统：本地 JSON 文件 + 环境变量 + SSM 机密 + 服务端下发合并
category: configuration_system
scope:
    - '**'
source_files:
    - src/dev_client/backend/internal/config/config.go
    - src/user_client/backend/internal/config/config.go
    - src/card_server/internal/core/server.go
    - src/card_server/cmd/cardserver/main.go
    - src/card_server/internal/core/params.go
    - installer/card_server/deploy.ps1
    - installer/card_server/ssm_seed.ps1
    - installer/card_server/deploy.env
    - src/admin_client/lib/server_url.dart
    - src/dev_client/backend/cmd/fengshen-engine/main.go
---

## 1. 整体方案

仓库包含三类运行实体，各自采用不同的配置来源与加载策略：

- **客户端引擎（dev_client / user_client 的 `fengshen-engine`）**：以 exe 同目录下的 `config.json` 为持久化配置源，通过 `internal/config` 包加载、校验、保存；用户版额外支持授权码服务端下发的核心参数在运行时内存合并。
- **card_server（AWS Lambda）**：无配置文件，全部依赖环境变量注入（`MASTER_KEY`、`SESSION_KEY`、`ADMIN_ROOT_PASSWORD`、`TABLE_*`、`DDB_ENDPOINT`、`AWS_REGION`），由 `core.NewServerFromEnv` 集中读取。
- **Flutter 管理端/用户端**：桌面/移动构建通过运行时环境变量 `CARDKEY_URL` 指定 card_server 地址，Web 构建忽略该变量。

## 2. 关键文件与职责

| 路径 | 职责 |
|---|---|
| `src/dev_client/backend/internal/config/config.go` | 内部版引擎配置结构、默认值、JSON 加载/合并/保存、字段校验、模板渲染 |
| `src/user_client/backend/internal/config/config.go` | 用户版引擎配置结构，增加 `CoreProfile`（服务端下发秘方）、`LocalOverrideSections`（本地界面接管节）、`MergeCore` 合并策略、`StripCoreJSON`/`StripCoreSections` 迁移剥离 |
| `src/card_server/internal/core/server.go` | Lambda 服务初始化：从 `os.Getenv` 读密钥、表名、DynamoDB endpoint，构造 `Server` |
| `src/card_server/cmd/cardserver/main.go` | Lambda 入口，调用 `NewServerFromEnv` 并启动 Function URL 处理器 |
| `src/card_server/internal/core/params.go` | 项目参数库（DynamoDB 中 `project#__params__` 行）的读写，版本自增 + 乐观锁 |
| `installer/card_server/deploy.ps1` | SAM 部署脚本：交叉编译 bootstrap、打包 function.zip、首次建栈或日常更新代码 |
| `installer/card_server/ssm_seed.ps1` | 将 `deploy.env` 中的三项机密写入 AWS SSM Parameter Store（SecureString） |
| `installer/card_server/deploy.env` | 示例机密占位（注释说明用途），部署期可被环境变量或 SSM 覆盖 |
| `src/admin_client/lib/server_url.dart` | Flutter 侧按平台导出 IO/Web 实现，调试时读 `CARDKEY_URL` 环境变量 |
| `src/dev_client/backend/cmd/fengshen-engine/main.go` | 引擎主程序：定位 `config.json`、启动 HTTP API、headless 模式、ffmpeg 就绪流水线 |

## 3. 架构与设计约定

### 3.1 本地配置（`config.json`）
- 位置：与 `fengshen-engine.exe` 同目录。
- 加载流程：`Default()` 提供出厂默认 → `store.LoadJSON` 读取磁盘 → 经 `mergeJSON`（先 marshal base → unmarshal map → 递归 mergeMap 覆盖 → remarshal）完成缺字段补全 → `Validate()` 做字段级校验（正则合法性、区间范围、概率 0~1、必填项等）→ 返回。
- 保存：`Save(path)` 写回同一文件。
- 迁移：启动时执行 `migrateOutNamePrefix` 剥除旧模板中的 `{prefix}` 占位；用户版还执行 `StripCoreSections` 剥离不应落盘的服务端托管核心段。

### 3.2 服务端下发与本地覆盖（用户版特有）
- 三组“秘方”（`concat`/`clip`/`params`）不落盘、不进任务快照，仅 `verify-task` 后内存合并。
- `LocalOverrideSections = {"colors": true, "texts": true}` 声明可由本地界面接管的节；这些节在 `MergeCore` 中以本地值为准覆盖远端下发。
- 非秘方节（`encode`/`colors`/`texts`）：若本地关闭则用远端下发覆盖；下发为零值时保留本地值以防升级窗口期空配置。
- 任务结束后调用 `ZeroizeCore` 尽力清零内存中的秘方。

### 3.3 环境变量与机密（card_server）
- 所有敏感项通过环境变量注入：`MASTER_KEY`（信封加密主密钥）、`SESSION_KEY`（会话 HMAC 密钥）、`ADMIN_ROOT_PASSWORD`（root 初始密码）、`TABLE_CARDS/AUDIT/USERS`、`DDB_ENDPOINT`（非空时走 DynamoDB Local 假凭据）、`AWS_REGION`。
- 部署期机密优先级：环境变量 > 同区 SSM SecureString（默认前缀 `/fengshen-cardkey`）> `-First` 交互输入。
- `deploy.ps1` 在首次部署时自动生成 `SESSION_KEY` 并写回 SSM；后续日常更新只 `update-function-code`，不碰机密。
- `ssm_seed.ps1` 提供一次性迁入/轮换工具，写入后读回核验。

### 3.4 项目参数库（DynamoDB）
- 每个项目一个行 `pk = project + "#__params__"`，含 `version`（自增）和 `payload`（明文 JSON）。
- `PutParams` 使用条件写（`attribute_not_exists` 或 `version = :oldv`）实现乐观锁并发控制，失败返回 `CodeConflict`。
- 管理端 PUT 参数后，客户端通过 `verify-task` 拉取并在本地 `MergeCore`。

### 3.5 Flutter 客户端地址
- 桌面/移动调试构建读取运行时环境变量 `CARDKEY_URL`；发布构建忽略该变量防止劫持。
- Web 构建无法读取进程环境变量，需通过其他方式配置。

## 4. 约束与规则

- **配置缺失行为**：`config.json` 不存在或解析失败时回退 `Default()` 并报错，但不崩溃、不覆盖原文件。
- **秘方不可落盘**：用户版中 `concat`/`clip`/`params` 不得出现在 `config.json` 中；启动迁移会主动剥离残留。
- **密钥长度校验**：`SESSION_KEY` 与 `MASTER_KEY` 必须为 32 字节原文或 base64(32 字节)，部署脚本严格校验，否则抛错。
- **root 密码长度**：`ADMIN_ROOT_PASSWORD` 至少 8 位，部署时强制检查。
- **并发安全**：参数库写入使用 DynamoDB 条件表达式 + TransactWriteItems 保证版本一致性；冲突时返回明确错误码。
- **TTL 要求**：授权码表 `dynamo_fengshen_cardkey` 的 TTL 必须启用，部署脚本部署后自动校验。
- **Lambda 二进制权限**：打包时必须设置 `bootstrap` 文件属性为 `0755`，否则 Lambda 报 Permission denied。
- **前端同步**：`LocalOverrideSections` 与前端 `lib/models.dart` 的 `kEnabledConfigNavIds` 保持一致，新增本地接管节需两端同步。
- **日志脱敏**：SSE 事件中心对 debug 级别日志在非 internal flavor 下丢弃，避免泄露调试信息。