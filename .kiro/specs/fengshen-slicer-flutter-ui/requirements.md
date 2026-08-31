# 需求文档：峰神引擎·切片生成器 Flutter 商用 UI

## 简介

将现有 Go+Fyne 桌面工具的界面整体改造为 Flutter 桌面壳，视觉按已确认的「方案 A(Tauri 风格设计稿）」执行：浅色企业控制台、品牌蓝 #3B5BFD、卡片式参数面板、左侧导航、底部状态栏。Go 引擎（扫描/重叠检测/母带/28维去重出片）原样保留，新增 `-serve` 本地服务模式供 Flutter 调用。所有子进程（引擎、ffmpeg、ffprobe）不得弹出控制台窗口，一切进度经管道汇入界面进度条。授权席位功能仅做界面与数据桩预留，激活逻辑后续实现。

## 需求

### 需求 1：商用级界面风格

**用户故事：** 作为软件采购方/最终用户，我希望界面达到可对外销售的商用水准，以便我愿意为之付费并信任其专业性。

#### 验收标准（EARS)

1. WHEN 应用启动 THEN 系统 SHALL 呈现方案 A 风格主窗口：左侧 236px 导航栏（品牌头、7 个分类项、左下角授权卡片）、右侧内容区、底部 34px 状态栏
2. THE SYSTEM SHALL 使用设计稿 token 体系：背景 #F5F6F8、卡片 #FFFFFF、边框 #E3E6EC、主色 #3B5BFD、成功色 #1E9E62、卡片圆角 12px
3. WHEN 用户点击导航项 THEN 系统 SHALL 以主色浅底高亮当前项并在 300ms 内切换内容页
4. THE SYSTEM SHALL 全部界面文案使用中文，字体使用配置项指定的中文字体（默认微软雅黑）
5. WHILE 任何页面渲染时 THE SYSTEM SHALL 不出现未样式化的原生控件默认外观

### 需求 2：窗口化与全屏自适应美观

**用户故事：** 作为用户，我希望无论窗口化（1280×860）还是最大化/全屏，界面都不拉伸变形、不出现大片空洞，以便在各种显示器上都美观。

#### 验收标准（EARS)

1. THE SYSTEM SHALL 设定最小窗口尺寸 1100×700，小于该尺寸时允许系统裁切而非挤压布局
2. WHEN 窗口宽度 ≥ 1500px THEN 系统 SHALL 将内容区限宽（≤1100px）水平居中，两侧留白
3. WHEN 窗口宽度 < 1500px THEN 系统 SHALL 内容区铺满可用宽度（保留 28px 内边距）
4. WHEN 参数卡片区可用宽度 ≥ 900px THEN 系统 SHALL 以双列网格排布字段；WHEN < 900px THEN 系统 SHALL 切换为单列
5. WHEN 运行页任务卡区可用宽度变化 THEN 系统 SHALL 按 3 列（≥1100px)/ 2 列（≥700px)/ 1 列自适应
6. WHEN 窗口最大化 THEN 系统 SHALL 保持导航栏宽度不变、状态栏贴底、日志控制台纵向伸展填充剩余空间
7. THE SYSTEM SHALL 在所有支持尺寸下不产生水平滚动条（日志行除外，日志容器自身横向滚动）

### 需求 3：子进程零弹窗

**用户故事：** 作为商业软件用户，我不希望运行过程中闪现任何黑色控制台窗口，以便产品看起来是完整的桌面软件而非脚本拼装。

#### 验收标准（EARS)

1. WHEN Flutter 壳拉起 Go 引擎进程 THEN 系统 SHALL 以隐藏窗口方式启动（无控制台、无任务栏图标）
2. WHEN Go 引擎拉起 ffmpeg/ffprobe 子进程（ffmpeg.go 全部 5 处、fingerprint.go:77、master/helpers.go:10)THEN 系统 SHALL 设置 CREATE_NO_WINDOW 与 HideWindow
3. THE SYSTEM SHALL 在不改变 `-H=windowsgui` 主程序行为的前提下兼容 headless 调试模式（headless 下允许控制台输出日志文本）
4. WHEN 用户从扫描到出片完整跑完一轮 THEN 系统 SHALL 全程无控制台窗口闪现（以录屏/观察验证）

### 需求 4：全链路进度可视化

**用户故事：** 作为用户，我希望每一个耗时子任务的进度都体现在界面进度条中，以便我随时知道还要等多久。

#### 验收标准（EARS)

