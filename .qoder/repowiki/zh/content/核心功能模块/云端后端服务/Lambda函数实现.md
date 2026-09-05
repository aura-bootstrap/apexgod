# Lambda函数实现

<cite>
**本文引用的文件**
- [src/card_server/cmd/cardserver/main.go](file://src/card_server/cmd/cardserver/main.go)
- [src/card_server/internal/core/handler.go](file://src/card_server/internal/core/handler.go)
- [src/card_server/internal/core/types.go](file://src/card_server/internal/core/types.go)
- [src/card_server/internal/core/server.go](file://src/card_server/internal/core/server.go)
- [src/card_server/internal/core/admin.go](file://src/card_server/internal/core/admin.go)
- [src/card_server/internal/core/ratelimit.go](file://src/card_server/internal/core/ratelimit.go)
- [src/card_server/internal/core/replay.go](file://src/card_server/internal/core/replay.go)
- [src/card_server/deploy/template.yaml](file://src/card_server/deploy/template.yaml)
- [installer/card_server/deploy.ps1](file://installer/card_server/deploy.ps1)
- [installer/card_server/README.md](file://installer/card_server/README.md)
</cite>

## 目录
1. [简介](#简介)
2. [项目结构](#项目结构)
3. [核心组件](#核心组件)
4. [架构总览](#架构总览)
5. [详细组件分析](#详细组件分析)
6. [依赖关系分析](#依赖关系分析)
7. [性能与冷启动优化](#性能与冷启动优化)
8. [故障排查指南](#故障排查指南)
9. [结论](#结论)
10. [附录：环境变量与配置](#附录环境变量与配置)

## 简介
本仓库的 card_server 以 AWS Lambda（provided.al2023 + arm64）为载体，通过 Lambda Function URL v2 暴露公网 HTTPS 接口，不经过 API Gateway。请求体采用统一 JSON 信封，按 action 路由到激活、校验或参数下发等流程；管理端走 /admin/* 前缀，基于会话令牌鉴权并具备角色闸与限频保护。存储使用 DynamoDB（三表：授权码、审计、管理员账户），并通过 IAM 最小权限策略控制访问。部署由 SAM 模板与 PowerShell 脚本完成，支持首次建栈与日常仅更新代码。

## 项目结构
- 入口与运行时
  - cmd/cardserver/main.go：Lambda 入口，解析 Function URL v2 事件，调用 core 层处理并返回响应。
  - deploy/template.yaml：SAM 模板，定义 Lambda、DynamoDB 表、Function URL、CORS、IAM 策略与环境变量。
  - installer/card_server/deploy.ps1：构建、打包、部署脚本，负责交叉编译、zip 打包、首次/日常部署与密钥读取。
- 核心逻辑
  - internal/core：统一请求抽象、信封解析、路由、限频、防重放、管理 API、加密与类型定义。
- 其他
  - installer/card_server/README.md：部署说明、机密来源与优先级、注意事项。

```mermaid
graph TB
A["客户端/管理端"] --> B["Lambda Function URL<br/>HTTPS (v2)"]
B --> C["cardserver/main.go<br/>事件解析/路径提取/Base64解码"]
C --> D["core.Server.HandleRequest<br/>信封解析/路由/限频/防重放"]
D --> E["业务处理器<br/>activate/verify/verify-task"]
D --> F["管理API /admin/*<br/>登录/会话/角色闸/路由"]
E --> G["DynamoDB<br/>授权码/审计/管理员表"]
F --> G
```

**图表来源**
- [src/card_server/cmd/cardserver/main.go:1-116](file://src/card_server/cmd/cardserver/main.go#L1-L116)
- [src/card_server/internal/core/handler.go:1-220](file://src/card_server/internal/core/handler.go#L1-L220)
- [src/card_server/deploy/template.yaml:87-145](file://src/card_server/deploy/template.yaml#L87-L145)

**章节来源**
- [src/card_server/cmd/cardserver/main.go:1-116](file://src/card_server/cmd/cardserver/main.go#L1-L116)
- [src/card_server/deploy/template.yaml:1-145](file://src/card_server/deploy/template.yaml#L1-L145)
- [installer/card_server/deploy.ps1:1-175](file://installer/card_server/deploy.ps1#L1-L175)
- [installer/card_server/README.md:1-63](file://installer/card_server/README.md#L1-L63)

## 核心组件
- Lambda 入口与事件适配
  - 解析 Function URL v2 事件：Body 可能 Base64 编码，需先解码；Path 取自 RawPath，Query 取自 RawQueryString；Header 大小写不敏感读取 Authorization。
  - 将事件转换为内部 Request，并调用 Server.HandleRequest。
  - 将业务 Resp 映射为 HTTP 状态码并封装为 LambdaFunctionURLResponse。
- 统一请求与信封
  - Request：包含 Method、Path、Body、SourceIP、AuthHeader。
  - Envelope：project、action、task_info、auth（card_key、machine_hash、ts、nonce、degraded、vm_hint、proof）。
  - Resp：统一成功/失败结构，携带业务字段（param_key、expires_at、param_pack、param_version 等）。
- 服务器初始化与依赖注入
  - NewServerFromEnv：从环境变量加载表名、密钥、DynamoDB 客户端（支持本地 DDB Local）、时钟注入点。
  - 项目策略注册表通过 GetStrategyFunc 注入，避免循环依赖。
- 管理 API
  - /admin/*：登录换无状态会话令牌、角色闸、IP 限频/爆破锁、路由到账号/业务/参数/审计等操作。
- 限频与防重放
  - 固定窗口计数 Hit、连续失败锁 FailLock/LockedFor/ResetFail。
  - ts 偏差检查 CheckTS、nonce 条件写入 CheckNonce（TTL 覆盖整个时间窗）。
- 错误与状态码映射
  - statusOf：将业务错误码映射为 HTTP 状态码（如 UNAUTHORIZED→401、RATE_LIMITED→429 等）。

**章节来源**
- [src/card_server/cmd/cardserver/main.go:22-116](file://src/card_server/cmd/cardserver/main.go#L22-L116)
- [src/card_server/internal/core/handler.go:20-105](file://src/card_server/internal/core/handler.go#L20-L105)
- [src/card_server/internal/core/types.go:7-73](file://src/card_server/internal/core/types.go#L7-L73)
- [src/card_server/internal/core/server.go:13-79](file://src/card_server/internal/core/server.go#L13-L79)
- [src/card_server/internal/core/admin.go:10-15](file://src/card_server/internal/core/admin.go#L10-L15)
- [src/card_server/internal/core/ratelimit.go:13-147](file://src/card_server/internal/core/ratelimit.go#L13-L147)
- [src/card_server/internal/core/replay.go:12-63](file://src/card_server/internal/core/replay.go#L12-L63)

## 架构总览
系统采用“事件驱动 + 中间件式管线”的无服务器架构：
- 事件源：Lambda Function URL v2 事件。
- 入口层：事件解析、Base64 解码、路径/查询拼接、头读取。
- 网关层（核心管线）：信封解析 → 项目策略校验 → 授权码归一化 → action 白名单 → ts 窗 → 卡存在性预读 → 限频闸门 → nonce 烧写 → 业务分发。
- 业务层：activate/verify/verify-task 分别执行激活、校验、参数下发。
- 管理面：/admin/* 独立鉴权与路由，提供账号与业务管理能力。
- 存储层：DynamoDB 三表，配合 TTL、PITR 与最小权限 IAM。

```mermaid
sequenceDiagram
participant C as "客户端"
participant L as "Lambda入口(main.go)"
participant H as "核心处理(handler.go)"
participant RL as "限频(ratelimit.go)"
participant RP as "防重放(replay.go)"
participant S as "业务(activate/verify/verify-task)"
participant D as "DynamoDB"
C->>L : "HTTP POST / (Function URL v2)"
L->>L : "Base64解码/路径/查询/头"
L->>H : "HandleRequest(Request)"
H->>H : "信封解析/项目/授权码归一化/action白名单"
H->>RP : "CheckTS"
H->>D : "getCard(一致性读)"
H->>RL : "envelopeRateLimit(action, project, key, ip)"
RL-->>H : "允许/拒绝"
H->>RP : "CheckNonce(条件写)"
H->>S : "分发到具体动作"
S->>D : "事务写(业务+审计)"
S-->>H : "Resp"
H-->>L : "Resp"
L-->>C : "HTTP 响应(状态码映射)"
```

**图表来源**
- [src/card_server/cmd/cardserver/main.go:38-59](file://src/card_server/cmd/cardserver/main.go#L38-L59)
- [src/card_server/internal/core/handler.go:41-105](file://src/card_server/internal/core/handler.go#L41-L105)
- [src/card_server/internal/core/ratelimit.go:18-56](file://src/card_server/internal/core/ratelimit.go#L18-L56)
- [src/card_server/internal/core/replay.go:23-54](file://src/card_server/internal/core/replay.go#L23-L54)

## 详细组件分析

### Lambda 入口与 Function URL v2 协议
- 事件解析
  - Body：若 IsBase64Encoded=true，则进行 Base64 解码后作为字符串传入核心。
  - Path：取 RawPath（不含阶段前缀），若为空则为“/”；若存在 RawQueryString，则拼接为“path?query”。
  - Headers：大小写不敏感读取 Authorization。
- 响应封装
  - 统一设置 content-type 为 application/json; charset=utf-8。
  - 将业务 Resp 的 OK/Code 映射为 HTTP 状态码（statusOf）。
- 错误映射
  - 常见业务码映射：UNAUTHORIZED→401、FORBIDDEN→403、CONFLICT→409、RATE_LIMITED→429、SERVER_BUSY→503、BAD_REQUEST/TASK_INFO_INVALID/PROJECT_UNKNOWN/REPLAY/TS_SKEW→400，默认→403。

```mermaid
flowchart TD
Start(["进入 handle"]) --> Decode{"IsBase64Encoded?"}
Decode --> |是| B64["Base64解码Body"]
Decode --> |否| UseBody["直接使用Body"]
B64 --> BuildReq["构造Request(Path/Query/Header/IP)"]
UseBody --> BuildReq
BuildReq --> CallCore["调用 HandleRequest"]
CallCore --> MapStatus{"resp.OK ?"}
MapStatus --> |是| Ok["200 + JSON"]
MapStatus --> |否| Err["根据 Code 映射状态码 + JSON"]
Ok --> End(["返回响应"])
Err --> End
```

**图表来源**
- [src/card_server/cmd/cardserver/main.go:38-59](file://src/card_server/cmd/cardserver/main.go#L38-L59)
- [src/card_server/cmd/cardserver/main.go:88-115](file://src/card_server/cmd/cardserver/main.go#L88-L115)

**章节来源**
- [src/card_server/cmd/cardserver/main.go:38-116](file://src/card_server/cmd/cardserver/main.go#L38-L116)

### 核心处理管线（中间件链）
- 顺序与职责
  1) 信封解析/项目注册表/授权码归一化/机器码形态校验/action 白名单（纯 CPU，零 DDB）。
  2) CheckTS（无状态 ts 窗，零 DDB）。
  3) 卡存在性预读（一致性读 1 RCU；不存在即拒，避免后续写放大）。
  4) 限频/爆破锁闸门（fail-closed：DDB 抖动 → SERVER_BUSY，不静默放行）。
  5) CheckNonce（nonce 条件写烧写；过闸后才消耗写）。
  6) 业务分发（状态机事务写）。
- 动作路由
  - activate：生成 param_key（可带旧 key 封装用于同机幂等重激活）。
  - verify：校验授权码有效性并返回过期时间。
  - verify-task：先验授权码，再校验 task_info schema，最后用 master key 解封 param_key 并打包参数下发。

```mermaid
flowchart TD
A["收到Request"] --> P1["解析Envelope/Project/Action"]
P1 --> P2["Normalize CardKey/MachineHash"]
P2 --> P3{"Action在白名单?"}
P3 --> |否| E1["返回 BAD_REQUEST"]
P3 --> |是| P4["CheckTS(ts窗)"]
P4 --> P5["getCard(一致性读)"]
P5 --> P6{"卡存在?"}
P6 --> |否| E2["CARD_NOT_FOUND"]
P6 --> |是| P7["envelopeRateLimit(限频闸门)"]
P7 --> P8{"是否被限?"}
P8 --> |是| E3["RATE_LIMITED"]
P8 --> |否| P9["CheckNonce(条件写)"]
P9 --> P10{"分发动作"}
P10 --> |activate| Act["Activate"]
P10 --> |verify| Ver["Verify"]
P10 --> |verify-task| Vt["VerifyTask"]
Act --> R["返回Resp"]
Ver --> R
Vt --> R
```

**图表来源**
- [src/card_server/internal/core/handler.go:41-105](file://src/card_server/internal/core/handler.go#L41-L105)
- [src/card_server/internal/core/replay.go:23-54](file://src/card_server/internal/core/replay.go#L23-L54)
- [src/card_server/internal/core/ratelimit.go:18-56](file://src/card_server/internal/core/ratelimit.go#L18-L56)

**章节来源**
- [src/card_server/internal/core/handler.go:1-220](file://src/card_server/internal/core/handler.go#L1-L220)

### 管理 API（/admin/*）
- 鉴权与会话
  - 登录：POST /admin/login，校验用户名/密码，签发无状态会话令牌（HMAC 签名）。
  - 会话校验：ResolveSession 验证 Authorization 头中的会话令牌。
- 角色闸
  - root：拥有所有功能管理权（users/cards/params/projects/audit）。
  - admin：仅能管理业务（cards/params/projects/audit）。
  - me/password/logout：两角色皆可。
- 限频与防爆破
  - IP 总量限频（如 60/min）。
  - 登录连续失败锁定（用户名@IP，失败多次锁定一段时间）。
- 路由
  - users：用户列表、创建、状态切换、重置密码、删除。
  - cards：生成、查询、封禁/解封/解绑。
  - params：参数库 PUT/GET（含乐观锁 base_version）。
  - audit：审计日志查询（__admin__ 占位项目用于账号管理审计）。
  - projects：列出已注册项目号。

```mermaid
sequenceDiagram
participant M as "管理端"
participant L as "Lambda入口"
participant A as "handleAdmin"
participant RL as "限频/爆破锁"
participant DB as "DynamoDB"
M->>L : "POST /admin/login {username,password}"
L->>A : "handleAdmin(login)"
A->>RL : "Hit('loginip', ip, 60)"
RL-->>A : "计数"
A->>RL : "LockedFor('login', username@ip)"
RL-->>A : "剩余秒数"
A->>DB : "校验用户名/密码"
DB-->>A : "用户信息"
A-->>M : "{token, username, role}"
M->>L : "GET /admin/users (Authorization : token)"
L->>A : "handleAdmin(users)"
A->>RL : "Hit('admin', ip, 60)"
RL-->>A : "计数"
A->>DB : "ListUsers()"
DB-->>A : "用户列表"
A-->>M : "响应"
```

**图表来源**
- [src/card_server/internal/core/admin.go:36-113](file://src/card_server/internal/core/admin.go#L36-L113)
- [src/card_server/internal/core/admin.go:265-308](file://src/card_server/internal/core/admin.go#L265-L308)
- [src/card_server/internal/core/ratelimit.go:18-56](file://src/card_server/internal/core/ratelimit.go#L18-L56)

**章节来源**
- [src/card_server/internal/core/admin.go:10-353](file://src/card_server/internal/core/admin.go#L10-L353)

### 限频与防重放
- 固定窗口限频
  - 使用 rl#scope#id 行记录窗口计数与 TTL，窗口翻转时条件更新，失败重试一次。
  - 不同动作不同桶：activate（按 IP 10/min + 连续失败锁）、verify（按 project:key:ip 120/min）、verify-task（按 project:key:ip 30/min）。
- 连续失败锁
  - FailLock：累计失败次数达到阈值后锁定一段时间；成功路径 ResetFail 清零。
  - LockedFor：查询剩余锁定秒数。
- 防重放
  - CheckTS：拒绝时间偏差超过 ±300s 的请求。
  - CheckNonce：对每个 project#nonce#xxx 进行条件写入（attribute_not_exists），TTL 为 600s（≥2×tsSkewSec）。

```mermaid
flowchart TD
S["请求进入"] --> TS["CheckTS(ts窗)"]
TS --> |通过| N["CheckNonce(条件写)"]
TS --> |失败| E1["返回 TS_SKEW"]
N --> |成功| Next["继续业务"]
N --> |冲突| E2["返回 REPLAY"]
```

**图表来源**
- [src/card_server/internal/core/replay.go:23-54](file://src/card_server/internal/core/replay.go#L23-L54)
- [src/card_server/internal/core/ratelimit.go:18-147](file://src/card_server/internal/core/ratelimit.go#L18-L147)

**章节来源**
- [src/card_server/internal/core/ratelimit.go:13-147](file://src/card_server/internal/core/ratelimit.go#L13-L147)
- [src/card_server/internal/core/replay.go:12-63](file://src/card_server/internal/core/replay.go#L12-L63)

### 数据模型与类型
- Envelope：project、action、task_info、auth（card_key、machine_hash、ts、nonce、degraded、vm_hint、proof）。
- Auth：承载鉴权与防重放所需字段。
- Resp：统一响应结构，区分成功字段（param_key、expires_at、param_pack、param_version）与失败字段（code、message）。
- ParamPack：AES-256-GCM 参数包（v、iv、ct、tag，均 base64）。

```mermaid
classDiagram
class Envelope {
+string Project
+string Action
+json.RawMessage TaskInfo
+Auth Auth
}
class Auth {
+string CardKey
+string MachineHash
+int64 TS
+string Nonce
+bool Degraded
+bool VMHint
+string Proof
}
class Resp {
+bool OK
+string Code
+string Message
+string ParamKey
+int64 ExpiresAt
+bool ParamKeyWrapped
+ParamPack* ParamPack
+int64 ParamVersion
}
class ParamPack {
+int V
+string IV
+string CT
+string Tag
}
Envelope --> Auth : "包含"
Resp --> ParamPack : "可选"
```

**图表来源**
- [src/card_server/internal/core/types.go:7-54](file://src/card_server/internal/core/types.go#L7-L54)

**章节来源**
- [src/card_server/internal/core/types.go:7-99](file://src/card_server/internal/core/types.go#L7-L99)

## 依赖关系分析
- 模块耦合
  - main.go 依赖 events 与 lambda SDK，负责事件适配与响应封装。
  - handler.go 依赖 types、ratelimit、replay 以及业务处理器（activate/verify/verify-task）。
  - server.go 提供 Server 结构与依赖注入（DynamoDB、表名、密钥、时钟）。
  - admin.go 依赖 ratelimit 与用户/会话管理逻辑。
- 外部依赖
  - AWS SDK v2（DynamoDB、config）。
  - AWS Lambda Go SDK（events、lambda）。
- 部署与配置
  - template.yaml 定义 Lambda、Function URL、CORS、IAM 策略与环境变量。
  - deploy.ps1 负责构建、打包、首次/日常部署与密钥读取。

```mermaid
graph LR
M["main.go"] --> H["handler.go"]
H --> T["types.go"]
H --> R["ratelimit.go"]
H --> P["replay.go"]
H --> A["admin.go"]
H --> S["server.go"]
S --> DDB["DynamoDB"]
M --> LSDK["aws-lambda-go"]
S --> AWSSDK["aws-sdk-go-v2"]
```

**图表来源**
- [src/card_server/cmd/cardserver/main.go:1-20](file://src/card_server/cmd/cardserver/main.go#L1-L20)
- [src/card_server/internal/core/server.go:1-11](file://src/card_server/internal/core/server.go#L1-L11)

**章节来源**
- [src/card_server/cmd/cardserver/main.go:1-20](file://src/card_server/cmd/cardserver/main.go#L1-L20)
- [src/card_server/internal/core/server.go:1-11](file://src/card_server/internal/core/server.go#L1-L11)

## 性能与冷启动优化
- 冷启动优化
  - 使用 provided.al2023 运行时与单一静态二进制 bootstrap，减少容器启动开销。
  - 构建参数 -trimpath -ldflags '-s -w' 减小体积，提升加载速度。
  - 冷启动幂等种入 root（EnsureRoot），失败仅日志不致命，保证服务可用性。
- 内存与超时
  - 模板中 MemorySize=256MB、Timeout=10s，适合轻量鉴权与参数下发场景。
- 请求处理优化
  - 早期短路：ts 窗、卡存在性预读、限频闸门均在 DDB 写之前拦截，降低写放大。
  - 一致性读：getCard 使用一致性读，避免读到未生效数据导致误判。
  - 限频与防重放：fail-closed 策略，在 DDB 抖动时宁可拒绝也不静默放行。
- 网络与序列化
  - 统一 JSON 信封与响应，减少多格式转换成本。
  - Base64 仅在必要时解码，避免额外开销。

[本节为通用指导，无需特定文件引用]

## 故障排查指南
- 常见问题定位
  - 400 Bad Request：请求体非合法 JSON、缺少 project/card_key、task_info 非法、未知 action。
  - 401 Unauthorized：会话令牌无效或未携带。
  - 403 Forbidden：角色不足或 CARD_* 授权拒绝。
  - 409 Conflict：乐观锁版本冲突，提示刷新后重试。
  - 429 Too Many Requests：限频触发（activate/verify/verify-task 不同桶）。
  - 503 Service Unavailable：服务端繁忙（DDB 抖动或内部错误）。
  - REPLAY/TS_SKEW：重放或时间偏差过大。
- 调试建议
  - 检查 Function URL 的 CORS 配置是否允许管理端 Web 源。
  - 确认环境变量 TABLE_CARDS/TABLE_AUDIT/TABLE_USERS 指向正确表名。
  - 检查 IAM 策略是否包含 TransactWriteItems 权限（跨表事务必需）。
  - 使用 devlocal 模式（DDB_ENDPOINT）本地联调，固定凭据避免 IMDS 影响。
  - 查看日志中的限频与防重放相关输出，定位瓶颈与异常。

**章节来源**
- [src/card_server/cmd/cardserver/main.go:97-115](file://src/card_server/cmd/cardserver/main.go#L97-L115)
- [src/card_server/internal/core/handler.go:207-220](file://src/card_server/internal/core/handler.go#L207-L220)
- [src/card_server/internal/core/admin.go:46-60](file://src/card_server/internal/core/admin.go#L46-L60)
- [src/card_server/deploy/template.yaml:116-140](file://src/card_server/deploy/template.yaml#L116-L140)

## 结论
该 Lambda 函数实现以简洁的事件驱动架构为核心，通过严格的中间件式管线保障安全与稳定性：信封解析、项目策略、授权码归一化、ts 窗、卡存在性预读、限频闸门、nonce 烧写与业务分发层层把关。管理面提供完善的鉴权、角色闸与限频保护。存储层使用 DynamoDB 三表并配合 TTL、PITR 与最小权限 IAM。部署流程自动化，支持首次建栈与日常快速更新。整体设计兼顾安全性、可扩展性与成本效益。

[本节为总结，无需特定文件引用]

## 附录：环境变量与配置
- 环境变量
  - TABLE_CARDS：授权码表名（默认 dynamo_fengshen_cardkey）。
  - TABLE_AUDIT：审计表名（默认 dynamo_fengshen_cardkey_audit）。
  - TABLE_USERS：管理员账户表名（默认 dynamo_fengshen_admin_user）。
  - ADMIN_ROOT_PASSWORD：root 初始密码（部署期种入）。
  - SESSION_KEY：会话令牌 HMAC 签名密钥（32 字节原文或 base64(32字节)）。
  - MASTER_KEY：param_key 信封加密主密钥（32 字节原文或 base64(32字节)）。
  - DDB_ENDPOINT：本地 DynamoDB Local 端点（开发/测试）。
  - AWS_REGION：区域（本地模式缺省 us-east-1）。
- 机密来源优先级
  - 环境变量 > SSM Parameter Store（SecureString，默认前缀 /fengshen-cardkey）> 首次交互输入。
- 部署要点
  - 首次：sam deploy 建三表 + 函数 + IAM 角色 + Function URL。
  - 日常：update-function-code 仅更新代码，最快且不动机密/表。
  - 产物：function.zip 仅含 bootstrap，强制 0755 可执行位。

**章节来源**
- [src/card_server/internal/core/server.go:31-79](file://src/card_server/internal/core/server.go#L31-L79)
- [src/card_server/deploy/template.yaml:97-105](file://src/card_server/deploy/template.yaml#L97-L105)
- [installer/card_server/deploy.ps1:46-73](file://installer/card_server/deploy.ps1#L46-L73)
- [installer/card_server/README.md:16-36](file://installer/card_server/README.md#L16-L36)