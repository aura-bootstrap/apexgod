# 客户端API

<cite>
**本文引用的文件**
- [src/user_client/backend/internal/cardkey/client.go](file://src/user_client/backend/internal/cardkey/client.go)
- [src/user_client/backend/cmd/fengshen-engine/cardkey_api.go](file://src/user_client/backend/cmd/fengshen-engine/cardkey_api.go)
- [src/user_client/backend/internal/cardkey/guard.go](file://src/user_client/backend/internal/cardkey/guard.go)
- [src/user_client/backend/internal/cardkey/keyfile.go](file://src/user_client/backend/internal/cardkey/keyfile.go)
- [src/user_client/backend/internal/cardkey/unpack.go](file://src/user_client/backend/internal/cardkey/unpack.go)
- [src/card_server/internal/core/handler.go](file://src/card_server/internal/core/handler.go)
- [src/card_server/internal/core/types.go](file://src/card_server/internal/core/types.go)
- [src/card_server/internal/core/crypto.go](file://src/card_server/internal/core/crypto.go)
- [src/user_client/frontend/lib/cardkey.dart](file://src/user_client/frontend/lib/cardkey.dart)
</cite>

## 目录
1. [简介](#简介)
2. [项目结构](#项目结构)
3. [核心组件](#核心组件)
4. [架构总览](#架构总览)
5. [详细组件分析](#详细组件分析)
6. [依赖关系分析](#依赖关系分析)
7. [性能与可靠性](#性能与可靠性)
8. [故障排查指南](#故障排查指南)
9. [结论](#结论)
10. [附录：信封格式与调用示例](#附录信封格式与调用示例)

## 简介
本文件面向客户端开发者，系统化说明 /api/cardkey/* 前缀的客户端接口与后端授权码服务（cardserver）之间的交互协议。重点覆盖：
- 信封 Envelope 的结构、字段含义与使用方式
- 三个核心 action：activate、verify、verify-task 的参数、流程与安全机制
- 授权码验证流程、设备绑定机制与安全防护（防重放、限流、时间窗等）
- 参数包 ParamPack 的加密/解密与 AAD 绑定
- 不同编程语言的调用要点与最佳实践

## 项目结构
- 本地引擎侧提供 HTTP 端点 /api/cardkey/status、/api/cardkey/activate、/api/cardkey/deactivate，供 Flutter 前端或上层应用调用。这些端点内部通过 Guard 编排，最终调用远端 cardserver 的 Function URL 进行授权码激活与校验。
- 远端 cardserver 统一接收 POST 信封，按 action 路由到 activate/verify/verify-task 处理逻辑，并返回统一响应 Resp。

```mermaid
graph TB
FE["Flutter/上层应用"] --> LAPI["本地引擎 /api/cardkey/*"]
LAPI --> GUARD["Guard(机器码/密钥管理)"]
GUARD --> CLIENT["Client(信封封装+重试)"]
CLIENT --> SERVER["cardserver Function URL<br/>/api/cardkey/*"]
SERVER --> HANDLER["handler.go 路由分发"]
HANDLER --> CORE["业务处理: activate/verify/verify-task"]
```

图表来源
- [src/user_client/backend/cmd/fengshen-engine/cardkey_api.go:51-85](file://src/user_client/backend/cmd/fengshen-engine/cardkey_api.go#L51-L85)
- [src/user_client/backend/internal/cardkey/guard.go:17-52](file://src/user_client/backend/internal/cardkey/guard.go#L17-L52)
- [src/user_client/backend/internal/cardkey/client.go:17-48](file://src/user_client/backend/internal/cardkey/client.go#L17-L48)
- [src/card_server/internal/core/handler.go:9-105](file://src/card_server/internal/core/handler.go#L9-L105)

章节来源
- [src/user_client/backend/cmd/fengshen-engine/cardkey_api.go:51-85](file://src/user_client/backend/cmd/fengshen-engine/cardkey_api.go#L51-L85)
- [src/user_client/backend/internal/cardkey/guard.go:17-52](file://src/user_client/backend/internal/cardkey/guard.go#L17-L52)
- [src/user_client/backend/internal/cardkey/client.go:17-48](file://src/user_client/backend/internal/cardkey/client.go#L17-L48)
- [src/card_server/internal/core/handler.go:9-105](file://src/card_server/internal/core/handler.go#L9-L105)

## 核心组件
- 信封 Envelope：统一请求体，包含 project、action、task_info（可选）、auth（鉴权段）。
- 鉴权 Auth：card_key、machine_hash、ts、nonce，以及仅在 activate 时使用的 degraded、vm_hint、proof。
- 响应 Resp：统一成功/失败结构；activate/verify 返回 param_key、expires_at、param_key_wrapped；verify-task 返回 param_pack、param_version、expires_at。
- 参数包 ParamPack：AES-256-GCM 加密的任务参数，含 v、iv、ct、tag，并通过 AAD 绑定 card_key、nonce、param_version。
- 本地存储 KeyFile：cardkey.json，DPAPI 保护 param_key，记录授权码、机器码、过期时间与参数版本。

章节来源
- [src/card_server/internal/core/types.go:7-54](file://src/card_server/internal/core/types.go#L7-L54)
- [src/user_client/backend/internal/cardkey/client.go:43-70](file://src/user_client/backend/internal/cardkey/client.go#L43-L70)
- [src/user_client/backend/internal/cardkey/keyfile.go:11-27](file://src/user_client/backend/internal/cardkey/keyfile.go#L11-L27)
- [src/user_client/backend/internal/cardkey/unpack.go:18-55](file://src/user_client/backend/internal/cardkey/unpack.go#L18-L55)

## 架构总览
- 客户端发起 /api/cardkey/activate 或 /api/cardkey/status 等本地端点请求。
- 本地引擎将用户输入（如授权码）交由 Guard 编排：采集机器码、读取/写入本地 cardkey.json、构造信封并调用远端 cardserver。
- cardserver 解析信封，执行 ts 窗口检查、限频、防重放 nonce 烧写、状态机事务，再返回统一响应。
- 客户端根据 resp.ok 与错误码决定后续动作（如提示用户、重试、重新激活）。

```mermaid
sequenceDiagram
participant App as "应用"
participant Local as "本地引擎 /api/cardkey/*"
participant Guard as "Guard"
participant Client as "Client"
participant Server as "cardserver"
App->>Local : POST /api/cardkey/activate {card_key}
Local->>Guard : Activate(card_key)
Guard->>Client : call("activate", taskInfo=nil)
Client->>Server : POST 信封{project,action=activate,auth}
Server-->>Client : Resp{ok,param_key|wrapped,expires_at}
Client-->>Guard : 返回结果
Guard-->>Local : 保存卡信息(cardkey.json)
Local-->>App : 返回状态(脱敏)
```

图表来源
- [src/user_client/backend/cmd/fengshen-engine/cardkey_api.go:55-75](file://src/user_client/backend/cmd/fengshen-engine/cardkey_api.go#L55-L75)
- [src/user_client/backend/internal/cardkey/guard.go:126-167](file://src/user_client/backend/internal/cardkey/guard.go#L126-L167)
- [src/user_client/backend/internal/cardkey/client.go:179-218](file://src/user_client/backend/internal/cardkey/client.go#L179-L218)
- [src/card_server/internal/core/handler.go:146-161](file://src/card_server/internal/core/handler.go#L146-L161)

## 详细组件分析

### 信封 Envelope 与响应 Resp
- Envelope
  - project：项目标识（固定为 fengshen）
  - action：枚举值 activate、verify、verify-task
  - task_info：仅 verify-task 需要，JSON 对象，由策略层 ValidateTaskInfo 校验
  - auth：鉴权段
    - card_key：授权码（服务端会归一化）
    - machine_hash：机器指纹（64位十六进制，服务端会归一化）
    - ts：Unix 秒级时间戳
    - nonce：一次性随机串，服务端见后即焚，防重放
    - degraded、vm_hint：仅 activate 有意义，用于运营可见性
    - proof：同机幂等重激活持有证明（HMAC），仅 activate 携带
- Resp
  - ok：是否成功
  - code/message：失败时的错误码与中文消息
  - activate/verify 成功：param_key（base64）、expires_at、param_key_wrapped（true 表示用旧 key 封装的新 key）
  - verify-task 成功：param_pack（v/iv/ct/tag）、param_version、expires_at

章节来源
- [src/card_server/internal/core/types.go:7-54](file://src/card_server/internal/core/types.go#L7-L54)
- [src/user_client/backend/internal/cardkey/client.go:43-70](file://src/user_client/backend/internal/cardkey/client.go#L43-L70)
- [src/card_server/internal/core/handler.go:41-105](file://src/card_server/internal/core/handler.go#L41-L105)

### activate（激活）
- 目的：完成授权码激活，获取 param_key 并落盘 cardkey.json，设置过期时间。
- 流程要点
  - 本地采集机器码与虚拟机迹象（degraded、vm_hint），必要时携带 proof 以支持同机幂等重激活。
  - 客户端每次尝试生成新的 ts+nonce，避免复用已焚烧的 nonce。
  - 若服务端返回 param_key_wrapped=true，则需用本地旧 param_key 解封新 key。
  - 成功后将 card_key、machine_hash、param_key（DPAPI 保护）、activated_at、expires_at、param_version 写入 cardkey.json。
- 安全要点
  - 防重放：nonce 一次性，服务端条件写烧写。
  - 限流：按 IP 限制激活频率，连续失败触发锁。
  - 时间窗：ts 偏差过大将被拒绝。
  - 同机幂等重激活：通过 proof 防止他机夺号换 key。

```mermaid
flowchart TD
Start(["开始"]) --> Collect["采集机器码/虚拟机迹象"]
Collect --> BuildAuth{"是否已有旧 param_key?"}
BuildAuth -- 是 --> AddProof["计算 proof(HMAC)"]
BuildAuth -- 否 --> SkipProof["跳过 proof"]
AddProof --> CallActivate["调用服务端 activate"]
SkipProof --> CallActivate
CallActivate --> RespOK{"ok==true ?"}
RespOK -- 否 --> HandleErr["按错误码提示/重试"]
RespOK -- 是 --> CheckWrapped{"param_key_wrapped ?"}
CheckWrapped -- 是 --> Unwrap["用旧 key 解封新 key"]
CheckWrapped -- 否 --> UsePlain["直接使用明文 key"]
Unwrap --> SaveKey["DPAPI 保护后写入 cardkey.json"]
UsePlain --> SaveKey
SaveKey --> End(["结束"])
HandleErr --> End
```

图表来源
- [src/user_client/backend/internal/cardkey/guard.go:126-167](file://src/user_client/backend/internal/cardkey/guard.go#L126-L167)
- [src/user_client/backend/internal/cardkey/client.go:179-218](file://src/user_client/backend/internal/cardkey/client.go#L179-L218)
- [src/card_server/internal/core/handler.go:146-161](file://src/card_server/internal/core/handler.go#L146-L161)

章节来源
- [src/user_client/backend/internal/cardkey/guard.go:126-167](file://src/user_client/backend/internal/cardkey/guard.go#L126-L167)
- [src/user_client/backend/internal/cardkey/client.go:179-218](file://src/user_client/backend/internal/cardkey/client.go#L179-L218)
- [src/card_server/internal/core/handler.go:146-161](file://src/card_server/internal/core/handler.go#L146-L161)

### verify（轻量校验）
- 目的：在关键节点快速校验授权有效性，不下载任务参数。
- 流程要点
  - 构造 auth（card_key、machine_hash、ts、nonce），发送 action=verify。
  - 服务端校验授权码状态、时间窗、限频、防重放，返回 expires_at。
- 适用场景：启动时或任务执行前做轻量闸门检查。

```mermaid
sequenceDiagram
participant App as "应用"
participant Guard as "Guard"
participant Client as "Client"
participant Server as "cardserver"
App->>Guard : Check()
Guard->>Client : Verify(card_key,machine_hash)
Client->>Server : POST 信封{action=verify,auth}
Server-->>Client : Resp{ok,expires_at}
Client-->>Guard : 成功/错误
Guard-->>App : 通过/失败
```

图表来源
- [src/user_client/backend/internal/cardkey/guard.go:183-196](file://src/user_client/backend/internal/cardkey/guard.go#L183-L196)
- [src/user_client/backend/internal/cardkey/client.go:220-230](file://src/user_client/backend/internal/cardkey/client.go#L220-L230)
- [src/card_server/internal/core/handler.go:163-169](file://src/card_server/internal/core/handler.go#L163-L169)

章节来源
- [src/user_client/backend/internal/cardkey/guard.go:183-196](file://src/user_client/backend/internal/cardkey/guard.go#L183-L196)
- [src/user_client/backend/internal/cardkey/client.go:220-230](file://src/user_client/backend/internal/cardkey/client.go#L220-L230)
- [src/card_server/internal/core/handler.go:163-169](file://src/card_server/internal/core/handler.go#L163-L169)

### verify-task（获取任务参数）
- 目的：在授权通过后，获取加密的任务参数包 param_pack，并在本地用 param_key 解包得到 CoreProfile。
- 流程要点
  - 先执行 verify（确保授权有效），再发送 action=verify-task，附带 task_info。
  - 服务端校验 task_info schema，生成参数，用 master key 打开 param_key_enc，打包为 ParamPack（AES-256-GCM，AAD=card_key|nonce|version）。
  - 客户端收到 param_pack 后，用本地 param_key 与本次成功的 nonce、param_version 解包。
  - 若解包失败（密钥失配/篡改/AAD 错），视为本地凭据失效，清除 cardkey.json 并引导重新激活。
- 安全要点
  - AAD 绑定 card_key、nonce、param_version，任一不匹配即失败。
  - 参数版本更新后落盘，便于下次请求参考。

```mermaid
sequenceDiagram
participant App as "应用"
participant Guard as "Guard"
participant Client as "Client"
participant Server as "cardserver"
App->>Guard : FetchCore(task_info)
Guard->>Client : FetchParams(task_info)
Client->>Server : POST 信封{action=verify-task,auth,task_info}
Server-->>Client : Resp{ok,param_pack,param_version,expires_at}
Client-->>Guard : 返回 param_pack + nonce + version
Guard->>Guard : UnpackCoreProfile(param_key, pack, card_key, nonce, version)
Guard-->>App : CoreProfile 或 引导重新激活
```

图表来源
- [src/user_client/backend/internal/cardkey/guard.go:198-236](file://src/user_client/backend/internal/cardkey/guard.go#L198-L236)
- [src/user_client/backend/internal/cardkey/client.go:232-245](file://src/user_client/backend/internal/cardkey/client.go#L232-L245)
- [src/card_server/internal/core/handler.go:171-205](file://src/card_server/internal/core/handler.go#L171-L205)
- [src/user_client/backend/internal/cardkey/unpack.go:18-55](file://src/user_client/backend/internal/cardkey/unpack.go#L18-L55)

章节来源
- [src/user_client/backend/internal/cardkey/guard.go:198-236](file://src/user_client/backend/internal/cardkey/guard.go#L198-L236)
- [src/user_client/backend/internal/cardkey/client.go:232-245](file://src/user_client/backend/internal/cardkey/client.go#L232-L245)
- [src/card_server/internal/core/handler.go:171-205](file://src/card_server/internal/core/handler.go#L171-L205)
- [src/user_client/backend/internal/cardkey/unpack.go:18-55](file://src/user_client/backend/internal/cardkey/unpack.go#L18-L55)

### 本地 API（/api/cardkey/*）
- GET /api/cardkey/status：返回当前授权状态（已脱敏：授权码前4后4、机器码前8），不包含敏感字段。
- POST /api/cardkey/activate：提交 {card_key}，成功返回状态；失败返回 409 与中文自救提示。
- POST /api/cardkey/deactivate：清除本地激活（不换绑；换绑需管理端操作）。

章节来源
- [src/user_client/backend/cmd/fengshen-engine/cardkey_api.go:51-85](file://src/user_client/backend/cmd/fengshen-engine/cardkey_api.go#L51-L85)
- [src/user_client/frontend/lib/cardkey.dart:3-7](file://src/user_client/frontend/lib/cardkey.dart#L3-L7)

## 依赖关系分析
- 客户端侧
  - Guard 负责机器码采集、本地密钥管理、与服务端通信编排。
  - Client 负责信封封装、指数退避重试、可重试错误码识别。
  - KeyFile 负责 cardkey.json 的读写与 DPAPI 保护。
  - unpack 提供 AES-256-GCM 解包与 AAD 重组。
- 服务端侧
  - handler 负责信封解析、action 路由、限频、防重放、业务处理。
  - types 定义 Envelope/Auth/Resp/ParamPack 等数据结构。
  - crypto 提供 PackParams/UnpackParams、NormalizeMachineHash、ConstantTimeEqual 等工具。

```mermaid
graph LR
Guard["Guard"] --> Client["Client"]
Guard --> KeyFile["KeyFile"]
Client --> Unpack["unpack(AES-GCM)"]
Client --> Server["cardserver handler"]
Server --> Types["types(Envelope/Auth/Resp)"]
Server --> Crypto["crypto(Pack/Unpack)"]
```

图表来源
- [src/user_client/backend/internal/cardkey/guard.go:17-52](file://src/user_client/backend/internal/cardkey/guard.go#L17-L52)
- [src/user_client/backend/internal/cardkey/client.go:17-48](file://src/user_client/backend/internal/cardkey/client.go#L17-L48)
- [src/user_client/backend/internal/cardkey/keyfile.go:11-27](file://src/user_client/backend/internal/cardkey/keyfile.go#L11-L27)
- [src/user_client/backend/internal/cardkey/unpack.go:18-55](file://src/user_client/backend/internal/cardkey/unpack.go#L18-L55)
- [src/card_server/internal/core/handler.go:9-105](file://src/card_server/internal/core/handler.go#L9-L105)
- [src/card_server/internal/core/types.go:7-54](file://src/card_server/internal/core/types.go#L7-L54)
- [src/card_server/internal/core/crypto.go:141-189](file://src/card_server/internal/core/crypto.go#L141-L189)

章节来源
- [src/user_client/backend/internal/cardkey/guard.go:17-52](file://src/user_client/backend/internal/cardkey/guard.go#L17-L52)
- [src/user_client/backend/internal/cardkey/client.go:17-48](file://src/user_client/backend/internal/cardkey/client.go#L17-L48)
- [src/user_client/backend/internal/cardkey/keyfile.go:11-27](file://src/user_client/backend/internal/cardkey/keyfile.go#L11-L27)
- [src/user_client/backend/internal/cardkey/unpack.go:18-55](file://src/user_client/backend/internal/cardkey/unpack.go#L18-L55)
- [src/card_server/internal/core/handler.go:9-105](file://src/card_server/internal/core/handler.go#L9-L105)
- [src/card_server/internal/core/types.go:7-54](file://src/card_server/internal/core/types.go#L7-L54)
- [src/card_server/internal/core/crypto.go:141-189](file://src/card_server/internal/core/crypto.go#L141-L189)

## 性能与可靠性
- 指数退避重试：网络错误、5xx、SERVER_BUSY/RATE_LIMITED/REPLAY 等软失败，按 1s/2s/4s 重试最多 3 次。
- 限流与防爆破：
  - activate：按 IP 限制 10/min，连续失败 10 次锁定 30min。
  - verify：每授权码+源 IP 120/min。
  - verify-task：每授权码+源 IP 30/min（更严格）。
- 防重放：nonce 一次性，服务端条件写烧写；客户端每次尝试必须生成新的 ts+nonce。
- 时间窗：ts 偏差过大直接拒绝，避免时钟漂移攻击。
- 参数包完整性：AES-256-GCM 加 tag，AAD 绑定 card_key、nonce、param_version，任何篡改或不匹配均失败。

章节来源
- [src/user_client/backend/internal/cardkey/client.go:72-81](file://src/user_client/backend/internal/cardkey/client.go#L72-L81)
- [src/user_client/backend/internal/cardkey/client.go:105-138](file://src/user_client/backend/internal/cardkey/client.go#L105-L138)
- [src/card_server/internal/core/handler.go:87-144](file://src/card_server/internal/core/handler.go#L87-L144)
- [src/card_server/internal/core/crypto.go:141-189](file://src/card_server/internal/core/crypto.go#L141-L189)

## 故障排查指南
- 常见错误码与自救提示（客户端映射表）
  - CARD_NOT_FOUND：授权码不存在，请核对后重新输入
  - CARD_BANNED：该授权码已被封禁，请联系发行方
  - CARD_BOUND_OTHER：该授权码已绑定其他电脑，或本机授权数据已丢失；请联系发行方解绑后重新激活
  - CARD_EXPIRED：授权码已到期，请续期或购买新授权码
  - REPLAY：请求被拒绝（防重放），请重试
  - TS_SKEW：本机时间与服务器偏差过大，请校准系统时间后重试
  - RATE_LIMITED：操作过于频繁，请稍后再试
  - TASK_INFO_INVALID：任务参数非法（客户端版本过旧），请升级软件
  - PROJECT_UNKNOWN：项目未注册（客户端版本过旧），请升级软件
  - UNAUTHORIZED：未授权访问
  - SERVER_BUSY：服务繁忙，请稍后再试
  - NO_PARAMS：参数库未配置，请联系发行方
  - BAD_REQUEST：请求非法（客户端版本过旧），请升级软件
- 本地自检建议
  - 确认系统时间准确（NTP）
  - 确认网络可达且无代理拦截
  - 若多次 REPLAY 或 RATE_LIMITED，等待一段时间再试
  - 若出现密钥失配（解包失败），清除本地授权并重新激活
- 日志与调试
  - 本地引擎返回 409 时，error 文本通常已是中文提示
  - 可使用服务端辅助工具 unpack 解码 param_pack 核对下发内容（开发/冒烟阶段）

章节来源
- [src/user_client/backend/internal/cardkey/client.go:247-292](file://src/user_client/backend/internal/cardkey/client.go#L247-L292)
- [src/user_client/frontend/lib/cardkey.dart:46-69](file://src/user_client/frontend/lib/cardkey.dart#L46-L69)
- [src/card_server/cmd/unpack/main.go:1-40](file://src/card_server/cmd/unpack/main.go#L1-L40)

## 结论
本客户端 API 通过统一的信封协议与强安全机制（防重放、限流、时间窗、GCM 完整性校验）实现授权码激活、校验与任务参数下发。客户端应严格遵循每次请求生成新 ts+nonce、正确组装 AAD、处理可重试错误与自愈流程（密钥失配时重新激活）。本地 API 提供友好的状态查询与激活入口，便于上层应用集成。

## 附录：信封格式与调用示例

### 信封 Envelope 结构
- 字段
  - project：字符串，项目标识（fengshen）
  - action：枚举，activate | verify | verify-task
  - task_info：可选 JSON 对象，仅 verify-task 使用
  - auth：鉴权段
    - card_key：字符串，授权码
    - machine_hash：字符串，64 位十六进制机器指纹
    - ts：整数，Unix 秒
    - nonce：字符串，一次性随机串
    - degraded：布尔，仅 activate 使用
    - vm_hint：布尔，仅 activate 使用
    - proof：字符串，仅 activate 使用（同机幂等重激活持有证明）

章节来源
- [src/card_server/internal/core/types.go:7-28](file://src/card_server/internal/core/types.go#L7-L28)
- [src/user_client/backend/internal/cardkey/client.go:43-48](file://src/user_client/backend/internal/cardkey/client.go#L43-L48)

### 响应 Resp 结构
- 通用字段
  - ok：布尔
  - code：字符串（失败时）
  - message：字符串（失败时）
- activate/verify 成功
  - param_key：字符串（base64，仅 activate）
  - expires_at：整数（秒级 epoch）
  - param_key_wrapped：布尔（true 表示新 key 用旧 key 封装）
- verify-task 成功
  - param_pack：对象 {v, iv, ct, tag}
  - param_version：整数
  - expires_at：整数

章节来源
- [src/card_server/internal/core/types.go:30-54](file://src/card_server/internal/core/types.go#L30-L54)
- [src/user_client/backend/internal/cardkey/client.go:50-70](file://src/user_client/backend/internal/cardkey/client.go#L50-L70)

### 参数包 ParamPack 与 AAD
- ParamPack
  - v：协议版本（当前 3）
  - iv：12 字节随机 IV（base64）
  - ct：密文（base64）
  - tag：认证标签（base64）
- AAD 组成
  - card_key + "|" + task_nonce + "|" + param_version
- 加密算法
  - AES-256-GCM，服务端 PackParams，客户端 UnpackCoreProfile

章节来源
- [src/card_server/internal/core/crypto.go:141-189](file://src/card_server/internal/core/crypto.go#L141-L189)
- [src/user_client/backend/internal/cardkey/unpack.go:18-55](file://src/user_client/backend/internal/cardkey/unpack.go#L18-L55)

### 调用示例（概念性）
- 激活（activate）
  - 请求体：{project, action="activate", auth{card_key, machine_hash, ts, nonce, degraded?, vm_hint?, proof?}}
  - 响应：{ok:true, param_key:"...", expires_at:..., param_key_wrapped?:...}
- 校验（verify）
  - 请求体：{project, action="verify", auth{card_key, machine_hash, ts, nonce}}
  - 响应：{ok:true, expires_at:...}
- 获取参数（verify-task）
  - 请求体：{project, action="verify-task", task_info:{...}, auth{card_key, machine_hash, ts, nonce}}
  - 响应：{ok:true, param_pack:{v,iv,ct,tag}, param_version:..., expires_at:...}

注意：以上为概念性示例，实际字段与类型请参考上述结构定义。

### 不同语言调用要点
- Go
  - 使用 Client 封装信封，自动处理重试与错误码映射；调用 Activate/Verify/FetchParams。
  - 使用 UnpackCoreProfile 解包参数，注意传入正确的 card_key、nonce、param_version。
- Dart/Flutter
  - 通过本地 /api/cardkey/* 端点与引擎交互；错误码映射到中文提示。
  - 使用 CardkeyStatus 模型展示状态（已脱敏）。
- 其他语言
  - 直接 POST JSON 信封到 cardserver Function URL；实现指数退避重试与错误码处理。
  - 实现 AES-256-GCM 解包，确保 AAD 与 nonce/version 一致。

章节来源
- [src/user_client/backend/internal/cardkey/client.go:17-48](file://src/user_client/backend/internal/cardkey/client.go#L17-L48)
- [src/user_client/backend/internal/cardkey/unpack.go:18-55](file://src/user_client/backend/internal/cardkey/unpack.go#L18-L55)
- [src/user_client/frontend/lib/cardkey.dart:3-7](file://src/user_client/frontend/lib/cardkey.dart#L3-L7)