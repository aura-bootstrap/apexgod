# CloudFormation模板配置

<cite>
**本文引用的文件**
- [template.yaml](file://src/card_server/deploy/template.yaml)
- [deploy.ps1](file://installer/card_server/deploy.ps1)
- [ssm_seed.ps1](file://installer/card_server/ssm_seed.ps1)
- [deploy.sh](file://src/card_server/deploy/deploy.sh)
- [cardserver main.go](file://src/card_server/cmd/cardserver/main.go)
- [audit.go](file://src/card_server/internal/core/audit.go)
- [cardkey.go](file://src/card_server/internal/core/cardkey.go)
- [user.go](file://src/card_server/internal/core/user.go)
- [params.go](file://src/card_server/internal/core/params.go)
</cite>

## 目录
1. [简介](#简介)
2. [项目结构](#项目结构)
3. [核心组件](#核心组件)
4. [架构总览](#架构总览)
5. [详细组件分析](#详细组件分析)
6. [依赖关系分析](#依赖关系分析)
7. [性能与成本考量](#性能与成本考量)
8. [故障排查指南](#故障排查指南)
9. [结论](#结论)
10. [附录：参数与输出清单](#附录参数与输出清单)

## 简介
本文件面向使用 AWS SAM/CloudFormation 部署 cardserver 的工程师，系统化说明 template.yaml 中的资源定义、参数化机密传递、SAM 扩展用法、事件与权限策略、以及自定义资源配置方法。同时提供模板验证、错误排查和版本管理的实践建议，帮助你在全球账号（ap-east-1）环境下安全、可重复地交付服务。

## 项目结构
- 部署模板位于 src/card_server/deploy/template.yaml，描述 Lambda 函数、DynamoDB 表、IAM 权限与 Function URL。
- 部署脚本：
  - Windows: installer/card_server/deploy.ps1（首次创建栈并注入参数；日常仅更新代码）
  - Linux/macOS: src/card_server/deploy/deploy.sh（等价流程）
- 机密管理：installer/card_server/ssm_seed.ps1 将敏感参数写入同区 SSM SecureString，供部署时读取。
- 应用入口：src/card_server/cmd/cardserver/main.go 作为 Lambda 启动入口，处理 Function URL 请求。

```mermaid
graph TB
subgraph "部署产物"
TPL["template.yaml"]
ZIP["function.zip(bootstrap)"]
end
subgraph "AWS 资源"
FN["Lambda 函数<br/>provided.al2023/arm64"]
DDB1["DynamoDB 表: 授权码"]
DDB2["DynamoDB 表: 审计"]
DDB3["DynamoDB 表: 管理员账户"]
URL["Function URL(HTTPS, 无 API Gateway)"]
end
subgraph "机密存储"
SSM["SSM Parameter Store<br/>SecureString"]
end
TPL --> FN
ZIP --> FN
FN --> DDB1
FN --> DDB2
FN --> DDB3
URL --> FN
SSM --> |部署期注入| TPL
```

图表来源
- [template.yaml:87-144](file://src/card_server/deploy/template.yaml#L87-L144)
- [deploy.ps1:117-158](file://installer/card_server/deploy.ps1#L117-L158)
- [deploy.sh:39-61](file://src/card_server/deploy/deploy.sh#L39-L61)
- [ssm_seed.ps1:54-80](file://installer/card_server/ssm_seed.ps1#L54-L80)

章节来源
- [template.yaml:1-31](file://src/card_server/deploy/template.yaml#L1-L31)
- [deploy.ps1:1-32](file://installer/card_server/deploy.ps1#L1-L32)
- [deploy.sh:1-17](file://src/card_server/deploy/deploy.sh#L1-L17)
- [ssm_seed.ps1:1-25](file://installer/card_server/ssm_seed.ps1#L1-L25)

## 核心组件
- 计算：Lambda 函数（provided.al2023，arm64，最小包 bootstrap），通过 Function URL 暴露公网 HTTPS 接口，CORS 由模板参数控制。
- 存储：三张 DynamoDB 表（授权码、审计、管理员账户），按需计费，开启点时间恢复；授权码表启用 TTL。
- 权限：最小权限 IAM 策略，包含 DynamoDB CRUD 与跨表事务 TransactWriteItems 的细粒度授权；审计表追加不可改。
- 机密：通过 Parameters（NoEcho）传入 AdminRootPassword、SessionKey、MasterKey；真实值来自同区 SSM SecureString，部署时注入环境变量。

章节来源
- [template.yaml:11-31](file://src/card_server/deploy/template.yaml#L11-L31)
- [template.yaml:32-86](file://src/card_server/deploy/template.yaml#L32-L86)
- [template.yaml:87-144](file://src/card_server/deploy/template.yaml#L87-L144)

## 架构总览
- 入口：客户端/管理端通过 Lambda Function URL 访问，无需 API Gateway。
- 鉴权：应用层实现会话令牌校验与授权码信封校验；CORS 允许指定源。
- 数据：所有写操作以跨表事务形式进行，业务项与审计项原子一致；审计表只增不删。
- 机密：部署期从 SSM 读取并注入到 Lambda 环境变量；运行时不落地明文到模板或仓库。

```mermaid
sequenceDiagram
participant Client as "客户端/管理端"
participant URL as "Lambda Function URL"
participant Fn as "Lambda(bootstrap)"
participant DDB as "DynamoDB(三表)"
participant SSM as "SSM(部署期)"
Note over SSM,Fn : 首次部署时从 SSM 读取机密并注入环境变量
Client->>URL : HTTPS 请求(payload v2)
URL->>Fn : 转发请求
Fn->>DDB : 读/写(含跨表事务)
DDB-->>Fn : 结果
Fn-->>Client : 响应(JSON)
```

图表来源
- [template.yaml:87-144](file://src/card_server/deploy/template.yaml#L87-L144)
- [deploy.ps1:117-158](file://installer/card_server/deploy.ps1#L117-L158)
- [deploy.sh:39-61](file://src/card_server/deploy/deploy.sh#L39-L61)
- [ssm_seed.ps1:54-80](file://installer/card_server/ssm_seed.ps1#L54-L80)

## 详细组件分析

### 参数化配置与机密传递
- 模板参数（Parameters）
  - AdminRootPassword：超级管理员 root 初始密码，长度≥8，NoEcho。
  - SessionKey：会话 HMAC 签名密钥，32 字节原文或 base64(32 字节)，NoEcho。
  - MasterKey：信封加密主密钥，32 字节原文或 base64(32 字节)，NoEcho。
  - AdminWebOrigin：管理端 Web 托管源，用于 CORS AllowOrigins，默认 *。
- 机密来源与优先级
  - 环境变量 > 同区 SSM SecureString(/fengshen-cardkey/*) > 交互输入（首次部署）。
  - deploy.ps1 在首次部署时自动生成 SESSION_KEY 并写回 SSM（轮换会使全部会话失效）。
- 注入方式
  - 模板中通过 Environment Variables 将参数映射为运行时环境变量，供 Lambda 读取。

章节来源
- [template.yaml:11-31](file://src/card_server/deploy/template.yaml#L11-L31)
- [template.yaml:97-104](file://src/card_server/deploy/template.yaml#L97-L104)
- [deploy.ps1:46-73](file://installer/card_server/deploy.ps1#L46-L73)
- [deploy.ps1:117-158](file://installer/card_server/deploy.ps1#L117-L158)
- [ssm_seed.ps1:34-80](file://installer/card_server/ssm_seed.ps1#L34-L80)

### DynamoDB 表设计
- 授权码表（dynamo_fengshen_cardkey）
  - 主键：pk（S）
  - GSI1：gsi1pk（S）+ gsi1sk（N）
  - GSI2：gsi2pk（S）
  - TTL：字段 ttl，按过期清理授权码
  - 点时间恢复：开启
- 审计表（dynamo_fengshen_cardkey_audit）
  - 复合主键：pk（S）+ sk（S）
  - 只增：条件表达式保证同键不覆盖
  - 点时间恢复：开启
- 管理员账户表（dynamo_fengshen_admin_user）
  - 主键：username（S）
  - 点时间恢复：开启

```mermaid
erDiagram
CARDKEY {
string pk PK
string gsi1pk
number gsi1sk
string gsi2pk
number ttl
}
AUDIT {
string pk PK
string sk PK
string actor
string action
string project
string reason
string detail
}
ADMIN_USER {
string username PK
}
```

图表来源
- [template.yaml:32-86](file://src/card_server/deploy/template.yaml#L32-L86)

章节来源
- [template.yaml:32-86](file://src/card_server/deploy/template.yaml#L32-L86)
- [cardkey.go:85-136](file://src/card_server/internal/core/cardkey.go#L85-L136)
- [audit.go:17-63](file://src/card_server/internal/core/audit.go#L17-L63)
- [user.go:288-307](file://src/card_server/internal/core/user.go#L288-L307)
- [params.go:70-89](file://src/card_server/internal/core/params.go#L70-L89)

### Lambda 函数与 Function URL
- 运行时：provided.al2023，arm64，Handler=bootstrap，内存 256MB，超时 10s。
- 代码包：dist/function.zip（仅含 bootstrap，强制可执行位）。
- 事件模型：Lambda Function URL payload v2（LambdaFunctionURLRequest），路径与查询串取自 RawPath/RawQueryString。
- 暴露方式：Function URL（AuthType=NONE），CORS 由 AdminWebOrigin 控制。

```mermaid
flowchart TD
Start(["请求进入"]) --> Parse["解析 payload v2<br/>RawPath / RawQueryString"]
Parse --> Auth["应用层鉴权<br/>会话令牌/授权码信封"]
Auth --> DB["DynamoDB 读写(含跨表事务)"]
DB --> Resp["返回 JSON 响应"]
```

图表来源
- [template.yaml:87-115](file://src/card_server/deploy/template.yaml#L87-L115)
- [cardserver main.go:1-36](file://src/card_server/cmd/cardserver/main.go#L1-L36)

章节来源
- [template.yaml:87-115](file://src/card_server/deploy/template.yaml#L87-L115)
- [cardserver main.go:1-36](file://src/card_server/cmd/cardserver/main.go#L1-L36)

### 权限策略（IAM）
- 最小权限原则：
  - 对授权码表与管理员表授予 DynamoDBCrudPolicy（CRUD）。
  - 显式授予跨表事务 TransactWriteItems 权限（因 SAM 内置策略不包含该动作）。
  - 审计表仅允许 PutItem、TransactWriteItems、Query（追加不可改）。
- 资源范围：精确到各表的 ARN，避免宽泛授权。

```mermaid
classDiagram
class Policy {
+DynamoDBCrudPolicy(CardkeyTable)
+DynamoDBCrudPolicy(AdminUserTable)
+Statement(TransactWriteAllTables)
+Statement(AuditAppendOnly)
}
```

图表来源
- [template.yaml:116-139](file://src/card_server/deploy/template.yaml#L116-L139)

章节来源
- [template.yaml:116-139](file://src/card_server/deploy/template.yaml#L116-L139)

### 事件映射与调用链
- 入口：Function URL 接收 HTTP 请求，转换为 LambdaFunctionURLRequest(v2)。
- 处理：应用层路由至对应处理器，执行业务逻辑（生成/激活/禁用授权码、参数下发等）。
- 数据一致性：关键写操作通过 TransactWriteItems 将业务项与审计项写入同一事务，确保一致性与可追溯性。

```mermaid
sequenceDiagram
participant C as "客户端"
participant F as "Lambda"
participant A as "应用层"
participant D as "DynamoDB"
C->>F : HTTP 请求
F->>A : 解析 payload v2
A->>D : TransactWriteItems(业务+审计)
D-->>A : 成功/失败
A-->>C : 响应
```

图表来源
- [cardkey.go:85-136](file://src/card_server/internal/core/cardkey.go#L85-L136)
- [audit.go:17-63](file://src/card_server/internal/core/audit.go#L17-L63)
- [user.go:288-307](file://src/card_server/internal/core/user.go#L288-L307)
- [params.go:70-89](file://src/card_server/internal/core/params.go#L70-L89)

章节来源
- [cardkey.go:85-136](file://src/card_server/internal/core/cardkey.go#L85-L136)
- [audit.go:17-63](file://src/card_server/internal/core/audit.go#L17-L63)
- [user.go:288-307](file://src/card_server/internal/core/user.go#L288-L307)
- [params.go:70-89](file://src/card_server/internal/core/params.go#L70-L89)

### 自定义资源配置方法与最佳实践
- 新增 DynamoDB 表
  - 在 Resources 下新增 Table 定义，设置 KeySchema、AttributeDefinitions、TTL、PointInTimeRecoverySpecification。
  - 在 Functions.Policies 中补充最小权限（如 DynamoDBCrudPolicy 或 Statement）。
- 新增 Lambda 函数
  - 使用 AWS::Serverless::Function 定义 Runtime、Architectures、CodeUri、Environment、FunctionUrlConfig。
  - 如需多环境，可通过 Parameters 与 Outputs 组合实现。
- 调整 CORS
  - 修改 FunctionUrlConfig.Cors.AllowOrigins，结合 AdminWebOrigin 参数化。
- 机密管理
  - 始终通过 SSM SecureString 管理，部署脚本优先从环境变量或 SSM 读取，禁止入库。
  - 定期轮换 SessionKey/MasterKey，注意轮换影响范围（会话失效、历史参数解密失败）。

章节来源
- [template.yaml:32-86](file://src/card_server/deploy/template.yaml#L32-L86)
- [template.yaml:87-144](file://src/card_server/deploy/template.yaml#L87-L144)
- [deploy.ps1:46-73](file://installer/card_server/deploy.ps1#L46-L73)
- [ssm_seed.ps1:54-80](file://installer/card_server/ssm_seed.ps1#L54-L80)

## 依赖关系分析
- 模板与脚本
  - deploy.ps1/deploy.sh 负责编译打包 function.zip，并通过 sam deploy/aws lambda update-function-code 完成部署。
  - ssm_seed.ps1 负责将敏感参数写入 SSM，供首次部署或轮换使用。
- 运行时依赖
  - Lambda 函数依赖三个 DynamoDB 表，并通过 Function URL 对外暴露。
  - 应用层通过 TransactWriteItems 保证业务与审计的一致性。

```mermaid
graph LR
PS["deploy.ps1"] --> TPL["template.yaml"]
SH["deploy.sh"] --> TPL
SSM["ssm_seed.ps1"] --> PS
PS --> FN["Lambda 函数"]
SH --> FN
FN --> DDB["DynamoDB 三表"]
```

图表来源
- [deploy.ps1:117-174](file://installer/card_server/deploy.ps1#L117-L174)
- [deploy.sh:39-72](file://src/card_server/deploy/deploy.sh#L39-L72)
- [ssm_seed.ps1:54-80](file://installer/card_server/ssm_seed.ps1#L54-L80)
- [template.yaml:87-144](file://src/card_server/deploy/template.yaml#L87-L144)

章节来源
- [deploy.ps1:117-174](file://installer/card_server/deploy.ps1#L117-L174)
- [deploy.sh:39-72](file://src/card_server/deploy/deploy.sh#L39-L72)
- [ssm_seed.ps1:54-80](file://installer/card_server/ssm_seed.ps1#L54-L80)
- [template.yaml:87-144](file://src/card_server/deploy/template.yaml#L87-L144)

## 性能与成本考量
- 计算
  - provided.al2023 + arm64 二进制，冷启动快、内存 256MB、超时 10s，适合轻量 API。
  - 仅使用 Function URL，省去 API Gateway 阶段前缀与网关费用。
- 存储
  - DynamoDB 按需计费，减少闲置成本；开启点时间恢复提升容灾能力。
  - 授权码表 TTL 自动清理过期条目，控制存储增长。
- 网络
  - 全球账号 ap-east-1，延迟与合规需结合业务评估；必要时考虑多区域复制与边缘缓存。

[本节为通用指导，不直接分析具体文件]

## 故障排查指南
- 首次部署失败
  - 检查 aws/sam/cli 是否安装且具备相应权限（IAM、SSM、Lambda、DynamoDB、CloudFormation）。
  - 确认 SSM 参数齐全（admin-root-password、session-key、master-key），否则回退 guided 模式。
- TTL 未生效
  - 部署后核验授权码表 TTL 状态必须为 ENABLED；若未生效，检查模板 TimeToLiveSpecification 与部署区域。
- 权限不足（AccessDenied）
  - 确认 IAM 策略包含 TransactWriteItems 与审计表追加权限；审计表不允许 Update/Delete。
- 会话失效或鉴权异常
  - 检查 SessionKey 是否正确注入；轮换会导致全部会话失效，需重新签发。
- 代码更新未生效
  - 使用 update-function-code 发布新版本并等待 function-updated；确认 zip 内 bootstrap 可执行位正确。

章节来源
- [deploy.ps1:117-174](file://installer/card_server/deploy.ps1#L117-L174)
- [deploy.sh:39-72](file://src/card_server/deploy/deploy.sh#L39-L72)
- [template.yaml:116-139](file://src/card_server/deploy/template.yaml#L116-L139)
- [template.yaml:57-59](file://src/card_server/deploy/template.yaml#L57-L59)

## 结论
本模板以最小化资源（Lambda + DynamoDB + Function URL）构建 cardserver，配合 SSM 机密管理与严格 IAM 策略，实现安全、可观测、可扩展的无服务器部署。通过参数化与脚本化流程，支持首次一键部署与日常快速迭代。建议在变更时遵循“先验证、再灰度、后全量”的原则，并结合审计表与日志进行持续监控。

[本节为总结，不直接分析具体文件]

## 附录：参数与输出清单
- 模板参数（Parameters）
  - AdminRootPassword：超级管理员 root 初始密码（长度≥8，NoEcho）
  - SessionKey：会话 HMAC 签名密钥（32 字节原文或 base64(32 字节)，NoEcho）
  - MasterKey：信封加密主密钥（32 字节原文或 base64(32 字节)，NoEcho）
  - AdminWebOrigin：管理端 Web 托管源（CORS AllowOrigins，默认 *）
- 输出（Outputs）
  - FunctionUrl：Lambda Function URL 入口地址（客户端 baseUrl）

章节来源
- [template.yaml:11-31](file://src/card_server/deploy/template.yaml#L11-L31)
- [template.yaml:141-144](file://src/card_server/deploy/template.yaml#L141-L144)