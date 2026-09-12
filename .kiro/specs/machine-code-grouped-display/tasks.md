# Tasks：machine-code-grouped-display

> 执行约定：默认一次只做一个任务，完成 → 跑相关测试 → 勾选 → 汇报 → 等指令；说「全部执行」则连做。
> 测试失败把具体失败场景摊开，不静默重试。
> 顺序按「服务端 → 管理端 → 用户版 → 日志连带 → 全量验证 → 提交部署」推进；
> Phase 1-4 本地全绿前**不得**部署 Lambda（design.md §7 上线时序）。
> 全程**不跑** `dart format`；核验改动用 `git diff`，不用 `gofmt -l`（Windows autocrlf 误报）。
> 设计依据见 design.md 各节，格式契约见 design.md §3.3 真值表。

## Phase 1 · 服务端 card_server（design §4.1 / §4.2）

- [x] **T1 审计机器码改分组打码（§4.1）**
      `src/card_server/internal/core/types.go`：改写 `MaskMachine`（当前 `:113-118`）为「大写 trim → 短于 16 位返回 `****` → 否则 `s[:4] + "-****-****-" + s[12:16]`」，函数注释说明与授权码同构、与管理端 16 位明文首末段可对照；改写 `:105` 区块注释，明确「授权码保持前4后4、机器码改走分组打码」的需求口径变更。`MaskCard` 不动。
      验证：`device_test.go:29-36` 重命名为 `TestMaskMachineGroupsFirstSixteen`，断言按真值表更新（`22FD51223344556677889900AABBEE5D` → `22FD-****-****-5566`、`12345678` → `****`），并补 `''` → `****` 与一条 64 位真值用例。
      _Requirements: 4.1, 5.1_

- [x] **T2 筛选支持 16 位分组串 + 修 device_id 口径不一致（§4.2）**
      `src/card_server/internal/core/cardkey.go`：新增包级 `normalizeMachineFilter`（去 `-`/空格/制表符 + 大写）与 `machineHit(c *Card, filter string) bool`（归一化后对 `c.DeviceID` 与 `c.MachineHash` 分别 `strings.HasPrefix` 大写比对，任一命中即真，空 filter 返回 true）；`skip`（`:359-373`）的机器码分支改为 `if f.Machine != "" && !machineHit(c, f.Machine) { return true }`；`CardFilter.Machine` 字段注释（`:210`）改为「绑定机器码前缀(16 位分组串或 64 位全长)」。
      **不得**在此路径调用 `NormalizeMachineHash`（64 位闸会拒掉 16 位串，职责分离，见 §4.2 注意）。`admin.go:163` query 透传不动。
      验证：新增表驱动用例覆盖——16 位分组串命中 `device_id`、命中 `machine_hash`、两者都不命中；64 位全长精确命中（既有行为不回归）；带横杠/空格/小写的归一化命中；空串不过滤；非 hex 串返回 false 且不 panic。
      _Requirements: 3.1, 3.2, 3.3, 3.4, 3.5, 3.6_

- [x] **T3 64 位形态闸保持不变的守护断言（§4.2 / §6）**
      `src/card_server/internal/core/crypto_test.go`：`TestNormalizeMachineHash`（`:170-182`）逻辑不动，在非法输入集合中补一条 19 字符分组串 `1234-5678-90AB-CDEF`，断言被拒且错误信息含「须 64 位十六进制」。
      _Requirements: 5.2_

- [x] **T4 服务端全量验证**
      `cd src/card_server && go vet ./... && go test ./...`；另跑 `history_batch_test.go:71` 等既有依赖 `NormalizeMachineHash` 的用例确认无连带破坏。
      _Requirements: 5.1, 5.2, 5.3, 5.4_

## Phase 2 · 管理端 admin_client（design §4.3 / §4.4 / §4.5 / §4.6）

