---
kind: error_handling
name: card_server 统一错误码与响应封装体系
category: error_handling
scope:
    - '**'
source_files:
    - src/card_server/internal/core/types.go
    - src/card_server/internal/core/handler.go
    - src/card_server/internal/core/admin.go
    - src/card_server/internal/core/ratelimit.go
    - src/card_server/cmd/cardserver/main.go
    - src/card_server/internal/core/crypto.go
    - src/card_server/internal/core/machine.go
    - src/card_server/internal/core/replay.go
---

## 1. 采用的系统/方法

仓库的 Go 服务端（`src/card_server/internal/core`）采用**自定义结构化错误码 + 统一响应体**的错误处理方案，而非依赖第三方错误库。核心思路：
- 所有业务错误通过 `codedError`（私有类型，含 `code`、`msg` 字段）向上返回；
- 顶层 handler (`HandleRequest` / `handleAdmin`) 将 `error` 统一转换为 `Resp{OK, Code, Message}`；
- Lambda 入口 `cmd/cardserver/main.go` 再将 `Resp.Code` 映射为 HTTP 状态码（如 `CodeUnauthorized → 401`、`CodeRateLimited → 429`、`CodeServerBusy → 503`），其余默认 403。

客户端侧（Flutter admin_client / dev_client / user_client）使用 Dart 的 `Future` + `try/catch` 调用后端 API，根据 `Resp.OK` 与 `Resp.Code` 分支处理，无统一的 Dart 错误类型定义。

## 2. 关键文件与包

| 文件 | 职责 |
|---|---|
| `src/card_server/internal/core/types.go` | 定义 `Envelope`、`Auth`、`Resp`、`ParamPack` 等统一请求/响应结构，以及全部错误码常量（`CARD_NOT_FOUND`、`REPLAY`、`RATE_LIMITED`、`CONFLICT` 等）和 `codedError` 类型 |
| `src/card_server/internal/core/handler.go` | 信封解析 → action 路由 → 限频/防重放 → 业务分发；集中实现 `toResp`、`errResp`、`rateLimitedResp` 三个错误→响应转换函数 |
| `src/card_server/internal/core/admin.go` | `/admin/*` 管理端路由，复用同一套错误码与限频/爆破锁机制 |
| `src/card_server/internal/core/ratelimit.go` | 基于 DynamoDB 的固定窗口限频与连续失败锁，失败时回退为 `SERVER_BUSY` |
| `src/card_server/cmd/cardserver/main.go` | Lambda Function URL 入口，负责把 `Resp.Code` 转为 HTTP 状态码 |
| `src/card_server/internal/core/crypto.go` | 底层加密参数校验错误（`IV 非法`、`密文非法`、`tag 非法`、`参数包校验失败`）直接 `errors.New` 返回，由上层 `toResp` 兜底 |
| `src/card_server/internal/core/machine.go`、`audit.go`、`replay.go` | 机器码/审计/防重放路径中用 `errors.As` 识别 DynamoDB 条件冲突异常并降级为 `SERVER_BUSY` |

## 3. 架构与约定

### 3.1 错误码清单与语义
`types.go` 集中声明全部业务错误码：
- 授权码状态类：`CARD_NOT_FOUND`、`CARD_BANNED`、`CARD_BOUND_OTHER`、`CARD_EXPIRED`
- 安全类：`REPLAY`（nonce 重复）、`TS_SKEW`（时间戳漂移）、`UNAUTHORIZED`、`FORBIDDEN`
- 限流类：`RATE_LIMITED`
- 数据类：`TASK_INFO_INVALID`、`PROJECT_UNKNOWN`、`CONFLICT`（乐观锁版本冲突）、`NO_PARAMS`
- 通用类：`BAD_REQUEST`、`SERVER_BUSY`

### 3.2 错误传播链
```
业务层 return codedError(...) / fmt.Errorf(...)
  → handler.toResp(err) 识别 *codedError → 取 code/msg
  → errResp(code, msg) 构造 Resp{OK:false, Code, Message}
  → Lambda 入口 statusOf(code) 映射 HTTP 状态码
```
非 `*codedError` 的未知错误会被记录日志并降级为 `CodeServerBusy`，避免内部细节泄露给客户端。

### 3.3 限频/防爆破的 fail-closed 策略
在 `handler.go` 与 `admin.go` 中，DynamoDB 抖动导致的限频/锁查询失败一律返回 `SERVER_BUSY`，注释明确“宁可拒绝也不静默放行”。激活失败超过阈值后通过 `FailLock` 锁定 IP 30 分钟，并在响应消息中追加 `(连续失败过多,已锁定 30 分钟)`。

### 3.4 项目号白名单校验
所有 `/admin/*` 及信封中的 `project` 必须通过 `getStrategy(project)` 注册表校验，未注册的项目号返回 `PROJECT_UNKNOWN`，防止攻击者利用保留前缀（如 `rl`、`__admin__`）操纵限频行或读取敏感数据。

### 3.5 客户端侧
Flutter 客户端（`src/admin_client/lib/api.dart`、`src/dev_client/backend/frontend/lib/engine_client.dart`、`src/user_client/backend/frontend/lib/engine_client.dart`）按 `Resp.OK` 分支：成功走业务逻辑，失败弹出 Toast 提示 `Resp.Message`，不抛出 Dart 异常到 UI 层。

## 4. 约定与约束

- **禁止向客户端暴露堆栈/内部错误**：`toResp` 对非 `*codedError` 错误仅记录日志并返回 `SERVER_BUSY`（`handler.go:213-214`）。
- **错误码必须来自 `types.go` 常量**：所有 `errResp` 调用均引用预定义常量，新增错误需先在常量区声明。
- **DynamoDB 条件冲突统一降级**：`ratelimit.go`、`machine.go`、`replay.go`、`cardkey.go` 中通过 `errors.As` 匹配 `ConditionalCheckFailedException` / `TransactionCanceledException`，统一视为 `SERVER_BUSY`，体现“存储抖动不改变业务结果”的容错原则。
- **HTTP 状态码映射集中化**：`statusOf` 是唯一的错误码→HTTP 状态映射点，新增错误码需在此补充分支。
- **管理端登录/操作强制带 actor**：所有写操作通过 `actor` 写入审计表，错误响应中不携带敏感信息（授权码/机器码经 `MaskCard`/`MaskMachine` 脱敏）。
- **无 panic/recover 模式**：Go 代码未发现 `panic()` 调用；错误一律以返回值形式上抛，符合 Go 常规实践。
- **客户端 Flutter 侧无全局错误拦截器**：各页面自行 try/catch 并显示 Toast，未定义统一的 Dart 错误类型或拦截中间件。