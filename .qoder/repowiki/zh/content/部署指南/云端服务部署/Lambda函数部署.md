# Lambda函数部署

<cite>
**本文引用的文件**
- [deploy.sh](file://src/card_server/deploy/deploy.sh)
- [template.yaml](file://src/card_server/deploy/template.yaml)
- [deploy.ps1](file://installer/card_server/deploy.ps1)
- [go.mod](file://src/card_server/go.mod)
</cite>

## 目录
1. [简介](#简介)
2. [项目结构](#项目结构)
3. [核心组件](#核心组件)
4. [架构总览](#架构总览)
5. [详细组件分析](#详细组件分析)
6. [依赖关系分析](#依赖关系分析)
7. [性能与体积优化](#性能与体积优化)
8. [故障排除指南](#故障排除指南)
9. [结论](#结论)
10. [附录：完整部署步骤](#附录完整部署步骤)

## 简介
本仓库为授权码鉴权与参数下发平台（cardserver）的AWS Lambda部署文档。重点说明：
- 交叉编译生成ARM64 Linux静态可执行文件作为Lambda入口bootstrap
- 仅打包bootstrap到ZIP的原因与优化考量
- 首次部署与后续更新的自动化流程
- 使用update-function-code进行代码更新与版本发布
- 常见构建与部署问题的排查方法

## 项目结构
与Lambda部署直接相关的目录与文件：
- src/card_server/deploy/deploy.sh：类Unix环境的一键部署脚本（含交叉编译、打包、首次/更新部署）
- src/card_server/deploy/template.yaml：SAM模板，定义Lambda、DynamoDB表、Function URL与IAM权限
- installer/card_server/deploy.ps1：Windows环境的等效部署脚本
- src/card_server/go.mod：Go模块与依赖声明

```mermaid
graph TB
A["开发者工作区"] --> B["src/card_server/cmd/cardserver<br/>主程序入口"]
B --> C["src/card_server/deploy/deploy.sh<br/>Linux/macOS部署脚本"]
B --> D["installer/card_server/deploy.ps1<br/>Windows部署脚本"]
C --> E["dist/bootstrap<br/>ARM64 Linux静态二进制"]
D --> E
E --> F["dist/function.zip<br/>仅包含bootstrap"]
F --> G["AWS Lambda<br/>provided.al2023 / arm64"]
G --> H["DynamoDB三表<br/>授权码/审计/管理员账户"]
```

图表来源
- [deploy.sh:27-37](file://src/card_server/deploy/deploy.sh#L27-L37)
- [deploy.ps1:75-105](file://installer/card_server/deploy.ps1#L75-L105)
- [template.yaml:87-145](file://src/card_server/deploy/template.yaml#L87-L145)

章节来源
- [deploy.sh:1-72](file://src/card_server/deploy/deploy.sh#L1-L72)
- [deploy.ps1:1-175](file://installer/card_server/deploy.ps1#L1-L175)
- [template.yaml:1-145](file://src/card_server/deploy/template.yaml#L1-L145)

## 核心组件
- 交叉编译与产物：通过设置GOOS=linux、GOARCH=arm64、CGO_ENABLED=0，将Go源码编译为ARM64 Linux静态可执行文件bootstrap，并输出到dist/bootstrap
- ZIP打包：仅将bootstrap放入function.zip，确保包体最小化；在Windows路径下强制设置可执行位0755，避免Lambda报Permission denied
- 首次部署：使用SAM模板创建Lambda函数、DynamoDB表、Function URL与IAM策略，并将机密从SSM或环境变量注入
- 更新发布：使用aws lambda update-function-code上传新的function.zip并自动发布新版本，等待生效并输出LastModified等信息

章节来源
- [deploy.sh:27-37](file://src/card_server/deploy/deploy.sh#L27-L37)
- [deploy.sh:64-71](file://src/card_server/deploy/deploy.sh#L64-L71)
- [deploy.ps1:75-105](file://installer/card_server/deploy.ps1#L75-L105)
- [deploy.ps1:161-174](file://installer/card_server/deploy.ps1#L161-L174)
- [template.yaml:87-145](file://src/card_server/deploy/template.yaml#L87-L145)

## 架构总览
Lambda运行时采用provided.al2023自定义运行时，入口为bootstrap可执行文件。应用通过环境变量读取配置与密钥，访问DynamoDB三张表（授权码、审计、管理员账户），并通过Function URL暴露公网HTTPS接口，无需API Gateway。

```mermaid
sequenceDiagram
participant Dev as "开发者"
participant Script as "部署脚本"
participant Lambda as "AWS Lambda"
participant DDB as "DynamoDB"
participant SSM as "Parameter Store(SSM)"
Dev->>Script : 运行部署脚本(首次/更新)
Script->>Script : 交叉编译 GOOS=linux GOARCH=arm64 CGO_ENABLED=0
Script->>Script : 打包 dist/function.zip(仅 bootstrap)
alt 首次部署
Script->>SSM : 读取机密(环境变量优先)
Script->>Lambda : SAM部署(建表/函数/URL/IAM)
else 更新部署
Script->>Lambda : update-function-code --zip-file fileb : //dist/function.zip --publish
end
Lambda->>DDB : 读写授权码/审计/管理员数据
Lambda-->>Dev : 返回Function URL与状态信息
```

图表来源
- [deploy.sh:27-37](file://src/card_server/deploy/deploy.sh#L27-L37)
- [deploy.sh:39-61](file://src/card_server/deploy/deploy.sh#L39-L61)
- [deploy.sh:64-71](file://src/card_server/deploy/deploy.sh#L64-L71)
- [deploy.ps1:75-105](file://installer/card_server/deploy.ps1#L75-L105)
- [deploy.ps1:117-174](file://installer/card_server/deploy.ps1#L117-L174)
- [template.yaml:87-145](file://src/card_server/deploy/template.yaml#L87-L145)

## 详细组件分析

### 交叉编译与bootstrap生成
- 目标平台：Linux ARM64（GOOS=linux, GOARCH=arm64）
- 关闭CGO：CGO_ENABLED=0，确保生成完全静态链接的二进制，避免依赖系统库导致兼容性问题
- 构建选项：-trimpath去除本地路径信息；-ldflags '-s -w'剥离符号与调试信息以减小体积
- 输出位置：dist/bootstrap，供后续打包为function.zip

```mermaid
flowchart TD
Start(["开始"]) --> SetEnv["设置环境变量<br/>GOOS=linux<br/>GOARCH=arm64<br/>CGO_ENABLED=0"]
SetEnv --> Build["go build -trimpath -ldflags '-s -w' -o dist/bootstrap ./cmd/cardserver"]
Build --> Check{"构建成功?"}
Check --> |否| Fail["失败：检查依赖/工具链/权限"]
Check --> |是| Pack["进入ZIP打包阶段"]
Fail --> End(["结束"])
Pack --> End
```

图表来源
- [deploy.sh:27-29](file://src/card_server/deploy/deploy.sh#L27-L29)
- [deploy.ps1:75-83](file://installer/card_server/deploy.ps1#L75-L83)

章节来源
- [deploy.sh:27-29](file://src/card_server/deploy/deploy.sh#L27-L29)
- [deploy.ps1:75-83](file://installer/card_server/deploy.ps1#L75-L83)
- [go.mod:1-29](file://src/card_server/go.mod#L1-L29)

### ZIP打包与可执行位设置
- 仅包含bootstrap：function.zip中只放入bootstrap，不引入其他文件或依赖，最大化减少包大小与冷启动开销
- Windows可执行位：Windows默认zip不包含Unix可执行位，脚本通过Python zipfile设置external_attr为0755，使Lambda能正确执行
- 压缩方式：使用ZIP_DEFLATED压缩，平衡体积与解压速度

```mermaid
flowchart TD
PStart(["开始"]) --> CreateZip["创建 function.zip"]
CreateZip --> AddBoot["添加 bootstrap 文件"]
AddBoot --> SetPerm{"是否Windows环境?"}
SetPerm --> |是| FixPerm["设置外部属性 0755<br/>rwxr-xr-x"]
SetPerm --> |否| Done["完成"]
FixPerm --> Done
Done --> PEnd(["结束"])
```

图表来源
- [deploy.sh:31-37](file://src/card_server/deploy/deploy.sh#L31-L37)
- [deploy.ps1:85-98](file://installer/card_server/deploy.ps1#L85-L98)

章节来源
- [deploy.sh:31-37](file://src/card_server/deploy/deploy.sh#L31-L37)
- [deploy.ps1:85-98](file://installer/card_server/deploy.ps1#L85-L98)

### 首次部署流程（SAM）
- 参数来源：优先使用环境变量，其次从同区SSM SecureString读取三项机密（admin-root-password、session-key、master-key）
- 资源创建：通过SAM模板创建Lambda函数（provided.al2023/arm64）、DynamoDB三表（PAY_PER_REQUEST+TTL）、Function URL（AuthType NONE，CORS允许管理端源）
- 权限策略：授予Lambda对三张表的CRUD权限，并对审计表追加写权限；补充TransactWriteItems跨表事务权限
- 后置校验：部署后检查授权码表TTL是否ENABLED，确保失效授权码可回收

```mermaid
sequenceDiagram
participant Dev as "开发者"
participant PS as "PowerShell脚本"
participant SAM as "SAM CLI"
participant CFN as "CloudFormation"
participant L as "Lambda"
participant D as "DynamoDB"
Dev->>PS : 运行 deploy.ps1 -First
PS->>PS : 读取/生成机密(环境变量 > SSM)
PS->>SAM : sam deploy --template ... --parameter-overrides ...
SAM->>CFN : 创建堆栈(函数/表/URL/IAM)
CFN-->>L : 创建函数(入口 bootstrap)
CFN-->>D : 创建三张表(启用TTL)
PS->>D : 校验 TTL 状态
PS-->>Dev : 输出 FunctionUrl 与结果
```

图表来源
- [deploy.ps1:117-153](file://installer/card_server/deploy.ps1#L117-L153)
- [template.yaml:32-145](file://src/card_server/deploy/template.yaml#L32-L145)

章节来源
- [deploy.ps1:117-153](file://installer/card_server/deploy.ps1#L117-L153)
- [template.yaml:32-145](file://src/card_server/deploy/template.yaml#L32-L145)

### 更新发布流程（update-function-code）
- 日常更新：仅调用update-function-code上传新的function.zip并自动发布新版本，无需重建基础设施
- 等待生效：使用wait命令等待函数更新完成，再查询LastModified、CodeSize、State等配置信息
- 版本管理：--publish参数会创建新版本，便于回滚与灰度

```mermaid
sequenceDiagram
participant Dev as "开发者"
participant SH as "Bash脚本"
participant AWS as "AWS CLI"
participant L as "Lambda"
Dev->>SH : 运行 deploy.sh (无 --first)
SH->>AWS : aws lambda update-function-code --zip-file fileb : //dist/function.zip --publish
AWS->>L : 上传代码并发布新版本
SH->>AWS : aws lambda wait function-updated
AWS-->>SH : 返回函数配置(LastModified/CodeSize/State)
SH-->>Dev : 输出更新结果
```

图表来源
- [deploy.sh:64-71](file://src/card_server/deploy/deploy.sh#L64-L71)
- [deploy.ps1:161-174](file://installer/card_server/deploy.ps1#L161-L174)

章节来源
- [deploy.sh:64-71](file://src/card_server/deploy/deploy.sh#L64-L71)
- [deploy.ps1:161-174](file://installer/card_server/deploy.ps1#L161-L174)

## 依赖关系分析
- Go模块依赖：主要依赖AWS SDK v2（DynamoDB、配置加载、凭证等），以及aws-lambda-go用于Lambda事件处理
- 运行时依赖：Lambda provided.al2023提供AlmaLinux 2023基础镜像，配合ARM64架构
- 外部服务：DynamoDB（三张表）、Parameter Store（机密存储）

```mermaid
graph LR
App["cardserver 应用"] --> SDK["aws-sdk-go-v2"]
App --> LambdaGo["aws-lambda-go"]
App --> DDB["DynamoDB"]
App --> SSM["Parameter Store(SSM)"]
```

图表来源
- [go.mod:1-29](file://src/card_server/go.mod#L1-L29)
- [template.yaml:87-145](file://src/card_server/deploy/template.yaml#L87-L145)

章节来源
- [go.mod:1-29](file://src/card_server/go.mod#L1-L29)
- [template.yaml:87-145](file://src/card_server/deploy/template.yaml#L87-L145)

## 性能与体积优化
- 静态链接与CGO禁用：CGO_ENABLED=0确保无动态依赖，提升兼容性并减少体积
- 构建裁剪：-trimpath去除本地路径；-ldflags '-s -w'移除符号与调试信息
- 最小ZIP：仅包含bootstrap，避免无关文件增加包大小与冷启动时间
- 可执行位：Windows环境下强制0755，避免权限问题导致的额外重试与错误

[本节为通用指导，不直接分析具体文件]

## 故障排除指南
- Permission denied（Lambda无法执行bootstrap）
  - 原因：Windows打包未设置Unix可执行位
  - 解决：使用脚本中的Python zipfile设置external_attr为0755
  - 参考路径：[deploy.ps1:85-98](file://installer/card_server/deploy.ps1#L85-L98)

- 构建失败（go build报错）
  - 检查：Go工具链安装、网络下载依赖、权限
  - 参考路径：[deploy.ps1:75-83](file://installer/card_server/deploy.ps1#L75-L83)

- 首次部署失败（sam deploy报错）
  - 检查：AWS凭证、区域、IAM权限、SAM CLI安装
  - 参考路径：[deploy.ps1:117-147](file://installer/card_server/deploy.ps1#L117-L147)

- TTL未生效（授权码堆积）
  - 检查：DynamoDB表TimeToLiveSpecification是否正确启用
  - 参考路径：[deploy.ps1:149-153](file://installer/card_server/deploy.ps1#L149-L153), [template.yaml:57-59](file://src/card_server/deploy/template.yaml#L57-L59)

- 更新后未生效
  - 检查：update-function-code是否成功、wait是否超时、版本是否发布
  - 参考路径：[deploy.sh:64-71](file://src/card_server/deploy/deploy.sh#L64-L71), [deploy.ps1:161-174](file://installer/card_server/deploy.ps1#L161-L174)

章节来源
- [deploy.ps1:85-98](file://installer/card_server/deploy.ps1#L85-L98)
- [deploy.ps1:75-83](file://installer/card_server/deploy.ps1#L75-L83)
- [deploy.ps1:117-147](file://installer/card_server/deploy.ps1#L117-L147)
- [deploy.ps1:149-153](file://installer/card_server/deploy.ps1#L149-L153)
- [deploy.sh:64-71](file://src/card_server/deploy/deploy.sh#L64-L71)
- [template.yaml:57-59](file://src/card_server/deploy/template.yaml#L57-L59)

## 结论
本项目通过严格的交叉编译与最小化ZIP打包，实现了高效、稳定的AWS Lambda部署。首次部署使用SAM模板一次性创建所有资源，后续更新仅需上传bootstrap并自动发布新版本。通过完善的脚本与校验机制，降低了部署复杂度与出错概率。

[本节为总结性内容，不直接分析具体文件]

## 附录：完整部署步骤

### 前置条件
- 已安装Go工具链、Python、AWS CLI、SAM CLI
- 已配置AWS凭证与区域（默认ap-east-1）
- 可选：预先在SSM种入机密（admin-root-password、session-key、master-key）

### 首次部署
- Windows环境：
  - 运行：powershell -File installer\card_server\deploy.ps1 -First
  - 脚本将交叉编译、打包、创建资源并输出Function URL
- 类Unix环境：
  - 运行：./src/card_server/deploy/deploy.sh --first
  - 脚本将交叉编译、打包、创建资源并校验TTL

### 后续更新
- Windows环境：
  - 运行：powershell -File installer\card_server\deploy.ps1
  - 脚本将交叉编译、打包、更新函数并发布新版本
- 类Unix环境：
  - 运行：./src/card_server/deploy/deploy.sh
  - 脚本将交叉编译、打包、更新函数并发布新版本

### 关键命令参考
- 交叉编译：GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags '-s -w' -o dist/bootstrap ./cmd/cardserver
- 打包ZIP：仅包含bootstrap，Windows下设置0755可执行位
- 首次部署：sam deploy --template deploy/template.yaml --stack-name fengshen-cardkey --capabilities CAPABILITY_IAM --resolve-s3 --no-confirm-changeset --no-fail-on-empty-changeset --parameter-overrides ...
- 更新发布：aws lambda update-function-code --function-name fengshen-cardkey --region ap-east-1 --zip-file fileb://dist/function.zip --publish

章节来源
- [deploy.ps1:1-21](file://installer/card_server/deploy.ps1#L1-L21)
- [deploy.ps1:75-105](file://installer/card_server/deploy.ps1#L75-L105)
- [deploy.ps1:117-174](file://installer/card_server/deploy.ps1#L117-L174)
- [deploy.sh:1-11](file://src/card_server/deploy/deploy.sh#L1-L11)
- [deploy.sh:27-37](file://src/card_server/deploy/deploy.sh#L27-L37)
- [deploy.sh:39-71](file://src/card_server/deploy/deploy.sh#L39-L71)
- [template.yaml:87-145](file://src/card_server/deploy/template.yaml#L87-L145)