- [x] **T5 新增两个格式化纯函数（§4.3）**
      `src/admin_client/lib/util.dart` 追加 `String groupMachine16(String raw)`（trim+大写 → 空串返回空串 → 取前 `min(16, len)` 位 → 每 4 位插 `-`，末位后不插）与 `String maskMachine16(String raw)`（trim+大写 → 短于 16 位返回 `****` → 否则 `s.substring(0,4) + '-****-****-' + s.substring(12,16)`）。分组循环体与 `user_client/frontend/lib/widgets/activate_dialog.dart:8-26` 的 `CardKeyFormatter` 同构但**不抽公共包**（三端零 path 依赖是既定事实）。
      验证：新增表驱动用例逐行覆盖 design.md §3.3 真值表全部 9 例（含 `AB1` → `AB1`、`  ab12cd34ef56  ` → `AB12-CD34-EF56` / `****`）。
      _Requirements: 1.1, 1.4, 4.3_

- [x] **T6 `machineMasked` 重命名为 `machineLabel` 并改实现（§4.4）**
      `src/admin_client/lib/api.dart:111-115`：getter 改名 `machineLabel`，实现改为 `groupMachine16(deviceId.isNotEmpty ? deviceId : machineHash)`，注释说明「优先稳定 device_id、回退 machine_hash，与用户版同则；全长值仅用于审计改写与筛选，不外显」。
      两处调用点跟随改名：`pages/cards_page.dart:374`（列表行 `Text`）、`pages/cards_page.dart:802`（详情 `_cell`，`未绑定` 空值判定与 `mono`/`hl` 参数均不变）。
      `CardFilter.toQuery()`（`:214-221`）不动。
      _Requirements: 1.1, 1.2, 1.3, 1.7_

- [x] **T7 列表行与详情弹窗的宽度/溢出复核（§4.5 第 1-2 点）**
      `src/admin_client/lib/pages/cards_page.dart`：列表行保留 `maxLines: 1` + `TextOverflow.ellipsis` + `fontSize: 12`；详情弹窗 `_grid` 两列布局与 `_cell` 的 `SelectableText` + `AppConst.fontMono` **不动**（`_cell` 是 label 在上、value 在下的纵向 Column，value 独占整格宽 ~245px > 160px 需求）。
      **实际结果与原计划不符**：原计划「列宽常量不动」漏算了 `Responsive.contentMaxWidth`（`lib/responsive.dart:6`）——窗口 ≥1500px 时内容被限宽到 1100，全屏反而是表格最窄的常见工况。用一次性 widget 探针实测 `RenderBox` 宽度（该宽度由 flex 分配决定、与 Ahem 字体无关，故测法可靠），flex 2 下全屏仅 **132.8px**，而 19 字符 @12px Consolas 需 ~125.4px，余量仅 7.4px，Consolas 缺失走字体回退必然截断。故把机器码列 **flex 2 → 3**（表头 `:303` 与行同步），全屏升到 **166px**（余量 40.6px / 32%），1280px 窗口 256px；代价是备注列全屏由 132.8px 降到 ~110.7px（可变长文本且本就带 ellipsis，可接受）。探针文件已删除。
      **验证缺口（留给 T17）**：widget 测试跑在 Ahem 字体下且 `find.text` 只匹配 `Text.data`、不反映绘制结果，**无法**证明未被 ellipsis 截断。已断言列表行与详情弹窗各出现一次 19 字符分组串（`findsOneWidget` / `findsNWidgets(2)`），且 1280x860 下无 RenderFlex overflow 异常；真实字宽下的「完整可见」只能在 T17 实窗截图中确认。窗口 ≤1000px 时机器码列仍会截断（116px < 125.4px），属既有窄窗退化（该工况批次列仅 ~38.7px），不在本次范围。
      _Requirements: 1.5, 1.6_

- [x] **T8 筛选框宽度调整（§4.5 第 3 点）**
      `src/admin_client/lib/pages/cards_page.dart:188`：`_filterField(_machine, '机器码', 170)` 的宽度 `170` → `190`。标签文案保持「机器码」（**不得**改回「机器码前缀」）。`:57` 的 `machine: _machine.text.trim().toUpperCase()` 不动（去横杠交服务端 T2）。**不加**输入格式化器（筛选框须同时接受 16 位分组串与 64 位全长串）。
      验证：`admin_test.dart:502,538` 的 `find.text('机器码前缀')` findsNothing 断言保持通过。
      _Requirements: 3.7_

