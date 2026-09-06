# Design：配置区双视图与表单/JSON 同步（config-zone-dual-view）

对应需求：`.kiro/specs/config-zone-dual-view/requirements.md`（FR-1 ~ FR-11）。

## 1. 总览

两端各引入一个「配置存储状态机」（dev 融入既有 `AppState`，admin 新建 `ParamsStore`），
作为表单页与 JSON 页的**唯一数据源**；两个页面只是它的投影。自动保存、冲突接管、
JSON 文本重写规则全部收敛在状态机内，页面不各自实现同步逻辑。

```
表单页控件 onChanged ──> store.editFromForm(key, value) ─┐
                                                        ├─> data(唯一源) ─> notifyListeners
JSON 页 TextField onChanged ─> store.editFromJsonText(t) ─┘        │
远端加载/冲突接管 ────────────> store.applyRemote(map, version)     │
                                                                   v
                                    防抖 1s ─> _save() ─> dev: PUT /api/config
                                                    └─> admin: putParams(base=version)
```

## 2. 核心状态机（两端同构，各自实现）

状态字段：

- `Map<String,dynamic> data`：唯一数据源（dev = 引擎 config；admin = params payload）。
- `EditOrigin lastOrigin`：`form | json | remote`，标记最近一次 data 变更来源。
- `String jsonError`：JSON 解析失败提示（仅 json 来源产生；非空时**不写回 data、不触发保存**）。
- 保存相位：`idle | saving | saved | failed(原因)`；`String saveError`。
- admin 另含 `int version`、`bool loadFailed`（加载失败禁存保护，继承现 params_page 语义）。
- 私有：`Timer? _debounce`、`bool _inFlight`、`bool _pending`。

方法语义：

- `editFromForm(key, value)`：`setPath(data, key, value)`；`lastOrigin=form`；清 jsonError；`_touch()`。
- `editFromJsonText(text)`：`jsonDecode` 成功且顶层为 object → `data = m`（整体替换）、
  `lastOrigin=json`、清 jsonError、`_touch()`；失败 → 仅置 jsonError + notify（FR-4）。
- `applyRemote(map, {version})`：整体替换 data、`lastOrigin=remote`、**取消防抖与 pending**
  （远端态即已落盘态）、notify。用于首载与冲突接管。
- `prettyJson` getter：`JsonEncoder.withIndent('  ')`。
- `_touch()`：notify + 重置 1s 防抖 Timer → `_save()`。
- `_save()`：
  1. `loadFailed`（admin）→ 直接返回（禁存保护）。
  2. `_inFlight` → `_pending=true` 返回（C-2 不叠发）。
  3. `_inFlight=true`、相位=saving、notify；调 persist：
     - dev：`client.putConfig(data)`；捕 `ConfigValidationException` → 相位=failed(校验问题串)，
       不落盘（C-4）。
     - admin：`api.putParams(data, baseVersion: version)`；成功 → version=回传值、相位=saved；
       `e.conflict` → **冲突接管**：`await load()`（GET params）→ `applyRemote` →
       `onToast('参数已被他人修改，已加载最新版本')`（FR-5）；其他 ApiException →
       相位=failed(msg)。
  4. finally：`_inFlight=false`；若 `_pending` → 清位并再起 1s 防抖补一发；notify。

**JSON 编辑器文本重写规则**（防光标跳）：JSON 页监听 store；仅当
`lastOrigin != json` 且 `controller.text != store.prettyJson` 时重写 controller.text
（保留光标于文末）；`lastOrigin == json` 时绝不动 controller（用户正在打字）。
表单页无需特殊规则：控件族 `TextFieldWidget/SliderNumberField` 既有 `didUpdateWidget`
外部值同步逻辑已覆盖（`SliderNumberField` 有 `_editing` 守卫，拖拽中不被回冲）。

**null 容忍**（admin NO_PARAMS 首配 / payload 缺键，C-6）：`buildFieldControl` 各控件对
null 值天然容错（`asDouble??0`、`value?.toString()??''`、chips 空列表、bool false、
range 回落 sliderMin/Max、dropdown initialValue null），无需改控件族。

## 3. dev_client 改动

| 文件 | 改动 |
|---|---|
| `lib/app_state.dart` | 融入状态机：新增 `lastOrigin/jsonError/savePhase/saveError` + 防抖三件套；`editConfig` 改走 `editFromForm` 语义；新增 `setConfigJson(text)`；`saveConfig` 并入 `_save`（校验失败→failed 不落盘）；**删除 `dirty` 与 `reloadConfig`**（FR-6/FR-8） |
| `lib/pages/config_page.dart` | 页头移除「重置」「保存配置」按钮，仅留标题/副标题（ffmpeg 徽标保留） |
| `lib/pages/json_page.dart`（新） | 「JSON 编辑」页：页头标题+「拷贝」按钮（`Clipboard.setData(prettyJson)` + Toast「已拷贝」）；错误行（jsonError / failed 相位）；monospace TextField（minLines 18）onChanged → `setConfigJson`；监听按重写规则同步 |
| `lib/app_shell.dart` | `navConfig` 末尾加 `NavItem('json', 'JSON 编辑', Icons.data_object)`；状态栏 `dirty` 块改为自动保存状态：saving=『自动保存…』(dim)、saved=『已自动保存』(faint)、failed=『● 保存失败:原因』(danger) |
| `lib/main.dart` | page switch 增 `'json' => JsonPageView(state: state)` |
| 版本 | `kAppVersion` 2.10.0→2.11.0；`installer/dev_client/setup.iss` MyAppVersion；`pubspec.yaml` version |

