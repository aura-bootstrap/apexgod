# FFmpeg集成与转码

<cite>
**本文引用的文件**
- [ffmpeg.go](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go)
- [fallback.go](file://src/dev_client/backend/internal/ffmpeg/fallback.go)
- [proc_windows.go](file://src/dev_client/backend/internal/ffmpeg/proc_windows.go)
- [proc_other.go](file://src/dev_client/backend/internal/ffmpeg/proc_other.go)
- [ffmpeg_test.go](file://src/dev_client/backend/internal/ffmpeg/ffmpeg_test.go)
- [fallback_test.go](file://src/dev_client/backend/internal/ffmpeg/fallback_test.go)
- [engine.go](file://src/dev_client/backend/internal/engine/engine.go)
- [task.go](file://src/dev_client/backend/cmd/fengshen-engine/task.go)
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
本文件面向“FFmpeg集成与转码”目标，系统化梳理工程中的FFmpeg进程管理、命令构建与执行监控机制；详述硬件编码检测、GPU加速支持与软件回退策略；解释视频格式识别、元数据提取和质量评估能力；文档化转码参数配置（编解码器选择、质量设置、性能优化）；提供可操作的代码示例路径以展示如何执行视频转码任务、错误处理与日志记录；并说明跨平台兼容性、依赖管理与Runner结构体使用方法、进度回调机制及下载器组件。

## 项目结构
本项目在dev_client与user_client后端均包含相同的FFmpeg封装与引擎编排逻辑：
- ffmpeg包：封装ffmpeg/ffprobe的进程创建、自检、探测、转码执行、进度解析、下载器与ZIP解压等能力，并提供硬编探测与软编回退策略。
- engine包：编排扫描→时长探测→重叠检测→母带构建→出片的全流程，并通过事件通道上报状态与进度。
- task.go：HTTP任务接口，负责任务创建、运行、停止、删除与队列调度，并与engine.Run对接。

```mermaid
graph TB
subgraph "FFmpeg封装"
R["Runner<br/>进程/命令/进度"]
FB["Fallback<br/>硬编探测/软编回退"]
PC["HiddenCommand<br/>跨平台隐藏窗口"]
end
subgraph "引擎编排"
E["Engine.Run<br/>扫描/时长/重叠/母带/出片"]
end
subgraph "任务服务"
T["Task API<br/>创建/运行/停止/删除"]
end
T --> E
E --> R
R --> FB
R --> PC
```

图表来源
- [ffmpeg.go:21-38](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L21-L38)
- [fallback.go:12-27](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L12-L27)
- [proc_windows.go:11-20](file://src/dev_client/backend/internal/ffmpeg/proc_windows.go#L11-L20)
- [engine.go:104-324](file://src/dev_client/backend/internal/engine/engine.go#L104-L324)
- [task.go:231-289](file://src/dev_client/backend/cmd/fengshen-engine/task.go#L231-L289)

章节来源
- [ffmpeg.go:21-391](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L21-L391)
- [fallback.go:12-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L12-L177)
- [proc_windows.go:11-20](file://src/dev_client/backend/internal/ffmpeg/proc_windows.go#L11-L20)
- [proc_other.go:10-13](file://src/dev_client/backend/internal/ffmpeg/proc_other.go#L10-L13)
- [engine.go:104-324](file://src/dev_client/backend/internal/engine/engine.go#L104-L324)
- [task.go:231-289](file://src/dev_client/backend/cmd/fengshen-engine/task.go#L231-L289)

## 核心组件
- Runner：封装ffmpeg/ffprobe路径发现、自检、命令执行、进度解析、媒体探测、下载与ZIP解压。支持并发安全与测试桩注入。
- Fallback：硬编可用性探测与两级保底（硬编失败→软编），并在失败时清理半成品、切换模式并回调UI。
- HiddenCommand：Windows下隐藏控制台窗口，非Windows透传。
- Engine：全流程编排，通过事件上报阶段与进度，协调scan/compose/master/fingerprint/store等模块。
- Task API：任务生命周期管理、队列调度、与engine.Run对接，统一事件消费。

章节来源
- [ffmpeg.go:21-391](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L21-L391)
- [fallback.go:12-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L12-L177)
- [proc_windows.go:11-20](file://src/dev_client/backend/internal/ffmpeg/proc_windows.go#L11-L20)
- [proc_other.go:10-13](file://src/dev_client/backend/internal/ffmpeg/proc_other.go#L10-L13)
- [engine.go:21-324](file://src/dev_client/backend/internal/engine/engine.go#L21-L324)
- [task.go:231-289](file://src/dev_client/backend/cmd/fengshen-engine/task.go#L231-L289)

## 架构总览
下图展示了从任务API到FFmpeg执行的完整调用链，包括硬编探测与软编回退、进度回调与错误处理。

```mermaid
sequenceDiagram
participant UI as "前端/客户端"
participant API as "Task API"
participant ENG as "Engine.Run"
participant RUN as "Runner.RunWithProgress"
participant FB as "Fallback.ResolveEncode"
participant FF as "ffmpeg进程"
UI->>API : POST /api/tasks/{id}/run
API->>ENG : Run(ctx, cfg, runner, workDir, batch, vf, events)
ENG->>FB : ResolveEncode(codec, preset)
FB-->>ENG : (useCodec, usePreset, fellBack)
ENG->>RUN : RunWithProgress(args, totalSec, cb, stderrFile)
RUN->>FF : 启动ffmpeg(含-progress pipe : 1)
FF-->>RUN : out_time_us=... 进度行
RUN-->>ENG : 回调cb(pct)
ENG-->>API : 事件EvTaskProgress/EvTaskDone
API-->>UI : 推送进度/完成
```

图表来源
- [task.go:231-289](file://src/dev_client/backend/cmd/fengshen-engine/task.go#L231-L289)
- [engine.go:104-324](file://src/dev_client/backend/internal/engine/engine.go#L104-L324)
- [ffmpeg.go:205-253](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L205-L253)
- [fallback.go:81-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L81-L177)

## 详细组件分析

### Runner：进程管理、命令构建与执行监控
- 路径自检：优先内置bin目录，其次系统PATH；成对检查ffmpeg/ffprobe版本横幅，避免被异常退出码误导。
- 命令执行：Run将stderr写入文件以避免管道死锁，失败时附带尾部日志便于定位。
- 进度监控：RunWithProgress使用-progress pipe:1解析out_time_us计算百分比，支持totalSec归一化。
- 媒体探测：ProbeDuration读取时长；ProbeVideoStream获取首个视频流宽高与帧率。
- 下载器：Downloader支持代理、重试、进度回调；ExtractFFmpeg仅提取必要二进制并防护ZipSlip。

```mermaid
flowchart TD
Start(["开始"]) --> Check["自检ffmpeg/ffprobe<br/>内置或系统PATH"]
Check --> |成功| Exec["执行命令<br/>Run/RunWithProgress"]
Check --> |失败| Err["返回组合错误"]
Exec --> Progress{"是否启用进度?"}
Progress --> |是| Parse["解析-out_time_us<br/>计算pct"]
Progress --> |否| Done["等待结束"]
Parse --> Done
Done --> End(["结束"])
```

图表来源
- [ffmpeg.go:49-117](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L49-L117)
- [ffmpeg.go:139-164](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L139-L164)
- [ffmpeg.go:205-253](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L205-L253)
- [ffmpeg.go:166-203](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L166-L203)
- [ffmpeg.go:268-391](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L268-L391)

章节来源
- [ffmpeg.go:21-391](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L21-L391)
- [ffmpeg_test.go:13-129](file://src/dev_client/backend/internal/ffmpeg/ffmpeg_test.go#L13-L129)

### Fallback：硬件编码检测、GPU加速与软件回退
- 硬编判定：IsHardwareCodec识别厂商硬编后缀（nvenc/qsv/amf）。
- 探针：probeCodec用lavfi生成极短片段进行真编码，验证编码器可用性与产物大小。
- 模式解析：ResolveEncode根据codecCap缓存决定useCodec/usePreset，必要时回落至CPU软编。
- 两级保底：RunEncode先按记录模式执行；若硬编失败则清理半成品、切换软编重跑；软编仍失败则上抛错误。
- 模式切换回调：OnModeChange通知上层刷新UI徽章。

```mermaid
classDiagram
class Runner {
+Exist() error
+Snapshot() (ffmpegPath, ffprobePath, source)
+Run(ctx, args, stderrFile) error
+RunWithProgress(ctx, args, totalSec, cb, stderrFile) error
+ProbeDuration(ctx, file) float64
+ProbeVideoStream(ctx, file) (w,h,fps)
+CodecUsable(ctx, codec) bool
+ResolveEncode(ctx, codec, preset) (string,string,bool)
+EncodeMode(codec) string
+RunEncode(ctx, codec, preset, build, totalSec, cb, stderrFile, outPath, onLog) error
}
```

图表来源
- [fallback.go:29-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L29-L177)
- [ffmpeg.go:21-391](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L21-L391)

章节来源
- [fallback.go:12-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L12-L177)
- [fallback_test.go:75-253](file://src/dev_client/backend/internal/ffmpeg/fallback_test.go#L75-L253)

### 跨平台兼容：HiddenCommand
- Windows：隐藏控制台窗口，避免黑窗闪现。
- 其他平台：直接透传exec.CommandContext。

章节来源
- [proc_windows.go:11-20](file://src/dev_client/backend/internal/ffmpeg/proc_windows.go#L11-L20)
- [proc_other.go:10-13](file://src/dev_client/backend/internal/ffmpeg/proc_other.go#L10-L13)

### 引擎编排：扫描→时长→重叠→母带→出片
- 授权闸门：可选Verifier在开头与关键节点校验，失败即中止。
- 扫描与计划：支持手动指定剧集文件或正则识别，生成拼接计划。
- 时长探测：通过Runner.ProbeDuration批量读取。
- 重叠检测：基于指纹哈希检测重复片段，减少冗余。
- 母带构建与验证：构建后校验时长与有效性。
- 出片：并发worker池，去重store避免重复工作，事件上报进度与结果。

```mermaid
sequenceDiagram
participant API as "Task API"
participant ENG as "Engine.Run"
participant SCAN as "Scan"
participant DUR as "Durations"
participant FP as "Fingerprint"
participant M as "Master.Build"
participant C as "Compose.Version"
API->>ENG : Run(...)
ENG->>SCAN : EpisodesFromFiles/Episodes
ENG->>DUR : Durations(r, eps)
ENG->>FP : DetectOverlaps(plan, opts)
ENG->>M : Build(plan, overlaps, encode)
ENG->>C : Version(..., masterPath, cfg)
C-->>ENG : EvTaskProgress/EvTaskDone
ENG-->>API : EvAllDone
```

图表来源
- [engine.go:104-324](file://src/dev_client/backend/internal/engine/engine.go#L104-L324)

章节来源
- [engine.go:21-324](file://src/dev_client/backend/internal/engine/engine.go#L21-L324)

### 任务API：创建/运行/停止/删除与队列调度
- 创建任务：参数快照落库，工作区初始化，可选择立即运行。
- 运行任务：断点续跑，忙时入队，ffmpeg未就绪保持排队。
- 停止任务：运行中取消上下文，排队中移出队列。
- 删除任务：删除工作区与数据库记录。
- 自动调度：一轮结束后取下一个排队任务。

章节来源
- [task.go:47-158](file://src/dev_client/backend/cmd/fengshen-engine/task.go#L47-L158)
- [task.go:160-203](file://src/dev_client/backend/cmd/fengshen-engine/task.go#L160-L203)
- [task.go:231-289](file://src/dev_client/backend/cmd/fengshen-engine/task.go#L231-L289)
- [task.go:291-324](file://src/dev_client/backend/cmd/fengshen-engine/task.go#L291-L324)
- [task.go:405-465](file://src/dev_client/backend/cmd/fengshen-engine/task.go#L405-L465)

## 依赖关系分析
- Runner依赖HiddenCommand进行跨平台进程创建，依赖os/exec执行ffmpeg/ffprobe。
- Fallback依赖Runner的CodecUsable/ResolveEncode/RunEncode实现硬编探测与回退。
- Engine依赖Runner进行时长探测、重叠检测、母带构建与版本出片。
- Task API依赖Engine与Runner，管理任务生命周期与队列。

```mermaid
graph LR
TaskAPI["Task API"] --> Engine["Engine.Run"]
Engine --> Runner["Runner"]
Runner --> Hidden["HiddenCommand"]
Runner --> Fallback["Fallback"]
```

图表来源
- [task.go:231-289](file://src/dev_client/backend/cmd/fengshen-engine/task.go#L231-L289)
- [engine.go:104-324](file://src/dev_client/backend/internal/engine/engine.go#L104-L324)
- [ffmpeg.go:21-391](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L21-L391)
- [fallback.go:12-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L12-L177)
- [proc_windows.go:11-20](file://src/dev_client/backend/internal/ffmpeg/proc_windows.go#L11-L20)

章节来源
- [task.go:231-289](file://src/dev_client/backend/cmd/fengshen-engine/task.go#L231-L289)
- [engine.go:104-324](file://src/dev_client/backend/internal/engine/engine.go#L104-L324)
- [ffmpeg.go:21-391](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L21-L391)
- [fallback.go:12-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L12-L177)

## 性能考量
- 进度解析：使用-progress pipe:1与-nostats减少额外开销，按out_time_us估算进度。
- 硬编探测：采用极短视频片段与合理分辨率避免误判（如最小帧尺寸限制）。
- 回退策略：硬编失败一次后在本进程内不再尝试该硬编，避免重复失败浪费资源。
- 并发出片：多worker并行处理版本，结合去重store避免重复工作。
- 日志与错误：stderr写文件并截取尾部，避免管道缓冲导致死锁，提升稳定性。

[本节为通用性能建议，不直接分析具体文件]

## 故障排查指南
- ffmpeg/ffprobe不可用：检查内置bin与系统PATH，确认二者成对且版本横幅正常。
- 硬编不可用：查看ResolveEncode与EncodeMode，确认是否已回退至软编；检查onLog日志。
- 转码失败：查看stderr文件尾部信息；关注RunWithProgress的错误包装。
- 下载失败：检查代理配置与网络连通性；注意Download的重试机制。
- ZipSlip防护：确保ExtractFFmpeg目标路径合法，拒绝越界路径。

章节来源
- [ffmpeg.go:49-117](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L49-L117)
- [ffmpeg.go:139-164](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L139-L164)
- [ffmpeg.go:205-253](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L205-L253)
- [ffmpeg.go:268-391](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L268-L391)
- [fallback.go:81-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L81-L177)

## 结论
本集成通过Runner统一封装FFmpeg/ffprobe的进程管理、命令构建与执行监控，结合Fallback的两级保底策略实现稳定的硬件编码与软件回退；Engine编排了完整的转码流水线，并通过事件通道提供细粒度的进度与状态反馈；Task API提供了健壮的任务生命周期管理与队列调度。整体设计兼顾性能、可靠性与可观测性，适用于跨平台桌面应用。

[本节为总结性内容，不直接分析具体文件]

## 附录

### 转码参数配置要点
- 编解码器选择：优先硬编（nvenc/qsv/amf），不可用时回退libx264。
- 质量与预设：preset影响速度与质量权衡；可根据设备能力调整。
- 性能优化：启用-progress与-nostats；合理设置workers与目标数量；利用去重store避免重复工作。

章节来源
- [fallback.go:23-27](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L23-L27)
- [engine.go:242-311](file://src/dev_client/backend/internal/engine/engine.go#L242-L311)

### 代码示例路径（不直接粘贴代码）
- 执行基础转码：参考Runner.Run的参数组装与stderr文件输出。
- 带进度转码：参考RunWithProgress的-progress解析与回调。
- 硬编探测与回退：参考ResolveEncode与RunEncode的流程。
- 媒体探测：参考ProbeDuration与ProbeVideoStream。
- 下载与解压：参考Downloader.Download与ExtractFFmpeg。

章节来源
- [ffmpeg.go:139-164](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L139-L164)
- [ffmpeg.go:205-253](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L205-L253)
- [fallback.go:81-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L81-L177)
- [ffmpeg.go:166-203](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L166-L203)
- [ffmpeg.go:268-391](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L268-L391)

### Runner结构体使用方法
- 构造：NewRunner(binDir)指定内置bin目录。
- 自检：Exist()检查并固定路径对；Snapshot()读取当前连接快照。
- 执行：Run()/RunWithProgress()执行命令；ProbeDuration()/ProbeVideoStream()探测媒体。
- 回退：ResolveEncode()/RunEncode()实现硬编探测与软编回退；OnModeChange回调更新UI。

章节来源
- [ffmpeg.go:40-74](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L40-L74)
- [ffmpeg.go:139-164](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L139-L164)
- [ffmpeg.go:166-253](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L166-L253)
- [fallback.go:81-177](file://src/dev_client/backend/internal/ffmpeg/fallback.go#L81-L177)

### 进度回调机制
- RunWithProgress通过-progress pipe:1解析out_time_us，按totalSec计算百分比并回调。
- Engine在版本出片阶段通过compose.Version回调EvTaskProgress，最终由Task API消费并推送给前端。

章节来源
- [ffmpeg.go:205-253](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L205-L253)
- [engine.go:276-304](file://src/dev_client/backend/internal/engine/engine.go#L276-L304)

### 下载器组件
- Downloader支持代理、重试、进度回调；Download方法循环重试并报告百分比。
- ExtractFFmpeg仅提取ffmpeg.exe/ffprobe.exe，防护ZipSlip路径攻击。

章节来源
- [ffmpeg.go:268-391](file://src/dev_client/backend/internal/ffmpeg/ffmpeg.go#L268-L391)