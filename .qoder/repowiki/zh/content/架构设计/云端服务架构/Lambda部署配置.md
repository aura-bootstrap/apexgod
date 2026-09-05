# Lambda部署配置

<cite>
**本文引用的文件**
- [template.yaml](file://src/card_server/deploy/template.yaml)
- [deploy.sh](file://src/card_server/deploy/deploy.sh)
- [deploy.ps1](file://installer/card_server/deploy.ps1)
- [ssm_seed.ps1](file://installer/card_server/ssm_seed.ps1)
- [main.go](file://src/card_server/cmd/cardserver/main.go)
- [server.go](file://src/card_server/internal/core/server.go)
- [params.go](file://src/card_server/internal/core/params.go)
- [types.go](file://src/card_server/internal/core/types.go)
- [README.md](file://src/card_server/deploy/README.md)
</cite>

## 目录
1. [简介](#简介)
2. [项目结构](#项目结构)
3. [核心组件](#核心组件)
4. [架构总览](#架构总览)
5. [详细组件分析](#详细组件分析)
6. [依赖关系分析](#依赖关系分析)
7. [性能与容量规划](#性能与容量规划)
8. [监控与可观测性](#监控与可观测性)
9. [故障排除指南](#故障排除指南)
10. [结论](#结论)
11. [附录：环境变量与密钥管理](#附录环境变量与密钥管理)

## 简介
本文件面向在 AWS 上部署 cardserver（授权码鉴权与参数下发平台）的工程师，聚焦于基于 SAM/CloudFormation 的 Lambda 部署配置。内容涵盖 CloudFormation 模板结构与选项、函数定义、环境变量与 IAM 权限、构建与发布流程、版本管理与回滚策略，以及性能调优、监控与排障建议。目标读者既包括运维与 DevOps 人员，也包括后端开发者。

## 项目结构
cardserver 的部署由以下关键部分组成：
- 基础设施即代码：SAM 模板 template.yaml，声明 DynamoDB 表、Lambda 函数、Function URL、IAM 权限等。
- 部署脚本：Windows 侧 deploy.ps1 与类 Unix 侧 deploy.sh，负责交叉编译、打包、首次部署与日常更新。
- 机密管理：ssm_seed.ps1 将敏感参数写入 SSM SecureString，供部署时读取。
- 运行时入口：cmd/cardserver/main.go 作为 Lambda bootstrap，解析 Function URL v2 事件并路由到内核。
- 业务内核：internal/core 提供服务器初始化、DynamoDB 访问、参数库操作、错误类型等。

```mermaid
graph TB
A["开发者工作站"] --> B["部署脚本<br/>deploy.ps1 / deploy.sh"]
B --> C["SAM/CloudFormation<br/>template.yaml"]
C --> D["AWS Lambda<br/>fengshen-cardkey"]
C --> E["DynamoDB 三表<br/>授权码/审计/管理员账户"]
A --> F["SSM Parameter Store<br/>SecureString"]
B --> F
D --> E
```

图表来源
- [template.yaml:32-144](file://src/card_server/deploy/template.yaml#L32-L144)
- [deploy.ps1:75-174](file://installer/card_server/deploy.ps1#L75-L174)
- [deploy.sh:27-71](file://src/card_server/deploy/deploy.sh#L27-L71)

章节来源
- [template.yaml:1-144](file://src/card_server/deploy/template.yaml#L1-L144)
- [deploy.ps1:1-175](file://installer/card_server/deploy.ps1#L1-L175)
- [deploy.sh:1-72](file://src/card_server/deploy/deploy.sh#L1-L72)
- [ssm_seed.ps1:1-81](file://installer/card_server/ssm_seed.ps1#L1-L81)
- [main.go:1-116](file://src/card_server/cmd/cardserver/main.go#L1-L116)
- [server.go:1-79](file://src/card_server/internal/core/server.go#L1-L79)
- [params.go:1-90](file://src/card_server/internal/core/params.go#L1-L90)
- [types.go:1-99](file://src/card_server/internal/core/types.go#L1-L99)
- [README.md:1-50](file://src/card_server/deploy/README.md#L1-L50)

## 核心组件
- CloudFormation/SAM 资源
  - DynamoDB 表：授权码表、审计表、管理员用户表，按需计费，启用点-in-time 恢复；授权码表开启 TTL。
  - Lambda 函数：provided.al2023 运行时、arm64 架构、最小化 zip（仅 bootstrap）。
  - Function URL：公网 HTTPS，AuthType NONE，CORS 允许管理端源。
  - IAM 权限：对三张表的 CRUD 与 TransactWriteItems 权限；审计表追加只写。
- 部署脚本
  - Windows：deploy.ps1，支持首次部署与日常更新，自动从环境变量或 SSM 读取机密，必要时自动生成 SESSION_KEY。
  - 类 Unix：deploy.sh，功能等价，便于 CI/CD 集成。
- 机密管理
  - ssm_seed.ps1 将三项机密写入同区 SSM SecureString，并在写入后读回核验。
- 运行时
  - main.go 接收 LambdaFunctionURLRequest(v2)，构造请求并调用内核处理。
  - server.go 根据环境变量初始化 Server，注入表名、密钥、DDB 客户端等。

章节来源
- [template.yaml:32-144](file://src/card_server/deploy/template.yaml#L32-L144)
- [deploy.ps1:46-174](file://installer/card_server/deploy.ps1#L46-L174)
- [deploy.sh:20-71](file://src/card_server/deploy/deploy.sh#L20-L71)
- [ssm_seed.ps1:34-80](file://installer/card_server/ssm_seed.ps1#L34-L80)
- [main.go:24-59](file://src/card_server/cmd/cardserver/main.go#L24-L59)
- [server.go:31-71](file://src/card_server/internal/core/server.go#L31-L71)

## 架构总览
cardserver 以“无 API Gateway”的最小化架构暴露公网 HTTPS 入口：
- 客户端/管理端通过 Lambda Function URL 直接访问。
- 应用层鉴权：admin 会话令牌与客户端授权码信封。
- 数据层：DynamoDB 三表承载授权码、审计日志与管理员账户。
- 安全：密钥通过 SAM Parameters 注入环境变量，真实值存于同区 SSM SecureString。

```mermaid
sequenceDiagram
participant Client as "客户端/管理端"
participant Lambda as "Lambda 函数<br/>fengshen-cardkey"
participant Core as "内核 core.Server"
participant DDB as "DynamoDB 三表"
Client->>Lambda : "HTTPS 请求(Function URL v2)"
Lambda->>Core : "handle(ctx, ev)"
Core->>DDB : "查询/事务写入(授权码/审计/用户)"
DDB-->>Core : "结果/错误"
Core-->>Lambda : "Resp(ok, code, message, ...)"
Lambda-->>Client : "HTTP 响应(JSON)"
```

图表来源
- [main.go:38-59](file://src/card_server/cmd/cardserver/main.go#L38-L59)
- [server.go:31-71](file://src/card_server/internal/core/server.go#L31-L71)
- [params.go:22-88](file://src/card_server/internal/core/params.go#L22-L88)
- [template.yaml:87-144](file://src/card_server/deploy/template.yaml#L87-L144)

## 详细组件分析

### CloudFormation/SAM 模板分析
- 参数与机密
  - AdminRootPassword：超级管理员 root 初始密码，部署期幂等种入。
  - SessionKey：会话令牌 HMAC 签名密钥，泄露可伪造会话，轮换使全部会话失效。
  - MasterKey：param_key 信封加密主密钥，泄露可解全部参数包。
  - AdminWebOrigin：管理端 Web CORS 白名单。
- 资源
  - 三张 DynamoDB 表：授权码表启用 TTL；审计表限制为追加不可改；管理员用户表用于账号管理。
  - Lambda 函数：Runtime provided.al2023，Architectures arm64，Handler bootstrap，MemorySize 256，Timeout 10s。
  - FunctionUrlConfig：AuthType NONE，CORS 允许指定源与方法/头。
  - Policies：对授权码表与管理员用户表授予 CRUD 与 TransactWriteItems；审计表仅 Put/TransactWrite/Query。
- 输出
  - FunctionUrl：客户端与管理端共用入口地址。

```mermaid
flowchart TD
Start(["开始"]) --> Params["读取参数<br/>AdminRootPassword/SessionKey/MasterKey/AdminWebOrigin"]
Params --> Tables["创建/校验三张 DynamoDB 表"]
Tables --> Fn["创建/更新 Lambda 函数<br/>runtime/arm64/handler/bootstrap"]
Fn --> URL["创建 Function URL<br/>AuthType NONE + CORS"]
URL --> IAM["授予 IAM 权限<br/>DynamoDB CRUD + TransactWriteItems"]
IAM --> Output["输出 FunctionUrl"]
Output --> End(["结束"])
```

图表来源
- [template.yaml:11-31](file://src/card_server/deploy/template.yaml#L11-L31)
- [template.yaml:32-86](file://src/card_server/deploy/template.yaml#L32-L86)
- [template.yaml:87-144](file://src/card_server/deploy/template.yaml#L87-L144)

章节来源
- [template.yaml:1-144](file://src/card_server/deploy/template.yaml#L1-L144)

### 部署脚本工作流程
- 首次部署（Windows）
  - 检查工具链（go/python/aws/sam）。
  - 交叉编译 linux/arm64 静态二进制 bootstrap。
  - 打包 function.zip（强制 0755 可执行位）。
  - 从环境变量或 SSM 读取机密；若缺失则交互输入或自动生成 SESSION_KEY 并写回 SSM。
  - 执行 sam deploy，创建栈、表、函数、URL、IAM。
  - 校验授权码表 TTL 状态，打印 FunctionUrl。
- 日常更新（Windows/类 Unix）
  - 交叉编译并打包。
  - 调用 update-function-code 上传 zip，等待生效，输出 LastModified。
- 机密迁移
  - ssm_seed.ps1 将三项机密写入 SSM SecureString，并读回核验。

```mermaid
sequenceDiagram
participant Dev as "开发者"
participant PS as "deploy.ps1"
participant SH as "deploy.sh"
participant SAM as "sam deploy"
participant AWS as "AWS(Lambda/DDB/CFN)"
participant SSM as "SSM SecureString"
Dev->>PS : "首次部署(-First)"
PS->>PS : "交叉编译+打包"
PS->>SSM : "读取/生成机密"
PS->>SAM : "部署模板(template.yaml)"
SAM->>AWS : "创建/更新资源"
AWS-->>PS : "Outputs(FunctionUrl)"
Dev->>SH : "日常更新"
SH->>SH : "交叉编译+打包"
SH->>AWS : "update-function-code"
AWS-->>SH : "LastModified/State"
```

图表来源
- [deploy.ps1:75-174](file://installer/card_server/deploy.ps1#L75-L174)
- [deploy.sh:27-71](file://src/card_server/deploy/deploy.sh#L27-L71)
- [ssm_seed.ps1:64-80](file://installer/card_server/ssm_seed.ps1#L64-L80)

章节来源
- [deploy.ps1:1-175](file://installer/card_server/deploy.ps1#L1-L175)
- [deploy.sh:1-72](file://src/card_server/deploy/deploy.sh#L1-L72)
- [ssm_seed.ps1:1-81](file://installer/card_server/ssm_seed.ps1#L1-L81)

### 运行时入口与内核
- Lambda 入口
  - 接收 LambdaFunctionURLRequest(v2)，解码 base64 body，提取路径与查询串，构造 Request 并调用内核。
  - 将业务错误码映射为 HTTP 状态码。
- 内核初始化
  - NewServerFromEnv 从环境变量加载 MASTER_KEY、SESSION_KEY、表名、DDB 客户端配置（支持本地 DDB Local）。
  - 注入 RootPassword、Projects 列表等。
- 参数库
  - GetParams/PutParams：参数库行 pk=project#__params__，版本自增，使用条件写实现乐观锁，并通过事务写入审计项。

```mermaid
classDiagram
class Server {
+DB : DynamoDB客户端
+TableCards : string
+TableAudit : string
+TableUsers : string
+SessionKey : []byte
+RootPassword : string
+MasterKey : []byte
+Now() : time.Time
+GetParams(project) : ParamsRow
+PutParams(project,payload,actor,baseVersion) : int64
}
class ParamsRow {
+Version : int64
+Payload : json.RawMessage
}
Server --> ParamsRow : "读写参数库"
```

图表来源
- [server.go:13-71](file://src/card_server/internal/core/server.go#L13-L71)
- [params.go:15-88](file://src/card_server/internal/core/params.go#L15-L88)

章节来源
- [main.go:24-59](file://src/card_server/cmd/cardserver/main.go#L24-L59)
- [server.go:1-79](file://src/card_server/internal/core/server.go#L1-L79)
- [params.go:1-90](file://src/card_server/internal/core/params.go#L1-L90)

### 环境变量与作用
- TABLE_CARDS：授权码表名，默认 dynamo_fengshen_cardkey。
- TABLE_AUDIT：审计表名，默认 dynamo_fengshen_cardkey_audit。
- TABLE_USERS：管理员用户表名，默认 dynamo_fengshen_admin_user。
- ADMIN_ROOT_PASSWORD：超级管理员 root 初始密码，部署期幂等种入。
- SESSION_KEY：会话令牌 HMAC 签名密钥，泄露可伪造会话，轮换会使全部会话失效。
- MASTER_KEY：param_key 信封加密主密钥，泄露可解全部参数包，轮换会导致存量 param_key_enc 无法解密。
- DDB_ENDPOINT：非空时指向本地 DDB Local，便于开发测试。

章节来源
- [server.go:31-71](file://src/card_server/internal/core/server.go#L31-L71)
- [template.yaml:97-104](file://src/card_server/deploy/template.yaml#L97-L104)
- [README.md:30-34](file://src/card_server/deploy/README.md#L30-L34)

### 不同环境部署策略、版本管理与回滚
- 环境策略
  - 开发/测试：可使用 DDB_ENDPOINT 指向本地 DDB Local，配合假凭据快速验证。
  - 生产：使用 ap-east-1 区域，Function URL 暴露公网 HTTPS，严格设置 AdminWebOrigin。
- 版本管理
  - 每次更新通过 update-function-code 上传新的 function.zip，并 publish 新版本。
  - 建议在 CI 中归档 dist/function.zip 带时间戳，便于回滚。
- 回滚机制
  - 回滚 = 重新上传上一个可用的 zip 并 publish。
  - 对于首次部署后的变更，优先使用 update-function-code 进行灰度与回滚。

章节来源
- [deploy.ps1:161-174](file://installer/card_server/deploy.ps1#L161-L174)
- [deploy.sh:64-71](file://src/card_server/deploy/deploy.sh#L64-L71)
- [README.md:36-44](file://src/card_server/deploy/README.md#L36-L44)

## 依赖关系分析
- 外部依赖
  - AWS CLI、SAM CLI、Go 工具链、Python（打包 zip）。
  - AWS 服务：Lambda、DynamoDB、CloudFormation、SSM。
- 内部依赖
  - cmd/cardserver/main.go 依赖 internal/core 与 internal/project。
  - internal/core 依赖 aws-sdk-go-v2 的 DynamoDB 客户端。
- 耦合与内聚
  - 内核与项目逻辑通过 Strategy 注册表解耦，避免环依赖。
  - 部署脚本与模板职责清晰：脚本负责构建与发布，模板负责资源声明。

```mermaid
graph LR
Main["cmd/cardserver/main.go"] --> Core["internal/core"]
Core --> Project["internal/project"]
Core --> SDK["aws-sdk-go-v2(DynamoDB)"]
Deploy["deploy.ps1 / deploy.sh"] --> Template["template.yaml"]
Deploy --> SSM["SSM SecureString"]
Template --> Lambda["AWS Lambda"]
Template --> DDB["DynamoDB 三表"]
```

图表来源
- [main.go:15-30](file://src/card_server/cmd/cardserver/main.go#L15-L30)
- [server.go:3-11](file://src/card_server/internal/core/server.go#L3-L11)
- [template.yaml:87-144](file://src/card_server/deploy/template.yaml#L87-L144)
- [deploy.ps1:75-174](file://installer/card_server/deploy.ps1#L75-L174)
- [deploy.sh:27-71](file://src/card_server/deploy/deploy.sh#L27-L71)

章节来源
- [main.go:1-116](file://src/card_server/cmd/cardserver/main.go#L1-L116)
- [server.go:1-79](file://src/card_server/internal/core/server.go#L1-L79)
- [template.yaml:1-144](file://src/card_server/deploy/template.yaml#L1-L144)
- [deploy.ps1:1-175](file://installer/card_server/deploy.ps1#L1-L175)
- [deploy.sh:1-72](file://src/card_server/deploy/deploy.sh#L1-L72)

## 性能与容量规划
- Lambda 函数
  - MemorySize 256MB，Timeout 10s，适合轻量鉴权与参数下发场景。
  - 如需更高吞吐，可评估增大内存与并发上限，并结合冷启动优化（保持函数实例活跃）。
- DynamoDB 表
  - 采用按需计费模式，适合波动负载。
  - 授权码表启用 TTL，减少过期数据堆积；合理设计分区键与全局二级索引以提升查询性能。
- 网络与缓存
  - 使用 Function URL 直连，避免 API Gateway 额外延迟。
  - 热点参数库可通过客户端缓存与版本控制降低服务端压力。

[本节为通用指导，不直接分析具体文件]

## 监控与可观测性
- 日志
  - Lambda 控制台与 CloudWatch Logs 查看请求与错误日志。
  - 内核错误通过 types.go 的错误码统一返回，便于前端提示与埋点。
- 指标
  - 关注 Lambda 的 Duration、Errors、Throttles；DynamoDB 的 Read/WriteCapacity、Throttles。
- 审计
  - 审计表记录关键操作（如参数库更新），结合 Query 能力进行合规审查。

[本节为通用指导，不直接分析具体文件]

## 故障排除指南
- 首次部署失败
  - 检查 aws cli 凭证是否具备 Lambda/DynamoDB/CFN 权限；确认 sam cli 已安装。
  - 若 SSM 机密不全，脚本会回退交互式输入；确保至少三项机密齐全。
- 函数更新未生效
  - 确认 update-function-code 成功且 wait 完成；检查 LastModified 与 State。
- 授权码表 TTL 未生效
  - 部署后校验 TTL 状态；若未 ENABLED，检查模板 TimeToLiveSpecification。
- 会话或参数包异常
  - SESSION_KEY 泄露需立即轮换（所有会话失效）；MASTER_KEY 轮换会导致存量 param_key_enc 无法解密，谨慎操作。
- 本地调试
  - 设置 DDB_ENDPOINT 指向本地 DDB Local，并使用固定假凭据进行联调。

章节来源
- [deploy.ps1:117-157](file://installer/card_server/deploy.ps1#L117-L157)
- [deploy.sh:39-61](file://src/card_server/deploy/deploy.sh#L39-L61)
- [README.md:30-44](file://src/card_server/deploy/README.md#L30-L44)
- [server.go:42-55](file://src/card_server/internal/core/server.go#L42-L55)

## 结论
cardserver 采用极简的 Lambda + DynamoDB 架构，通过 SAM 模板与部署脚本实现一键首次部署与秒级日常更新。环境变量与 SSM SecureString 协同管理机密，确保最小权限与安全基线。配合 TTL、审计表与错误码体系，满足高可用与可观测性需求。建议在生产环境中严格管控 AdminWebOrigin、定期轮换密钥并归档发布产物，以实现稳健的版本管理与回滚能力。

[本节为总结性内容，不直接分析具体文件]

## 附录：环境变量与密钥管理
- 环境变量清单
  - TABLE_CARDS/TABLE_AUDIT/TABLE_USERS：表名，默认值见 server.go。
  - ADMIN_ROOT_PASSWORD：root 初始密码，首次部署幂等种入。
  - SESSION_KEY：会话 HMAC 密钥，泄露需轮换。
  - MASTER_KEY：信封加密主密钥，泄露需轮换且影响存量数据。
  - DDB_ENDPOINT：本地 DDB Local 调试用。
- 密钥来源优先级
  - 环境变量 > SSM SecureString > 交互输入（首次部署）。
- 最佳实践
  - 使用 SSM SecureString 存储机密，避免明文进入仓库。
  - 定期轮换 SESSION_KEY 与 MASTER_KEY，并评估影响范围。
  - 生产环境收紧 AdminWebOrigin，仅允许受信任的管理端源。

章节来源
- [server.go:31-71](file://src/card_server/internal/core/server.go#L31-L71)
- [deploy.ps1:46-132](file://installer/card_server/deploy.ps1#L46-L132)
- [ssm_seed.ps1:34-80](file://installer/card_server/ssm_seed.ps1#L34-L80)
- [template.yaml:11-31](file://src/card_server/deploy/template.yaml#L11-L31)