注：运行页顶部 `runFields`（workers/versions_per_process）经 `editConfig` 上报，
随之纳入自动保存——与 FR-8「任一改动自动落盘」一致，属预期行为变更。

## 4. admin_client 改动

| 文件 | 改动 |
|---|---|
| `lib/config_def.dart`（新） | 自 dev `models.dart` L1-195 复制：getPath/setPath/asDouble/FieldKind/FieldDef/FieldGroup/ConfigPage/configPages（**不含** runFields 与任务模型） |
| `lib/responsive.dart`（新） | 复制 dev `responsive.dart`（fieldColumns + CenteredContent） |
| `lib/widgets/param_field.dart`（新） | 复制 dev 控件族全文，import 改指 `../config_def.dart`、`../theme.dart`（admin token 同名兼容：ink/dim/faint/primarySoft/primaryInk/border/surface/radiusCtrl 均存在） |
| `lib/params_store.dart`（新） | §2 状态机 admin 实现：persist=putParams、load=api.params（NO_PARAMS → version 0 + data={}）、loadFailed 禁存、冲突接管、`onToast` 回调字段 |
| `lib/state.dart` | `AdminState` 增 `final ParamsStore params`（构造时随 api 建立） |
| `lib/pages/config_form_page.dart`（新） | dev ConfigPageView 移植版：页头标题/副标题 + 自动保存状态文本（saving/saved vN/failed）；分组卡片 + 响应式网格；`buildFieldControl(def, value: getPath(store.data, key), onChanged: store.editFromForm)`；initState 调 `store.ensureLoaded()`；**无保存/重置按钮** |
| `lib/pages/params_page.dart` | 改造为状态机投影：保留 kReferenceConfig/版本徽标/插入参考配置（改为 `controller.text=pretty(ref)` 后走 `editFromJsonText`）/错误条/加载失败禁存；**移除「重新加载」「保存新版本」按钮**；编辑器 onChanged → `editFromJsonText`；监听按重写规则同步；页头加自动保存状态文本 |
| `lib/main.dart` | 导航分组：`_SectionLabel('工作区')`（授权码/审计/账号管理[root]）+ `_SectionLabel('配置')`（拼接与重叠/裁剪/去重参数/颜色与文案/编码/JSON 编辑）+ 末尾修改密码；`_SectionLabel` 自 dev app_shell 复制；**窄屏(<900) 弃 NavigationBar 改 AppBar+Drawer**（Drawer 内同款分组列表；body 不变）——10+ 项 NavigationBar 不可用，FR-1 可达性由 Drawer 保证 |
| `AdminShell.initState` | 注册 `st.params.onToast = (m) => TopToast.show(context, m)`（冲突接管提示通道） |
| 版本 | `installer/admin_client/setup.iss` MyAppVersion 1.1.0→1.2.0；`pubspec.yaml` version |

导航 id 用字符串（同 dev）替换现 `_nav` 索引，避免分组后索引越界逻辑复杂化；
`dests` 列表顺序 = 侧栏顺序，body 按 id switch。

## 5. 测试同步策略

- dev：`models_test/overflow_test/dedup_golden_test/zz_ui_shots_test` 引用 `configPages`
  不受影响（字段表未动）；新增 `json_sync_test.dart`：表单 editConfig → JSON 控制器文本
  同步；setConfigJson 合法 → 表单值同步、非法 → jsonError 且 data 不变；拷贝按钮经
  `TestDefaultBinaryMessenger` mock Clipboard 断言内容；防抖用 `FakeAsync`/`tester.pump(1s)`
  断言 fake engine 收到 putConfig。
- admin：`admin_test.dart` 乐观锁用例重写为冲突接管用例（注入 409 → 断言自动 reload 接管 +
  Toast 文案）；导航 finder `'参数'` → `'JSON 编辑'`；新增表单⇄JSON 同步用例（fake api）。
- card_server 零改动，`go test ./...` 基线不变。

## 6. 非功能与取舍

- **防抖 1s**：滑杆拖拽连发只合并为一发保存；审计/版本增量 = 编辑批次而非击键数。
- **冲突接管丢本地编辑**：FR-5 已定（用户确认），Toast 明示；不做三方合并（复杂度不值）。
- **不抽共享 package**：字段表/控件族双份副本，遵循仓库既有惯例（logfile/slider_thumb 先例）；
  漂移风险由「admin 副本源自 dev 同commit复制 + 双端测试」兜底。
- **JSON 重写规则**是光标体验的关键不变式：任何实现改动不得在 `lastOrigin==json` 时
  重写控制器文本。
- **窄屏 Drawer** 牺牲一步可达性换全部 nav 可达；宽屏侧栏不变。

## 7. 发布

双端 `flutter build windows --release` → 组装 release → ISCC → 静默安装 → 启动验收
（AC-9 截图：admin 两分区侧栏+表单页+JSON 页、dev JSON 页+状态栏自动保存态、窄窗 Drawer）。
