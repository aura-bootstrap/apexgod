# IAM权限配置

<cite>
**本文引用的文件**
- [template.yaml](file://src/card_server/deploy/template.yaml)
- [deploy.ps1](file://installer/card_server/deploy.ps1)
- [deploy.sh](file://src/card_server/deploy/deploy.sh)
- [ssm_seed.ps1](file://installer/card_server/ssm_seed.ps1)
- [server.go](file://src/card_server/internal/core/server.go)
</cite>

## 目录
1. [简介](#简介)
2. [项目结构](#项目结构)
3. [核心组件](#核心组件)
4. [架构总览](#架构总览)
5. [详细组件分析](#详细组件分析)
6. [依赖关系分析](#依赖关系分析)
7. [性能与最小权限考量](#性能与最小权限考量)
8. [故障排查指南](#故障排查指南)
9. [结论](#结论)
10. [附录：环境隔离与权限升级流程](#附录：环境隔离与权限升级流程)

## 简介
本文面向本项目的Lambda执行角色IAM权限配置，围绕“最小权限原则”展开，覆盖DynamoDB、SSM、CloudWatch等服务的访问策略；说明内联策略与托管策略的使用场景与最佳实践；给出跨服务权限委托（Service Role与Trust Policy）的配置方法；并提供权限验证与调试手段（含IAM Access Analyzer思路）、不同环境的权限隔离策略与权限升级流程，以及常见权限错误的诊断与解决方法。

## 项目结构
本项目通过SAM模板定义Lambda函数与DynamoDB表，并通过部署脚本读取机密参数（SSM SecureString），将环境变量注入到Lambda中。核心权限集中在SAM模板的Policies块中，遵循最小权限原则对三张DynamoDB表进行细粒度授权，并对审计表实施“仅追加”限制。

```mermaid
graph TB
Dev["开发者/CI"] --> SAM["SAM 部署(template.yaml)"]
SAM --> CFN["CloudFormation Stack"]
CFN --> Lambda["Lambda 函数<br/>fengshen-cardkey"]
CFN --> DDB1["DynamoDB 表: dynamo_fengshen_cardkey"]
CFN --> DDB2["DynamoDB 表: dynamo_fengshen_cardkey_audit"]
CFN --> DDB3["DynamoDB 表: dynamo_fengshen_admin_user"]
Dev --> SSM["SSM Parameter Store<br/>SecureString"]
Lambda --> DDB1
Lambda --> DDB2
Lambda --> DDB3
```

图表来源
- [template.yaml:32-144](file://src/card_server/deploy/template.yaml#L32-L144)
- [deploy.ps1:117-147](file://installer/card_server/deploy.ps1#L117-L147)
- [deploy.sh:39-55](file://src/card_server/deploy/deploy.sh#L39-L55)

章节来源
- [template.yaml:1-144](file://src/card_server/deploy/template.yaml#L1-L144)
- [deploy.ps1:1-175](file://installer/card_server/deploy.ps1#L1-L175)
- [deploy.sh:1-72](file://src/card_server/deploy/deploy.sh#L1-L72)

## 核心组件
- Lambda函数：提供HTTP接口（Function URL），无API Gateway，应用层鉴权。
- DynamoDB三张表：业务数据、审计日志、管理员账户。
- SSM参数：存放敏感信息（初始密码、会话密钥、主密钥）。
- 部署脚本：首次部署创建资源与IAM角色；日常更新仅替换代码。

章节来源
- [template.yaml:87-144](file://src/card_server/deploy/template.yaml#L87-L144)
- [deploy.ps1:117-175](file://installer/card_server/deploy.ps1#L117-L175)
- [deploy.sh:39-72](file://src/card_server/deploy/deploy.sh#L39-L72)

## 架构总览
下图展示了从请求到数据写入的完整链路，以及IAM权限在其中的作用点。

```mermaid
sequenceDiagram
participant Client as "客户端/管理端"
participant Lambda as "Lambda 函数"
participant DDB as "DynamoDB(三张表)"
participant SSM as "SSM 参数存储"
participant IAM as "IAM 权限校验"
Client->>Lambda : HTTPS 请求(Function URL)
Lambda->>IAM : 以执行角色调用AWS API
IAM-->>Lambda : 允许/拒绝
Lambda->>SSM : 读取/解密参数(按需)
SSM-->>Lambda : 返回参数值
Lambda->>DDB : PutItem/Query/TransactWriteItems
DDB-->>Lambda : 返回结果
Lambda-->>Client : 响应
```

图表来源
- [template.yaml:87-144](file://src/card_server/deploy/template.yaml#L87-L144)
- [deploy.ps1:46-61](file://installer/card_server/deploy.ps1#L46-L61)
- [deploy.sh:20-25](file://src/card_server/deploy/deploy.sh#L20-L25)

## 详细组件分析

### Lambda执行角色的最小权限策略
- 使用SAM内置策略模板对两张业务表授予CRUD权限：
  - 授权码表：dynamo_fengshen_cardkey
  - 管理员用户表：dynamo_fengshen_admin_user
- 针对跨表事务写操作，显式补充TransactWriteItems权限至相关表ARN。
- 审计表采用“仅追加”策略：仅允许PutItem、TransactWriteItems、Query，禁止Update/DeleteItem。

```mermaid
flowchart TD
Start(["进入Lambda"]) --> CheckPerm["IAM检查: 是否允许DynamoDB操作?"]
CheckPerm --> |否| Deny["拒绝并返回错误"]
CheckPerm --> |是| ReadEnv["读取环境变量(表名/密钥)"]
ReadEnv --> CallDDB["调用DynamoDB API"]
CallDDB --> AuditOnly{"是否写入审计表?"}
AuditOnly --> |是| AppendOnly["仅允许Put/TransactWrite/Query"]
AuditOnly --> |否| CRUD["允许CRUD(受模板策略约束)"]
AppendOnly --> Result["返回结果"]
CRUD --> Result
Deny --> End(["结束"])
Result --> End
```

图表来源
- [template.yaml:116-139](file://src/card_server/deploy/template.yaml#L116-L139)

章节来源
- [template.yaml:116-139](file://src/card_server/deploy/template.yaml#L116-L139)

### 内联策略与托管策略的使用场景与最佳实践
- 内联策略：
  - 用于精确控制特定资源（如三张具体表ARN）的最小权限。
  - 适合“仅追加”审计表、跨表事务写等细粒度需求。
- 托管策略：
  - 可使用AWS提供的通用策略模板（如DynamoDBCrudPolicy）快速授权常用操作。
  - 建议结合内联策略补齐模板未覆盖的动作（例如TransactWriteItems）。
- 最佳实践：
  - 优先使用资源级限定（表ARN）而非通配符。
  - 对高敏感资源（审计表）采用更严格的动作白名单。
  - 定期审查策略变更，避免权限漂移。

章节来源
- [template.yaml:116-139](file://src/card_server/deploy/template.yaml#L116-L139)

### 跨服务权限委托（Service Role与Trust Policy）
- Service Role：由CloudFormation/SAM为Lambda自动创建的执行角色，并在模板中附加上述内联策略。
- Trust Policy：默认信任Lambda服务扮演该角色，使Lambda能够以该角色调用AWS API。
- 若需扩展到其他服务（如S3、KMS等），应在同一角色上追加对应资源的内联策略，保持单一职责与最小权限。

章节来源
- [template.yaml:87-144](file://src/card_server/deploy/template.yaml#L87-L144)

### 机密管理与SSM集成
- 机密来源优先级：环境变量 > 同区SSM SecureString > 首次部署交互输入。
- 部署脚本会读取或生成必要参数，并将SESSION_KEY回写到SSM（需要ssm:PutParameter）。
- 运行时通过环境变量注入到Lambda，避免硬编码。

```mermaid
sequenceDiagram
participant Dev as "开发者"
participant Script as "部署脚本"
participant SSM as "SSM"
participant CFN as "CloudFormation"
participant Lambda as "Lambda"
Dev->>Script : 运行首次部署
Script->>SSM : 读取/写入SecureString
Script->>CFN : 传递参数(AdminRootPassword/SessionKey/MasterKey)
CFN->>Lambda : 设置环境变量
Lambda->>Lambda : 启动时读取环境变量
```

图表来源
- [deploy.ps1:46-61](file://installer/card_server/deploy.ps1#L46-L61)
- [deploy.ps1:117-147](file://installer/card_server/deploy.ps1#L117-L147)
- [deploy.sh:20-55](file://src/card_server/deploy/deploy.sh#L20-L55)
- [ssm_seed.ps1:54-62](file://installer/card_server/ssm_seed.ps1#L54-L62)

章节来源
- [deploy.ps1:46-61](file://installer/card_server/deploy.ps1#L46-L61)
- [deploy.sh:20-55](file://src/card_server/deploy/deploy.sh#L20-L55)
- [ssm_seed.ps1:54-62](file://installer/card_server/ssm_seed.ps1#L54-L62)

### CloudWatch权限说明
- 当前模板未显式声明CloudWatch相关策略。Lambda默认可写入其所在区域的日志流。
- 如需自定义日志组/流或跨账号/跨域日志聚合，请在执行角色上追加对应的CloudWatch Logs内联策略，遵循最小权限原则。

章节来源
- [template.yaml:87-144](file://src/card_server/deploy/template.yaml#L87-L144)

## 依赖关系分析
- 运行时依赖：
  - DynamoDB：读/写业务表、审计表；跨表事务写需TransactWriteItems。
  - SSM：部署期读取/写入SecureString；运行时通过环境变量获取密钥。
  - CloudWatch：默认日志写入无需额外策略；如需自定义则需追加策略。
- 部署期依赖：
  - SAM/CloudFormation：创建资源与IAM角色。
  - AWS CLI：执行部署与查询。

```mermaid
graph LR
Lambda["Lambda 执行角色"] --> DDB["DynamoDB 表"]
Lambda --> SSM["SSM 参数存储"]
Lambda --> CW["CloudWatch Logs(默认)"]
Dev["部署脚本"] --> CFN["CloudFormation"]
CFN --> Lambda
```

图表来源
- [template.yaml:87-144](file://src/card_server/deploy/template.yaml#L87-L144)
- [deploy.ps1:117-147](file://installer/card_server/deploy.ps1#L117-L147)
- [deploy.sh:39-55](file://src/card_server/deploy/deploy.sh#L39-L55)

章节来源
- [template.yaml:87-144](file://src/card_server/deploy/template.yaml#L87-L144)
- [deploy.ps1:117-147](file://installer/card_server/deploy.ps1#L117-L147)
- [deploy.sh:39-55](file://src/card_server/deploy/deploy.sh#L39-L55)

## 性能与最小权限考量
- 最小权限：
  - 仅对需要的表授予必要的动作；审计表严格限制为“仅追加”。
  - 跨表事务写明确列出所需表ARN，避免通配。
- 性能影响：
  - 细粒度策略不会带来显著开销，但能降低误用风险。
  - 合理设计DynamoDB索引与TTL，减少不必要扫描。
- 安全加固：
  - 使用SSM SecureString管理密钥，避免明文入仓。
  - 定期轮换会话密钥与主密钥（注意会话失效影响）。

章节来源
- [template.yaml:116-139](file://src/card_server/deploy/template.yaml#L116-L139)
- [deploy.ps1:120-132](file://installer/card_server/deploy.ps1#L120-L132)
- [ssm_seed.ps1:64-80](file://installer/card_server/ssm_seed.ps1#L64-L80)

## 故障排查指南
- 常见问题与定位：
  - AccessDenied（DynamoDB）：检查是否缺少TransactWriteItems或目标表ARN是否正确。
  - Permission denied（Lambda执行）：确认zip中bootstrap具备可执行位（部署脚本已处理）。
  - TTL未生效：部署后核验授权码表TTL状态，确保TimeToLiveSpecification正确。
  - SSM读取失败：确认部署凭证具备ssm:GetParameter；写入需ssm:PutParameter。
- 调试步骤：
  - 查看CloudWatch日志定位错误堆栈。
  - 使用IAM Access Analyzer分析角色策略与实际访问，识别未使用的权限或潜在风险。
  - 逐步缩小范围：先测试单表CRUD，再测试跨表事务。

章节来源
- [deploy.ps1:85-98](file://installer/card_server/deploy.ps1#L85-L98)
- [deploy.ps1:149-153](file://installer/card_server/deploy.ps1#L149-L153)
- [deploy.sh:56-60](file://src/card_server/deploy/deploy.sh#L56-L60)
- [template.yaml:57-59](file://src/card_server/deploy/template.yaml#L57-L59)

## 结论
本项目通过SAM模板集中管理Lambda执行角色的IAM权限，遵循最小权限原则对DynamoDB进行细粒度授权，并对审计表实施“仅追加”限制。机密通过SSM SecureString管理，部署脚本负责首次部署与日常更新。建议在后续演进中持续使用IAM Access Analyzer进行权限审计，并结合环境隔离与权限升级流程保障安全与稳定性。

## 附录：环境隔离与权限升级流程
- 环境隔离：
  - 按环境划分Stack与表名前缀，避免跨环境串扰。
  - 使用不同的SSM参数前缀与区域，隔离机密与配置。
- 权限升级流程：
  - 变更模板中的Policies，先在开发环境验证。
  - 通过CI/CD流水线推送变更集，人工审批后在生产环境执行。
  - 变更后使用Access Analyzer与日志监控验证权限有效性。
- 权限验证与调试：
  - 使用IAM Access Analyzer生成报告，关注“未使用权限”和“外部访问”。
  - 结合CloudWatch日志与DynamoDB指标定位瓶颈与异常。

[本节为概念性内容，不直接引用具体文件]