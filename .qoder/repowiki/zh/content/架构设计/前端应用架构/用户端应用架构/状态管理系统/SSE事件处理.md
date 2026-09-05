# SSE事件处理

<cite>
**本文引用的文件**
- [engine.go](file://src/dev_client/backend/internal/engine/engine.go)
- [main.go（开发版引擎）](file://src/dev_client/backend/cmd/fengshen-engine/main.go)
- [main.go（用户版引擎）](file://src/user_client/backend/cmd/fengshen-engine/main.go)
- [app_state.dart（开发版前端状态）](file://src/dev_client/frontend/lib/app_state.dart)
- [app_state.dart（用户版前端状态）](file://src/user_client/frontend/lib/app_state.dart)
- [engine_client.dart（开发版客户端）](file://src/dev_client/frontend/lib/engine_client.dart)
- [engine_client.dart（用户版客户端）](file://src/user_client/frontend/lib/engine_client.dart)
- [models.dart](file://src/user_client/frontend/lib/models.dart)
- [logfile.go](file://src/user_client/backend/internal/logfile/logfile.go)
</cite>

## 目录
1. [简介](#简介)
2. [项目结构](#项目结构)
3. [核心组件](#核心组件)
4. [架构总览](#架构总览)
5. [详细组件分析](#详细组件分析)
6. [依赖关系分析](#依赖关系分析)
7. [性能考量](#性能考量)
8. [故障排查指南](#故障排查指南)
9. [结论](#结论)
10. [附录](#附录)

## 简介
本文件系统性文档化 fengshen-slicer 的 SSE（Server-Sent Events）事件处理系统，覆盖：
- EngineEvent 类型定义与事件语义
- 服务端事件分发与 SSE 连接管理（含心跳、重连策略、错误恢复）
- 前端事件分发与状态同步（_onEvent）
- 日志系统设计（级别、滚动、脱敏）
- 事件处理流程图与调试技巧

## 项目结构
SSE 事件流贯穿“Go 引擎后端 → HTTP/SSE 服务 → Flutter 前端”三层：
- Go 引擎内部通过 channel 广播 engine.Event
- 事件中心 eventHub 将事件广播给所有 SSE 订阅者，并写入本地日志
- Flutter 前端通过 EngineClient 建立 /events 长连接，解析 data: 帧为 EngineEvent，并在 AppState._onEvent 中更新 UI 状态

```mermaid
graph TB
subgraph "Go 引擎"
E["engine.Run<br/>产生 engine.Event"]
H["eventHub.publish<br/>广播/写日志"]
end
subgraph "HTTP/SSE 服务"
S["/events 处理器<br/>keep-alive + ping"]
end
subgraph "Flutter 前端"
C["EngineClient.events()<br/>解析 data: 帧"]
A["AppState._onEvent<br/>状态同步/UI更新"]
end
E --> H --> S --> C --> A
```

**图表来源**
- [engine.go:104-322](file://src/dev_client/backend/internal/engine/engine.go#L104-L322)
- [main.go（开发版引擎）:458-546](file://src/dev_client/backend/cmd/fengshen-engine/main.go#L458-L546)
- [main.go（用户版引擎）:513-602](file://src/user_client/backend/cmd/fengshen-engine/main.go#L513-L602)
- [engine_client.dart（开发版）:201-229](file://src/dev_client/frontend/lib/engine_client.dart#L201-L229)
- [engine_client.dart（用户版）:234-263](file://src/user_client/frontend/lib/engine_client.dart#L234-L263)
- [app_state.dart（开发版）:420-489](file://src/dev_client/frontend/lib/app_state.dart#L420-L489)
- [app_state.dart（用户版）:444-513](file://src/user_client/frontend/lib/app_state.dart#L444-L513)

**章节来源**
- [engine.go:21-52](file://src/dev_client/backend/internal/engine/engine.go#L21-L52)
- [main.go（开发版引擎）:458-546](file://src/dev_client/backend/cmd/fengshen-engine/main.go#L458-L546)
- [main.go（用户版引擎）:513-602](file://src/user_client/backend/cmd/fengshen-engine/main.go#L513-L602)
- [engine_client.dart（开发版）:201-229](file://src/dev_client/frontend/lib/engine_client.dart#L201-L229)
- [engine_client.dart（用户版）:234-263](file://src/user_client/frontend/lib/engine_client.dart#L234-L263)
- [app_state.dart（开发版）:420-489](file://src/dev_client/frontend/lib/app_state.dart#L420-L489)
- [app_state.dart（用户版）:444-513](file://src/user_client/frontend/lib/app_state.dart#L444-L513)

## 核心组件
- 事件模型与级别
  - EventType：log、stage、stage_progress、task_start、task_progress、task_done、all_done、error、queue、ffmpeg
  - Event.Level：debug、info、warn、error；EvError 恒 error 级；非日志事件 Level 为空串
  - Event 字段：Type、Level、TaskID、Pct、Msg、Ts
- 事件中心 eventHub
  - publish：统一归一化级别、过滤 debug（user flavor）、写本地日志、时间戳、广播到所有 SSE 通道
  - handleSSE：注册客户端通道、设置响应头、每 15 秒发送 keep-alive ping、将事件序列化为 data: JSON 推送
- 前端事件客户端
  - EngineClient.events()：发起 GET /events，按 \n\n 分帧，解析 data: 行成 EngineEvent
  - 用户版额外携带 X-Fengshen-Token 头进行本地令牌鉴权
- 前端状态机
  - AppState._onEvent：根据事件类型更新阶段、任务进度、完成计数、队列/ffmpeg 状态、错误提示等，并触发 UI 刷新

**章节来源**
- [engine.go:21-52](file://src/dev_client/backend/internal/engine/engine.go#L21-L52)
- [engine.go:54-95](file://src/dev_client/backend/internal/engine/engine.go#L54-L95)
- [main.go（开发版引擎）:458-546](file://src/dev_client/backend/cmd/fengshen-engine/main.go#L458-L546)
- [main.go（用户版引擎）:513-602](file://src/user_client/backend/cmd/fengshen-engine/main.go#L513-L602)
- [engine_client.dart（开发版）:201-229](file://src/dev_client/frontend/lib/engine_client.dart#L201-L229)
- [engine_client.dart（用户版）:234-263](file://src/user_client/frontend/lib/engine_client.dart#L234-L263)
- [app_state.dart（开发版）:420-489](file://src/dev_client/frontend/lib/app_state.dart#L420-L489)
- [app_state.dart（用户版）:444-513](file://src/user_client/frontend/lib/app_state.dart#L444-L513)

## 架构总览
下图展示从引擎运行到前端渲染的端到端流程，包括事件类型映射、SSE 传输与前端状态同步。

```mermaid
sequenceDiagram
participant Eng as "引擎(engine.Run)"
participant Hub as "eventHub"
participant SSE as "/events 处理器"
participant FE as "EngineClient.events()"
participant ST as "AppState._onEvent"
Eng->>Hub : publish(Event{type, level, taskId, pct, msg, ts})
Hub->>SSE : 广播到每个客户端通道
SSE-->>FE : text/event-stream; data : {json}
FE-->>ST : yield EngineEvent(type, level, taskId, pct, msg, ts)
ST->>ST : 更新阶段/任务进度/计数/队列/ffmpeg/错误
ST-->>FE : notifyListeners() 刷新UI
```

**图表来源**
- [engine.go:104-322](file://src/dev_client/backend/internal/engine/engine.go#L104-L322)
- [main.go（开发版引擎）:468-546](file://src/dev_client/backend/cmd/fengshen-engine/main.go#L468-L546)
- [main.go（用户版引擎）:523-602](file://src/user_client/backend/cmd/fengshen-engine/main.go#L523-L602)
- [engine_client.dart（开发版）:201-229](file://src/dev_client/frontend/lib/engine_client.dart#L201-L229)
- [engine_client.dart（用户版）:234-263](file://src/user_client/frontend/lib/engine_client.dart#L234-L263)
- [app_state.dart（开发版）:420-489](file://src/dev_client/frontend/lib/app_state.dart#L420-L489)
- [app_state.dart（用户版）:444-513](file://src/user_client/frontend/lib/app_state.dart#L444-L513)

## 详细组件分析

### 事件类型与处理逻辑
- log：记录诊断/信息/警告/错误；前端按 level 分类追加日志
- stage：阶段切换（扫描/探测时长/重叠检测/母带构建/出片），重置阶段进度，必要时拉取任务列表与运行状态
- stage_progress：阶段内进度 0~1
- task_start：创建版本任务卡
- task_progress：更新版本进度
- task_done：标记成功/失败/中断；更新完成/失败计数；延迟刷新任务窗口以避开竞态
- queue：队列变化（入队/出队/调度），刷新任务列表与队列计数
- ffmpeg：ffmpeg 就绪状态机迁移（检查/下载/就绪/失败），刷新状态条
- error：运行级错误，停止运行，弹出 Toast
- all_done：一轮结束，停止运行，延迟刷新运行状态以跟随自动调度下一任务

```mermaid
flowchart TD
Start(["收到 EngineEvent"]) --> Type{"事件类型"}
Type --> |log| Log["追加日志(按级别)"]
Type --> |stage| Stage["更新阶段/重置进度/必要时刷新任务与运行状态"]
Type --> |stage_progress| SP["更新阶段进度"]
Type --> |task_start| TS["创建任务卡"]
Type --> |task_progress| TP["更新任务进度"]
Type --> |task_done| TD["更新任务结果/计数/日志/延迟刷新任务列表"]
Type --> |queue| Q["刷新任务列表与队列计数"]
Type --> |ffmpeg| FF["刷新 ffmpeg 状态"]
Type --> |error| ER["停止运行/记录错误/弹Toast"]
Type --> |all_done| AD["停止运行/记录完成/延迟刷新运行状态"]
Log --> End(["通知UI刷新"])
Stage --> End
SP --> End
TS --> End
TP --> End
TD --> End
Q --> End
FF --> End
ER --> End
AD --> End
```

**图表来源**
- [app_state.dart（开发版）:420-489](file://src/dev_client/frontend/lib/app_state.dart#L420-L489)
- [app_state.dart（用户版）:444-513](file://src/user_client/frontend/lib/app_state.dart#L444-L513)

**章节来源**
- [engine.go:21-52](file://src/dev_client/backend/internal/engine/engine.go#L21-L52)
- [app_state.dart（开发版）:420-489](file://src/dev_client/frontend/lib/app_state.dart#L420-L489)
- [app_state.dart（用户版）:444-513](file://src/user_client/frontend/lib/app_state.dart#L444-L513)

### SSE 连接管理与重连策略
- 服务端
  - 设置 Content-Type 为 text/event-stream，禁用缓存，保持连接
  - 每 15 秒发送 ": ping" 心跳，避免中间设备断开空闲连接
  - 慢客户端丢事件不阻塞引擎（通道满或写入失败时丢弃）
- 客户端
  - EngineClient.events() 持续读取流并按 \n\n 分帧，解析 data: 行
  - 用户版在请求头携带 X-Fengshen-Token 进行本地令牌鉴权
- 前端重连
  - 断线后指数退避重连：初始 1s，每次乘以 2，上限 8s；收到新事件后重置为 1s
  - 连接恢复后标记 engineConnected=true，并继续监听

```mermaid
sequenceDiagram
participant FE as "AppState"
participant EC as "EngineClient"
participant SV as "SSE 服务器"
FE->>EC : events()
EC->>SV : GET /events (可选 : X-Fengshen-Token)
SV-->>EC : text/event-stream (data : ...)
EC-->>FE : Stream<EngineEvent>
Note over FE,SV : 断线触发 onDone -> _reconnect
FE->>FE : _retrySec = min(_retrySec*2, 8)
FE->>EC : 延迟_retrySec后重试 events()
SV-->>FE : 恢复后继续推送事件
```

**图表来源**
- [main.go（开发版引擎）:506-546](file://src/dev_client/backend/cmd/fengshen-engine/main.go#L506-L546)
- [main.go（用户版引擎）:561-602](file://src/user_client/backend/cmd/fengshen-engine/main.go#L561-L602)
- [engine_client.dart（开发版）:201-229](file://src/dev_client/frontend/lib/engine_client.dart#L201-L229)
- [engine_client.dart（用户版）:234-263](file://src/user_client/frontend/lib/engine_client.dart#L234-L263)
- [app_state.dart（开发版）:402-414](file://src/dev_client/frontend/lib/app_state.dart#L402-L414)
- [app_state.dart（用户版）:426-438](file://src/user_client/frontend/lib/app_state.dart#L426-L438)

**章节来源**
- [main.go（开发版引擎）:506-546](file://src/dev_client/backend/cmd/fengshen-engine/main.go#L506-L546)
- [main.go（用户版引擎）:561-602](file://src/user_client/backend/cmd/fengshen-engine/main.go#L561-L602)
- [engine_client.dart（开发版）:201-229](file://src/dev_client/frontend/lib/engine_client.dart#L201-L229)
- [engine_client.dart（用户版）:234-263](file://src/user_client/frontend/lib/engine_client.dart#L234-L263)
- [app_state.dart（开发版）:402-414](file://src/dev_client/frontend/lib/app_state.dart#L402-L414)
- [app_state.dart（用户版）:426-438](file://src/user_client/frontend/lib/app_state.dart#L426-L438)

### 事件分发与状态同步（_onEvent）
- 优先级与并发
  - 事件串行消费（Stream 顺序保证），无显式优先级队列
  - 对耗时操作使用 Future.delayed 避免读写竞态（如任务完成后的任务列表刷新）
- 状态同步策略
  - 阶段事件触发任务/运行状态补拉，确保外部启动的任务也能正确显示
  - 任务完成计数先落库，再延迟刷新任务窗口，保证 UI 与数据库一致
  - 队列/ffmpeg 事件直接刷新对应视图，保证实时性

```mermaid
flowchart TD
Ev["_onEvent(ev)"] --> Reset["_retrySec=1, engineConnected=true"]
Reset --> Switch{"ev.type"}
Switch --> |log| L["追加日志(按级别)"]
Switch --> |stage| S["更新阶段/重置进度/必要时刷新任务与运行状态"]
Switch --> |task_done| D["更新任务结果/计数/日志/延迟刷新任务列表"]
Switch --> |queue| Q["刷新任务列表与队列计数"]
Switch --> |ffmpeg| F["刷新 ffmpeg 状态"]
Switch --> |error| E["停止运行/记录错误/弹Toast"]
Switch --> |all_done| A["停止运行/记录完成/延迟刷新运行状态"]
L --> Notify["notifyListeners()"]
S --> Notify
D --> Notify
Q --> Notify
F --> Notify
E --> Notify
A --> Notify
```

**图表来源**
- [app_state.dart（开发版）:420-489](file://src/dev_client/frontend/lib/app_state.dart#L420-L489)
- [app_state.dart（用户版）:444-513](file://src/user_client/frontend/lib/app_state.dart#L444-L513)

**章节来源**
- [app_state.dart（开发版）:420-489](file://src/dev_client/frontend/lib/app_state.dart#L420-L489)
- [app_state.dart（用户版）:444-513](file://src/user_client/frontend/lib/app_state.dart#L444-L513)

### 日志系统设计
- 级别分类
  - debug：仅 internal flavor 可见；user flavor 在 emit/hub 层丢弃
  - info/warn/error：正常业务日志
  - EvError 恒 error 级
- 最大日志数量限制
  - 前端内存日志列表上限 maxLogs=500，超出裁剪旧条目
- 日志滚动机制
  - 服务端 logfile 模块：单文件上限 4MB，超限时滚动为 app-YYYYMMDD-HHMMSS.log，最多保留 10 个历史文件
  - 脱敏规则：授权码、机器码哈希、长 base64 串均被替换，防止敏感信息落盘
- 降级策略
  - 日志写入失败静默降级，不影响引擎运行

```mermaid
classDiagram
class Logger {
+dir string
+f *os.File
+size int64
+Write(level, msg)
+Close()
-rotateLocked()
-prune()
}
class Sanitize {
+Sanitize(s string) string
}
Logger --> Sanitize : "写入前脱敏"
```

**图表来源**
- [logfile.go:1-139](file://src/user_client/backend/internal/logfile/logfile.go#L1-L139)

**章节来源**
- [engine.go:37-95](file://src/dev_client/backend/internal/engine/engine.go#L37-L95)
- [main.go（开发版引擎）:468-488](file://src/dev_client/backend/cmd/fengshen-engine/main.go#L468-L488)
- [main.go（用户版引擎）:523-543](file://src/user_client/backend/cmd/fengshen-engine/main.go#L523-L543)
- [logfile.go:1-139](file://src/user_client/backend/internal/logfile/logfile.go#L1-L139)
- [app_state.dart（开发版）:498-503](file://src/dev_client/frontend/lib/app_state.dart#L498-L503)
- [app_state.dart（用户版）:522-527](file://src/user_client/frontend/lib/app_state.dart#L522-L527)

## 依赖关系分析
- 引擎内部依赖
  - engine.Run 在各阶段 emit 事件（扫描/探测/重叠/母带/出片）
  - ffmpeg 状态变化通过 EvFfmpeg 通知前端刷新
- 事件中心依赖
  - eventHub 依赖 logfile 进行本地日志落盘
  - 事件类型名称映射表 eventTypeNames 用于序列化
- 前端依赖
  - EngineClient 负责 HTTP/SSE 通信与令牌鉴权（用户版）
  - AppState 消费事件并驱动 UI 状态变更

```mermaid
graph LR
Run["engine.Run"] --> Emit["emit/publish"]
Emit --> Hub["eventHub"]
Hub --> Log["logfile.Logger"]
Hub --> SSE["/events 处理器"]
SSE --> Client["EngineClient.events()"]
Client --> State["AppState._onEvent"]
```

**图表来源**
- [engine.go:104-322](file://src/dev_client/backend/internal/engine/engine.go#L104-L322)
- [main.go（开发版引擎）:468-546](file://src/dev_client/backend/cmd/fengshen-engine/main.go#L468-L546)
- [main.go（用户版引擎）:523-602](file://src/user_client/backend/cmd/fengshen-engine/main.go#L523-L602)
- [engine_client.dart（开发版）:201-229](file://src/dev_client/frontend/lib/engine_client.dart#L201-L229)
- [engine_client.dart（用户版）:234-263](file://src/user_client/frontend/lib/engine_client.dart#L234-L263)
- [app_state.dart（开发版）:420-489](file://src/dev_client/frontend/lib/app_state.dart#L420-L489)
- [app_state.dart（用户版）:444-513](file://src/user_client/frontend/lib/app_state.dart#L444-L513)

**章节来源**
- [engine.go:104-322](file://src/dev_client/backend/internal/engine/engine.go#L104-L322)
- [main.go（开发版引擎）:468-546](file://src/dev_client/backend/cmd/fengshen-engine/main.go#L468-L546)
- [main.go（用户版引擎）:523-602](file://src/user_client/backend/cmd/fengshen-engine/main.go#L523-L602)
- [engine_client.dart（开发版）:201-229](file://src/dev_client/frontend/lib/engine_client.dart#L201-L229)
- [engine_client.dart（用户版）:234-263](file://src/user_client/frontend/lib/engine_client.dart#L234-L263)
- [app_state.dart（开发版）:420-489](file://src/dev_client/frontend/lib/app_state.dart#L420-L489)
- [app_state.dart（用户版）:444-513](file://src/user_client/frontend/lib/app_state.dart#L444-L513)

## 性能考量
- 事件丢弃策略：通道满或慢客户端写入失败时丢弃事件，避免阻塞引擎
- 心跳保活：每 15 秒发送 ping，降低中间代理/防火墙超时风险
- 前端日志限长：内存日志上限 500 条，避免 UI 卡顿
- 滚动日志：单文件 4MB 上限，历史保留 10 个，控制磁盘占用
- 并发出片：多 worker 并行处理版本，事件按任务粒度上报，减少 UI 抖动

[本节为通用指导，无需特定文件引用]

## 故障排查指南
- SSE 连接失败
  - 检查服务端是否返回 200；用户版需携带 X-Fengshen-Token
  - 确认 /events 路由已注册且支持 Flusher
- 事件丢失
  - 关注慢客户端丢弃策略；必要时增加客户端缓冲或降低事件频率
- 前端未刷新
  - 检查 _onEvent 分支是否正确调用 notifyListeners
  - 任务完成后刷新有 150ms 延迟，属预期行为
- 日志缺失
  - 确认 logfile 打开成功；失败会静默降级
  - 检查 debug 级别是否在 user flavor 中被丢弃
- 重连风暴
  - 指数退避上限 8s，避免频繁重连；收到事件后重置为 1s

**章节来源**
- [main.go（用户版引擎）:561-602](file://src/user_client/backend/cmd/fengshen-engine/main.go#L561-L602)
- [engine_client.dart（用户版）:234-263](file://src/user_client/frontend/lib/engine_client.dart#L234-L263)
- [app_state.dart（开发版）:402-414](file://src/dev_client/frontend/lib/app_state.dart#L402-L414)
- [app_state.dart（用户版）:426-438](file://src/user_client/frontend/lib/app_state.dart#L426-L438)
- [logfile.go:1-139](file://src/user_client/backend/internal/logfile/logfile.go#L1-L139)

## 结论
该 SSE 事件处理系统通过清晰的类型定义、可靠的事件分发与连接管理、以及完善的日志与重连机制，实现了高可用、低耦合的前后端实时交互。前端基于事件的状态同步简洁高效，适合大规模任务并行场景下的实时反馈需求。

[本节为总结，无需特定文件引用]

## 附录
- 事件类型与字段说明
  - type：log/stage/stage_progress/task_start/task_progress/task_done/all_done/error/queue/ffmpeg
  - level：debug/info/warn/error（仅 log/error 事件携带）
  - taskId：任务 ID（task_* 事件）
  - pct：进度 0~1（stage_progress/task_progress）
  - msg：消息文本（stage/task_done/all_done/error 等）
  - ts：事件时间（HH:mm:ss）

**章节来源**
- [engine.go:21-52](file://src/dev_client/backend/internal/engine/engine.go#L21-L52)
- [models.dart:317-335](file://src/user_client/frontend/lib/models.dart#L317-L335)