1. WHILE 母带构建的分段重编码执行中 THE SYSTEM SHALL 将每段进度（段序号/总段数及段内 ffmpeg 进度）经事件流推送到界面总进度卡
2. WHILE 单版本出片执行中 THE SYSTEM SHALL 继续经 `-progress pipe:1` 解析 out_time 更新对应任务卡进度条（现有能力保留）
3. WHEN ffmpeg 内置下载执行中 THEN 系统 SHALL 在编码与环境页以进度条显示百分比（现有回调保留，界面重绘）
4. WHILE 出片阶段 THE SYSTEM SHALL 更新四张统计卡：已出片 n/N、失败数、平均单版本耗时、预计剩余时间
5. WHEN 引擎发出阶段事件（扫描/探测/重叠/母带/出片）THEN 系统 SHALL 在总进度卡上以徽标显示当前阶段名

### 需求 5：六个配置页完整保留

**用户故事：** 作为用户，我希望原有全部 41 个配置项在新界面中依然可编辑、可校验、可保存，以便不丢失任何调参能力。

#### 验收标准（EARS)

1. THE SYSTEM SHALL 提供「项目/拼接与重叠/裁剪/去重参数/颜色与文案/编码与环境」六个配置页，覆盖 fields.go 声明的全部字段（授权字段除外）
2. WHEN 字段为概率/幅度类单值浮点（hue_prob、noise_prob、scale_jitter、eq_jitter、hue_max、color_temp_prob、rotate_max、rotate_prob、atempo_jitter)THEN 系统 SHALL 以滑杆+数值输入框联动呈现
3. WHEN 字段为 RangeF 区间（pixel_shift、ct_temperature、ct_mix、bar_alpha、bar_height、top_font_size、scroll_font_size、scroll_speed、audio_gain)THEN 系统 SHALL 以 min~max 双输入框呈现并校验 min≤max
4. WHEN 字段为选项类（fps_choices、crf_choices、clip.mode、encode.codec)THEN 系统 SHALL 以可选中/取消的 chips 或下拉呈现
5. WHEN 用户点击保存 THEN 系统 SHALL 调用引擎端 cfg.Validate()，校验失败以 SnackBar 列出全部错误且不写盘
6. THE SYSTEM SHALL 保留项目页的「浏览素材目录/扫描剧集」与编码页的「ffmpeg 状态徽标 + 两档下载」交互

### 需求 6：运行监控页

**用户故事：** 作为用户，我希望运行页像监控大屏一样呈现任务状态，以便批量出片时一目了然。

#### 验收标准（EARS)

1. THE SYSTEM SHALL 在运行页呈现：运行参数（并行数/目标数）、开始/停止按钮、统计卡×4、总进度卡、任务卡网格、深色日志控制台
2. WHEN 收到 SSE 任务事件（TaskStart/TaskProgress/TaskDone)THEN 系统 SHALL 在 500ms 内更新对应任务卡
3. THE SYSTEM SHALL 以等宽字体渲染日志控制台，支持自动滚动、保留最近 500 行，阶段行与成功行着色区分
4. WHEN 用户点击停止 THEN 系统 SHALL 经 API 取消引擎上下文并在日志中记录「停止中」
5. WHILE 引擎未运行 THE SYSTEM SHALL 显示空态引导（「点击开始生成」)而非空白

### 需求 7：授权席位预留（桩）

**用户故事：** 作为后续授权功能的开发者，我希望界面与数据层都已留出挂载点，以便我只需实现激活/校验逻辑本身。

#### 验收标准（EARS)

1. THE SYSTEM SHALL 在侧边栏左下角固定呈现授权卡片（方案名称、席位用量条、到期时间）
2. THE SYSTEM SHALL 由 Go 侧 `internal/license` 包提供 `Status()`：读取 exe 旁 license.json；文件缺失时返回试用态 `{plan:"trial", seats:0, used:0}`
3. THE SYSTEM SHALL 通过 `GET /api/license` 暴露授权状态供 Flutter 渲染
4. WHERE license.json 存在且字段完整 THE SYSTEM SHALL 原样透传 plan/seats/used/expires 字段（不做真实性校验，校验留 TODO 注释）
5. THE SYSTEM SHALL 不做任何功能限制（桩阶段全部功能可用）

### 需求 8：兼容性与回归

**用户故事：** 作为现有用户，我希望改造后原有工作流（headless 批跑、断点续跑、Fyne 旧版）不被破坏。

#### 验收标准（EARS)

1. THE SYSTEM SHALL 保留 `-headless -target N` 无界面模式且行为不变
2. THE SYSTEM SHALL 保留 config.json 的读写格式与默认值（Flutter 与 Fyne 共用同一份配置）
3. IF 改造涉及 engine/master/compose 的事件或进度逻辑 THEN THE SYSTEM SHALL 保持 `go test ./...` 全部通过
4. THE SYSTEM SHALL 提供一键构建脚本产出发布目录（Flutter exe + Go 引擎 exe + bin/ffmpeg 位）