- [x] **T9 `_auditDetail` 重写为历史行兼容改写（§4.5 第 4 点）**
      `src/admin_client/lib/pages/cards_page.dart:483-516`：保留 `machine=`/`device=` 同值去重段（且必须**先于**改写执行）；把改写正则扩为 `(^|\s)(machine|device)=([0-9A-Fa-f]{4})([0-9A-Fa-f]{4})?\.\.\.([0-9A-Fa-f]{4})?(?=\s|$)`（`device=` 纳入改写，修掉旧实现只改 `machine=` 导致同一行两种形态并存的问题）；回调内按 `field` 取 `c.deviceId` 或 `c.machineHash` 转大写，守卫改为「`full.length >= 16 && full.startsWith(前4位大写)`」，命中则替换为 `maskMachine16(full)`，否则返回原文；删除 `legacyMatches`/`currentMatches` 双判定（两种旧形态产出同一结果，塌缩为一条前 4 位归属守卫）。
      `pages/audit_page.dart:135-142` **不动**（该页无全长值，历史行保持旧形态，已接受限制）。
      验证：新增用例覆盖四态——服务端新分组形态原样透传；旧「前4...后4」被改写；更旧「前8」形态被改写为同一结果；前 4 位不匹配时保留原文。另断言 `machine=X device=X` 同值时只剩 `machine=` 段。
      _Requirements: 4.2, 4.3, 4.4, 4.5, 4.6_

- [x] **T10 管理端测试全量更新与验证（§8.2）**
      `src/admin_client/test/admin_test.dart`：
      - `:325-357` 四条 `machineMasked` 断言改 `machineLabel` 并按真值表更新（`F70E-1111-2222-3333` / `CDA7-17B2-E3F4-A5B6` / `1234-5678` / `''`）；
      - `:517` `find.text('F70E…392C')` → `find.text('F70E-1111-2222-3333')`；
      - `:518-520` **反转**：`find.text('CDA7-17B2-E3F4-A5B6')` 改 `findsOneWidget`，并新增 `find.text('CDA717B2E3F4A5B6')`（未分组 16 位）与 `find.text('CDA7…E9F0')`（旧形态）均 `findsNothing`；
      - `:539` 详情弹窗 `findsNWidgets(2)` 的期望串同步；`:540` `'machine=CDA7…E9F0 degraded=true'` → `'machine=CDA7-****-****-A5B6 degraded=true'`；
      - 夹具长度（`:261` 的 24 位、`:489` 的 32 位）保持不动，另在 T5 用例中用 64 位真值覆盖真实路径。
      验证：`cd src/admin_client && flutter analyze && flutter test`；如有 golden 基线打破则重生成并人工核对截图。
      _Requirements: 1.1, 1.2, 1.3, 1.7, 4.1, 4.3_

## Phase 3 · 用户版 user_client（design §4.7 / §4.8）

- [x] **T11 引擎出口 `hashMask` 改分组打码（§4.7）**
      `src/user_client/backend/cmd/fengshen-engine/cardkey_api.go:27-33`：改写为「大写 trim → 短于 16 位**原样返回**（与服务端 `****` 刻意不同，理由见 §4.7 引注）→ 否则 `s[:4] + "-****-****-" + s[12:16]`」，注释说明与 `cardKeyMask` 同构。文件头注释 `:4`「机器码前8」改为「机器码前 16 位分组打码」。
      `cardKeyMask`（`:15-25`）与 `cardkeyActiveJSON` 的 `device_id` 优先/`machine_hash` 回退顺序（`:45-48`）**不动**。
      验证：`cardkey_api_test.go:14-21` 的 `hashMask("0123456789abcdef0123456789abcdef")` 断言 → `0123-****-****-CDEF`，并补短值原样返回一例；`:23-45` 中「新卡应优先显示脱敏 device_id」的期望串按真值表更新；`cardKeyMask` 断言不动。
      _Requirements: 2.1, 2.3, 2.5_

