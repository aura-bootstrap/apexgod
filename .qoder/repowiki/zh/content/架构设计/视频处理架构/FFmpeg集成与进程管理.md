# FFmpeg集成与进程管理

<cite>
**本文引用的文件**
- [ffmpeg.go](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go)
- [fallback.go](file://src/dev_client/backend/internal/ffmpeg/fallback.go)
- [proc_windows.go](file://src/dev_client/backend/internal/ffmpeg/proc_windows.go)
- [proc_other.go](file://src/dev_client/backend/internal/ffmpeg/proc_other.go)
- [ffmpeg_test.go](file://src/dev_client/backend/internal/ffmpeg/ffmpeg_test.go)
- [fallback_test.go](file://src/dev_client/backend/internal/ffmpeg/fallback_test.go)
- [engine.go](file://src/dev_client/backend/internal/engine/engine.go)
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
本文件系统性梳理项目中FFmpeg与FFprobe的集成与进程管理方案，重点围绕Runner结构体的设计：自动发现机制（内置vs系统PATH）、并发安全的进程管理、自检流程（版本检查、超时控制、错误处理）、隐藏进程启动、标准输出重定向与错误日志捕获、进度跟踪（-progress解析与回调）、硬件编码器检测与回退策略、以及生命周期管理与资源清理的最佳实践。

## 项目结构
- ffmpeg包位于后端内部模块，提供统一的FFmpeg/FFprobe调用抽象，屏蔽平台差异与进程细节。
- 引擎层通过Runner进行媒体探测、时长读取、重叠检测、母带构建与转码编排。
- 测试覆盖关键路径：自检失败、ZipSlip防护、进度行解析、两级回退等。

```mermaid
graph TB
subgraph "后端"
ENG["engine.Run<br/>任务编排"]
FFM["ffmpeg.Runner<br/>封装调用"]
FB["fallback<br/>硬编→软编回退"]
PROCW["proc_windows.go<br/>隐藏进程(Windows)"]
PROCO["proc_other.go<br/>隐藏进程(非Windows)"]
end
ENG --> FFM
FFM --> FB
FFM --> PROCW
FFM --> PROCO
```

图表来源
- [engine.go:104-200](file://src/dev_client/backend/internal/engine/engine.go#L104-L200)
- [ffmpeg.go:21-74](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L21-L74)
- [fallback.go:81-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L81-L177)
- [proc_windows.go:11-20](file://src/dev_client/backend/internal/ffmpeg/proc_windows.go#L11-L20)
- [proc_other.go:10-13](file://src/dev_client/backend/internal/ffmpeg/proc_other.go#L10-L13)

章节来源
- [engine.go:104-200](file://src/dev_client/backend/internal/engine/engine.go#L104-L200)
- [ffmpeg.go:21-74](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L21-L74)

## 核心组件
- Runner：统一封装FFmpeg/FFprobe路径、自检、执行、进度回调、编码器能力缓存与模式切换。
- 隐藏进程：Windows下创建无控制台窗口的子进程；非Windows直接透传。
- 自检：成对执行--version并校验版本横幅，支持内置优先与系统PATH回退。
- 进度跟踪：基于-progress pipe:1解析out_time_us，计算百分比并回调。
- 回退策略：硬编码器不可用或真跑失败时，自动回退到CPU软编并记录模式。

章节来源
- [ffmpeg.go:21-74](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L21-L74)
- [ffmpeg.go:139-164](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L139-L164)
- [ffmpeg.go:205-266](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L205-L266)
- [fallback.go:29-113](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L29-L113)
- [fallback.go:115-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L115-L177)
- [proc_windows.go:11-20](file://src/dev_client/backend/internal/ffmpeg/proc_windows.go#L11-L20)
- [proc_other.go:10-13](file://src/dev_client/backend/internal/ffmpeg/proc_other.go#L10-L13)

## 架构总览
Runner作为FFmpeg集成的唯一入口，向上为引擎提供稳定的探测与转码能力，向下通过HiddenCommand创建进程，结合上下文取消、超时与错误日志，保证健壮性。

```mermaid
sequenceDiagram
participant E as "引擎(engine)"
participant R as "Runner"
participant P as "HiddenCommand(进程)"
participant S as "标准输出/错误流"
E->>R : Exist() 自检
R->>P : ffmpeg --version / ffprobe --version
P-->>R : 版本横幅(成功) 或 错误(失败)
R-->>E : 就绪(内置/系统PATH)
E->>R : RunWithProgress(args, totalSec, cb, stderrFile)
R->>P : ffmpeg -progress pipe : 1 ...
P-->>S : 输出 out_time_us=...
R->>R : 解析进度 → cb(pct)
P-->>R : Wait() 返回退出码
R-->>E : 成功/失败(附stderr尾部)
```

图表来源
- [ffmpeg.go:49-117](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L49-L117)
- [ffmpeg.go:205-266](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L205-L266)
- [proc_windows.go:11-20](file://src/dev_client/backend/internal/ffmpeg/proc_windows.go#L11-L20)
- [proc_other.go:10-13](file://src/dev_client/backend/internal/ffmpeg/proc_other.go#L10-L13)

## 详细组件分析

### Runner设计与自动发现机制
- 路径解析：优先使用binDir下的ffmpeg.exe/ffprobe.exe；若自检失败则回退至系统PATH查找。
- 并发安全：Exist/Snapshot使用互斥锁保护路径与Source字段，避免自检与状态查询并发冲突。
- 自检流程：checkPair依次对ffmpeg与ffprobe执行--version，以版本横幅判定可用性；单次检查设置15秒超时；失败组合错误信息包含两侧原因。
- 来源标记：Source记录“内置”或“系统 PATH”，未就绪为空。

```mermaid
flowchart TD
Start(["开始"]) --> CheckBuiltin["尝试内置对自检"]
CheckBuiltin --> |成功| SetBuiltin["设置路径+Source=内置"]
CheckBuiltin --> |失败| CheckSystem["系统PATH查找ffmpeg/ffprobe"]
CheckSystem --> |成功| SetSystem["设置路径+Source=系统 PATH"]
CheckSystem --> |失败| Fail["返回组合错误(内置/PATH均不可用)"]
SetBuiltin --> End(["结束"])
SetSystem --> End
Fail --> End
```

图表来源
- [ffmpeg.go:49-117](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L49-L117)

章节来源
- [ffmpeg.go:21-74](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L21-L74)
- [ffmpeg.go:76-117](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L76-L117)

### 隐藏进程启动与IO重定向
- Windows：通过SysProcAttr隐藏窗口并设置CREATE_NO_WINDOW，确保不弹出控制台。
- 非Windows：直接透传命令，无需隐藏。
- 标准输出：RunWithProgress将stdout管道化用于解析-progress；Run将stdout丢弃以避免阻塞。
- 错误日志：stderr写入指定文件，失败时附加末尾3KB便于诊断。

章节来源
- [proc_windows.go:11-20](file://src/dev_client/backend/internal/ffmpeg/proc_windows.go#L11-L20)
- [proc_other.go:10-13](file://src/dev_client/backend/internal/ffmpeg/proc_other.go#L10-L13)
- [ffmpeg.go:139-164](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L139-L164)
- [ffmpeg.go:205-266](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L205-L266)

### 进程自检流程：版本检查、超时与错误处理
- 版本横幅判定：忽略--version的退出码异常，仅依据输出是否包含“xxx version”判断。
- 超时控制：每次自检使用15秒超时，防止卡死。
- 错误聚合：内置与系统PATH两端失败时，错误消息同时说明两侧原因，便于定位。

章节来源
- [ffmpeg.go:84-117](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L84-L117)
- [ffmpeg_test.go:41-63](file://src/dev_client/backend/internal/ffmpeg/ffmpeg_test.go#L41-L63)

### 进度跟踪实现：-progress参数解析与回调
- 参数注入：RunWithProgress在args前追加“-progress pipe:1 -nostats”。
- 解析逻辑：扫描stdout逐行匹配“out_time_us=...”，转换为秒后按totalSec计算百分比，限制在[0,1]范围回调。
- 完成通知：进程结束后回调100%。
- 可测性：ParseProgressLine抽离以便单元测试。

```mermaid
flowchart TD
S(["启动ffmpeg"]) --> Pipe["打开stdout管道"]
Pipe --> Scan{"读取一行"}
Scan --> |匹配 out_time_us=...| Parse["解析微秒→秒"]
Parse --> Calc["pct = 秒/totalSec 上限为1"]
Calc --> CB["回调cb(pct)"]
Scan --> |其他行| Scan
CB --> Scan
Scan --> |EOF| Wait["Wait进程"]
Wait --> Done{"成功?"}
Done --> |是| Final["回调100%并返回"]
Done --> |否| Err["拼接stderr尾部并返回错误"]
```

图表来源
- [ffmpeg.go:205-266](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L205-L266)

章节来源
- [ffmpeg.go:205-266](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L205-L266)
- [ffmpeg_test.go:65-75](file://src/dev_client/backend/internal/ffmpeg/ffmpeg_test.go#L65-L75)

### 硬件编码器检测与回退策略
- 识别硬编：IsHardwareCodec根据后缀匹配_nvenc/_qsv/_amf。
- 探针机制：probeCodec使用lavfi生成极短视频，以目标编码器编码临时文件，验证产物非空且退出码正常。
- 模式判定：ResolveEncode在硬编不可用时直接落软编(libx264, veryfast)，并记录模式；后续同进程内复用缓存。
- 两级回退：RunEncode先按模式执行，若硬编真跑失败则清理半成品、切换CPU软编重试；若软编仍失败则原样上抛错误。
- 模式切换回调：OnModeChange在硬编→软编切换时触发，供上层刷新UI徽章。

```mermaid
classDiagram
class Runner {
+string FFmpeg
+string FFprobe
+string Source
+Exist() error
+Snapshot() (string,string,string)
+ProbeDuration(ctx,file) float64
+ProbeVideoStream(ctx,file) (int,int,string)
+Run(ctx,args,stderrFile) error
+RunWithProgress(ctx,args,totalSec,cb,stderrFile) error
+CodecUsable(ctx,codec) bool
+ResolveEncode(ctx,codec,preset) (string,string,bool)
+EncodeMode(codec) string
+RunEncode(ctx,codec,preset,build,totalSec,cb,stderrFile,outPath,onLog) error
}
class Fallback {
+IsHardwareCodec(codec) bool
+probeCodec(ctx,codec) bool
+ResolveEncode(ctx,codec,preset) (string,string,bool)
+RunEncode(...)
}
Runner --> Fallback : "使用"
```

图表来源
- [fallback.go:29-113](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L29-L113)
- [fallback.go:115-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L115-L177)

章节来源
- [fallback.go:29-113](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L29-L113)
- [fallback.go:115-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L115-L177)
- [fallback_test.go:75-253](file://src/dev_client/backend/internal/ffmpeg/fallback_test.go#L75-L253)

### 进程生命周期管理与资源清理
- 上下文取消：所有进程通过exec.CommandContext创建，支持父上下文取消终止子进程。
- 超时控制：自检使用15秒超时；探针编码使用30秒超时。
- 资源释放：stderr文件句柄及时关闭；失败时删除半成品防止续跑复用残片。
- 错误恢复：硬编失败→清理→软编重试；软编失败原样上抛；中断路径不清理失败语义，但清理半成品。

章节来源
- [ffmpeg.go:84-117](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L84-L117)
- [ffmpeg.go:139-164](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L139-L164)
- [ffmpeg.go:205-266](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L205-L266)
- [fallback.go:115-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L115-L177)

### 与引擎的集成点
- 引擎在扫描、时长探测、重叠检测、母带构建与出片阶段均通过Runner调用FFmpeg/FFprobe。
- 事件通道上报阶段变化、进度、错误等，便于前端刷新状态。

章节来源
- [engine.go:104-200](file://src/dev_client/backend/internal/engine/engine.go#L104-L200)

## 依赖关系分析
- Runner依赖HiddenCommand创建进程，Windows与非Windows行为不同。
- 回退逻辑依赖Runner的探针与执行接口，并通过codecCap缓存结果。
- 引擎依赖Runner提供探测与转码能力，并通过事件通道解耦状态更新。

```mermaid
graph LR
Engine["engine.Run"] --> Runner["ffmpeg.Runner"]
Runner --> Hidden["HiddenCommand"]
Runner --> Fallback["fallback.ResolveEncode/RunEncode"]
Fallback --> Runner
```

图表来源
- [engine.go:104-200](file://src/dev_client/backend/internal/engine/engine.go#L104-L200)
- [ffmpeg.go:21-74](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L21-L74)
- [fallback.go:81-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L81-L177)
- [proc_windows.go:11-20](file://src/dev_client/backend/internal/ffmpeg/proc_windows.go#L11-L20)
- [proc_other.go:10-13](file://src/dev_client/backend/internal/ffmpeg/proc_other.go#L10-L13)

章节来源
- [engine.go:104-200](file://src/dev_client/backend/internal/engine/engine.go#L104-L200)
- [ffmpeg.go:21-74](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L21-L74)
- [fallback.go:81-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L81-L177)

## 性能考量
- 自检与探针均设置超时，避免长时间阻塞。
- 进度解析使用缓冲Scanner，减少内存分配与GC压力。
- 编码器能力缓存避免重复探测；同一进程内多次调用直接读缓存。
- 标准输出丢弃或管道化，避免管道缓冲导致死锁。
- 错误日志仅保留尾部片段，降低I/O开销。

## 故障排查指南
- 自检失败：检查内置目录是否存在有效二进制；确认系统PATH中是否有匹配的ffmpeg/ffprobe；查看错误消息是否同时包含两侧原因。
- 进度不更新：确认传入totalSec大于0；检查-progress参数是否正确注入；核对out_time_us行解析逻辑。
- 硬编失败：查看stderr文件尾部；确认驱动/显存/格式支持；观察是否已触发回退到软编；必要时重启进程重置缓存。
- 下载失败：检查代理配置与网络连通性；关注重试次数与错误堆栈。

章节来源
- [ffmpeg.go:84-117](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L84-L117)
- [ffmpeg.go:139-164](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L139-L164)
- [ffmpeg.go:205-266](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L205-L266)
- [fallback.go:115-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L115-L177)

## 结论
该实现以Runner为核心，提供了稳健的FFmpeg/FFprobe集成方案：自动发现与自检、隐藏进程、进度回调、硬件编码器检测与两级回退、完善的超时与错误处理、以及清晰的资源清理策略。配合引擎的事件通道，实现了端到端的可观测性与可靠性。

## 附录
- 安全：ExtractFFmpeg从zip提取时严格校验路径，拒绝ZipSlip攻击。
- 可测试性：probeFn/runFn测试缝允许在不spawn真实进程的情况下验证回退逻辑。
- 兼容性：Windows与非Windows平台通过构建标签区分隐藏进程行为。

章节来源
- [ffmpeg.go:344-390](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L344-L390)
- [ffmpeg_test.go:77-129](file://src/dev_client/backend/internal/ffmpeg/ffmpeg_test.go#L77-L129)
- [fallback_test.go:12-64](file://src/dev_client/backend/internal/ffmpeg/fallback_test.go#L12-L64)