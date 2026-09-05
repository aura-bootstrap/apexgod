# FFmpeg状态管理

<cite>
**本文引用的文件**
- [ffmpeg_state.go](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go)
- [ffmpeg_state.go](file://src/user_client/backend/cmd/fengshen-engine/ffmpeg_state.go)
- [ffmpeg.go](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go)
- [ffmpeg.go](file://src/user_client/backend/internal/ffmpeg/ffmpeg.go)
- [fallback.go](file://src/dev_client/backend/internal/ffmpeg/fallback.go)
- [fallback.go](file://src/user_client/backend/internal/ffmpeg/fallback.go)
- [proc_windows.go](file://src/dev_client/backend/internal/ffmpeg/proc_windows.go)
- [proc_windows.go](file://src/user_client/backend/internal/ffmpeg/proc_windows.go)
- [ffmpeg_state_test.go](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state_test.go)
- [ffmpeg_state_test.go](file://src/user_client/backend/cmd/fengshen-engine/ffmpeg_state_test.go)
</cite>

## 目录
1. [简介](#简介)
2. [项目结构](#项目结构)
3. [核心组件](#核心组件)
4. [架构总览](#架构总览)
5. [详细组件分析](#详细组件分析)
6. [依赖关系分析](#依赖关系分析)
7. [性能考量](#性能考量)
8. [故障排除指南](#故障排除指南)
9. [结论](#结论)

## 简介
本文件系统性文档化 FFmpeg 就绪状态管理与检测流程，覆盖以下要点：
- 就绪状态机：checking、downloading、ready、failed 四阶段及转换逻辑
- FFmpeg 检测流程：内置检查、系统 PATH 查找、静默安装与重连
- 编码模式检测：GPU 硬编与 CPU 软编的自动识别与回退策略
- 下载进度实时更新：百分比计算、错误处理、用户提示
- encodeMode 与 encodeCodec 字段管理：来源、缓存与持久化
- 状态转换图与故障排除指南

## 项目结构
FFmpeg 状态管理由“引擎侧（cmd）”和“底层能力（internal/ffmpeg）”两部分组成。引擎侧负责状态机、HTTP API、事件广播与任务闸门；底层能力负责进程执行、下载解压、编码器探测与回退。

```mermaid
graph TB
subgraph "引擎层"
A["ffmpeg_state.go<br/>状态机/HTTP/SSE"]
end
subgraph "底层能力"
B["ffmpeg.go<br/>Runner/Downloader/Exist"]
C["fallback.go<br/>编码模式判定/回退"]
D["proc_windows.go<br/>隐藏控制台子进程"]
end
A --> B
A --> C
B --> D
```

图表来源
- [ffmpeg_state.go:142-175](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L142-L175)
- [ffmpeg.go:49-117](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L49-L117)
- [fallback.go:81-94](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L81-L94)
- [proc_windows.go:11-20](file://src/dev_client/backend/internal/ffmpeg/proc_windows.go#L11-L20)

章节来源
- [ffmpeg_state.go:1-303](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L1-L303)
- [ffmpeg.go:1-391](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L1-L391)
- [fallback.go:1-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L1-L177)
- [proc_windows.go:1-21](file://src/dev_client/backend/internal/ffmpeg/proc_windows.go#L1-L21)

## 核心组件
- 状态机与流水线：负责 checking → downloading → ready/failed 的状态迁移、SSE 事件广播、SQLite KV 记忆、任务闸门唤醒
- Runner：封装 ffmpeg/ffprobe 调用、路径自检、版本校验、进度解析、下载与解压
- 回退机制：硬编可用性探针、运行时失败回退到软编、模式缓存与切换回调
- 进程创建：Windows 下隐藏控制台窗口，避免黑窗弹出

章节来源
- [ffmpeg_state.go:23-88](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L23-L88)
- [ffmpeg.go:21-74](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L21-L74)
- [fallback.go:12-38](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L12-L38)
- [proc_windows.go:11-20](file://src/dev_client/backend/internal/ffmpeg/proc_windows.go#L11-L20)

## 架构总览
下图展示从 HTTP 请求到状态迁移、下载、解压、自检、编码模式判定、事件广播的完整链路。

```mermaid
sequenceDiagram
participant UI as "前端/客户端"
participant API as "HTTP 接口(ffmpeg_state.go)"
participant SM as "状态机(ffmpeg_state.go)"
participant DL as "下载器(ffmpeg.go)"
participant EX as "解压(ffmpeg.go)"
participant R as "Runner.Exist(ffmpeg.go)"
participant EM as "编码模式(resolveEncodeMode)"
participant HUB as "事件中心(SSE)"
UI->>API : POST /api/ffmpeg/download {build}
API->>SM : ffTryStart()
SM-->>API : 允许/拒绝
API->>SM : ffSet(downloading)
API->>HUB : EvStage/EvFfmpeg(进度节流)
API->>DL : Download(url, tmpZip, cb)
DL-->>API : 进度回调 pct
API->>SM : 更新 ffPct
API->>EX : ExtractFFmpeg(tmpZip, binDir)
EX-->>API : 成功/失败
API->>R : Exist()
R-->>API : 成功/失败
API->>SM : ffReadyNow()
SM->>EM : resolveEncodeMode()
EM-->>SM : GPU/CPU 模式
SM->>HUB : EvFfmpeg(含 encode_mode/encode_codec)
```

图表来源
- [ffmpeg_state.go:254-302](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L254-L302)
- [ffmpeg_state.go:177-202](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L177-L202)
- [ffmpeg.go:283-342](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L283-L342)
- [ffmpeg.go:344-390](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L344-L390)
- [ffmpeg.go:49-67](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L49-L67)
- [ffmpeg_state.go:90-118](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L90-L118)

## 详细组件分析

### 就绪状态机与转换逻辑
- 阶段定义：checking、downloading、ready、failed
- 互斥启动：ffTryStart 防止 recheck 与 download 并发双跑
- 状态迁移：ffSet 更新内存态、落 SQLite KV、广播 SSE
- 就绪后动作：ffReadyNow 置 ready、resolveEncodeMode、唤醒排队任务
- 完整流水线：ffPipeline 先尝试内置/系统 PATH，失败则后台静默下载安装并连接

```mermaid
stateDiagram-v2
[*] --> checking : "启动/手动重试"
checking --> downloading : "内置/系统不可用"
checking --> ready : "内置/系统可用"
downloading --> failed : "下载/解压/连接失败"
downloading --> ready : "下载完成且连接成功"
failed --> checking : "手动重试"
ready --> checking : "手动重试"
```

图表来源
- [ffmpeg_state.go:23-43](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L23-L43)
- [ffmpeg_state.go:142-175](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L142-L175)
- [ffmpeg_state.go:243-252](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L243-L252)

章节来源
- [ffmpeg_state.go:23-88](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L23-L88)
- [ffmpeg_state.go:142-175](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L142-L175)
- [ffmpeg_state.go:204-241](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L204-L241)

### FFmpeg 检测流程
- 内置检查：优先检查 exe 旁 bin\ 下的 ffmpeg.exe/ffprobe.exe，成对执行 --version 验证
- 系统 PATH 回退：若内置不可用，使用 exec.LookPath 查找系统 PATH 中的 ffmpeg/ffprobe
- 版本校验：以输出横幅为准，忽略异常退出码；超时保护
- 结果记录：Runner.Source 标记来源（内置/系统 PATH），Snapshot 暴露给上层

```mermaid
flowchart TD
Start(["开始"]) --> CheckBuiltin["检查内置 ffmpeg/ffprobe"]
CheckBuiltin --> BuiltinOK{"内置可用?"}
BuiltinOK --> |是| SetSource["设置 Source=内置"]
BuiltinOK --> |否| CheckPATH["系统 PATH 查找"]
CheckPATH --> PATHOK{"PATH 可用?"}
PATHOK --> |是| SetSourcePATH["设置 Source=系统 PATH"]
PATHOK --> |否| Fail["返回组合错误"]
SetSource --> End(["结束"])
SetSourcePATH --> End
Fail --> End
```

图表来源
- [ffmpeg.go:49-67](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L49-L67)
- [ffmpeg.go:76-117](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L76-L117)

章节来源
- [ffmpeg.go:49-117](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L49-L117)

### 静默安装与解压
- 下载：Downloader.Download 支持代理、重试 3 次、进度回调（已知 Content-Length 时按字节比例；未知时仅累计已下载 MB）
- 解压：ExtractFFmpeg 仅提取 ffmpeg.exe/ffprobe.exe，包含 ZipSlip 防护
- 重连：解压成功后再次调用 Runner.Exist 命中内置对

```mermaid
sequenceDiagram
participant S as "服务器"
participant D as "Downloader"
participant FS as "文件系统"
participant R as "Runner"
S->>D : Download(url, tmpZip, cb)
D-->>S : 进度回调 pct (0~1)
D-->>FS : 写入临时 zip
S->>FS : ExtractFFmpeg(tmpZip, binDir)
FS-->>S : 成功/失败
S->>R : Exist()
R-->>S : 成功/失败
```

图表来源
- [ffmpeg_state.go:177-202](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L177-L202)
- [ffmpeg.go:283-342](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L283-L342)
- [ffmpeg.go:344-390](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L344-L390)

章节来源
- [ffmpeg_state.go:177-202](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L177-L202)
- [ffmpeg.go:283-390](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L283-L390)

### 编码模式检测与回退策略
- 硬编识别：IsHardwareCodec 判断是否厂商硬编（_nvenc/_qsv/_amf）
- 启动探针：ResolveEncode 在启动检查通过后进行一次 lavfi 探针（0.2s 图像编码），判定 GPU 可用性
- 模式缓存：codecCap 缓存每编码器可用性；EncodeMode 对外暴露当前模式（gpu/cpu/未判定）
- 运行回退：RunEncode 真跑失败且为硬编时，清理半成品、切换到 libx264 veryfast 重跑，并将该硬编置否，后续直接使用软编
- 模式切换回调：OnModeChange 通知上层刷新 UI 徽章

```mermaid
flowchart TD
Start(["开始"]) --> IsHW{"是否为硬编?"}
IsHW --> |否| UseCPU["直接使用 CPU 软编"]
IsHW --> |是| Probe["lavfi 探针(0.2s)"]
Probe --> ProbeOK{"探针成功?"}
ProbeOK --> |是| UseGPU["使用 GPU 硬编"]
ProbeOK --> |否| UseCPU
UseGPU --> Run["执行编码"]
UseCPU --> Run
Run --> Err{"运行失败?"}
Err --> |否| Done(["完成"])
Err --> |是| HWCheck{"当前为硬编?"}
HWCheck --> |否| FailErr["原样上抛错误"]
HWCheck --> |是| Fallback["清理半成品→切换软编重跑"]
Fallback --> FBRun["软编执行"]
FBRun --> FBOK{"软编成功?"}
FBOK --> |是| Done
FBOK --> |否| FailErr
```

图表来源
- [fallback.go:29-38](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L29-L38)
- [fallback.go:40-94](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L40-L94)
- [fallback.go:115-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L115-L177)

章节来源
- [fallback.go:12-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L12-L177)

### 下载进度实时更新机制
- 进度来源：Downloader.downloadOnce 每次读取数据块后回调 pct；当 ContentLength 已知时为 got/total；未知时仅累计已下载 MB（上层可据此估算）
- 节流推送：状态机在回调中维护 lastPct，每 1% 或达到 100% 才推一次 EvFfmpeg，避免频繁事件风暴
- 错误处理：下载失败重试 3 次，最终失败设置 failed 并广播错误日志
- 用户提示：EvStage/EvAllDone/EvError 等事件用于界面提示下载阶段、完成与失败

```mermaid
sequenceDiagram
participant DL as "Downloader"
participant CB as "状态机回调"
participant HUB as "事件中心"
DL->>CB : 进度回调 pct
CB->>CB : 更新 ffPct
alt 节流条件满足
CB->>HUB : EvFfmpeg(pct)
else 不满足
CB-->>CB : 跳过推送
end
DL-->>CB : 失败/成功
CB->>HUB : EvError/EvAllDone
```

图表来源
- [ffmpeg_state.go:157-175](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L157-L175)
- [ffmpeg_state.go:283-300](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L283-L300)
- [ffmpeg.go:283-342](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L283-L342)

章节来源
- [ffmpeg_state.go:157-175](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L157-L175)
- [ffmpeg_state.go:283-300](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L283-L300)
- [ffmpeg.go:283-342](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L283-L342)

### encodeMode 与 encodeCodec 字段管理
- 来源：来自配置 Encode.Codec 与 Encode.Preset
- 判定：启动检查通过后调用 resolveEncodeMode，根据 IsHardwareCodec 与 ResolveEncode 结果确定 gpu/cpu
- 缓存：runner.codecCap 缓存编码器可用性；EncodeMode 对外暴露当前模式
- 持久化：rememberEncodeMode 将 encode_mode 与 encode_codec 合入 SQLite KV（键 ffmpeg_state），供快照 last 字段回读
- 快照：ffSnapshot 在 ready 时返回 encode_mode 与 encode_codec，供前端显示模式徽章

```mermaid
classDiagram
class Server {
+ffSnapshot() map
+resolveEncodeMode()
+rememberEncodeMode(codec)
}
class Runner {
+EncodeMode(codec) string
-codecCap map
}
Server --> Runner : "读取/写入模式"
```

图表来源
- [ffmpeg_state.go:90-140](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L90-L140)
- [ffmpeg_state.go:204-236](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L204-L236)
- [fallback.go:96-113](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L96-L113)

章节来源
- [ffmpeg_state.go:90-140](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L90-L140)
- [ffmpeg_state.go:204-236](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L204-L236)
- [fallback.go:96-113](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L96-L113)

### 进程创建与平台适配
- Windows 隐藏控制台：HiddenCommand 通过 CREATE_NO_WINDOW 与 HideWindow 避免弹出黑窗
- 统一封装：所有 ffmpeg/ffprobe 子进程均通过 HiddenCommand 创建，保证输出经管道回界面

章节来源
- [proc_windows.go:11-20](file://src/dev_client/backend/internal/ffmpeg/proc_windows.go#L11-L20)

## 依赖关系分析
- 耦合性：状态机依赖 Runner 进行自检与编码；Runner 依赖 Downloader 与平台进程封装；回退机制与 Runner 共享 codecCap 缓存
- 内聚性：每个模块职责清晰——状态机负责流程控制，Runner 负责执行与探测，回退负责策略，进程封装负责平台差异
- 外部依赖：SQLite KV（任务模式）、HTTP 下载、操作系统进程管理

```mermaid
graph LR
SM["状态机(ffmpeg_state.go)"] --> R["Runner(ffmpeg.go)"]
SM --> FB["回退(fallback.go)"]
R --> DL["下载器(ffmpeg.go)"]
R --> PC["进程封装(proc_windows.go)"]
FB --> R
```

图表来源
- [ffmpeg_state.go:142-175](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L142-L175)
- [ffmpeg.go:21-74](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L21-L74)
- [fallback.go:81-94](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L81-L94)
- [proc_windows.go:11-20](file://src/dev_client/backend/internal/ffmpeg/proc_windows.go#L11-L20)

章节来源
- [ffmpeg_state.go:142-175](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state.go#L142-L175)
- [ffmpeg.go:21-74](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L21-L74)
- [fallback.go:81-94](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L81-L94)
- [proc_windows.go:11-20](file://src/dev_client/backend/internal/ffmpeg/proc_windows.go#L11-L20)

## 性能考量
- 下载节流：每 1% 推送一次 EvFfmpeg，避免 UI 频繁刷新
- 探针优化：lavfi 探针使用 256x256 尺寸与 0.2s 时长，兼顾准确性与速度
- 超时保护：--version 自检 15s 超时；下载客户端 30 分钟超时；探针 30s 超时
- 重试策略：下载失败最多重试 3 次，带指数退避（2s、4s）
- 缓存：codecCap 缓存编码器可用性，减少重复探测

[本节为通用指导，无需特定文件引用]

## 故障排除指南
- 无法检测到 FFmpeg：
  - 检查内置 bin\ 是否存在 ffmpeg.exe/ffprobe.exe
  - 确认系统 PATH 是否包含 ffmpeg/ffprobe
  - 查看错误信息中的组合错误（内置失败原因与 PATH 失败原因）
- 下载失败：
  - 检查网络与代理配置（cfg.Env.Proxy）
  - 自定义下载地址（cfg.Env.FFmpegURL）是否可达
  - 关注 EvError 事件中的错误详情
- 编码失败：
  - 观察是否发生硬编→软编回退（onLog 会提示）
  - 检查是否有半成品残留被清理
  - 查看 stderrFile 与 stderrFile+".cpu" 末尾 3KB 日志
- 状态卡住：
  - 使用 GET /api/ffmpeg/status 获取 phase、ready、pct、error
  - 使用 POST /api/ffmpeg/recheck 触发重新检测（进行中会 409）
  - 注意互斥：检查/下载中不允许重复启动

章节来源
- [ffmpeg_state_test.go:48-102](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state_test.go#L48-L102)
- [ffmpeg_state_test.go:184-240](file://src/dev_client/backend/cmd/fengshen-engine/ffmpeg_state_test.go#L184-L240)
- [ffmpeg.go:76-117](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L76-L117)
- [ffmpeg.go:283-342](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L283-L342)
- [fallback.go:115-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L115-L177)

## 结论
本系统通过明确的状态机、健壮的检测流程、可靠的下载解压机制以及智能的编码模式回退策略，实现了 FFmpeg 的自动化就绪与稳定运行。状态迁移可观测、可重试；下载进度实时反馈；编码模式自动适配硬件环境并提供回退保障。配合完善的测试覆盖与错误处理，可在多种环境下提供一致的用户体验。

[本节为总结性内容，无需特定文件引用]