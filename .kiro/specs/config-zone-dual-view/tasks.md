# Tasks：配置区双视图与表单/JSON 同步（config-zone-dual-view）

对应：`requirements.md`（FR-1~11）+ `design.md`（§2 状态机 / §3 dev / §4 admin / §5 测试 / §7 发布）。
实现期一次只做一个任务，完成后勾选 + 汇报 + 等指令（除非用户说「全部执行」）。

## admin_client

- [x] **T1 基础三件复制**：新建 `lib/config_def.dart`（dev models.dart L1-195：getPath/setPath/
      asDouble/FieldKind/FieldDef/FieldGroup/ConfigPage/configPages，不含 runFields）、
      `lib/responsive.dart`（fieldColumns + CenteredContent）、`lib/widgets/param_field.dart`
      （控件族全文，import 改指 config_def/theme）。
      Demo：`flutter analyze` admin 无 error；三文件与 dev 源同语义。
- [ ] **T2 ParamsStore 状态机**：新建 `lib/params_store.dart`（design §2：data/lastOrigin/
      jsonError/savePhase/saveError/version/loadFailed/debounce/inFlight/pending；
      editFromForm/editFromJsonText/applyRemote/prettyJson/ensureLoaded/_save；
      persist=putParams(base=version)；CONFLICT→load+applyRemote+onToast；loadFailed 禁存；
      NO_PARAMS→version0+data={}）；`state.dart` AdminState 增 `final ParamsStore params`。
      Demo：fake api 单测路径可跑（用例在 T6 落）；analyze 干净。
- [ ] **T3 表单页投影**：新建 `lib/pages/config_form_page.dart`（页头标题/副标题+自动保存状态
      文本；分组卡片+响应式网格；buildFieldControl 接 store.data/editFromForm；
      initState ensureLoaded；加载中 spinner；无保存/重置按钮）。
      Demo：analyze 干净；页面构造仅需 (state, page)。
- [ ] **T4 JSON 页改造**：`params_page.dart` 改造为状态机投影（保留 kReferenceConfig/版本徽标/
      插入参考配置[改走 editFromJsonText]/错误条[jsonError+saveError]/禁存保护；移除「重新加载」
      「保存新版本」；编辑器 onChanged→editFromJsonText；监听重写规则[lastOrigin!=json 且文本
      不同才重写]；页头自动保存状态文本 saving/saved vN/failed）。
      Demo：analyze 干净；手测留 T12。
- [ ] **T5 导航重构**：`main.dart` 导航改字符串 id 分组：工作区(授权码/审计/账号管理[root]) +
      配置(拼接与重叠/裁剪/去重参数/颜色与文案/编码/JSON 编辑) + 末尾修改密码；复制 dev
      `_SectionLabel`；窄屏(<900) 弃 NavigationBar 改 AppBar+Drawer（分组列表同款）；
      AdminShell.initState 注册 `st.params.onToast → TopToast`。
      Demo：宽屏侧栏见两分区标题；窄窗 Drawer 可达全部项。
- [ ] **T6 admin 测试同步**：`admin_test.dart`：导航 finder『参数』→『JSON 编辑』；乐观锁用例
      重写为冲突接管（注入 409 → 断言自动 reload 接管+Toast 文案+编辑器文本=最新版）；新增
      表单⇄JSON 同步用例（表单改→JSON 文本同步；JSON 改合法→表单值同步；非法→错误条且
      putParams 未调用）；防抖断言（pump 1s 才发 putParams；连发只一发）。
      Demo：`flutter test` admin 全绿。

## dev_client

- [ ] **T7 AppState 状态机融入**：`app_state.dart` 增 lastOrigin/jsonError/savePhase/saveError +
      debounce/inFlight/pending；editConfig 走 editFromForm 语义；新增 setConfigJson(text)；
      saveConfig 并入 _save（putConfig；ConfigValidationException→failed 不落盘）；
      删除 dirty 与 reloadConfig（引用点同步：config_page/_StatusBar）。
      Demo：analyze 干净；既有 dev 测试除 T9 处理外不因签名报错。
- [ ] **T8 dev JSON 页+外壳**：新建 `lib/pages/json_page.dart`（页头『JSON 编辑』+拷贝按钮
      [Clipboard.setData(prettyJson)+Toast『已拷贝』]；错误行 jsonError/failed；monospace
      TextField minLines18 onChanged→setConfigJson；监听重写规则）；`app_shell.dart` navConfig
      加 NavItem('json','JSON 编辑',Icons.data_object)、状态栏 dirty 块改自动保存态
      （saving『自动保存…』/saved『已自动保存』/failed『● 保存失败:原因』）；`main.dart` switch
      增 'json'；`config_page.dart` 页头移除重置/保存配置按钮。
      Demo：analyze 干净；dev 启动见配置区第 6 项。
- [ ] **T9 dev 测试同步**：新增 `test/json_sync_test.dart`（表单 editConfig→JSON 控制器同步；
      setConfigJson 合法→config 更新/非法→jsonError 且 config 不变；拷贝按钮 mock Clipboard
      断言；pump 1s 断言 fake engine 收到 putConfig 且仅一发）；修既有引用 dirty/saveConfig/
      重置按钮 的用例（若有）。
      Demo：`flutter test` dev 全绿。

## 收尾

- [ ] **T10 提版**：dev 2.10.0→2.11.0（app_shell kAppVersion + installer/dev_client/setup.iss
      MyAppVersion + pubspec version）；admin 1.1.0→1.2.0（installer/admin_client/setup.iss +
      pubspec version）。
      Demo：三处/两处版本号一致。
- [ ] **T11 双端全绿**：`flutter analyze` + `flutter test` 双端；card_server `go test ./...`
      基线复跑（应零影响）。
      Demo：全绿输出留档。
- [ ] **T12 全链重发验收**：双端 `flutter build windows --release` → 组装 release →
      ISCC 双包 → 停旧实例静默安装 → 启动 → AC-1~7 实机抽验 + AC-9 截图（admin 两分区侧栏/
      表单页/JSON 页/窄窗 Drawer；dev JSON 页/状态栏自动保存态/拷贝粘贴闭环 AC-5）。
      Demo：截图入 `Documents\Claude\screenshots\fengshen-slicer\`。
- [ ] **T13 提交推送**：spec 三文档随代码提交（中文 commit message + Co-Authored-By 尾行），
      代理推送 origin main；工作区干净（card_server 记住登录 WIP 仍保留不提交）。
      Demo：`git status --short` 仅剩 card_server 三改一增。
