# Requirements：配置区双视图与表单/JSON 同步（config-zone-dual-view）

## 背景

原始诉求：「管理界面也分为工作区和配置区，把 dev_client 的配置区迁移到管理界面的配置区。
保留 admin_client 的 json 编辑界面，dev_client 也保留 json 编辑界面。修改配置区的其他 UI
界面，会自动修改 JSON 界面并保存。用户可以通过 dev_client 的最终 JSON 拷贝出来。」

两轮澄清结论：

- **迁移 = 复制双保留**：dev 配置区原样保留 5 个表单页并新增 JSON 编辑页；admin 配置区
  新增同一套表单页 + 保留既有 JSON 参数页。两端都是「表单 + JSON」双视图。
- **config.json 就是 params**：dev 本地 `config.json` 与 admin 服务端 params payload 是
  **同一份全量配置 JSON**（与 `config.Default()` / `kReferenceConfig` 同构），仅落点不同
  （dev = 引擎本地文件；admin = DynamoDB params 行）。
- **保存时机 = 双端防抖自动保存**：表单/JSON 任一改动 → JSON 界面自动同步 → 停止改动 1s
  后自动落盘；**去掉重置 / 重新加载 / 保存配置按钮**。

现状关键事实：

- dev 侧栏已分「工作区(任务/运行) + 配置(拼接与重叠/裁剪/去重参数/颜色与文案/编码)」五表单页，
  由 `models.dart` 声明式字段表（configPages/FieldGroup/FieldDef）+ `param_field.dart`
  控件族 + `config_page.dart` 通用页渲染；保存 = 显式「保存配置」(PUT /api/config)、「重置」。
  **dev 当前无 JSON 编辑界面**。
- admin 导航扁平（授权码/参数/审计/账号管理/修改密码）；`params_page.dart` = 全量 JSON
  编辑器（版本徽标 / 重新加载 / 插入参考配置 / 保存新版本 / 乐观锁 base_version /
  审计 params_update / 加载失败禁存保护）。

## 目标

- 两端导航统一为「工作区 + 配置」两分区（admin 新增分区标题样式，沿用 dev 的节标题视觉）。
- admin 配置区 = 迁移来的 5 个表单页 + 保留的 JSON 参数页；dev 配置区 = 原 5 个表单页 +
  新增「JSON 编辑」页。
- 双视图单一数据源：表单控件 ⇄ JSON 文本实时双向同步；停止改动 1s 防抖自动落盘
  （admin → PUT params 新版本 + 审计；dev → 引擎 config.json）。
- dev JSON 页一键拷贝最终 JSON；拷贝结果可原样粘贴进 admin JSON 编辑器保存（schema 同构）。

## 非目标

- 不改 dev 工作区（任务/运行）与表单页的数据来源（仍为本地引擎配置）；dev 不连 card_server。
- 不改 card_server params API（putParams 乐观锁 / 审计 / NO_PARAMS 首配语义均不变）。
- 不改 admin 授权码 / 审计 / 账号管理 / 修改密码 四页行为。
- 不抽两端共享 Flutter package（字段表与控件代码按仓库惯例独立副本，同 logfile 先例）。
- 不做 JSON 语法高亮 / 折叠 / schema 提示等编辑器增强（维持 monospace 纯 TextField）。

## 功能需求

- **FR-1 admin 两分区导航**：侧栏按 dev 式节标题分「工作区」（授权码、审计、账号管理[root
  仅见]）与「配置」（拼接与重叠、裁剪、去重参数、颜色与文案、编码、核心参数 JSON）；
  「修改密码」保持分区外末尾独立项。窄屏(<900) 须保证全部导航项可达（交互形态由 design 定）。
- **FR-2 配置表单页迁移**：dev 的 5 个表单页连同声明式字段表（models.dart 的 configPages /
  FieldGroup / FieldDef / getPath）与控件族（param_field.dart）整体移植入 admin_client；
  数据源 = AdminState 内存 params payload Map；页面形态（页头 + 分组卡片 + 响应式字段网格）
  沿用 dev ConfigPageView。
- **FR-3 admin JSON 编辑器保留**：params_page 既有能力全保留（版本徽标、插入参考配置、
  乐观锁、审计、加载失败禁存保护），移入配置区作「核心参数」导航项；**移除「重新加载」按钮**。
