# API参考文档

<cite>
**本文引用的文件**
- [src/card_server/cmd/cardserver/main.go](file://src/card_server/cmd/cardserver/main.go)
- [src/card_server/internal/core/server.go](file://src/card_server/internal/core/server.go)
- [src/card_server/internal/core/handler.go](file://src/card_server/internal/core/handler.go)
- [src/card_server/internal/core/admin.go](file://src/card_server/internal/core/admin.go)
- [src/card_server/internal/core/types.go](file://src/card_server/internal/core/types.go)
- [src/card_server/internal/core/user.go](file://src/card_server/internal/core/user.go)
- [src/card_server/internal/core/params.go](file://src/card_server/internal/core/params.go)
- [src/card_server/internal/core/ratelimit.go](file://src/card_server/internal/core/ratelimit.go)
- [src/card_server/internal/core/audit.go](file://src/card_server/internal/core/audit.go)
- [src/user_client/backend/cmd/fengshen-engine/main.go](file://src/user_client/backend/cmd/fengshen-engine/main.go)
- [src/user_client/backend/cmd/fengshen-engine/cardkey_api.go](file://src/user_client/backend/cmd/fengshen-engine/cardkey_api.go)
</cite>

## 目录
1. [简介](#简介)
2. [项目结构](#项目结构)
3. [核心组件](#核心组件)
4. [架构总览](#架构总览)
5. [详细接口说明](#详细接口说明)
6. [依赖关系分析](#依赖关系分析)
7. [性能与限流](#性能与限流)
8. [故障排查指南](#故障排查指南)
9. [结论](#结论)
10. [附录：调用示例](#附录调用示例)

## 简介
本参考文档面向“峰神切片器”的服务器端与管理端API，覆盖两类接口：
- 管理端API（/admin/*）：用于账号、授权码、参数库、审计等管理操作。
- 客户端API（/api/cardkey/*）：本地引擎暴露的授权码激活/状态查询/取消激活接口，供Flutter前端调用。

服务端采用Lambda Function URL作为公网入口，统一信封协议处理客户端请求；管理端通过会话令牌鉴权并受角色与IP限频保护。所有写操作均伴随审计记录。

## 项目结构
- card_server：云端服务，提供 /admin/* 管理API与信封协议处理（activate/verify/verify-task）。
- user_client/backend：本地引擎，提供 /api/cardkey/* 等接口给Flutter壳调用。

```mermaid
graph TB
A["客户端应用"] --> B["Lambda Function URL<br/>/ (信封协议)"]
A --> C["管理端Web/桌面"]
B --> D["core.HandleRequest<br/>路由分发"]
D --> E["/admin/* 管理API"]
D --> F["activate/verify/verify-task"]
C --> E
A --> G["本地引擎 /api/cardkey/*"]
G --> H["Guard 激活/状态/取消"]
```

图表来源
- [src/card_server/cmd/cardserver/main.go:24-58](file://src/card_server/cmd/cardserver/main.go#L24-L58)
- [src/card_server/internal/core/handler.go:41-105](file://src/card_server/internal/core/handler.go#L41-L105)
- [src/user_client/backend/cmd/fengshen-engine/main.go:238-265](file://src/user_client/backend/cmd/fengshen-engine/main.go#L238-L265)

章节来源
- [src/card_server/cmd/cardserver/main.go:24-58](file://src/card_server/cmd/cardserver/main.go#L24-L58)
- [src/card_server/internal/core/handler.go:41-105](file://src/card_server/internal/core/handler.go#L41-L105)
- [src/user_client/backend/cmd/fengshen-engine/main.go:238-265](file://src/user_client/backend/cmd/fengshen-engine/main.go#L238-L265)

## 核心组件
- Server：承载DynamoDB客户端、表名、密钥、时钟注入、项目注册表等依赖。
- Envelope/Resp/Auth：客户端统一请求/响应信封与鉴权字段。
- AdminReq/Admin路由：管理端登录、账号、授权码、参数库、审计等路由。
- 限频与防爆破：基于DynamoDB固定窗口计数与失败锁。
- 审计：所有关键写操作写入审计表，支持按授权码或项目查询。

章节来源
- [src/card_server/internal/core/server.go:13-79](file://src/card_server/internal/core/server.go#L13-L79)
- [src/card_server/internal/core/types.go:7-73](file://src/card_server/internal/core/types.go#L7-L73)
- [src/card_server/internal/core/admin.go:16-35](file://src/card_server/internal/core/admin.go#L16-L35)
- [src/card_server/internal/core/ratelimit.go:13-56](file://src/card_server/internal/core/ratelimit.go#L13-L56)
- [src/card_server/internal/core/audit.go:17-63](file://src/card_server/internal/core/audit.go#L17-L63)

## 架构总览
- Lambda入口将Function URL请求转换为统一的Request对象，交由Server.HandleRequest处理。
- 路径以/admin/开头的走管理API；其余按信封Action分发至activate/verify/verify-task。
- 管理API使用Bearer Token鉴权，受IP限频与爆破锁保护；业务API使用信封+时间戳+Nonce防重放。

```mermaid
sequenceDiagram
participant C as "客户端"
participant L as "Lambda入口"
participant S as "Server.HandleRequest"
participant A as "Admin路由"
participant R as "业务路由"
C->>L : HTTP 请求
L->>S : 构造 Request
alt 路径以 /admin/ 开头
S->>A : handleAdmin(...)
A-->>C : 返回 Resp
else 其他路径
S->>R : 解析信封/校验/限频/分发
R-->>C : 返回 Resp
end
```

图表来源
- [src/card_server/cmd/cardserver/main.go:38-58](file://src/card_server/cmd/cardserver/main.go#L38-L58)
- [src/card_server/internal/core/handler.go:41-105](file://src/card_server/internal/core/handler.go#L41-L105)
- [src/card_server/internal/core/admin.go:37-85](file://src/card_server/internal/core/admin.go#L37-L85)

## 详细接口说明

### 通用约定
- 认证方式
  - 管理端：Authorization: Bearer <token>
  - 客户端：信封JSON中的Auth字段（card_key/machine_hash/ts/nonce），以及可选proof（同机幂等重激活）
- 请求体
  - 管理端：JSON，字段见各接口
  - 客户端：Envelope JSON，包含project/action/task_info/auth
- 响应格式
  - 成功：{ ok: true, ...业务字段 }
  - 失败：{ ok: false, code: "...", message: "..." }
- 错误码
  - CARD_NOT_FOUND、CARD_BANNED、CARD_BOUND_OTHER、CARD_EXPIRED、REPLAY、TS_SKEW、RATE_LIMITED、TASK_INFO_INVALID、PROJECT_UNKNOWN、UNAUTHORIZED、FORBIDDEN、CONFLICT、SERVER_BUSY、BAD_REQUEST、NO_PARAMS

章节来源
- [src/card_server/internal/core/types.go:30-73](file://src/card_server/internal/core/types.go#L30-L73)
- [src/card_server/internal/core/handler.go:41-105](file://src/card_server/internal/core/handler.go#L41-L105)

### 管理端API（/admin/*）

#### 登录
- 方法：POST
- 路径：/admin/login
- 认证：无
- 请求体：
  - username: string
  - password: string
- 响应：
  - 成功：ok=true，message为JSON字符串，包含 token、username、role
  - 失败：ok=false，code/message
- 安全：每IP总量20/min；用户名@IP连续失败10次锁定30分钟
- 状态码映射：
  - UNAUTHORIZED → 401
  - RATE_LIMITED → 429
  - SERVER_BUSY → 503
  - BAD_REQUEST → 400

章节来源
- [src/card_server/internal/core/admin.go:265-308](file://src/card_server/internal/core/admin.go#L265-L308)
- [src/card_server/cmd/cardserver/main.go:97-115](file://src/card_server/cmd/cardserver/main.go#L97-L115)

#### 获取当前用户信息
- 方法：GET
- 路径：/admin/me
- 认证：Bearer Token
- 响应：ok=true，message为JSON字符串，包含 username、role

章节来源
- [src/card_server/internal/core/admin.go:105-107](file://src/card_server/internal/core/admin.go#L105-L107)

#### 登出（吊销会话）
- 方法：POST
- 路径：/admin/logout
- 认证：Bearer Token
- 响应：ok=true，message="已登出(会话已吊销)"
- 行为：服务端bump pass_epoch，使该账号所有在途令牌立即失效

章节来源
- [src/card_server/internal/core/admin.go:108-113](file://src/card_server/internal/core/admin.go#L108-L113)
- [src/card_server/internal/core/user.go:139-166](file://src/card_server/internal/core/user.go#L139-L166)

#### 修改自己密码
- 方法：POST
- 路径：/admin/password
- 认证：Bearer Token
- 请求体：
  - current_password: string
  - new_password: string
- 响应：ok=true，message="密码已修改,请重新登录"

章节来源
- [src/card_server/internal/core/admin.go:114-118](file://src/card_server/internal/core/admin.go#L114-L118)
- [src/card_server/internal/core/user.go:384-437](file://src/card_server/internal/core/user.go#L384-L437)

#### 账号管理（仅root）
- 列出账号
  - GET /admin/users
  - 响应：ok=true，message为账号列表JSON
- 创建管理员
  - POST /admin/users
  - 请求体：username, new_password
  - 响应：ok=true，message="账号已创建"
- 设置账号状态（启用/禁用）
  - POST /admin/users/{username}/status
  - 请求体：status(active|disabled), version(乐观锁)
  - 响应：ok=true，message="状态已更新"
- 重置账号密码
  - POST /admin/users/{username}/password
  - 请求体：new_password, version
  - 响应：ok=true，message="密码已重置"
- 删除账号
  - POST /admin/users/{username}/delete
  - 请求体：version
  - 响应：ok=true，message="账号已删除"

章节来源
- [src/card_server/internal/core/admin.go:120-147](file://src/card_server/internal/core/admin.go#L120-L147)
- [src/card_server/internal/core/user.go:195-382](file://src/card_server/internal/core/user.go#L195-L382)

#### 授权码管理
- 批量生成授权码
  - POST /admin/cards/generate
  - 请求体：project, count(1..1000), batch, valid_days(≥1), note
  - 响应：ok=true，message为换行分隔的授权码列表
- 查询授权码列表
  - GET /admin/cards?project=...&status=&batch=&key_prefix=&machine=&from=&to=&limit=&cursor=
  - 响应：ok=true，message为分页结果JSON（cards[], next_cursor?）
- 查询单个授权码详情
  - GET /admin/cards/{card_key}?project=...
  - 响应：ok=true，message为Card对象JSON
- 封禁/解封/解绑
  - POST /admin/cards/{card_key}/{ban|unban|unbind}?project=...
  - 请求体：reason
  - 响应：ok=true

章节来源
- [src/card_server/internal/core/admin.go:149-212](file://src/card_server/internal/core/admin.go#L149-L212)
- [src/card_server/internal/core/cardkey.go:69-136](file://src/card_server/internal/core/cardkey.go#L69-L136)
- [src/card_server/internal/core/cardkey.go:156-279](file://src/card_server/internal/core/cardkey.go#L156-L279)

#### 参数库管理
- 读取参数库
  - GET /admin/params?project=...
  - 响应：ok=true，param_version, message=JSON字符串
- 更新参数库（全量替换，版本自增）
  - PUT /admin/params
  - 请求体：project, payload(JSON对象), base_version
  - 响应：ok=true，param_version

章节来源
- [src/card_server/internal/core/admin.go:213-230](file://src/card_server/internal/core/admin.go#L213-L230)
- [src/card_server/internal/core/params.go:21-89](file://src/card_server/internal/core/params.go#L21-L89)

#### 审计查询
- GET /admin/audit?project=__admin__|<project>&card_key=*|<card_key>
- 响应：ok=true，message为审计条目数组JSON

章节来源
- [src/card_server/internal/core/admin.go:231-252](file://src/card_server/internal/core/admin.go#L231-L252)
- [src/card_server/internal/core/audit.go:65-97](file://src/card_server/internal/core/audit.go#L65-L97)

#### 项目清单
- GET /admin/projects
- 响应：ok=true，message为项目号数组JSON

章节来源
- [src/card_server/internal/core/admin.go:253-259](file://src/card_server/internal/core/admin.go#L253-L259)

### 客户端API（/api/cardkey/*）
本地引擎提供的接口，供Flutter壳调用，负责本地激活状态管理与远程授权交互。

- 查询授权码状态
  - GET /api/cardkey/status
  - 响应：{ activated: bool, card_key?: masked, machine_hash?: masked, activated_at?, expires_at?, param_version? }
- 激活授权码
  - POST /api/cardkey/activate
  - 请求体：{ card_key: string }
  - 响应：成功返回状态JSON；失败返回409 + 中文提示
- 取消激活（本地清除）
  - POST /api/cardkey/deactivate
  - 响应：成功返回状态JSON

注意：这些接口是本地HTTP服务，不直接对外网开放；它们会调用远端信封协议完成激活与验证。

章节来源
- [src/user_client/backend/cmd/fengshen-engine/cardkey_api.go:51-85](file://src/user_client/backend/cmd/fengshen-engine/cardkey_api.go#L51-L85)
- [src/user_client/backend/cmd/fengshen-engine/main.go:238-265](file://src/user_client/backend/cmd/fengshen-engine/main.go#L238-L265)

### 信封协议（activate / verify / verify-task）
- 入口：Function URL根路径（/）
- 请求体：Envelope JSON
  - project: string
  - action: "activate" | "verify" | "verify-task"
  - task_info: optional JSON对象（verify-task时由项目策略校验）
  - auth: { card_key, machine_hash, ts(Unix秒), nonce(base64), proof?(activate时) }
- 响应：Resp JSON（见类型定义）
- 安全流程：信封解析→项目注册表校验→授权码归一化→机器码形态校验→action白名单→时间戳窗→卡存在性预读→限频/防爆破→Nonce条件写→业务分发

章节来源
- [src/card_server/internal/core/handler.go:41-105](file://src/card_server/internal/core/handler.go#L41-L105)
- [src/card_server/internal/core/types.go:7-54](file://src/card_server/internal/core/types.go#L7-L54)

## 依赖关系分析
- 管理端与会话：
  - 登录签发HMAC签名会话令牌（含pass_epoch），有效期12小时
  - ResolveSession验签、过期、状态、pass_epoch一致性
- 授权码生命周期：
  - 生成→inactive→绑定后bound→可expire→可ban/unbind
- 参数库：
  - 全量替换，版本自增，并发控制通过base_version乐观锁
- 审计：
  - 所有关键写操作嵌入事务或独立写入审计表，支持按项目/授权码查询

```mermaid
classDiagram
class Server {
+DB
+TableCards
+TableAudit
+TableUsers
+HandleRequest()
+Login()
+IssueSession()
+GenerateCards()
+PutParams()
+AuditList()
}
class User {
+Username
+Role
+Status
+PassEpoch
+Version
}
class Card {
+PK
+Status
+MachineHash
+ValidDays
+ExpiresAt
}
class ParamsRow {
+Version
+Payload
}
Server --> User : "管理"
Server --> Card : "管理"
Server --> ParamsRow : "管理"
```

图表来源
- [src/card_server/internal/core/server.go:13-29](file://src/card_server/internal/core/server.go#L13-L29)
- [src/card_server/internal/core/user.go:30-41](file://src/card_server/internal/core/user.go#L30-L41)
- [src/card_server/internal/core/cardkey.go:23-45](file://src/card_server/internal/core/cardkey.go#L23-L45)
- [src/card_server/internal/core/params.go:15-19](file://src/card_server/internal/core/params.go#L15-L19)

## 性能与限流
- 信封限频
  - activate：按IP 10次/分钟；连续失败10次锁定30分钟
  - verify：按project+card_key+IP 120次/分钟
  - verify-task：按project+card_key+IP 30次/分钟
- 管理端限频
  - 非登录接口：按IP 60次/分钟
  - 登录：按IP 20次/分钟；用户名@IP连续失败10次锁定30分钟
- 存储层
  - 固定窗口计数与TTL自然过期
  - 失败锁通过locked_until字段实现
- 建议
  - 客户端重试需携带新nonce，避免重复消耗
  - 管理端翻页使用next_cursor，避免全量扫描

章节来源
- [src/card_server/internal/core/handler.go:107-144](file://src/card_server/internal/core/handler.go#L107-L144)
- [src/card_server/internal/core/admin.go:46-56](file://src/card_server/internal/core/admin.go#L46-L56)
- [src/card_server/internal/core/ratelimit.go:13-56](file://src/card_server/internal/core/ratelimit.go#L13-L56)

## 故障排查指南
- 常见错误码
  - UNAUTHORIZED：缺少或无效会话令牌/凭证
  - FORBIDDEN：角色不足（如admin访问账号管理）
  - RATE_LIMITED：触发限频或爆破锁
  - SERVER_BUSY：后端繁忙或限频存储异常
  - BAD_REQUEST：请求体非法或缺少必要字段
  - TASK_INFO_INVALID：任务参数校验失败
  - PROJECT_UNKNOWN：未知项目号
  - NO_PARAMS：参数库未配置
- 定位步骤
  - 检查Authorization头格式与Token是否过期
  - 核对project是否在注册表中
  - 查看审计日志确认操作链
  - 关注限频桶与失败锁剩余时间
  - 对verify-task先确认授权码有效再提交task_info

章节来源
- [src/card_server/internal/core/types.go:56-73](file://src/card_server/internal/core/types.go#L56-L73)
- [src/card_server/internal/core/admin.go:46-85](file://src/card_server/internal/core/admin.go#L46-L85)
- [src/card_server/internal/core/handler.go:171-205](file://src/card_server/internal/core/handler.go#L171-L205)

## 结论
本API体系通过信封协议与严格的安全闸门（时间戳窗、Nonce、限频、防爆破、角色权限）保障授权码平台的安全性与稳定性。管理端提供完整的账号、授权码、参数库与审计能力；客户端本地引擎简化了激活流程并提供友好反馈。建议在生产环境严格配置MASTER_KEY/SESSION_KEY，合理设置项目注册表，并结合审计进行持续监控。

## 附录：调用示例

以下示例展示如何使用不同语言调用关键接口。实际使用时请将BASE_URL替换为部署地址，并按接口要求填充请求体与头部。

- 管理端登录（Node.js）
  - 方法：POST
  - 路径：/admin/login
  - 请求体：{ username, password }
  - 成功后从message中解析token，后续请求携带Authorization: Bearer <token>

- 管理端生成授权码（Python requests）
  - 方法：POST
  - 路径：/admin/cards/generate
  - 请求体：{ project, count, batch, valid_days, note }
  - 成功后从message中按行拆分得到授权码列表

- 管理端查询授权码列表（curl）
  - 方法：GET
  - 路径：/admin/cards?project=PROJ&limit=50
  - 头部：Authorization: Bearer <token>
  - 若返回next_cursor，下次请求带上cursor继续翻页

- 客户端激活授权码（Flutter/Dart）
  - 方法：POST
  - 路径：/api/cardkey/activate
  - 请求体：{ card_key }
  - 成功后返回本地激活状态（含脱敏字段）

- 信封协议激活（Go net/http）
  - 方法：POST
  - 路径：/
  - 请求体：Envelope JSON（project, action="activate", auth={card_key,machine_hash,ts,nonce}）
  - 成功后从响应中获取param_key与expires_at

章节来源
- [src/card_server/internal/core/admin.go:265-308](file://src/card_server/internal/core/admin.go#L265-L308)
- [src/card_server/internal/core/admin.go:149-161](file://src/card_server/internal/core/admin.go#L149-L161)
- [src/card_server/internal/core/admin.go:162-176](file://src/card_server/internal/core/admin.go#L162-L176)
- [src/user_client/backend/cmd/fengshen-engine/cardkey_api.go:55-75](file://src/user_client/backend/cmd/fengshen-engine/cardkey_api.go#L55-L75)
- [src/card_server/internal/core/handler.go:97-104](file://src/card_server/internal/core/handler.go#L97-L104)