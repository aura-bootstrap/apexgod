# API网关配置

<cite>
**本文引用的文件**
- [src/card_server/deploy/template.yaml](file://src/card_server/deploy/template.yaml)
- [src/card_server/cmd/cardserver/main.go](file://src/card_server/cmd/cardserver/main.go)
- [src/card_server/internal/core/handler.go](file://src/card_server/internal/core/handler.go)
- [src/card_server/internal/core/admin.go](file://src/card_server/internal/core/admin.go)
- [src/card_server/internal/core/server.go](file://src/card_server/internal/core/server.go)
- [src/card_server/internal/core/types.go](file://src/card_server/internal/core/types.go)
- [installer/card_server/README.md](file://installer/card_server/README.md)
- [installer/card_server/deploy.ps1](file://installer/card_server/deploy.ps1)
</cite>

## 目录
1. [简介](#简介)
2. [项目结构](#项目结构)
3. [核心组件](#核心组件)
4. [架构总览](#架构总览)
5. [详细组件分析](#详细组件分析)
6. [依赖关系分析](#依赖关系分析)
7. [性能与容量规划](#性能与容量规划)
8. [故障排查指南](#故障排查指南)
9. [结论](#结论)
10. [附录](#附录)

## 简介
本文件面向“API网关配置”目标，结合仓库中实际实现，说明该服务不使用传统 API Gateway，而是通过 AWS Lambda Function URL 直接暴露公网 HTTPS 入口。文档覆盖：
- Lambda Function URL 的配置、CORS、访问控制策略
- 路由规则、路径参数与查询参数的处理方法
- 请求验证、响应格式化和错误处理机制
- 安全配置（密钥管理、会话鉴权、限流防重放）
- 版本管理、灰度发布与流量控制的实施方案
- 监控告警、日志收集与性能分析建议

## 项目结构
- 部署模板与脚本位于 deploy 与 installer 目录，定义 Lambda、DynamoDB 表、Function URL、CORS 与 IAM 权限。
- 运行时入口在 cmd/cardserver/main.go，负责接收 Lambda Function URL 事件并调用 core 层统一处理器。
- 业务路由与鉴权逻辑集中在 internal/core 下的 handler.go、admin.go、types.go 等文件中。

```mermaid
graph TB
Client["客户端/管理端"] --> URL["Lambda Function URL<br/>HTTPS 公网入口"]
URL --> Lambda["Lambda 函数<br/>provided.al2023 arm64"]
Lambda --> Core["core 统一入口<br/>HandleRequest / handleAdmin"]
Core --> DDB["DynamoDB 三表<br/>授权码/审计/管理员账户"]
Core --> SSM["SSM Parameter Store<br/>机密(部署期注入环境变量)"]
```

图表来源
- [src/card_server/deploy/template.yaml:87-145](file://src/card_server/deploy/template.yaml#L87-L145)
- [src/card_server/cmd/cardserver/main.go:1-36](file://src/card_server/cmd/cardserver/main.go#L1-L36)
- [src/card_server/internal/core/handler.go:40-105](file://src/card_server/internal/core/handler.go#L40-L105)

章节来源
- [src/card_server/deploy/template.yaml:1-145](file://src/card_server/deploy/template.yaml#L1-L145)
- [src/card_server/cmd/cardserver/main.go:1-36](file://src/card_server/cmd/cardserver/main.go#L1-L36)

## 核心组件
- Lambda Function URL：作为唯一公网入口，AuthType=NONE，由应用层完成鉴权；开启 CORS 允许管理端 Web 源。
- 统一请求抽象 Request：包含 Method、Path、Body、SourceIP、AuthHeader，供本地与 Lambda 入口共用。
- 信封协议 Envelope/Auth：客户端统一请求体，包含 project、action、auth（card_key、machine_hash、ts、nonce 等）。
- 管理 API：/admin/* 前缀走管理路由，含登录、账号管理、业务数据管理、审计查询等。
- 错误码与响应：统一 Resp 结构，ok/code/message 及业务字段；服务端错误映射为 HTTP 状态码。

章节来源
- [src/card_server/internal/core/handler.go:20-35](file://src/card_server/internal/core/handler.go#L20-L35)
- [src/card_server/internal/core/types.go:7-46](file://src/card_server/internal/core/types.go#L7-L46)
- [src/card_server/internal/core/admin.go:10-15](file://src/card_server/internal/core/admin.go#L10-L15)
- [src/card_server/internal/core/types.go:56-73](file://src/card_server/internal/core/types.go#L56-L73)

## 架构总览
系统采用“无 API Gateway + Lambda Function URL”的极简架构，所有鉴权、限流、审计均在应用层实现。

```mermaid
sequenceDiagram
participant C as "客户端/管理端"
participant F as "Lambda Function URL"
participant M as "cmd/cardserver/main.handle"
participant H as "core.HandleRequest"
participant A as "core.handleAdmin"
participant DB as "DynamoDB"
C->>F : POST / 或 GET /admin/...
F->>M : LambdaFunctionURLRequest(v2)
M->>H : 解析信封/路径/查询/头
alt 管理路由 /admin/*
H->>A : 鉴权+角色闸+路由分发
A->>DB : 读取/写入账号、业务数据、审计
A-->>H : Resp
else 业务信封
H->>H : 校验信封/时间窗/限频/防重放
H->>DB : 预读卡存在性/事务写
H-->>C : Resp
end
```

图表来源
- [src/card_server/cmd/cardserver/main.go:1-36](file://src/card_server/cmd/cardserver/main.go#L1-L36)
- [src/card_server/internal/core/handler.go:40-105](file://src/card_server/internal/core/handler.go#L40-L105)
- [src/card_server/internal/core/admin.go:36-85](file://src/card_server/internal/core/admin.go#L36-L85)

## 详细组件分析

### Lambda Function URL 配置与CORS
- 使用 SAM 模板创建 Lambda 函数与 Function URL，设置 AuthType=NONE，由应用层鉴权。
- CORS 允许指定来源（默认 *），方法与方法头允许通配，便于管理端 Web 跨域调用。
- 输出 FunctionUrl 供客户端与管理端配置 baseUrl。

章节来源
- [src/card_server/deploy/template.yaml:105-116](file://src/card_server/deploy/template.yaml#L105-L116)
- [src/card_server/deploy/template.yaml:141-145](file://src/card_server/deploy/template.yaml#L141-L145)

### 路由规则与路径参数
- 非 /admin/* 的请求按信封 action 分发：activate、verify、verify-task。
- /admin/* 管理路由：
  - /admin/login：POST，登录获取会话令牌
  - /admin/me：GET，当前会话信息
  - /admin/password：POST，修改密码
  - /admin/logout：POST，吊销会话
  - /admin/users：账号管理（root 专用）
  - /admin/cards：授权码生成/查询/封禁/解绑
  - /admin/params：参数库 PUT/GET
  - /admin/audit：审计查询
  - /admin/projects：项目清单
- 路径段拆分与首段识别由 adminParts 实现；query 参数统一解析。

章节来源
- [src/card_server/internal/core/handler.go:41-44](file://src/card_server/internal/core/handler.go#L41-L44)
- [src/card_server/internal/core/admin.go:36-85](file://src/card_server/internal/core/admin.go#L36-L85)
- [src/card_server/internal/core/admin.go:310-341](file://src/card_server/internal/core/admin.go#L310-L341)

### 查询参数与路径参数处理
- 管理端 query 参数通过 parseQuery 进行 URL 解码与键值提取，支持游标、批次名等含特殊字符的值。
- 路径参数通过 adminParts 拆分为段序列，再根据段数与段名匹配具体操作。

章节来源
- [src/card_server/internal/core/admin.go:310-341](file://src/card_server/internal/core/admin.go#L310-L341)

### 请求验证
- 信封必填字段校验：project、action、card_key、machine_hash 形态校验。
- action 白名单限制：仅 activate、verify、verify-task。
- 时间窗 CheckTS：拒绝时钟漂移与重放。
- 任务参数 task_info 校验：由项目策略 ValidateTaskInfo 校验。

章节来源
- [src/card_server/internal/core/handler.go:45-71](file://src/card_server/internal/core/handler.go#L45-L71)
- [src/card_server/internal/core/types.go:7-28](file://src/card_server/internal/core/types.go#L7-L28)

### 响应格式化与错误处理
- 统一 Resp 结构：ok、code、message 及业务字段（如 param_key、expires_at、param_pack）。
- 错误码集中定义：CARD_NOT_FOUND、RATE_LIMITED、UNAUTHORIZED、FORBIDDEN、SERVER_BUSY 等。
- 入口将错误码映射为 HTTP 状态码（如 401、403、409、429、503、400）。

章节来源
- [src/card_server/internal/core/types.go:30-73](file://src/card_server/internal/core/types.go#L30-L73)
- [src/card_server/cmd/cardserver/main.go:100-110](file://src/card_server/cmd/cardserver/main.go#L100-L110)

### 安全配置与访问控制
- 访问控制：Function URL 不启用内置鉴权（AuthType=NONE），由应用层实现：
  - 管理端：基于会话令牌的鉴权（登录后签发 token，服务端可吊销）
  - 业务端：基于授权码 card_key 与机器码 machine_hash 的信封鉴权
- 限流与防爆破：
  - 激活：按 IP 限流 10/min，连续失败 10 次锁 30min
  - 校验：按授权码+IP 120/min
  - 参数下发：按授权码+IP 30/min
  - 登录：每 IP 总量 20/min，用户名@IP 连续失败 10 次锁 30min
- 防重放：CheckNonce 烧 nonce，过闸后才消耗写，失败也消耗以强制客户端重试换新 nonce。
- 密钥管理：
  - 环境变量注入：ADMIN_ROOT_PASSWORD、SESSION_KEY、MASTER_KEY
  - 部署期从同区 SSM SecureString 读取，不落盘到代码仓库

章节来源
- [src/card_server/internal/core/handler.go:87-144](file://src/card_server/internal/core/handler.go#L87-L144)
- [src/card_server/internal/core/admin.go:41-56](file://src/card_server/internal/core/admin.go#L41-L56)
- [src/card_server/internal/core/server.go:31-70](file://src/card_server/internal/core/server.go#L31-L70)
- [installer/card_server/README.md:16-28](file://installer/card_server/README.md#L16-L28)

### CORS 设置
- 通过 FunctionUrlConfig.Cors 配置 AllowOrigins、AllowMethods、AllowHeaders。
- 默认 AllowOrigins=*，生产建议限定管理端域名。

章节来源
- [src/card_server/deploy/template.yaml:107-116](file://src/card_server/deploy/template.yaml#L107-L116)

### 版本管理、灰度发布与流量控制
- 版本管理：
  - 参数库带 Version 字段，下发时返回 ParamVersion，客户端需携带 BaseVersion 做乐观锁更新。
  - 信封协议版本 v 在 ParamPack 中声明。
- 灰度发布：
  - 使用 Lambda 别名与 Function URL 别名，配合部署脚本切换流量（例如先切小比例流量到新版本，观察指标后全量）。
  - 通过 SAM 部署新函数并发布新版本，逐步替换别名指向。
- 流量控制：
  - 应用层限流已实现（按动作/IP/授权码分桶），必要时可在 Lambda 层面增加并发限制（Reserved Concurrency）保护后端。

章节来源
- [src/card_server/internal/core/types.go:43-54](file://src/card_server/internal/core/types.go#L43-L54)
- [src/card_server/internal/core/admin.go:213-230](file://src/card_server/internal/core/admin.go#L213-L230)
- [src/card_server/deploy/template.yaml:87-105](file://src/card_server/deploy/template.yaml#L87-L105)

### 监控告警、日志收集与性能分析
- 日志：
  - 使用标准 log 包输出关键路径（限频异常、内部错误等），可通过 CloudWatch Logs 收集与分析。
- 指标与告警：
  - 建议采集 Lambda 错误率、超时率、冷启动次数、DDB 读写延迟与 RCU/WCU 使用率，设置阈值告警。
- 性能分析：
  - 关注信封管线中的 DDB 读写点（预读、限频、事务写），优化热点 key 与索引。
  - 合理设置 MemorySize 与 Timeout，避免冷启动抖动影响。

章节来源
- [src/card_server/internal/core/handler.go:107-144](file://src/card_server/internal/core/handler.go#L107-L144)
- [src/card_server/deploy/template.yaml:95-105](file://src/card_server/deploy/template.yaml#L95-L105)

## 依赖关系分析
- 部署依赖：SAM 模板定义 Lambda、DynamoDB 表、Function URL、IAM 策略。
- 运行依赖：环境变量注入密钥与表名；DDB 客户端用于数据存取。
- 模块耦合：cmd 仅负责事件适配与 HTTP 状态码映射；core 承载全部业务逻辑与路由。

```mermaid
graph LR
TPL["template.yaml"] --> L["Lambda 函数"]
TPL --> D1["DynamoDB 表: cards"]
TPL --> D2["DynamoDB 表: audit"]
TPL --> D3["DynamoDB 表: users"]
L --> CORE["core 层"]
CORE --> D1
CORE --> D2
CORE --> D3
```

图表来源
- [src/card_server/deploy/template.yaml:32-140](file://src/card_server/deploy/template.yaml#L32-L140)

章节来源
- [src/card_server/deploy/template.yaml:32-140](file://src/card_server/deploy/template.yaml#L32-L140)
- [src/card_server/internal/core/server.go:31-70](file://src/card_server/internal/core/server.go#L31-L70)

## 性能与容量规划
- 计算资源：arm64 Graviton 更经济；MemorySize 与 Timeout 根据负载调优。
- 存储与吞吐：DynamoDB 按需计费，注意热点 key 与 GSI 设计；审计表只追加不可改。
- 限流策略：按动作/IP/授权码分桶，防止恶意刷接口；DDB 抖动时 fail-closed 拒绝而非放行。
- 缓存与幂等：利用 nonce 防重放；参数库版本控制减少无效下发。

章节来源
- [src/card_server/deploy/template.yaml:91-105](file://src/card_server/deploy/template.yaml#L91-L105)
- [src/card_server/internal/core/handler.go:87-144](file://src/card_server/internal/core/handler.go#L87-L144)

## 故障排查指南
- 常见错误码：
  - BAD_REQUEST：请求体非法或缺少必填字段
  - UNAUTHORIZED：未认证或会话失效
  - FORBIDDEN：角色不足
  - RATE_LIMITED：触发限流
  - SERVER_BUSY：服务端繁忙或存储异常
  - CARD_NOT_FOUND/CARD_BANNED/CARD_EXPIRED：授权码状态问题
- 定位步骤：
  - 检查 Function URL 是否可达、CORS 是否允许
  - 查看 Lambda 日志，确认错误码与消息
  - 核对环境变量与 SSM 密钥是否正确注入
  - 检查 DynamoDB 表是否存在与权限是否足够

章节来源
- [src/card_server/internal/core/types.go:56-73](file://src/card_server/internal/core/types.go#L56-L73)
- [src/card_server/cmd/cardserver/main.go:100-110](file://src/card_server/cmd/cardserver/main.go#L100-L110)

## 结论
本项目通过 Lambda Function URL 提供简洁高效的 API 入口，结合应用层鉴权、限流与审计，满足安全与合规要求。部署模板清晰定义了资源与权限，便于快速交付与迭代。建议在生产环境细化 CORS、引入别名灰度与完善的监控告警体系，以提升稳定性与可观测性。

## 附录
- 部署流程参考：
  - 首次部署：构建 bootstrap、打包 function.zip、sam deploy 创建资源与 Function URL
  - 日常更新：update-function-code 仅换代码，快速生效
- 密钥管理：
  - 通过 SSM SecureString 存储敏感信息，部署时读取并注入环境变量
  - 轮换密钥会使会话失效，需谨慎操作

章节来源
- [installer/card_server/deploy.ps1:1-174](file://installer/card_server/deploy.ps1#L1-L174)
- [installer/card_server/README.md:1-32](file://installer/card_server/README.md#L1-L32)