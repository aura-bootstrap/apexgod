# DynamoDB数据库设置

<cite>
**本文引用的文件**
- [src/card_server/deploy/template.yaml](file://src/card_server/deploy/template.yaml)
- [src/card_server/cmd/mktables/main.go](file://src/card_server/cmd/mktables/main.go)
- [src/card_server/internal/core/cardkey.go](file://src/card_server/internal/core/cardkey.go)
- [src/card_server/internal/core/ratelimit.go](file://src/card_server/internal/core/ratelimit.go)
- [src/card_server/internal/core/audit.go](file://src/card_server/internal/core/audit.go)
- [src/card_server/internal/testutil/testutil.go](file://src/card_server/internal/testutil/testutil.go)
- [installer/card_server/deploy.ps1](file://installer/card_server/deploy.ps1)
- [src/card_server/deploy/deploy.sh](file://src/card_server/deploy/deploy.sh)
</cite>

## 目录
1. [简介](#简介)
2. [项目结构](#项目结构)
3. [核心组件](#核心组件)
4. [架构总览](#架构总览)
5. [详细组件分析](#详细组件分析)
6. [依赖关系分析](#依赖关系分析)
7. [性能考虑](#性能考虑)
8. [故障排查指南](#故障排查指南)
9. [结论](#结论)
10. [附录](#附录)

## 简介
本文件聚焦于授权码平台的DynamoDB数据库设置，覆盖以下方面：
- 授权码表（dynamo_fengshen_cardkey）的创建配置、主键设计、属性定义与索引策略
- TTL（Time To Live）功能的启用与过期机制
- CardKey实体（Card）的数据模型、字段定义与业务规则
- 初始数据导入方法与批量操作最佳实践
- 性能优化建议（预取吞吐量、查询优化）
- 备份恢复策略与数据迁移方案

## 项目结构
本项目通过AWS SAM模板部署Lambda函数与三张DynamoDB表（授权码表、审计表、管理员用户表），并提供本地建表工具用于开发环境。关键路径如下：
- 基础设施即代码：SAM模板定义表结构与TTL
- 本地建表脚本：在DynamoDB Local或云端快速初始化三张表并开启TTL
- 服务端核心逻辑：使用Go SDK对DynamoDB进行读写、事务、分页与限流

```mermaid
graph TB
A["SAM 模板<br/>template.yaml"] --> B["授权码表<br/>dynamo_fengshen_cardkey"]
A --> C["审计表<br/>dynamo_fengshen_cardkey_audit"]
A --> D["管理员用户表<br/>dynamo_fengshen_admin_user"]
E["mktables 工具<br/>cmd/mktables/main.go"] --> B
E --> C
E --> D
F["部署脚本<br/>deploy.ps1 / deploy.sh"] --> A
```

图表来源
- [src/card_server/deploy/template.yaml:33-85](file://src/card_server/deploy/template.yaml#L33-L85)
- [src/card_server/cmd/mktables/main.go:42-113](file://src/card_server/cmd/mktables/main.go#L42-L113)
- [installer/card_server/deploy.ps1:134-153](file://installer/card_server/deploy.ps1#L134-L153)
- [src/card_server/deploy/deploy.sh:39-62](file://src/card_server/deploy/deploy.sh#L39-L62)

章节来源
- [src/card_server/deploy/template.yaml:1-145](file://src/card_server/deploy/template.yaml#L1-L145)
- [src/card_server/cmd/mktables/main.go:1-128](file://src/card_server/cmd/mktables/main.go#L1-L128)

## 核心组件
- 授权码表（CardkeyTable）：存储授权码行（Card）、限频计数行（rl#...）、参数包等；采用按请求计费模式，启用点时间恢复（PITR）和TTL
- 审计表（CardkeyAuditTable）：只追加审计日志，支持按授权码查询审计链
- 管理员用户表（AdminUserTable）：存储管理员账户信息
- 本地建表工具（mktables）：幂等创建三张表并开启TTL，便于本地开发与测试
- 部署脚本：首次部署后校验TTL是否生效，确保过期授权码可被回收

章节来源
- [src/card_server/deploy/template.yaml:33-85](file://src/card_server/deploy/template.yaml#L33-L85)
- [src/card_server/cmd/mktables/main.go:42-113](file://src/card_server/cmd/mktables/main.go#L42-L113)
- [src/card_server/internal/testutil/testutil.go:140-184](file://src/card_server/internal/testutil/testutil.go#L140-L184)

## 架构总览
下图展示授权码平台中DynamoDB相关组件的交互关系：SAM模板定义表结构，mktables工具用于本地初始化，服务端核心逻辑通过Go SDK访问DynamoDB执行CRUD、事务、分页与限流。

```mermaid
graph TB
subgraph "基础设施"
T["SAM 模板<br/>template.yaml"]
P["部署脚本<br/>deploy.ps1 / deploy.sh"]
end
subgraph "DynamoDB 表"
K["授权码表<br/>pk, gsi1, gsi2, ttl"]
U["审计表<br/>pk, sk"]
M["管理员用户表<br/>username"]
end
subgraph "应用层"
S["cardserver 核心<br/>cardkey.go / ratelimit.go / audit.go"]
MK["mktables 工具"]
end
P --> T
T --> K
T --> U
T --> M
MK --> K
MK --> U
MK --> M
S --> K
S --> U
S --> M
```

图表来源
- [src/card_server/deploy/template.yaml:33-85](file://src/card_server/deploy/template.yaml#L33-L85)
- [src/card_server/cmd/mktables/main.go:42-113](file://src/card_server/cmd/mktables/main.go#L42-L113)
- [src/card_server/internal/core/cardkey.go:156-219](file://src/card_server/internal/core/cardkey.go#L156-L219)
- [src/card_server/internal/core/ratelimit.go:18-56](file://src/card_server/internal/core/ratelimit.go#L18-L56)
- [src/card_server/internal/core/audit.go:65-97](file://src/card_server/internal/core/audit.go#L65-L97)

## 详细组件分析

### 授权码表（dynamo_fengshen_cardkey）
- 主键设计
  - 分区键（Hash Key）：pk（字符串），用于唯一标识授权码行（格式为 project#card_key）
- 属性定义（Card实体关键字段）
  - status：状态（inactive/bound/banned）
  - machine_hash：绑定机器哈希
  - gen：版本/代次
  - valid_days：有效天数
  - activated_at：激活时间戳
  - expires_at：过期时间戳（用于惰性过期判定）
  - batch：批次号
  - note：备注
  - created_at：创建时间戳
  - degraded：机器码降级采集标记
  - vm_hint：虚拟机提示标记
  - param_key_enc：参数密钥密文（管理端不返回）
  - verify_count：验证次数
  - first_verify_at / last_verify_at：首次/最近验证时间
  - unbind_count：解绑次数
  - GSI辅助键：gsi1pk、gsi1sk、gsi2pk（内部索引键，不对外暴露）
- 索引策略
  - GSI1（gsi1）：分区键gsi1pk（project#status），排序键gsi1sk（时间戳），用于按状态列表查询
  - GSI2（gsi2）：分区键gsi2pk（project#batch），用于按批次列表查询
- TTL配置
  - 启用TTL，属性名为ttl（数值型Unix秒），用于自动清理过期记录（如限频计数行、临时nonce等）

```mermaid
classDiagram
class Card {
+string pk
+string status
+string machine_hash
+int64 gen
+int64 valid_days
+int64 activated_at
+int64 expires_at
+string batch
+string note
+int64 created_at
+bool degraded
+bool vm_hint
+string param_key_enc
+int64 verify_count
+int64 first_verify_at
+int64 last_verify_at
+int64 unbind_count
+string gsi1pk
+int64 gsi1sk
+string gsi2pk
}
```

图表来源
- [src/card_server/internal/core/cardkey.go:23-45](file://src/card_server/internal/core/cardkey.go#L23-L45)
- [src/card_server/deploy/template.yaml:40-59](file://src/card_server/deploy/template.yaml#L40-L59)
- [src/card_server/cmd/mktables/main.go:44-69](file://src/card_server/cmd/mktables/main.go#L44-L69)

章节来源
- [src/card_server/internal/core/cardkey.go:23-45](file://src/card_server/internal/core/cardkey.go#L23-L45)
- [src/card_server/deploy/template.yaml:40-59](file://src/card_server/deploy/template.yaml#L40-L59)
- [src/card_server/cmd/mktables/main.go:44-69](file://src/card_server/cmd/mktables/main.go#L44-L69)

### TTL（Time To Live）功能与过期机制
- 启用方式
  - 通过UpdateTimeToLiveAPI将属性名设置为ttl并启用
  - 部署脚本在首次部署后校验TTL状态必须为ENABLED
- 过期机制
  - 授权码过期：Card.ExpiresAt与当前时间比较进行惰性判定（已绑定卡才检查）
  - 限频计数行：写入时设置ttl为窗口时间的2倍，自然过期清理
  - 失败锁：记录locked_until与fails，达到阈值后锁定一段时间，TTL保证自动清理

```mermaid
sequenceDiagram
participant Client as "客户端/管理端"
participant Server as "cardserver 核心"
participant DDB as "DynamoDB"
Client->>Server : 生成/激活/验证请求
Server->>DDB : UpdateItem(设置ttl=now+window*2)
DDB-->>Server : 返回计数/状态
Server->>Server : 判断是否超限/锁定
Server-->>Client : 返回结果
Note over Server,DDB : TTL由DynamoDB后台清理过期项
```

图表来源
- [src/card_server/internal/core/ratelimit.go:18-56](file://src/card_server/internal/core/ratelimit.go#L18-L56)
- [src/card_server/internal/core/cardkey.go:49-52](file://src/card_server/internal/core/cardkey.go#L49-L52)
- [src/card_server/deploy/deploy.sh:56-60](file://src/card_server/deploy/deploy.sh#L56-L60)
- [installer/card_server/deploy.ps1:149-153](file://installer/card_server/deploy.ps1#L149-L153)

章节来源
- [src/card_server/internal/core/ratelimit.go:18-56](file://src/card_server/internal/core/ratelimit.go#L18-L56)
- [src/card_server/internal/core/cardkey.go:49-52](file://src/card_server/internal/core/cardkey.go#L49-L52)
- [src/card_server/deploy/deploy.sh:56-60](file://src/card_server/deploy/deploy.sh#L56-L60)
- [installer/card_server/deploy.ps1:149-153](file://installer/card_server/deploy.ps1#L149-L153)

### CardKey实体数据模型与业务规则
- 实体：Card（授权码行）
- 主键：pk = project#card_key
- 状态机：inactive → bound → banned（过期由expires_at惰性判定）
- 业务规则
  - 生成：批量生成时使用TransactWriteItems，每批最多99条（留1条审计），碰撞重试
  - 列表：优先走GSI（按状态/批次），否则Scan+Filter排除非授权码行
  - 详情：一致性读GetItem，避免读取旧态
  - 激活：条件更新gen防止并发冲突，同时写审计项

```mermaid
flowchart TD
Start(["开始"]) --> Gen["批量生成授权码"]
Gen --> Batch{"批次大小"}
Batch --> |≤99| Put["TransactWriteItems 写入卡片"]
Put --> Audit["同事务写入审计项"]
Audit --> Retry{"碰撞/取消?"}
Retry --> |是| Gen
Retry --> |否| End(["完成"])
```

图表来源
- [src/card_server/internal/core/cardkey.go:67-136](file://src/card_server/internal/core/cardkey.go#L67-L136)
- [src/card_server/internal/core/audit.go:37-63](file://src/card_server/internal/core/audit.go#L37-L63)

章节来源
- [src/card_server/internal/core/cardkey.go:67-136](file://src/card_server/internal/core/cardkey.go#L67-L136)
- [src/card_server/internal/core/audit.go:37-63](file://src/card_server/internal/core/audit.go#L37-L63)

### 初始数据导入与批量操作最佳实践
- 初始数据导入
  - 使用mktables工具在本地或云端创建三张表并开启TTL
  - 通过管理端接口调用GenerateCards批量生成授权码（数量1..1000，需指定project、batch、valid_days）
- 批量操作最佳实践
  - 使用TransactWriteItems分批写入（每批≤99条），配合attribute_not_exists(pk)条件避免重复
  - 碰撞处理：ConditionalCheckFailedException或TransactionCanceledException时整批换钥重试（最多3次）
  - 审计项与业务项同事务写入，保证一致性与可追溯性

章节来源
- [src/card_server/cmd/mktables/main.go:42-113](file://src/card_server/cmd/mktables/main.go#L42-L113)
- [src/card_server/internal/core/cardkey.go:67-136](file://src/card_server/internal/core/cardkey.go#L67-L136)
- [src/card_server/internal/core/audit.go:37-63](file://src/card_server/internal/core/audit.go#L37-L63)

### 性能优化建议
- 预取吞吐量设置
  - 表采用PAY_PER_REQUEST计费模式，无需预置容量，按需扩展
  - 建议在部署前评估峰值QPS，必要时调整Lambda内存/超时以匹配负载
- 查询优化技巧
  - 列表查询优先使用GSI（gsi1按状态、gsi2按批次），减少全表扫描
  - Scan场景下使用FilterExpression排除非授权码行（nonce、params、rl前缀）
  - 分页使用ExclusiveStartKey与LastEvaluatedKey，游标编码兼容旧格式
- 限频与锁
  - 固定窗口限频：UpdateItem原子计数+TTL自然过期，窗口翻转时删除旧窗重试
  - 连续失败锁：达到阈值后锁定一段时间，TTL保证自动清理

章节来源
- [src/card_server/deploy/template.yaml:37-59](file://src/card_server/deploy/template.yaml#L37-L59)
- [src/card_server/internal/core/cardkey.go:156-219](file://src/card_server/internal/core/cardkey.go#L156-L219)
- [src/card_server/internal/core/ratelimit.go:18-56](file://src/card_server/internal/core/ratelimit.go#L18-L56)

### 备份恢复策略与数据迁移方案
- 备份恢复
  - 所有表启用PointInTimeRecovery（PITR），支持按时间点恢复
  - 部署脚本在首次部署后校验TTL状态，确保过期数据可被回收
- 数据迁移
  - mktables工具幂等建表，已存在则跳过，适合多次运行
  - 测试环境可通过testutil快速创建表并开启TTL，便于集成测试

章节来源
- [src/card_server/deploy/template.yaml:37-85](file://src/card_server/deploy/template.yaml#L37-L85)
- [src/card_server/deploy/deploy.sh:56-60](file://src/card_server/deploy/deploy.sh#L56-L60)
- [src/card_server/cmd/mktables/main.go:72-83](file://src/card_server/cmd/mktables/main.go#L72-L83)
- [src/card_server/internal/testutil/testutil.go:140-184](file://src/card_server/internal/testutil/testutil.go#L140-L184)

## 依赖关系分析
- 表间依赖
  - 授权码表承载业务数据与限频计数，审计表记录操作日志，管理员用户表存储账户信息
- 服务依赖
  - cardserver核心模块依赖DynamoDB SDK进行CRUD、事务、分页与限流
  - 部署脚本依赖SAM模板与AWS CLI进行资源创建与校验

```mermaid
graph LR
Core["cardserver 核心"] --> DDBK["授权码表"]
Core --> DDBU["审计表"]
Core --> DDBM["管理员用户表"]
Deploy["部署脚本"] --> Template["SAM 模板"]
Template --> DDBK
Template --> DDBU
Template --> DDBM
```

图表来源
- [src/card_server/internal/core/cardkey.go:156-219](file://src/card_server/internal/core/cardkey.go#L156-L219)
- [src/card_server/internal/core/audit.go:65-97](file://src/card_server/internal/core/audit.go#L65-L97)
- [src/card_server/deploy/template.yaml:33-85](file://src/card_server/deploy/template.yaml#L33-L85)

章节来源
- [src/card_server/internal/core/cardkey.go:156-219](file://src/card_server/internal/core/cardkey.go#L156-L219)
- [src/card_server/internal/core/audit.go:65-97](file://src/card_server/internal/core/audit.go#L65-L97)
- [src/card_server/deploy/template.yaml:33-85](file://src/card_server/deploy/template.yaml#L33-L85)

## 性能考虑
- 按请求计费模式降低冷启动成本，适合波动负载
- 使用GSI减少全表扫描，提升列表查询性能
- 合理设置TTL避免数据膨胀，降低存储与查询成本
- 批量写入使用事务保证一致性，减少网络往返

[本节提供通用指导，无需特定文件引用]

## 故障排查指南
- TTL未生效
  - 检查部署脚本输出，确认TTL状态为ENABLED
  - 若未生效，检查SAM模板中的TimeToLiveSpecification配置
- 授权码生成碰撞
  - 观察ConditionalCheckFailedException或TransactionCanceledException，整批换钥重试
- 限频异常
  - 检查窗口翻转竞态，确认删除旧窗后重试逻辑
- 审计链不完整
  - 确认审计项与业务项同事务写入，避免部分成功

章节来源
- [src/card_server/deploy/deploy.sh:56-60](file://src/card_server/deploy/deploy.sh#L56-L60)
- [installer/card_server/deploy.ps1:149-153](file://installer/card_server/deploy.ps1#L149-L153)
- [src/card_server/internal/core/cardkey.go:124-132](file://src/card_server/internal/core/cardkey.go#L124-L132)
- [src/card_server/internal/core/ratelimit.go:38-54](file://src/card_server/internal/core/ratelimit.go#L38-L54)
- [src/card_server/internal/core/audit.go:37-63](file://src/card_server/internal/core/audit.go#L37-L63)

## 结论
本项目通过SAM模板与mktables工具实现了DynamoDB表的标准化创建与TTL启用，结合cardserver核心的事务写入、GSI查询与限流机制，构建了高可用、可扩展的授权码管理平台。建议在生产环境中持续监控TTL状态与查询性能，并根据负载调整Lambda资源配置。

[本节总结性内容，无需特定文件引用]

## 附录
- 关键配置位置
  - 表结构与TTL：SAM模板（template.yaml）
  - 本地建表：mktables工具（cmd/mktables/main.go）
  - 部署校验：部署脚本（deploy.ps1 / deploy.sh）
- 参考实现
  - Card实体定义：cardkey.go
  - 限频与锁：ratelimit.go
  - 审计日志：audit.go

[本节提供附加信息，无需特定文件引用]