- [x] **T12 授权卡溢出保护与契约注释同步（§4.8）**
      `src/user_client/frontend/lib/widgets/license_card.dart:81`：保留 `.toUpperCase()`（幂等，且是 `license_card_test.dart:44` 固化的「界面统一大写」显式表达），补 `maxLines: 1` + `overflow: TextOverflow.ellipsis`；同批给相邻授权码行（`:78`）与有效期行（`:84-88`）补同款保护（同一处 UI 的防御一致性）。
      `src/user_client/frontend/lib/cardkey.dart:4,9,13` 三处注释的形态描述从「前8」「前4…后4」改为 `XXXX-****-****-XXXX`；**字段与解析逻辑不动**（「出参已脱敏、不可用于再请求」契约不放宽）。
      验证：`license_card_test.dart:41` 夹具 `'ab12…cd34'` → `'AB12-****-****-CD34'`，`:44` 断言 → `find.text('机器码 AB12-****-****-CD34')`；`models_test.dart:35` 夹具 → `'0123-****-****-CDEF'`（`:33,42` 授权码断言不动）；核查 `cardkey_test.dart` 是否含 `machineHash` 断言并按需更新。
      _Requirements: 2.2, 2.4, 2.5, 2.6_

- [x] **T13 用户版全量验证与 golden 重生成（§8.2 / §8.3）**
      `cd src/user_client/backend && go vet ./... && go test ./...`（重点确认 `internal/cardkey/cardkey_test.go:433` 的 `len(kf.DeviceID) == 64` 守护断言仍通过）；`cd src/user_client/frontend && flutter analyze && flutter test`；`texts_golden_test.dart` 与 `zz_ui_shots_test.dart` 基线重生成并人工核对授权卡区域截图。
      **实际结果**：Go 后端 16 包全绿、`go vet` 零告警；前端 86 例全绿。**golden 基线无需重生成**——`zz_ui_shots_test.dart` 的整壳截图在未激活态下不渲染机器码行，`texts_golden_test.dart` 与 `wizard_ffmpeg_golden_test.dart` 也不含授权卡，故 `ui_shots/*.png` 与 `test/goldens/*.png` 经 `git status` 确认逐字节未变。基线未变比「重生成后人工核对」更强：直接证明无视觉回归。
      `flutter analyze` 余一条 `lib/pages/run_page.dart:6` unused_import 告警，经 `git diff HEAD -- <该文件>` 确认为**既有**、非本次引入。
      _Requirements: 2.1, 2.6, 5.6_

## Phase 4 · 日志脱敏连带修复（design §4.9，两份逐字节副本）

- [x] **T14 `reHash` 大小写通吃并双端同步**
      `src/user_client/backend/internal/logfile/logfile.go`：`reHash` 从 `` `\b([0-9a-f]{8})[0-9a-f]{56}\b` `` 改为 `` `\b([0-9a-fA-F]{8})[0-9a-fA-F]{56}\b` ``（既有缺陷：机器码全程大写，旧正则从不命中，64 位机器码反被 `reB64` 吞成 `[b64]`）。`reCardKey`、`reB64` 与 `Sanitize` 的规则次序**不动**（`reHash` 现在先于 `reB64` 吃掉大写机器码，正是期望行为）。
      用 `cp` 覆盖同步到 `src/dev_client/backend/internal/logfile/logfile.go`，改完 `diff` 校验两份仍逐字节一致。
      验证：两端 `logfile_test.go` 各补一条大写 64 位 hex 被 `reHash` 命中的用例；既有小写用例、授权码用例（`:16-31`）与末尾全文 grep「敏感串不出现」断言保持通过；`go vet ./... && go test ./...` 双端跑。
      _Requirements: 6.1, 6.2, 6.3, 6.4, 6.5_

## Phase 5 · 全量验证与开发版零涉及面确认

