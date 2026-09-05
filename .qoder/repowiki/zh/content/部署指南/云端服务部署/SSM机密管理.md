# SSM机密管理

<cite>
**本文引用的文件**
- [ssm_seed.ps1](file://installer/card_server/ssm_seed.ps1)
- [deploy.ps1](file://installer/card_server/deploy.ps1)
- [template.yaml](file://src/card_server/deploy/template.yaml)
- [server.go](file://src/card_server/internal/core/server.go)
- [crypto.go](file://src/card_server/internal/core/crypto.go)
- [admin.go](file://src/card_server/internal/core/admin.go)
- [params.go](file://src/card_server/internal/core/params.go)
- [README.md](file://installer/card_server/README.md)
</cite>

## 目录
1. [简介](#简介)
2. [项目结构](#项目结构)
3. [核心组件](#核心组件)
4. [架构总览](#架构总览)
5. [详细组件分析](#详细组件分析)
6. [依赖关系分析](#依赖关系分析)
7. [性能与安全考量](#性能与安全考量)
8. [故障排查指南](#故障排查指南)
9. [结论](#结论)
10. [附录：跨环境最佳实践与轮换审计](#附录：跨环境最佳实践与轮换审计)

## 简介
本文件面向“card_server”的机密管理方案，聚焦于使用 AWS Systems Manager Parameter Store（SSM）SecureString 安全存储管理员密码、会话密钥和主密钥。文档覆盖以下内容：
- 敏感信息的存储与管理方案
- PowerShell 脚本 ssm_seed.ps1 的使用方法（密钥生成、加密存储、权限配置）
- 环境变量与 SSM 参数的优先级处理
- 跨环境（开发、测试、生产）隔离策略
- 机密轮换与安全审计实施指南
- 常见安全问题与解决方案

## 项目结构
与机密管理直接相关的代码与脚本分布在安装部署脚本与服务端核心模块中：
- 部署与迁移脚本：
  - installer/card_server/ssm_seed.ps1：一次性将三项机密写入同区 SSM SecureString，并做校验
  - installer/card_server/deploy.ps1：首次部署时从环境变量或 SSM 读取机密，必要时自动生成 SESSION_KEY 并写回 SSM
  - src/card_server/deploy/template.yaml：SAM 模板定义参数与环境变量注入
- 服务端核心：
  - src/card_server/internal/core/server.go：按环境变量加载 MASTER_KEY、SESSION_KEY、ADMIN_ROOT_PASSWORD
  - src/card_server/internal/core/crypto.go：会话令牌 HMAC 签名、信封加密主密钥等
  - src/card_server/internal/core/admin.go：登录与会话签发流程
  - src/card_server/internal/core/params.go：参数库读写（与 param_key 相关）

```mermaid
graph TB
A["运维人员"] --> B["ssm_seed.ps1<br/>写入 SSM SecureString"]
A --> C["deploy.ps1<br/>首次部署读取/生成机密"]
C --> D["SAM template.yaml<br/>注入环境变量到 Lambda"]
D --> E["Lambda 函数<br/>card_server"]
E --> F["DynamoDB 表"]
E --> G["SSM SecureString<br/>运行时解密读取(可选)"]
```

图表来源
- [ssm_seed.ps1:1-80](file://installer/card_server/ssm_seed.ps1#L1-L80)
- [deploy.ps1:46-73](file://installer/card_server/deploy.ps1#L46-L73)
- [template.yaml:11-30](file://src/card_server/deploy/template.yaml#L11-L30)
- [server.go:31-70](file://src/card_server/internal/core/server.go#L31-L70)

章节来源
- [ssm_seed.ps1:1-80](file://installer/card_server/ssm_seed.ps1#L1-L80)
- [deploy.ps1:1-175](file://installer/card_server/deploy.ps1#L1-L175)
- [template.yaml:1-145](file://src/card_server/deploy/template.yaml#L1-L145)

## 核心组件
- 机密项与职责
  - admin-root-password：超级管理员 root 初始密码，部署期幂等种入，首次登录后应尽快修改
  - session-key：会话令牌 HMAC 签名密钥；泄露可伪造会话，轮换会使全部在线会话失效
  - master-key：param_key 信封加密主密钥；丢失会导致已激活机器无法解密参数，需离线备份
- 取值优先级
  - 环境变量 > 同区 SSM SecureString > 交互输入（仅在首次部署或迁移时）
- 运行期注入
  - Lambda 环境变量由 SAM 模板注入：ADMIN_ROOT_PASSWORD、SESSION_KEY、MASTER_KEY
  - 服务启动通过 NewServerFromEnv 读取环境变量并初始化 Server

章节来源
- [ssm_seed.ps1:5-14](file://installer/card_server/ssm_seed.ps1#L5-L14)
- [deploy.ps1:46-73](file://installer/card_server/deploy.ps1#L46-L73)
- [template.yaml:97-104](file://src/card_server/deploy/template.yaml#L97-L104)
- [server.go:31-70](file://src/card_server/internal/core/server.go#L31-L70)

## 架构总览
下图展示从部署到运行期的机密流转：

```mermaid
sequenceDiagram
participant Ops as "运维"
participant Seed as "ssm_seed.ps1"
participant Deploy as "deploy.ps1"
participant SAM as "template.yaml"
participant Lambda as "card_server(Lambda)"
participant SSM as "SSM SecureString"
participant DDB as "DynamoDB"
Ops->>Seed : 执行迁移/轮换
Seed->>SSM : PutParameter(admin-root-password, session-key, master-key)
Seed-->>Ops : 输出成功并读回核验
Ops->>Deploy : 首次部署(-First)
Deploy->>SSM : GetParameter(带解密)
Deploy->>SAM : 传入参数(NoEcho)
SAM->>Lambda : 注入环境变量(ADMIN_ROOT_PASSWORD/SESSION_KEY/MASTER_KEY)
Lambda->>DDB : 业务读写(参数/审计/用户)
```

图表来源
- [ssm_seed.ps1:54-62](file://installer/card_server/ssm_seed.ps1#L54-L62)
- [deploy.ps1:117-147](file://installer/card_server/deploy.ps1#L117-L147)
- [template.yaml:97-104](file://src/card_server/deploy/template.yaml#L97-L104)

## 详细组件分析

### ssm_seed.ps1：机密迁入与轮换
- 功能要点
  - 写入三个 SecureString 参数（默认前缀 /fengshen-cardkey），支持 Region、Profile、SsmPrefix 参数
  - 取值优先级：环境变量 > deploy.env（若存在）> 交互输入
  - 写后立即读回核验，确保一致性
  - 需要 aws cli 具备 ssm:PutParameter + ssm:GetParameter 权限
- 关键流程
  - 收集候选值（环境变量优先）
  - 校验长度与格式（session-key/master-key 须为 32 字节原文或 base64(32 字节)）
  - 调用 aws ssm put-parameter 写入 SecureString
  - 调用 aws ssm get-parameter --with-decryption 读回比对

```mermaid
flowchart TD
Start(["开始"]) --> ReadEnv["读取环境变量/本地env文件"]
ReadEnv --> Validate{"值是否满足要求?"}
Validate --> |否| Prompt["交互式提示输入"]
Validate --> |是| WriteSSM["写入 SSM SecureString"]
Prompt --> Validate
WriteSSM --> Verify["读回核验一致?"]
Verify --> |否| Error["报错退出"]
Verify --> |是| Done(["完成"])
```

图表来源
- [ssm_seed.ps1:34-62](file://installer/card_server/ssm_seed.ps1#L34-L62)
- [ssm_seed.ps1:64-80](file://installer/card_server/ssm_seed.ps1#L64-L80)

章节来源
- [ssm_seed.ps1:1-80](file://installer/card_server/ssm_seed.ps1#L1-L80)

### deploy.ps1：首次部署与自动密钥生成
- 功能要点
  - 首次部署(-First)时从环境变量或 SSM 读取三项机密
  - 若 SESSION_KEY 缺失则自动生成 32 字节 base64 并写回 SSM
  - 将参数以 NoEcho 形式传给 SAM，最终注入 Lambda 环境变量
  - 日常更新仅替换代码，不改动机密
- 关键流程
  - 构建 awsBase（Region/Profile）
  - 获取机密（环境变量优先，否则 SSM）
  - 自动生成并写回 SESSION_KEY（如缺失）
  - 校验强度后执行 sam deploy

```mermaid
sequenceDiagram
participant Dev as "开发者"
participant Deploy as "deploy.ps1"
participant SSM as "SSM SecureString"
participant SAM as "SAM 模板"
participant Lambda as "Lambda"
Dev->>Deploy : 执行 -First
Deploy->>SSM : Get-Secret(环境变量优先)
alt SESSION_KEY 缺失
Deploy->>Deploy : 生成 32 字节 base64
Deploy->>SSM : Set-SecretSsm(session-key)
end
Deploy->>SAM : 传入 AdminRootPassword/SessionKey/MasterKey
SAM->>Lambda : 注入环境变量
```

图表来源
- [deploy.ps1:46-73](file://installer/card_server/deploy.ps1#L46-L73)
- [deploy.ps1:117-147](file://installer/card_server/deploy.ps1#L117-L147)

章节来源
- [deploy.ps1:1-175](file://installer/card_server/deploy.ps1#L1-L175)

### template.yaml：参数与环境变量注入
- 参数定义
  - AdminRootPassword、SessionKey、MasterKey 均为 String 类型，设置 NoEcho 与最小长度
  - AdminWebOrigin 用于 CORS 控制
- 资源与环境
  - Lambda 函数通过 Environment.Variables 注入上述参数
  - DynamoDB 三表（授权码/审计/管理员账户）按需计费并启用 TTL 与 PITR

章节来源
- [template.yaml:11-30](file://src/card_server/deploy/template.yaml#L11-L30)
- [template.yaml:97-104](file://src/card_server/deploy/template.yaml#L97-L104)

### server.go：运行期机密加载
- 行为说明
  - NewServerFromEnv 从环境变量读取 MASTER_KEY、SESSION_KEY、ADMIN_ROOT_PASSWORD
  - 支持本地开发模式（DDB_ENDPOINT 非空时使用本地 DynamoDB）
  - 将密钥注入 Server 实例供后续认证与加解密使用

章节来源
- [server.go:31-70](file://src/card_server/internal/core/server.go#L31-L70)

### crypto.go：会话令牌与信封加密
- 会话令牌
  - SignSession/VerifySession：基于 HMAC-SHA256 的无状态令牌，载荷包含用户名、口令纪元与过期时间
  - 会话密钥（SESSION_KEY）泄露可伪造会话；轮换会令所有在线会话失效
- 信封加密
  - SealWithMaster/OpenWithMaster：使用 MASTER_KEY 对 param_key 进行信封加密（AES-GCM）
  - 主密钥丢失会导致已激活机器参数无法解密，必须离线备份
- 其他
  - DecodeKey：解析环境变量中的 32 字节密钥（原文或 base64）
  - PackParams/UnpackParams：参数包 AES-GCM 加密，含 IV、密文、tag 与 AAD

章节来源
- [crypto.go:76-123](file://src/card_server/internal/core/crypto.go#L76-L123)
- [crypto.go:141-189](file://src/card_server/internal/core/crypto.go#L141-L189)
- [crypto.go:335-382](file://src/card_server/internal/core/crypto.go#L335-L382)

### admin.go：登录与会话签发
- 行为说明
  - handleLogin 负责登录鉴权、限频与爆破锁
  - IssueSession 使用 SESSION_KEY 签发会话令牌
  - 登出时吊销会话（bump pass_epoch），使旧令牌立即失效

章节来源
- [admin.go:265-308](file://src/card_server/internal/core/admin.go#L265-L308)

## 依赖关系分析
- 脚本层
  - ssm_seed.ps1 依赖 aws cli 与 IAM 权限（ssm:PutParameter/ssm:GetParameter）
  - deploy.ps1 依赖 aws/sam cli，首次部署需 IAM 权限创建/更新资源
- 服务层
  - server.go 依赖环境变量注入的密钥
  - crypto.go 提供会话与信封加密能力
  - params.go 提供参数库读写（与 param_key 生命周期相关）

```mermaid
graph LR
Seed["ssm_seed.ps1"] --> SSM["SSM SecureString"]
Deploy["deploy.ps1"] --> SSM
Deploy --> Template["template.yaml"]
Template --> Lambda["Lambda(card_server)"]
Lambda --> Crypto["crypto.go"]
Lambda --> Server["server.go"]
Lambda --> Params["params.go"]
```

图表来源
- [ssm_seed.ps1:54-62](file://installer/card_server/ssm_seed.ps1#L54-L62)
- [deploy.ps1:46-73](file://installer/card_server/deploy.ps1#L46-L73)
- [template.yaml:97-104](file://src/card_server/deploy/template.yaml#L97-L104)
- [server.go:31-70](file://src/card_server/internal/core/server.go#L31-L70)
- [crypto.go:76-123](file://src/card_server/internal/core/crypto.go#L76-L123)
- [params.go:21-39](file://src/card_server/internal/core/params.go#L21-L39)

章节来源
- [ssm_seed.ps1:1-80](file://installer/card_server/ssm_seed.ps1#L1-L80)
- [deploy.ps1:1-175](file://installer/card_server/deploy.ps1#L1-L175)
- [template.yaml:1-145](file://src/card_server/deploy/template.yaml#L1-L145)
- [server.go:31-70](file://src/card_server/internal/core/server.go#L31-L70)
- [crypto.go:76-123](file://src/card_server/internal/core/crypto.go#L76-L123)
- [params.go:21-39](file://src/card_server/internal/core/params.go#L21-L39)

## 性能与安全考量
- 性能
  - 会话令牌为无状态 HMAC 签名，验证开销低，适合高并发场景
  - 参数包使用 AES-GCM，单次加解密成本可控，IV 随机保证密文不同
- 安全
  - 会话密钥泄露可伪造会话，建议严格管控访问与定期轮换
  - 主密钥丢失将导致历史数据不可用，务必离线备份且稳定不变
  - 管理员密码采用 PBKDF2-HMAC-SHA256 哈希存储，登录/改密时计算，避免常驻内存
  - 登录接口具备 IP 限频与连续失败锁定机制，降低暴力破解风险

[本节为通用指导，不直接分析具体文件]

## 故障排查指南
- 常见问题
  - 未找到 aws cli：在 Windows 上通过 choco install awscli 安装
  - 权限不足：确保 IAM 具备 ssm:GetParameter/ssm:PutParameter
  - 密钥格式错误：SESSION_KEY/MASTER_KEY 必须为 32 字节原文或 base64(32 字节)
  - 读回核验失败：检查 SSM 区域、Profile 与网络连通性
  - 首次部署失败：确认 SAM/AWS CLI 工具链与模板参数正确
- 定位步骤
  - 使用 ssm_seed.ps1 单独执行，观察写入与读回日志
  - 使用 deploy.ps1 -BuildOnly 先自检编译打包
  - 检查 Lambda 环境变量是否正确注入（CloudFormation/Stack 输出）
  - 核对 DynamoDB 表 TTL 是否启用（首次部署后会校验）

章节来源
- [ssm_seed.ps1:28-62](file://installer/card_server/ssm_seed.ps1#L28-L62)
- [deploy.ps1:75-101](file://installer/card_server/deploy.ps1#L75-L101)
- [deploy.ps1:149-153](file://installer/card_server/deploy.ps1#L149-L153)

## 结论
本项目通过 SSM SecureString 集中管理三类关键机密，结合环境变量注入与脚本化迁移/轮换，实现了部署期与运行期的安全分离。会话令牌与信封加密分别保障身份与会话、以及参数包的机密性与完整性。遵循本文的最佳实践与轮换审计流程，可有效降低安全风险并提升运维效率。

[本节为总结，不直接分析具体文件]

## 附录：跨环境最佳实践与轮换审计

### 跨环境隔离策略
- 环境划分
  - 开发/测试/生产各自独立 AWS 账号或至少独立 Region/Profile
  - 每个环境维护独立的 SSM 前缀（例如 /fengshen-cardkey-{env}）
- 权限最小化
  - 部署凭证仅授予必要权限（ssm:GetParameter/ssm:PutParameter、sam deploy 所需）
  - 运行期 Lambda 仅拥有 DynamoDB 读写与审计追加权限
- 机密来源
  - 生产环境优先通过 CI/CD 注入环境变量或从 SSM 读取，避免手工交互
  - 开发/测试可使用本地环境变量快速迭代

### 机密轮换流程
- 会话密钥（SESSION_KEY）
  - 生成新密钥并写入 SSM
  - 重新部署 Lambda（环境变量更新）
  - 注意：轮换会使所有在线会话失效，需在变更窗口执行
- 主密钥（MASTER_KEY）
  - 仅在不影响已激活机器的情况下轮换
  - 轮换后需同步更新客户端/服务端对 param_key 的封装与解封装逻辑
  - 务必提前离线备份，防止数据不可恢复
- 管理员密码（ADMIN_ROOT_PASSWORD）
  - 首次登录后尽快修改
  - 轮换后通知相关管理员重新登录

### 安全审计与合规
- 审计表追加不可改（IAM 限制 Update/Delete）
- 所有写操作记录 actor（真实用户名），便于溯源
- 登录失败次数与锁定策略降低暴力破解风险
- 建议开启 CloudTrail 与 SSM 访问日志，监控机密访问

### 常见问题与解决方案
- 问题：部署时报错“未找到 aws cli”
  - 解决：安装 aws cli 并配置 Profile/Region
- 问题：读回核验失败
  - 解决：检查 SSM 区域、Profile、网络与权限
- 问题：会话令牌无效
  - 解决：检查 SESSION_KEY 是否被轮换或泄露；必要时重新登录
- 问题：参数包解密失败
  - 解决：检查 MASTER_KEY 是否一致；确认 param_key_enc 未被篡改

章节来源
- [README.md:33-55](file://installer/card_server/README.md#L33-L55)
- [deploy.ps1:46-73](file://installer/card_server/deploy.ps1#L46-L73)
- [template.yaml:11-30](file://src/card_server/deploy/template.yaml#L11-L30)
- [admin.go:265-308](file://src/card_server/internal/core/admin.go#L265-L308)