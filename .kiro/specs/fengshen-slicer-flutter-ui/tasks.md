# 实施计划：峰神引擎·切片生成器 Flutter 商用 UI

## 任务

- [x] 1. 准备 Flutter 桌面开发环境
  - [x] 1.1 下载 Flutter stable zip 解压至 `W:\tools\flutter`，将 `W:\tools\flutter\bin` 加入 PATH
  - [x] 1.2 下载 VS Build Tools 引导器，静默安装 VCTools 工作负载（含 Windows 11 SDK、MSVC v143)
  - [x] 1.3 `flutter doctor` 确认 Windows 桌面就绪；`flutter create` 空壳工程 `flutter run -d windows` 出窗
  - _Requirements: 8.4_

- [x] 2. Go 引擎：子进程隐身 + license 桩 + 母带进度
  - [x] 2.1 新增 `internal/ffmpeg/proc_windows.go`:`hiddenCommand()` 设置 CREATE_NO_WINDOW + HideWindow；替换 ffmpeg.go(5 处）、fingerprint.go:77、master/helpers.go:10 的全部 `exec.CommandContext`
  - [x] 2.2 新增 `internal/license/license.go` 桩：`Status` 结构 + `Load(exeDir)` 读 license.json，缺失返回 trial;TODO 注释标注激活/验签挂载点；单测覆盖缺失/完整/损坏三用例
  - [x] 2.3 master.go 分段重编码改用 `RunWithProgress`，新增 `pctCb` 回调参数；engine 新增 `EvStageProgress` 事件并在探测/重叠/母带阶段按进度发事件
  - [x] 2.4 `go test ./...`（含 -race）全绿；现有 Fyne UI 编译不受影响
  - _Requirements: 3.1, 3.2, 3.3, 4.1, 7.2, 8.3_

- [x] 3. Go 引擎：`-serve` 服务模式
  - [x] 3.1 新增 `cmd/fengshen-engine/main.go`:`-serve -port 0` 启动，stdout 首行输出 `PORT=n`；持有 app.lock 单实例
  - [x] 3.2 实现 HTTP 路由：GET/PUT /api/config(Validate 422)、POST /api/scan、POST /api/run(409 防重）、POST /api/stop、GET /api/run/state、GET /api/ffmpeg/status、POST /api/ffmpeg/download、GET /api/license
  - [x] 3.3 实现 GET /events SSE:engine.Event（含新 EvStageProgress）序列化 JSON 推送；引擎 stdout 关闭时进程退出（防孤儿）
  - [x] 3.4 curl 手工验证全路由；`-headless` 模式回归测试行为不变
  - _Requirements: 3.1, 4.5, 5.5, 7.3, 8.1_

- [x] 4. Flutter 工程骨架 + 主题 + 主框架
  - [x] 4.1 `frontend/` 下 `flutter create --platforms windows .`;window 配置 1280×860 / min 1100×700(WM_GETMINMAXINFO)；标题"峰神引擎·切片生成器"(\u 转义，规避 MSVC 代码页）
  - [x] 4.2 `theme.dart` 按设计 token 定制 ColorScheme/卡片/按钮/输入框主题
  - [x] 4.3 `engine_client.dart`:spawn 引擎（引擎以 -H=windowsgui 构建，天然无窗）、PORT 握手、HTTP 封装、SSE 订阅、断线指数退避重连
  - [x] 4.4 `app_shell.dart`：左侧导航（7 项 + 品牌头 + 左下角授权卡片）+ 底部状态栏；`models.dart` Config/LicenseStatus/EngineEvent
  - [x] 4.5 `responsive.dart` 断点工具 + 内容限宽居中；三档宽度 widget test
  - _Requirements: 1.1, 1.2, 1.3, 1.4, 2.1, 2.2, 2.3, 2.6, 7.1_

- [x] 5. 六个配置页
  - [x] 5.1 `widgets/param_field.dart` 控件族：SliderNumber、RangeInput(min≤max 校验）、ChoiceChips、PathField、StyledDropdown、StyledMultiline
  - [x] 5.2 移植 fields.go 全部字段为 Dart 声明式定义（实际 54 个叶子键，配置页 52 + 运行页 2，已与 Go 反射键集逐一 diff 对齐）；实现项目页（含浏览/扫描）、拼接与重叠、裁剪三页
  - [x] 5.3 实现去重参数页（滑杆/双输入/chips 按字段类型映射，分组卡片）
  - [x] 5.4 实现颜色与文案页（多行库编辑）、编码与环境页（ffmpeg 状态徽标 + 两档下载 + 下载进度条）
  - [x] 5.5 保存走 PUT /api/config,422 时 SnackBar 列错 + 字段红字；重载回显正确
  - _Requirements: 4.3, 5.1, 5.2, 5.3, 5.4, 5.5, 5.6_

- [x] 6. 运行监控页
  - [x] 6.1 页面结构：运行参数（并行/目标）+ 开始/停止 + 空态引导
  - [x] 6.2 统计卡×4（已出片/失败/平均耗时/ETA，前端由事件流聚合）+ 总进度卡（阶段徽标 + 大进度条 + EvStageProgress)
  - [x] 6.3 任务卡网格（3/2/1 列自适应）+ 深色日志控制台（等宽、着色、自动滚动、500 行上限）
  - [x] 6.4 SSE 事件驱动全页刷新，500ms 内可见；停止按钮接 POST /api/stop
  - _Requirements: 4.2, 4.4, 4.5, 2.5, 6.1, 6.2, 6.3, 6.4, 6.5_

- [x] 7. 端到端验证 + 打包
  - [x] 7.1 合成素材端到端出片（versions=2)：出片 2 个文件；SSE 事件齐全（stage×5/stage_progress×15/task_start×2/task_progress×4/task_done×2/all_done)；运行期间 ffmpeg/ffprobe 无任何可见窗口（MainWindowHandle 检查）；注：本机无 N 卡需 codec=libx264；真实素材目录 W:\localhost 当前不存在，真素材回归待素材就位
  - [x] 7.2 1280×860 窗口 + 最大化（1936×1048）截图：限宽居中、侧边栏固定、授权卡左下、状态栏贯通，无溢出（W:\tools\flutter_ui_debug.png / flutter_ui_max.png / ui_before_nav.png)
  - [x] 7.3 `build.ps1` 一键发布：go build 引擎 + flutter build windows + 拷贝单目录包（2026-08-31 已完整跑通 release\；UI 双击启动自动拉起引擎、引擎 MainWindowHandle=0 无窗、真素材回归出片成功）
  - [x] 7.4 `go test ./...`(CGO, w64devkit）全绿 + `flutter analyze` 零问题 + `flutter test` 7 项全过
  - _Requirements: 1.5, 2.4, 2.5, 2.7, 3.4, 8.2, 8.4_