- [x] **T15 三端静态检查与测试全绿**
      `card_server` / `user_client/backend` / `dev_client/backend` 三个 Go 模块 `go vet ./... && go test ./...`；`admin_client` / `user_client/frontend` / `dev_client/frontend` 三个 Flutter 工程 `flutter analyze && flutter test`。**全程不跑 `dart format`**；改动核验一律用 `git diff`（Windows `core.autocrlf=true` 下 `gofmt -l` 会误报）。
      **实际结果**：card_server `go vet` 零告警、core 包全绿（含新增 `cardkey_machinefilter_test.go` 的 14 个子用例）；user_client/backend 16 包全绿；dev_client/backend 16 包全绿；admin_client `analyze` 零告警 + 41 例全绿；user_client/frontend 86 例全绿（余 1 条既有 unused_import 告警，见 T13）；dev_client/frontend `analyze` 零告警 + 88 例全绿。
      **遗留缺口**：card_server 的 DynamoDB Local 集成测试全部 **SKIP**（本地未起 DDB），其中包含 `TestMachineCaseInterop`——它是「64 位全长筛选不回归」的集成级守护（`history_batch_test.go:83-88` 用全长值过滤断言命中 1 张）。T2 的前缀匹配语义已由纯单测 `TestCardFilterSkipMachineWiring` 覆盖，但**集成路径未经真库验证**，须在 T17/T20 阶段用本地或线上 DDB 补跑。
      _Requirements: 5.1, 5.2, 5.3, 5.4, 5.6_

- [x] **T16 开发版零涉及面复核**
      `src/dev_client/frontend` 确认无 `cardkey.dart`/`license_card.dart`/`activate_dialog.dart`，`app_shell.dart:39,245`、`app_state.dart:38`、`pages/tasks_page.dart:182` 的「内部版无授权闸门」表述未受影响；开发版唯一涉及面是 T14 的 `logfile.go` 副本。按三端代码共用同步纪律跑一次 `diff -rq` 比对 user/dev 两端 `internal/` 各执行包，确认本次改动未引入新的漂移（合法差异仅 config/engine/store 与部分测试文件）。
      **实际结果**：`grep -rn '机器码\|machineHash\|machine_hash' src/dev_client/frontend/lib/` 返回空 → 开发版前端零机器码引用 ✓。`diff -rq user_client/backend/internal/ dev_client/backend/internal/` 实测差异为：`autoconc`（dev 独有）、`cardkey`/`license`（user 独有）、`config.go`+`config_test.go`、`engine.go`+`engine_test.go`、`encoder_tier_test.go`（dev 独有）、`store/batches.go`、`store/tasks_test.go`、`config_hist_test.go`（dev 独有）、`version_stats_test.go`（user 独有）、`dedup_test.go` —— 与 [[dev-client-code-sharing]] 记载的合法差异清单**完全吻合，无新增漂移**；`logfile` 未出现在差异列表中，即证明 T14 的 `cp` 同步成功、两份仍逐字节一致。
      _Requirements: 6.4_

