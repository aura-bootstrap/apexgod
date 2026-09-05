# DynamoDB集成

<cite>
**本文引用的文件**
- [server.go](file://src/card_server/internal/core/server.go)
- [cardkey.go](file://src/card_server/internal/core/cardkey.go)
- [audit.go](file://src/card_server/internal/core/audit.go)
- [user.go](file://src/card_server/internal/core/user.go)
- [admin.go](file://src/card_server/internal/core/admin.go)
- [types.go](file://src/card_server/internal/core/types.go)
- [mktables/main.go](file://src/card_server/cmd/mktables/main.go)
- [devlocal/main.go](file://src/card_server/cmd/devlocal/main.go)
- [cardserver/main.go](file://src/card_server/cmd/cardserver/main.go)
</cite>

## 目录
1. [简介](#简介)
2. [项目结构](#项目结构)
3. [核心组件](#核心组件)
4. [架构总览](#架构总览)
5. [详细组件分析](#详细组件分析)
6. [依赖关系分析](#依赖关系分析)
7. [性能与优化建议](#性能与优化建议)
8. [故障排查指南](#故障排查指南)
9. [结论](#结论)
10. [附录](#附录)

## 简介
本文件聚焦于DynamoDB集成的完整实现，覆盖客户端配置与连接管理、区域与凭据策略、三张核心表（授权码表、审计日志表、管理员用户表）的模型与索引设计、本地开发环境（DynamoDB Local）的配置与隔离策略，以及查询优化与最佳实践。内容基于服务端核心代码与工具脚本的实际实现进行说明，帮助读者在开发与生产环境中正确部署与使用。

## 项目结构
- 服务端核心位于 internal/core，封装DynamoDB客户端、表名、加密与会话等能力，并通过环境变量注入配置。
- 两个入口：
  - Lambda 函数入口 cmd/cardserver/main.go：通过Function URL直接暴露HTTP接口，内部调用 core.Server.HandleRequest。
  - 本地开发入口 cmd/devlocal/main.go：复用 HandleRequest，监听本地端口并映射业务错误到HTTP状态码。
- 建表工具 cmd/mktables/main.go：用于在DynamoDB Local或AWS中幂等创建三张默认表，并开启TTL。

```mermaid
graph TB
subgraph "运行入口"
L["Lambda 入口<br/>cmd/cardserver/main.go"]
D["本地入口<br/>cmd/devlocal/main.go"]
end
subgraph "核心服务"
S["Server<br/>internal/core/server.go"]
C["授权码逻辑<br/>internal/core/cardkey.go"]
A["审计逻辑<br/>internal/core/audit.go"]
U["管理员用户逻辑<br/>internal/core/user.go"]
R["路由与鉴权<br/>internal/core/admin.go"]
end
subgraph "存储"
DB["DynamoDB<br/>dynamodb.Client"]
end
L --> S
D --> S
S --> C
S --> A
S --> U
S --> R
C --> DB
A --> DB
U --> DB
R --> DB
```

图表来源
- [cardserver/main.go:24-58](file://src/card_server/cmd/cardserver/main.go#L24-L58)
- [devlocal/main.go:18-53](file://src/card_server/cmd/devlocal/main.go#L18-L53)
- [server.go:13-70](file://src/card_server/internal/core/server.go#L13-L70)
- [cardkey.go:71-136](file://src/card_server/internal/core/cardkey.go#L71-L136)
- [audit.go:37-96](file://src/card_server/internal/core/audit.go#L37-L96)
- [user.go:45-62](file://src/card_server/internal/core/user.go#L45-L62)
- [admin.go:37-100](file://src/card_server/internal/core/admin.go#L37-L100)

章节来源
- [cardserver/main.go:1-116](file://src/card_server/cmd/cardserver/main.go#L1-L116)
- [devlocal/main.go:1-74](file://src/card_server/cmd/devlocal/main.go#L1-L74)
- [server.go:1-79](file://src/card_server/internal/core/server.go#L1-L79)

## 核心组件
- Server 承载DynamoDB客户端、表名、密钥与时钟注入点，提供统一的环境初始化与表名解析。
- 授权码模块负责批量生成、列表查询（GSI/Scan）、详情获取与一致性读控制。
- 审计模块提供只追加式审计写入与按授权码时间序分页查询，含游标编解码。
- 管理员用户模块提供登录、会话签发与吊销、账号CRUD、密码重置与状态变更，全部写审计。
- 管理路由模块负责鉴权、角色闸限、IP限频与爆破锁，并将请求分发至具体业务逻辑。

章节来源
- [server.go:13-70](file://src/card_server/internal/core/server.go#L13-L70)
- [cardkey.go:16-45](file://src/card_server/internal/core/cardkey.go#L16-L45)
- [audit.go:17-63](file://src/card_server/internal/core/audit.go#L17-L63)
- [user.go:15-41](file://src/card_server/internal/core/user.go#L15-L41)
- [admin.go:10-15](file://src/card_server/internal/core/admin.go#L10-L15)

## 架构总览
系统采用“无状态入口 + 有状态内核”的分层模式：
- 入口层：Lambda Function URL 或本地HTTP服务，仅做协议适配与错误码映射。
- 内核层：core.Server 集中管理DynamoDB客户端、表名、加密与会话；各子模块按职责拆分。
- 存储层：DynamoDB 三张核心表，配合GSI与TTL满足高并发与低成本查询需求。

```mermaid
sequenceDiagram
participant Client as "客户端/管理端"
participant Lambda as "Lambda入口"
participant DevLocal as "本地入口"
participant Core as "core.Server"
participant DDB as "DynamoDB"
Client->>Lambda : HTTP请求(Function URL)
Lambda->>Core : HandleRequest(方法/路径/Body/IP/Auth)
Note over Core : 鉴权/限频/路由
Core->>DDB : 读/写(事务/Query/Scan)
DDB-->>Core : 结果
Core-->>Lambda : Resp
Lambda-->>Client : JSON响应
Client->>DevLocal : HTTP请求( : 18090)
DevLocal->>Core : HandleRequest(...)
Core->>DDB : 同上
DDB-->>Core : 结果
Core-->>DevLocal : Resp
DevLocal-->>Client : JSON响应(HTTP状态映射)
```

图表来源
- [cardserver/main.go:38-58](file://src/card_server/cmd/cardserver/main.go#L38-L58)
- [devlocal/main.go:32-53](file://src/card_server/cmd/devlocal/main.go#L32-L53)
- [admin.go:37-100](file://src/card_server/internal/core/admin.go#L37-L100)
- [cardkey.go:174-196](file://src/card_server/internal/core/cardkey.go#L174-L196)
- [audit.go:65-96](file://src/card_server/internal/core/audit.go#L65-L96)
- [user.go:168-193](file://src/card_server/internal/core/user.go#L168-L193)

## 详细组件分析

### DynamoDB客户端配置与连接管理
- 区域与凭据：
  - 当设置 DDB_ENDPOINT 时，视为本地DynamoDB Local：强制使用固定BaseEndpoint、指定区域（默认 us-east-1），并使用假凭据（AccessKeyID/SecretAccessKey均为"x"）。
  - 未设置 DDB_ENDPOINT 时走默认AWS凭证链（IAM/Lambda环境等），区域由AWS_REGION或默认值决定。
- 表名：
  - TABLE_CARDS/TABLE_AUDIT/TABLE_USERS 可配置，默认分别为授权码表、审计表、管理员用户表。
- 客户端实例化：
  - 通过 config.LoadDefaultConfig 加载配置后，使用 dynamodb.NewFromConfig 构建客户端。

```mermaid
flowchart TD
Start(["启动"]) --> CheckEP{"是否设置 DDB_ENDPOINT?"}
CheckEP --> |是| UseLocal["设置 BaseEndpoint<br/>Region=us-east-1(可覆盖)<br/>凭据=假凭据('x','x')"]
CheckEP --> |否| UseAWS["使用默认凭证链<br/>Region=AWS_REGION或默认"]
UseLocal --> BuildCfg["LoadDefaultConfig()"]
UseAWS --> BuildCfg
BuildCfg --> NewClient["NewFromConfig(cfg)"]
NewClient --> End(["就绪"])
```

图表来源
- [server.go:31-70](file://src/card_server/internal/core/server.go#L31-L70)
- [mktables/main.go:25-36](file://src/card_server/cmd/mktables/main.go#L25-L36)

章节来源
- [server.go:31-70](file://src/card_server/internal/core/server.go#L31-L70)
- [mktables/main.go:19-36](file://src/card_server/cmd/mktables/main.go#L19-L36)

### 表设计与索引

#### 授权码表 TableCards
- 主键：pk = project#card_key
- GSI1：gsi1(pk=project#status, sk=created_at)，用于按状态+时间倒序查询
- GSI2：gsi2(pk=project#batch)，用于按批次查询
- TTL：启用 ttl 字段自动过期（已绑定卡结合 expires_at 惰性判定）
- 典型操作：
  - 批量生成：TransactWriteItems 分批写入，附带一条审计项（同事务）
  - 列表查询：有 status/batch 走GSI Query，否则 Scan+Filter 排除非授权码行
  - 详情读取：GetItem 支持一致性读（状态机/封禁即时生效场景）

```mermaid
erDiagram
CARDKEY {
string pk PK
string status
int64 gen
int64 valid_days
int64 activated_at
int64 expires_at
string batch
string note
int64 created_at
bool degraded
bool vm_hint
string param_key_enc
int64 verify_count
int64 first_verify_at
int64 last_verify_at
int64 unbind_count
string gsi1pk
int64 gsi1sk
string gsi2pk
}
```

图表来源
- [cardkey.go:23-45](file://src/card_server/internal/core/cardkey.go#L23-L45)
- [mktables/main.go:42-71](file://src/card_server/cmd/mktables/main.go#L42-L71)

章节来源
- [cardkey.go:71-136](file://src/card_server/internal/core/cardkey.go#L71-L136)
- [cardkey.go:156-219](file://src/card_server/internal/core/cardkey.go#L156-L219)
- [cardkey.go:269-302](file://src/card_server/internal/core/cardkey.go#L269-L302)
- [mktables/main.go:42-83](file://src/card_server/cmd/mktables/main.go#L42-L83)

#### 审计日志表 TableAudit
- 主键：pk = project#card_key，sk = ts#seq#random（保证时间序与唯一性）
- 写入策略：只追加，条件表达式 attribute_not_exists(pk) 防止覆盖
- 查询策略：按 pk 正向扫描（时间升序），支持分页游标（base64url编码的LastEvaluatedKey）
- 事务审计：与业务写操作同事务提交，确保一致性

```mermaid
classDiagram
class AuditEntry {
+string actor
+string action
+string project
+string card_key
+string reason
+string detail
}
class AuditService {
+Record(ctx, entry) error
+AuditList(ctx, project, cardKey) []map
-auditTx(item, entry, ts) TransactWriteItem
-encodeCursor(key) string
-decodeCursor(s) map
}
AuditService --> AuditEntry : "构造/序列化"
```

图表来源
- [audit.go:17-56](file://src/card_server/internal/core/audit.go#L17-L56)
- [audit.go:65-147](file://src/card_server/internal/core/audit.go#L65-L147)

章节来源
- [audit.go:17-63](file://src/card_server/internal/core/audit.go#L17-L63)
- [audit.go:65-147](file://src/card_server/internal/core/audit.go#L65-L147)

#### 管理员用户表 TableUsers
- 主键：username
- 字段：role、pass_hash（不下发）、status、pass_epoch（会话失效控制）、version（乐观锁）、时间戳等
- 关键流程：
  - EnsureRoot：部署期幂等种入超级管理员（若未存在）
  - Login：校验用户名/密码，时序均衡防信息泄露
  - IssueSession/ResolveSession：无状态HMAC令牌，携带pass_epoch，支持吊销
  - 账号管理：CreateAdmin/SetUserStatus/ResetUserPassword/DeleteUser，均写审计
  - 变更自身密码：验证旧密码并bump pass_epoch使旧会话失效

```mermaid
sequenceDiagram
participant Admin as "管理端"
participant Core as "core.Server"
participant DDB as "DynamoDB"
Admin->>Core : POST /admin/login
Core->>DDB : GetItem(TableUsers, username)
DDB-->>Core : User
Core->>Core : VerifyPassword(...)
Core->>DDB : PutItem/Update(必要时)
Core-->>Admin : token, username, role
Admin->>Core : GET /admin/users (Bearer token)
Core->>Core : ResolveSession(token)
Core->>DDB : GetItem(TableUsers, username)
DDB-->>Core : User
Core-->>Admin : 用户列表
```

图表来源
- [user.go:64-110](file://src/card_server/internal/core/user.go#L64-L110)
- [user.go:116-193](file://src/card_server/internal/core/user.go#L116-L193)
- [user.go:195-382](file://src/card_server/internal/core/user.go#L195-L382)
- [admin.go:265-308](file://src/card_server/internal/core/admin.go#L265-L308)

章节来源
- [user.go:15-41](file://src/card_server/internal/core/user.go#L15-L41)
- [user.go:64-110](file://src/card_server/internal/core/user.go#L64-L110)
- [user.go:116-193](file://src/card_server/internal/core/user.go#L116-L193)
- [user.go:195-382](file://src/card_server/internal/core/user.go#L195-L382)

### 本地DynamoDB Local开发环境配置
- 端点：通过 DDB_ENDPOINT 指向DynamoDB Local（默认 http://127.0.0.1:8000）
- 区域：AWS_REGION 缺省为 us-east-1
- 凭据：使用假凭据（"x","x"），避免访问真实AWS
- 数据库隔离：DynamoDB Local在未开启 -sharedDb 时按 AccessKeyID 分库，需保证 mktables 与服务端使用相同凭据对，否则互相不可见表
- 建表：运行 mktables 工具幂等创建三张表，并开启TTL
- 本地服务：devlocal 监听 CARDKEY_ADDR（默认 :18090），将业务错误码映射为HTTP状态码

章节来源
- [server.go:42-55](file://src/card_server/internal/core/server.go#L42-L55)
- [mktables/main.go:19-36](file://src/card_server/cmd/mktables/main.go#L19-L36)
- [mktables/main.go:38-114](file://src/card_server/cmd/mktables/main.go#L38-L114)
- [devlocal/main.go:18-53](file://src/card_server/cmd/devlocal/main.go#L18-L53)

### 查询与分页优化
- 授权码列表：
  - 优先使用GSI：按 status 或 batch 精确匹配，减少全表扫描
  - 其他组合条件使用 Scan + FilterExpression 排除非授权码行（nonce/params/rl前缀）
  - 限制 Limit（默认50，最大200），避免单次返回过大
- 审计列表：
  - 按 pk 正向扫描，使用 base64url 编码的 LastEvaluatedKey 作为游标，兼容旧格式
  - 单授权码审计量级小，设置页上限（如100）防止失控
- 一致性读：
  - 状态机判定、封禁/禁用等敏感路径使用 ConsistentRead=true，避免最终一致窗口导致的状态不一致

章节来源
- [cardkey.go:156-219](file://src/card_server/internal/core/cardkey.go#L156-L219)
- [cardkey.go:269-302](file://src/card_server/internal/core/cardkey.go#L269-L302)
- [audit.go:65-147](file://src/card_server/internal/core/audit.go#L65-L147)
- [user.go:43-62](file://src/card_server/internal/core/user.go#L43-L62)

## 依赖关系分析
- 入口依赖 core.Server，核心依赖 dynamodb.Client
- 各模块通过 Server 聚合依赖，避免循环依赖
- 项目注册表通过外部注入 Projects 函数，保持内核与项目细节解耦

```mermaid
graph LR
CardServer["cmd/cardserver/main.go"] --> Core["internal/core/server.go"]
DevLocal["cmd/devlocal/main.go"] --> Core
Core --> DDB["aws-sdk-go-v2/service/dynamodb"]
Core --> Types["internal/core/types.go"]
Core --> Admin["internal/core/admin.go"]
Core --> Cards["internal/core/cardkey.go"]
Core --> Audit["internal/core/audit.go"]
Core --> Users["internal/core/user.go"]
```

图表来源
- [cardserver/main.go:24-58](file://src/card_server/cmd/cardserver/main.go#L24-L58)
- [devlocal/main.go:18-53](file://src/card_server/cmd/devlocal/main.go#L18-L53)
- [server.go:13-70](file://src/card_server/internal/core/server.go#L13-L70)
- [types.go:7-46](file://src/card_server/internal/core/types.go#L7-L46)
- [admin.go:37-100](file://src/card_server/internal/core/admin.go#L37-L100)
- [cardkey.go:71-136](file://src/card_server/internal/core/cardkey.go#L71-L136)
- [audit.go:37-96](file://src/card_server/internal/core/audit.go#L37-L96)
- [user.go:45-62](file://src/card_server/internal/core/user.go#L45-L62)

章节来源
- [cardserver/main.go:1-116](file://src/card_server/cmd/cardserver/main.go#L1-L116)
- [devlocal/main.go:1-74](file://src/card_server/cmd/devlocal/main.go#L1-L74)
- [server.go:1-79](file://src/card_server/internal/core/server.go#L1-L79)

## 性能与优化建议
- 使用GSI优先：授权码列表尽量通过 status/batch 走GSI Query，避免Scan带来的吞吐与成本压力
- 合理Limit与游标：限制每页大小，使用游标稳定翻页，避免大偏移
- 一致性读最小化：仅在必要路径（状态机/封禁/禁用）使用一致性读，其余可用最终一致提升吞吐
- 事务合并：将审计与业务写合并到同一事务，降低跨表一致性成本
- TTL与惰性过期：授权码过期通过 expires_at 惰性判定，结合TTL清理历史数据
- 本地开发隔离：DynamoDB Local未开启 -sharedDb 时需保证凭据一致，避免多进程/多实例互不可见

[本节为通用指导，不直接分析具体文件]

## 故障排查指南
- 无法连接DynamoDB Local：
  - 检查 DDB_ENDPOINT 是否正确，区域与凭据是否与 mktables 一致
  - 确认本地服务已启动且端口可达
- 表不存在或权限不足：
  - 运行 mktables 工具创建表；检查IAM策略或Local权限
- 查询结果为空或分页异常：
  - 检查GSI键是否符合预期；确认游标编码方式（base64url）与URL解码
- 会话无效或频繁登出：
  - 检查 pass_epoch 是否被更新（改密/禁用/删除）；确认令牌有效期与签名密钥
- 错误码映射：
  - Lambda与本地入口将业务错误码映射为HTTP状态码，便于前端处理

章节来源
- [server.go:42-55](file://src/card_server/internal/core/server.go#L42-L55)
- [mktables/main.go:19-36](file://src/card_server/cmd/mktables/main.go#L19-L36)
- [audit.go:103-147](file://src/card_server/internal/core/audit.go#L103-L147)
- [user.go:168-193](file://src/card_server/internal/core/user.go#L168-L193)
- [cardserver/main.go:97-115](file://src/card_server/cmd/cardserver/main.go#L97-L115)
- [devlocal/main.go:56-73](file://src/card_server/cmd/devlocal/main.go#L56-L73)

## 结论
本项目以清晰的层次与模块化设计实现了DynamoDB集成：通过统一的Server抽象客户端与表名，结合GSI与TTL优化查询与存储成本；审计与管理员账户体系完善，支持安全可控的管理操作；本地开发环境通过DynamoDB Local与工具脚本简化了联调与测试。遵循本文的配置与优化建议，可在开发与生产环境中稳定高效地运行。

[本节为总结，不直接分析具体文件]

## 附录
- 环境变量清单（节选）：
  - DDB_ENDPOINT：DynamoDB Local端点（可选）
  - AWS_REGION：区域（默认 us-east-1）
  - TABLE_CARDS/TABLE_AUDIT/TABLE_USERS：表名（可配置）
  - SESSION_KEY/MASTER_KEY：会话与信封加密密钥
  - ADMIN_ROOT_PASSWORD：初始root密码（可选）
  - CARDKEY_ADDR：本地服务监听地址（默认 :18090）

章节来源
- [server.go:31-70](file://src/card_server/internal/core/server.go#L31-L70)
- [mktables/main.go:19-36](file://src/card_server/cmd/mktables/main.go#L19-L36)
- [devlocal/main.go:18-53](file://src/card_server/cmd/devlocal/main.go#L18-L53)