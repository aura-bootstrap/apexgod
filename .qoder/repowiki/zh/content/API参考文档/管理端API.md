# 管理端API

<cite>
**本文引用的文件**
- [admin.go](file://src/card_server/internal/core/admin.go)
- [user.go](file://src/card_server/internal/core/user.go)
- [audit.go](file://src/card_server/internal/core/audit.go)
- [cardkey.go](file://src/card_server/internal/core/cardkey.go)
- [handler.go](file://src/card_server/internal/core/handler.go)
- [server.go](file://src/card_server/internal/core/server.go)
- [types.go](file://src/card_server/internal/core/types.go)
</cite>

## 目录
1. [简介](#简介)
2. [项目结构](#项目结构)
3. [核心组件](#核心组件)
4. [架构总览](#架构总览)
5. [详细接口说明](#详细接口说明)
6. [依赖关系分析](#依赖关系分析)
7. [性能与安全考量](#性能与安全考量)
8. [故障排查指南](#故障排查指南)
9. [结论](#结论)
10. [附录](#附录)

## 简介
本文件为管理端 API 的权威文档，覆盖所有 /admin/* 前缀的管理接口，包括：
- 认证与会话：登录、查看当前用户、修改密码、登出吊销会话
- 账号管理（仅超级管理员 root）：列出账号、创建管理员、启用/禁用、重置密码、删除账号
- 业务管理（root 与 admin 均可）：授权码生成、查询、封禁/解封/解绑；参数配置读写；项目列表
- 审计日志查询：按项目与授权码（或用户名）查询操作审计链

所有写操作均记录审计日志，actor 为真实用户名，确保可追溯到人。

## 项目结构
管理端入口统一由请求处理器识别 /admin/* 路径并路由到 handleAdmin，再根据首段（seg）进行角色校验与具体处理。

```mermaid
graph TB
A["HTTP 请求"] --> B["统一入口 HandleRequest"]
B --> C{"是否 /admin/* ?"}
C -- 是 --> D["handleAdmin<br/>鉴权+角色闸+路由"]
C -- 否 --> E["信封业务路由"]
D --> F["会话解析 ResolveSession"]
D --> G["限频/爆破锁 LockedFor/Hit"]
D --> H["子路由: me/password/logout/users/cards/params/audit/projects"]
```

图示来源
- [handler.go:41-44](file://src/card_server/internal/core/handler.go#L41-L44)
- [admin.go:37-85](file://src/card_server/internal/core/admin.go#L37-L85)

章节来源
- [handler.go:41-44](file://src/card_server/internal/core/handler.go#L41-L44)
- [admin.go:37-85](file://src/card_server/internal/core/admin.go#L37-L85)

## 核心组件
- 服务器内核 Server：承载 DynamoDB 客户端、表名、密钥、时钟注入、项目清单等
- 认证与会话：登录签发无状态 HMAC 令牌，支持吊销与过期校验
- 角色与权限：root（全量管理）、admin（仅业务），me/password/logout 两角色皆可
- 限频与防爆破：IP 级速率限制与失败锁定（登录与管理端各自独立桶）
- 数据模型：User、Card、Audit 等，配合 DynamoDB 事务写入保证一致性
- 审计：所有写操作以只增方式落库，支持分页游标查询

章节来源
- [server.go:13-29](file://src/card_server/internal/core/server.go#L13-L29)
- [user.go:19-41](file://src/card_server/internal/core/user.go#L19-L41)
- [cardkey.go:16-45](file://src/card_server/internal/core/cardkey.go#L16-L45)
- [audit.go:17-25](file://src/card_server/internal/core/audit.go#L17-L25)

## 架构总览
管理端 API 的安全与访问控制流程如下：

```mermaid
sequenceDiagram
participant C as "调用方"
participant H as "HandleRequest"
participant A as "handleAdmin"
participant L as "限频/防爆破"
participant S as "ResolveSession"
participant R as "路由分发"
participant DB as "DynamoDB"
C->>H : 发起 /admin/* 请求
H->>A : 进入管理路由
A->>L : IP 限频/登录防爆破
alt 非登录
A->>S : 校验 Bearer Token
S-->>A : 返回 User 或错误
end
A->>R : 角色闸 + 路由分发
R->>DB : 读/写(含事务+审计)
DB-->>R : 结果
R-->>C : 统一 Resp 响应
```

图示来源
- [handler.go:41-44](file://src/card_server/internal/core/handler.go#L41-L44)
- [admin.go:37-85](file://src/card_server/internal/core/admin.go#L37-L85)
- [user.go:168-193](file://src/card_server/internal/core/user.go#L168-L193)
- [types.go:30-73](file://src/card_server/internal/core/types.go#L30-L73)

## 详细接口说明

### 通用约定
- 基础路径：/admin
- 认证：除登录外，均需 Authorization: Bearer <token>
- 请求体：JSON，字段见各接口；部分接口通过 query 传参
- 响应：统一 Resp 结构，成功 ok=true，失败 ok=false 并带 code 与 message
- 项目号 project：业务接口必须提供且需已注册，否则返回 PROJECT_UNKNOWN
- 审计：所有写操作均记录审计，project 使用 __admin__ 表示账号管理审计

章节来源
- [types.go:30-73](file://src/card_server/internal/core/types.go#L30-L73)
- [admin.go:87-100](file://src/card_server/internal/core/admin.go#L87-L100)
- [user.go:19-27](file://src/card_server/internal/core/user.go#L19-L27)

### 认证与会话
- POST /admin/login
  - 描述：使用用户名与密码换取会话令牌
  - 请求体：username, password
  - 响应：ok=true，message 为 JSON 字符串，包含 token、username、role
  - 安全：每 IP 总量 20/min；用户名@IP 连续失败 10 次锁 30min
  - 示例：
    - 请求：POST /admin/login { "username":"admin", "password":"******" }
    - 响应：{ "ok":true, "message":"{\"token\":\"...\",\"username\":\"admin\",\"role\":\"admin\"}" }

- GET /admin/me
  - 描述：获取当前会话用户信息
  - 权限：任意已登录用户
  - 响应：ok=true，message 为 JSON 字符串，包含 username、role

- POST /admin/password
  - 描述：修改当前用户密码
  - 权限：任意已登录用户
  - 请求体：current_password, new_password
  - 响应：ok=true，message 提示重新登录

- POST /admin/logout
  - 描述：登出并吊销该账号全部在途会话（服务端 bump pass_epoch）
  - 权限：任意已登录用户
  - 响应：ok=true，message 提示会话已吊销

章节来源
- [admin.go:41-60](file://src/card_server/internal/core/admin.go#L41-L60)
- [admin.go:104-118](file://src/card_server/internal/core/admin.go#L104-L118)
- [admin.go:265-308](file://src/card_server/internal/core/admin.go#L265-L308)
- [user.go:116-137](file://src/card_server/internal/core/user.go#L116-L137)
- [user.go:139-166](file://src/card_server/internal/core/user.go#L139-L166)
- [user.go:168-193](file://src/card_server/internal/core/user.go#L168-L193)

### 账号管理（仅 root）
- GET /admin/users
  - 描述：列出所有管理员账户（不含密码）
  - 权限：root
  - 响应：ok=true，message 为 JSON 数组

- POST /admin/users
  - 描述：创建普通管理员账号
  - 权限：root
  - 请求体：username, new_password
  - 响应：ok=true，message 提示已创建

- POST /admin/users/{username}/status
  - 描述：启用/禁用账号（active|disabled）
  - 权限：root
  - 请求体：status, version（乐观锁）
  - 响应：ok=true，message 提示已更新

- POST /admin/users/{username}/password
  - 描述：重置指定账号密码
  - 权限：root
  - 请求体：new_password, version（乐观锁）
  - 响应：ok=true，message 提示已重置

- POST /admin/users/{username}/delete
  - 描述：硬删账号（不可恢复）
  - 权限：root
  - 请求体：version（乐观锁）
  - 响应：ok=true，message 提示已删除

章节来源
- [admin.go:120-147](file://src/card_server/internal/core/admin.go#L120-L147)
- [user.go:195-245](file://src/card_server/internal/core/user.go#L195-L245)
- [user.go:266-307](file://src/card_server/internal/core/user.go#L266-L307)
- [user.go:309-348](file://src/card_server/internal/core/user.go#L309-L348)
- [user.go:350-382](file://src/card_server/internal/core/user.go#L350-L382)

### 业务管理（root 与 admin）
- POST /admin/cards/generate
  - 描述：批量生成授权码
  - 权限：root 或 admin
  - 请求体：project, count(1..1000), batch, valid_days(≥1), note
  - 响应：ok=true，message 为生成的授权码列表（换行分隔）
  - 示例：
    - 请求：POST /admin/cards/generate { "project":"fengshen","count":10,"batch":"q1","valid_days":30,"note":"内测发放" }
    - 响应：{ "ok":true, "message":"KEY1\nKEY2\n..." }

- GET /admin/cards?project=...&status=&batch=&key_prefix=&machine=&from=&to=&limit=&cursor=
  - 描述：查询授权码列表（支持分页游标）
  - 权限：root 或 admin
  - 查询参数：
    - project（必填）
    - status（可选）
    - batch（可选）
    - key_prefix（可选）
    - machine（可选）
    - from/to（可选，created_at 范围）
    - limit（默认50，最大200）
    - cursor（上一页返回的 next_cursor）
  - 响应：ok=true，message 为 JSON 对象，包含 cards 与 next_cursor

- GET /admin/cards/{card_key}?project=...
  - 描述：查询单个授权码详情
  - 权限：root 或 admin
  - 路径参数：card_key
  - 查询参数：project（必填）
  - 响应：ok=true，message 为 JSON 对象（Card）

- POST /admin/cards/{card_key}/{op}?project=...
  - 描述：对授权码执行封禁/解封/解绑
  - 权限：root 或 admin
  - 路径参数：card_key, op(ban|unban|unbind)
  - 查询参数：project（必填）
  - 请求体：reason（可选）
  - 响应：ok=true

- PUT /admin/params?project=...
  - 描述：更新项目参数配置（带乐观锁 base_version）
  - 权限：root 或 admin
  - 查询参数：project（必填）
  - 请求体：payload(JSON), base_version
  - 响应：ok=true，param_version 为新版本

- GET /admin/params?project=...
  - 描述：读取项目参数配置
  - 权限：root 或 admin
  - 查询参数：project（必填）
  - 响应：ok=true，param_version，message 为 JSON 字符串（Payload）

- GET /admin/projects
  - 描述：列出已注册项目号
  - 权限：root 或 admin
  - 响应：ok=true，message 为 JSON 字符串（项目号数组）

章节来源
- [admin.go:149-260](file://src/card_server/internal/core/admin.go#L149-L260)
- [cardkey.go:54-136](file://src/card_server/internal/core/cardkey.go#L54-L136)
- [cardkey.go:156-267](file://src/card_server/internal/core/cardkey.go#L156-L267)
- [cardkey.go:269-302](file://src/card_server/internal/core/cardkey.go#L269-L302)

### 审计日志查询
- GET /admin/audit?project=...&card_key=...
  - 描述：查询审计链（账号管理审计在 __admin__ 项目下）
  - 权限：root 或 admin
  - 查询参数：
    - project（必填；账号管理审计用 __admin__）
    - card_key（可选；账号管理审计中为“目标用户名”）
  - 响应：ok=true，message 为 JSON 数组（审计条目）

章节来源
- [admin.go:231-252](file://src/card_server/internal/core/admin.go#L231-L252)
- [audit.go:65-97](file://src/card_server/internal/core/audit.go#L65-L97)

## 依赖关系分析
管理端 API 的核心依赖关系如下：

```mermaid
graph LR
H["HandleRequest"] --> A["handleAdmin"]
A --> U["User 服务<br/>登录/会话/账号管理"]
A --> K["CardKey 服务<br/>生成/列表/详情/操作"]
A --> P["Params 服务<br/>参数读写"]
A --> AU["Audit 服务<br/>审计写入/查询"]
A --> T["类型与错误<br/>Resp/错误码"]
U --> DB["DynamoDB"]
K --> DB
P --> DB
AU --> DB
```

图示来源
- [handler.go:41-44](file://src/card_server/internal/core/handler.go#L41-L44)
- [admin.go:37-85](file://src/card_server/internal/core/admin.go#L37-L85)
- [user.go:116-193](file://src/card_server/internal/core/user.go#L116-L193)
- [cardkey.go:71-136](file://src/card_server/internal/core/cardkey.go#L71-L136)
- [audit.go:37-97](file://src/card_server/internal/core/audit.go#L37-L97)
- [types.go:30-73](file://src/card_server/internal/core/types.go#L30-L73)

章节来源
- [server.go:13-29](file://src/card_server/internal/core/server.go#L13-L29)
- [admin.go:37-85](file://src/card_server/internal/core/admin.go#L37-L85)

## 性能与安全考量
- 限频与防爆破
  - 管理端：IP 级速率限制（fail-closed），超限返回 RATE_LIMITED
  - 登录：每 IP 20/min，用户名@IP 连续失败 10 次锁 30min
- 会话安全
  - 无状态 HMAC 令牌，有效期 12h；支持服务端吊销（bump pass_epoch）
  - 解析时校验签名、过期时间、账号状态与 pass_epoch
- 权限控制
  - 角色闸：root 拥有全部管理权；admin 仅业务；me/password/logout 两角色皆可
- 数据一致性
  - 关键写操作使用 DynamoDB 事务，审计与状态变更同生共死
  - 账号状态/密码变更即时生效（一致读）
- 审计追踪
  - 所有写操作记录审计，支持按项目与卡键（或用户名）查询

章节来源
- [admin.go:41-60](file://src/card_server/internal/core/admin.go#L41-L60)
- [admin.go:265-308](file://src/card_server/internal/core/admin.go#L265-L308)
- [user.go:168-193](file://src/card_server/internal/core/user.go#L168-L193)
- [user.go:139-166](file://src/card_server/internal/core/user.go#L139-L166)
- [audit.go:37-97](file://src/card_server/internal/core/audit.go#L37-L97)

## 故障排查指南
- 常见错误码
  - UNAUTHORIZED：缺少或无效会话令牌、账号不存在/已禁用、密码已变更
  - FORBIDDEN：角色不足（如 admin 访问 users*）
  - BAD_REQUEST：参数缺失或非法（如 project 未提供、数量越界）
  - CONFLICT：乐观锁版本冲突（请刷新后重试）
  - SERVER_BUSY：限频存储异常或服务繁忙
  - RATE_LIMITED：操作过于频繁
  - PROJECT_UNKNOWN：未知项目号
- 登录失败
  - 检查用户名与密码；关注是否触发登录防爆破锁定
- 会话失效
  - 检查是否被服务端吊销（logout）或密码已变更；需重新登录
- 参数更新冲突
  - 使用 base_version 进行乐观锁保护，冲突时重新加载参数后再次提交
- 审计查询为空
  - 确认 project 与 card_key 是否正确；账号管理审计请使用 project=__admin__

章节来源
- [types.go:56-73](file://src/card_server/internal/core/types.go#L56-L73)
- [admin.go:62-85](file://src/card_server/internal/core/admin.go#L62-L85)
- [user.go:116-193](file://src/card_server/internal/core/user.go#L116-L193)
- [audit.go:65-97](file://src/card_server/internal/core/audit.go#L65-L97)

## 结论
管理端 API 提供了完整的系统管理能力，涵盖认证、账号、业务与审计。通过严格的角色闸、会话机制、限频防爆破与审计追踪，确保管理操作安全可控、可追溯。建议在生产环境严格配置 SESSION_KEY、MASTER_KEY 与初始 root 密码，并基于项目注册表限定可管理的项目范围。

## 附录
- 环境变量（构建 Server 时使用）
  - TABLE_CARDS/TABLE_AUDIT/TABLE_USERS：表名
  - SESSION_KEY：会话令牌签名密钥
  - ADMIN_ROOT_PASSWORD：部署期种入 root 的初始密码
  - MASTER_KEY：参数包主密钥
  - DDB_ENDPOINT/AWS_REGION：本地或区域配置

章节来源
- [server.go:31-71](file://src/card_server/internal/core/server.go#L31-L71)