- **FR-4 双视图单一数据源（admin）**：表单控件改动 → payload 实时更新 → JSON 编辑器文本自动
  重生成（2 空格 pretty）；JSON 编辑器输入解析成功且顶层为 object → payload 实时更新 → 表单
  控件同步；解析失败 → 不写回 payload，编辑器区显示语法错误提示。
- **FR-5 防抖自动保存（admin）**：停止改动 1s 自动 `putParams`（base = 当前版本）；成功 →
  版本徽标更新；CONFLICT → **自动重新加载最新版本接管**（覆盖内存 payload 与编辑器文本）+
  Toast「参数已被他人修改，已加载最新版本」；其他失败 → 错误条显示并以下一次防抖重试；
  每次成功保存照旧写审计（params_update）。保存 in-flight 期间不并发叠发 PUT，合并为一发。
- **FR-6 去按钮**：dev 表单页头移除「重置」「保存配置」；admin params 页移除「重新加载」。
  回滚配置的唯一途径 = 在 JSON/表单里手动改回或「插入参考配置」。
- **FR-7 dev JSON 编辑页**：配置区末尾新增「JSON 编辑」导航项；显示当前全量 config 的 pretty
  JSON 且可编辑；与表单页按 FR-4 同款双向同步（数据源 = AppState 内存 config）；页头提供
  「拷贝」按钮（Clipboard 写入全量 pretty JSON + Toast 确认）。
- **FR-8 防抖自动保存（dev）**：停止改动 1s 自动经引擎 PUT /api/config 落盘；校验失败
  （ConfigValidationException）→ 不落盘、页头/状态栏显示校验问题、下次改动再重试；状态栏
  「配置已修改(未保存)」指示改为自动保存状态（保存中 / 已保存 / 保存失败:原因）。
- **FR-9 拷贝粘贴闭环**：dev 拷贝出的 JSON 与 admin params payload schema 同构（均同
  kReferenceConfig）；粘贴进 admin JSON 编辑器须能解析成功并经防抖自动保存生效。
- **FR-10 权限**：admin 配置区（含表单页与核心参数页）可见性与现 params 页一致（root 与
  admin 均可见）；不新增权限点。
- **FR-11 版本同步**：dev 2.10.0→2.11.0、admin 1.1.0→1.2.0；按惯例三处同步
  （installer setup.iss MyAppVersion、pubspec version、前端 kAppVersion 常量）。

## 验收标准

- **AC-1** admin 侧栏见两分区标题；5 个表单页可渲染并改字段；改动后 JSON 页文本实时同步；
  停改 1s 后服务端产生新版本且审计多一条 params_update。
- **AC-2** admin JSON 页直接改（合法）→ 表单控件值同步；非法 JSON → 显示错误且不发起保存。
- **AC-3** admin 冲突场景：编辑期间另一会话改 params → 防抖保存 CONFLICT → 自动加载最新
  版本接管 + Toast，不残留旧编辑内容。
- **AC-4** dev 配置区见「JSON 编辑」项；表单改 → JSON 实时同步；JSON 改 → 表单同步；
  停改 1s 后本地 config.json 内容更新。
- **AC-5** dev JSON 页点「拷贝」→ 剪贴板 == 当前 config pretty JSON；粘贴进 admin JSON
  编辑器可解析并自动保存生效。
- **AC-6** 两端 UI 不再出现「重置 / 重新加载 / 保存配置」按钮；dev 状态栏显示自动保存状态。
- **AC-7** admin 窄窗(<900) 全部导航项可达（截图留证）。
- **AC-8** 既有测试全绿：两端 `flutter test`（引用旧导航/按钮的 finder 同步修正）；
  card_server `go test ./...` 不受影响。
- **AC-9** 全链重发：两端 flutter build + ISCC + 静默安装 + 启动验收（截图：admin 两分区
  侧栏与表单页、dev JSON 编辑页）。

## 约束

- **C-1** 表单字段一律出自移植的声明式字段表，不逐页手写控件。
- **C-2** 防抖窗口 = 1s；in-flight 不叠发并发 PUT（合并待发改动，保存完成后补一发）。
- **C-3** admin 自动保存仍走 putParams 乐观锁，冲突处理按 FR-5，不绕过版本线。
- **C-4** dev 自动保存仍走引擎 Validate；校验失败绝不落盘。
- **C-5** 不引入新依赖（Clipboard 用 flutter/services 内置）。
- **C-6** NO_PARAMS 首配态：admin 表单页以空 payload 起编（控件显字段默认值），首次自动保存
  建立版本 1（沿用服务端 attribute_not_exists 首配语义）。