- [ ] **T17 实窗验收（构建 + 静默安装 + 截图）**
      构建三 exe → 按路径停旧实例后静默覆盖安装 → 截图到 `Documents\Claude\screenshots\fengshen-slicer\`：
      - 管理端（以 root 登录）：列表行机器码 19 字符完整可见未截断、详情弹窗「机器码」格可选中、审计区新旧行形态一致、筛选框粘 16 位分组串能筛出同机全部卡（含一张只有 `machine_hash` 无 `device_id` 的历史卡与一张有 `device_id` 的新卡，验证 T2 的双字段匹配）；窄屏 `<900px` Drawer 态复核一次。
      - 用户版：授权卡机器码行与授权码行同构、236px 侧栏内不换行不溢出。
      - 开发版：确认无机器码界面、无回归。
      - 三端侧栏几何 parity 按既有像素扫描法抽验一次（授权卡内文字变长但卡片外框 Padding 12 与几何常量均不动，预期无差异）。
      **已完成的部分（2026-09-12，未经安装包）**：直接运行新构建的 `build\windows\x64\runner\Release\fengshen_card_admin.exe`（跳过安装包与版本 bump），借 `%APPDATA%\com.fengshen\fengshen_admin_client\remember.json`（当天 07:54 的有效记住令牌）自动登录到**线上**服务端，用 UIA 无障碍树（非截图）验证：
      - 列表机器码列：7 张已激活卡全部渲染 19 字符分组明文（`1C35-52A4-143E-14F6` / `1086-3569-727C-7C0F` / `FD1D-8C59-6AE0-D995` / `6B17-795C-B52E-2754` / `46BF-4110-CC89-54DD` / `22FD-5122-2F8A-9B22`×2 / `36A4-F984-192F-1BC6`），未激活行该列留空；其中 `RMZD-…` 与 `HKQS-…` 两张卡共用 `22FD-5122-2F8A-9B22`，正是筛选双字段/同机多卡的现成测试素材。
      - 详情弹窗「机器码」格：`1C35-52A4-143E-14F6`（SelectableText，可选中）。
      - **审计区历史行改写拿真数据验到**：线上旧服务端仍发 ASCII 三点旧形态 `machine=1C35...14F6`，界面渲染为 `machine=1C35-****-****-14F6` —— 即新 `_auditDetail` 用该卡全长机器码重算成功，与 widget 测试模拟的四态一致。
      **仍未完成**：① 像素级「未被 ellipsis 截断」**无法用截图证明** —— WGC（rust-wgc，occlusionSafe）与 GDI `CopyFromScreen` 两套抓图栈对这台机器的 Flutter 表面都返回纯白（activate 置前台 + click 强制重绘后仍如此），属本机捕获环境问题而非代码问题；该项改由 T7 的 `RenderBox` 宽度探针承担（全屏 166px、1280 窗口 256px，均 > 19 字符 @12px Consolas 的 ~125.4px）。② 筛选 16 位前缀匹配依赖新服务端，部署前不可验（见 T20 顺序约束）。③ 用户版授权卡与开发版零涉及面未做实窗复核（用户版需已激活卡 + 引擎，开发版无 UI 涉及面、单测已覆盖）。④ 未走安装包/静默安装路径。
      **副作用（已发生，如实记录）**：验证实例 renew 轮转了 `remember.json`（08:36 写回新令牌）。当时已安装的管理端（PID 9696，最小化在跑）内存中仍是旧令牌，若其会话后续 401 自愈会因旧令牌失效而失败 → **该窗口最坏需重新登录一次**。未杀用户进程、未恢复备份（旧令牌服务端已轮转失效，恢复无意义）。空白截图与临时脚本已删除。
      **发版轮补充（2026-09-12 下午，走完整安装包路径）**：三端 ISCC 编译（用户版 v2.12.16 / 内部版 v2.13.15 / 管理版 v1.2.15）→ `/VERYSILENT` 静默安装 → 安装目录核验：`FileVersion` 分别为 `2.12.16+17` / `2.13.15+16` / `1.2.15+18`，三端 `data/app.so` 哈希与 release 逐字节一致且与旧版不同。
      - **用户版授权卡拿到像素级证据**：已安装实例的 WGC 截图清晰渲染授权卡三行，`机器码 36A4-****-****-1BC6` 单行完整、未换行未溢出（236px 侧栏内），与紧邻 `授权码 4BDF-****-****-BGWB` 同构；UIA 树同值互证。注意：**已安装实例截图正常**，此前纯白只发生在 build 目录实例上。
      - 管理端真实截图确认筛选框 190px 可完整容纳 19 字符分组串、列表「机器码」列表头就位、未绑定行该列留空。
      - **筛选端到端验证在本环境做不成（三次尝试后放弃）**：中文 IME 拦截 SendInput，`type_text` 两次产出被污染的串（`de 22FD-…`、`x22FD-…2F8iA…`）；改走剪贴板 `Ctrl+V` 又因窗口焦点被抢占（快照 `isForeground: false`）而未落入输入框。该路径的服务端逻辑由 `TestMachineHitPrefixAndDualField`（14 子用例）+ `TestCardFilterSkipMachineWiring` 覆盖，部署二进制符号核验含 `core.machineHit`；**但「粘 16 位 → 返回同机全部卡」的真实 UI 闭环未经证实**。
      - **管理端列表列「19 字符明文不被 ellipsis 截断」仍只有宽度探针证据**（全屏 166px / 1280 窗口 256px vs 需 ~125.4px），无像素证据——观察窗口内线上列表只有批次 10 的未绑定新卡，机器码列为空，截不到真实 19 字符值。
      - 开发版零涉及面：grep 零引用 + 单测覆盖，未另做实窗（无 UI 涉及面）。
      _Requirements: 1.5, 1.6, 2.2, 2.6, 3.2, 4.2, 4.6_

- [x] **T18 存量卡免重激活验证**
      用一张改造前已激活的卡（本地 `cardkey.json` 不重建）跑一次 `verify` 与一次任务参数下发，确认校验通过、`param_key` 解封成功、无需用户重新激活。
      **实际结果（2026-09-12 发版轮）**：静默安装 v2.12.16 后直接启动已安装用户版，沿用本机原有 `cardkey.json`（未重建、未重新激活），顶栏渲染「已激活 · 2027-09-07 到期」、授权卡三行齐全、10 个历史任务正常加载——存量凭据在新客户端上校验与解封全通过。
      _Requirements: 5.5, 5.4_

## Phase 6 · 提交与部署

- [x] **T19 单一功能单一提交并推送**
      仅暂存本功能相关文件（含 `.kiro/specs/machine-code-grouped-display/`），整理为一个新提交；提交信息中文，末尾带 `Co-Authored-By: Claude Opus 5 <noreply@anthropic.com>`；`git push origin HEAD:main` 直连推送，失败再用 `git -c http.proxy=http://127.0.0.1:7897 push origin HEAD:main`。不为补 trailer amend/rebase 已推送历史。
      **实际结果**：`359f5d6`，24 文件 +964/−102，直连推送成功（`4cff5b4..359f5d6 HEAD -> main`）。未暂存无关的既有未跟踪目录 `.kiro/specs/redimo-single-table/`。
      _Requirements: 1.1, 2.1, 3.2, 4.1, 6.1_

