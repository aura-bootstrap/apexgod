# 设计文档：峰神引擎·切片生成器 Flutter 商用 UI

## 概述

Flutter 桌面壳（Material 3 定制主题，还原方案 A/Tauri 风格设计稿）+ Go 引擎本地服务模式（`-serve`)。两者经 localhost HTTP + SSE 通信；Flutter 以隐藏窗口方式拉起引擎，引擎以 CREATE_NO_WINDOW 拉起 ffmpeg/ffprobe。视觉 token 全部来自 `designs/tauri.html`。

## 架构

```mermaid
graph LR
  subgraph Flutter壳[Flutter 桌面壳 fengshen-slicer-ui.exe]
    UI[页面层 6配置页+运行页]
    STATE[状态层 ChangeNotifier]
    CLI[EngineClient<br/>HTTP + SSE]
  end
  subgraph Go引擎[Go 引擎 fengshen-engine.exe -serve]
    API[HTTP API :随机端口 127.0.0.1]
    SSE[SSE /events]
    ENG[engine.Run 现有编排]
    LIC[internal/license 桩]
  end
  FF[ffmpeg.exe / ffprobe.exe<br/>CREATE_NO_WINDOW]
  UI --> STATE --> CLI
  CLI -->|spawn 隐藏窗口| API
  CLI -->|GET/PUT config, run/stop| API
  SSE -->|engine.Event JSON 流| CLI
  API --> ENG
  ENG -->|exec 隐身| FF
  ENG -->|out_time 进度| SSE
```

### 进程模型

- Flutter 启动时 `Process.start(engineExe, ['-serve','-port','0'], mode: detachedWithStdio, windowHidden: true)`，从引擎 stdout 首行读到实际端口（`PORT=xxxxx`)
- 引擎退出即壳退出前兜底 kill；壳崩溃后引擎经 stdout 关闭自检退出（防孤儿进程）
- 单实例沿用现有 app.lock 思路，由引擎在 -serve 启动时持有锁

## 组件与接口

### Go 侧（新增/改动）

**cmd/fengshen-engine/main.go**（新增，复用 internal 包）
- flags:`-serve`（启用服务模式）、`-port 0`、`-headless -target N`（原样保留）
- 服务模式路由：

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | /api/config | 返回 config.json 全量 |
| PUT | /api/config | Validate 后写盘；失败 422 + 错误列表 |
| POST | /api/scan | 扫描剧集，返回 {count, first, last} |
| POST | /api/run | 启动 engine.Run（已运行则 409) |
| POST | /api/stop | cancel() |
| GET | /api/run/state | {running, done, total, stage} |
| GET | /api/ffmpeg/status | {ready, version} |
| POST | /api/ffmpeg/download | {build} 下载，进度经 SSE |
| GET | /api/license | license.Status() |
| GET | /events | SSE,engine.Event JSON 行 |

**internal/ffmpeg/proc_windows.go**（新增）：`hiddenCommand(ctx, name, args...)` 统一设置 `SysProcAttr{HideWindow:true, CreationFlags:0x08000000}`；替换 ffmpeg.go 5 处、fingerprint.go:77、master/helpers.go:10 的全部 `exec.CommandContext`

**internal/master/master.go**（改动）：分段重编码由 `r.Run` 改为 `r.RunWithProgress`（段时长已知），回调经 logCb 之外新增 pctCb 上报；engine 在母带阶段发 `EvStageProgress{Pct}`（新增事件类型）

**internal/license/license.go**（新增桩）:
```go
type Status struct{ Plan string; Seats, Used int; Expires string }
func Load(exeDir string) Status // 读 license.json；缺失返回 trial 零值
// TODO: 激活码校验 / 机器码绑定 / 离线激活文件验签 —— 由用户后续实现
```

### Flutter 侧（frontend/ 新工程）

| 组件 | 职责 |
|---|---|
| `main.dart` | 入口、窗口 1280×860/min 1100×700(window_manager 或原生 runner 配置）、主题注入 |
| `theme.dart` | 设计 token:ColorScheme 定制（primary #3B5BFD、surface #F5F6F8)、卡片圆角 12、文字比例尺 |
| `engine_client.dart` | spawn 引擎、端口握手、HTTP(dio 或 http)、SSE 流解析、断线重连 |
| `models.dart` | Config 镜像（与 config.go JSON 对齐）、EngineEvent、LicenseStatus |
| `app_shell.dart` | 左侧导航（7 项）+ 品牌头 + 授权卡片（左下角固定）+ 底部状态栏；`LayoutBuilder` 驱动响应式 |
| `responsive.dart` | 断点：≥1500 限宽居中；卡片网格 ≥900 双列；任务卡 ≥1100/≥700 三/两列 |
| `widgets/param_field.dart` | 字段控件族：SliderNumber（滑杆+数值联动）、RangeInput(min~max 双框+校验）、ChoiceChips、PathField（浏览…)、StyledDropdown、StyledMultiline |
| `pages/*.dart` | 六配置页（字段定义从 fields.go 移植为 Dart 声明式列表）+ run_page.dart |
| `run_page.dart` | 统计卡×4、总进度卡（阶段徽标+大进度条）、任务卡网格、日志控制台（等宽、着色、自动滚动 500 行上限） |
| `license_card.dart` | 侧边栏左下角授权卡片，消费 /api/license；点击预留（TODO 激活对话框） |

### 设计 token（来自 designs/tauri.html)

```
背景 #F5F6F8 / 卡片 #FFFFFF / 边框 #E3E6EC / 主文 #161C28 / 次文 #5B6472
主色 #3B5BFD / 主色浅底 #EDF1FF / 成功 #1E9E62 / 警告 #C98A0B / 危险 #C03535
日志控制台底 #101623 / 圆角 12(卡片)·8(按钮/输入)·999(徽标)
```

## 数据模型

- **Config**:JSON 结构与 internal/config 完全一致（Flutter 端只做镜像反序列化，不改格式）
- **EngineEvent**:`{type: log|stage|stage_progress|task_start|task_progress|task_done|all_done|error, taskId, pct, msg, ts}`（在现有 EventType 上插入 `stage_progress`)
- **LicenseStatus**:`{plan, seats, used, expires}`
- **RunStats**（前端聚合）：由事件流累计 done/fail/平均耗时/ETA，引擎不另发

## 错误处理

- 引擎启动失败/端口握手超时 5s → 全屏错误页 + 重试按钮（不静默）
- PUT /api/config 返回 422 → SnackBar 列出全部校验错误，字段级红字定位
- SSE 断线 → 指数退避重连（1s/2s/4s，上限 8s)，状态栏显示「连接中断」
- ffmpeg 未就绪 → 运行页开始按钮禁用 + 提示跳转编码与环境页
- 运行中 API 失败 → 日志控制台注入红色错误行（不弹模态打断）

## 测试策略

- **Go**:`go test ./...` 全绿；为 `hiddenCommand` 加 windows 构建断言测试；license.Load 缺失/完整/损坏 JSON 三用例；master 进度回调单测
- **Flutter**:`flutter analyze` 零告警；`models_test.dart` 校验 Config JSON 与 Go 默认值往返一致；`responsive_test.dart` 断点布局 widget test(800/1280/2560 三档宽度）
- **端到端**：真实素材小规模跑一次（target=2)：全程无窗口弹出、SSE 进度刷新、产物落盘
- **视觉验收**:1280×860 窗口与最大化各截图，对照 designs/tauri.html 核对