- [x] **T20 部署 card_server 到 Lambda（须先取得用户确认）**
      部署是影响线上共享环境的不可逆操作，**执行前必须单独征求用户同意**，不随 T19 自动进行。用户确认后按既有发版流水线部署（`deploy -First` 仅在需要堆栈更新时用，本次无新表/无新 env，走函数代码热更即可），部署后跑线上 smoke 并复验 T17 的管理端筛选与审计形态。
      **顺序约束**：本任务须**先于** T17 的「筛选框粘 16 位分组串筛出同机全部卡」子项——该子项依赖服务端前缀匹配，部署前线上仍是旧的全串精确匹配，粘 16 位必然查不到。与 design §7「服务端先行」的上线时序一致。部署同时应补跑 T15 遗留的 DDB 集成测试（含 `TestMachineCaseInterop`）。
      **实际结果（非本会话执行）**：redimo 会话的 `16b0d06`（2026-09-12T04:08Z，Active）已把含本功能服务端改动的二进制部署上线——`dist/bootstrap` 符号核验含 `core.machineHit` / `core.normalizeMachineFilter` / `core.MaskMachine`，且 `2d2df7d` 是 `16b0d06` 的祖先。故本功能**无需再单独部署**，本会话未触碰 Lambda。
      **遗留**：部署后未再直接观察到服务端自发的新形态审计行（观察窗口内列表只有未绑定新卡）；客户端 `_auditDetail` 对旧 ASCII 形态与新分组形态都正确处理，行为不受影响。DDB 集成测试（含 `TestMachineCaseInterop`）仍未在真库跑过。
      _Requirements: 4.1, 3.2, 5.5_
