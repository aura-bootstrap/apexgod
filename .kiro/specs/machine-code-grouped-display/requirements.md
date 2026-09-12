# Requirements：机器码展示统一为授权码同构的 16 位分组格式（machine-code-grouped-display）

## 背景

机器码当前在三端的展示形态与授权码割裂：

| 项 | 现状（已核验） |
|---|---|
| 机器码全长 | **64 字符大写 hex**（`0-9A-F`，无分隔符）。两个来源：`machine_hash`（MAC+磁盘序列号 SHA256，`src/user_client/backend/internal/cardkey/machine.go:40-52`）与 `device_id`（Ed25519 公钥 SHA256，`identity.go:33-36`） |
| 授权码全长 | **19 字符 `XXXX-XXXX-XXXX-XXXX`**（16 个 Crockford base32 符号 + 3 横杠，`src/card_server/internal/core/crypto.go:20-45`） |
| 管理端机器码展示 | `前4…后4`（U+2026 单字符省略号），`src/admin_client/lib/api.dart:111-115` |
| 用户版机器码展示 | `前4…后4`，在 Go 引擎出口就已打码，`src/user_client/backend/cmd/fengshen-engine/cardkey_api.go:27-33` |
| 服务端审计机器码 | `前4...后4`（ASCII 三点），`src/card_server/internal/core/types.go:113-118` |
| 用户版授权码展示 | `ABCD-****-****-NPQR`，`cardkey_api.go:15-25` ← **本次要对齐的目标样式** |
| 开发版 | **无任何授权/机器码界面**（`src/dev_client/frontend/lib/app_shell.dart:39`「内部版:无授权卡片/激活徽标」，无 `cardkey.dart`/`license_card.dart`/`activate_dialog.dart`） |

关键字符集事实：Crockford base32 字母表 `0123456789ABCDEFGHJKMNPQRSTVWXYZ` **完整包含** hex 字母表 `0-9A-F`。因此 64 位大写 hex 机器码的前 16 位做四位分组后，与授权码在视觉上完全同构，无需任何字符映射或转码。

**已定基调（用户拍板）**：取实际机器码的**前 16 位**，管理端卡页面用 **16 位分组明文**，用户界面用**与授权码一致的打码模式**；底层逻辑、协议、存储**仍用全长 64 位机器码**。连带范围一并改：管理端「机器码」筛选框支持粘 16 位分组串（服务端按前缀匹配），服务端审计 `machine=`/`device=` 改为分组打码形态 —— 此项需要改 `card_server` 并**重新部署 Lambda**。

## 目标

- 机器码在管理端与用户版的可见形态统一为 `XXXX-XXXX-XXXX-XXXX` 四段分组，与授权码同构。
- 管理端卡管理页（列表行 + 详情弹窗）显示**前 16 位分组明文**；用户版授权卡显示**分组打码**（首末段明文、中间两段 `****`）。
- 管理员从界面上看到的 16 位机器码可直接粘进筛选框，筛出同一台机器绑定的全部授权码。
- 审计明细里的机器码与卡页面同构，首段/末段可与卡页面的 16 位明文逐字对照。
- 协议、存储、密码学绑定的机器码**逐字节不变**：仍是全长 64 位大写 hex。

## 非目标

- **不改机器码生成算法**：`MachineID()` / `deviceID()` / `hardware.go` 指纹三处 SHA256 全部原样。
- **不改服务端形态闸**：`NormalizeMachineHash`（`crypto.go:243-257`，强制 64 位 hex）与 `normalizeHexSHA256`（`device.go:67-76`）保持严格 64 位校验。**任何分组/打码形态都不得回流到 `machine_hash`、`device_id` 字段或信封 `Auth`。**
- **不改密码学绑定输入**：`ReactivateProof`（`unpack.go:66-68`）、`WrapAAD`/`ParamAAD`（`machine.go:85`）、`DeviceTranscript`/`DeviceMigrationTranscript`（`device.go:101-150`）全部继续代入全长机器码。
- **不改 DynamoDB 存储与下发**：`machine_hash`/`device_id` 仍全长入库、全长下发管理端（`cardkey.go:224-229` 投影不变）。
- **不做历史数据迁移**：已入库的审计行保持原文，靠展示层兼容改写。
- **不动授权码自身的展示与脱敏**：`MaskCard`（`types.go:106-111`，仅用于 `handler.go:196` 一行日志）、`NormalizeCardKey`、`CardKeyFormatter` 全部原样。
- **不动开发版前端**：已核验零机器码涉及面；开发版唯一同步点是 `logfile.go` 副本（见 FR-6）。
- **不改 `cksmoke` 的 `mask()`**（`src/user_client/backend/cmd/cksmoke/main.go:127-132`，前 5 位形态）：该工具脱敏的是授权码而非机器码，与本次口径无关，留作独立技术债。

---

## User Story 1 - 管理端卡页面显示 16 位分组明文机器码 (Priority: P1)

管理员在授权码列表与详情弹窗中看到的机器码，形态与授权码一致，可直接读、可选中复制，并与用户口述的打码机器码首末段对照。

### Acceptance Criteria

1. WHEN 管理端渲染一张 `device_id` 非空的授权码 THEN THE SYSTEM SHALL 取 `device_id` 转大写后的**前 16 个字符**，按每 4 位插入一个 `-` 输出 `XXXX-XXXX-XXXX-XXXX`（19 字符）。
2. WHEN 管理端渲染一张 `device_id` 为空但 `machine_hash` 非空的授权码 THEN THE SYSTEM SHALL 对 `machine_hash` 应用与 AC 1.1 完全相同的规则（回退优先级与现状一致）。
3. WHEN 授权码的 `device_id` 与 `machine_hash` 均为空（未绑定） THEN THE SYSTEM SHALL 在列表行显示空白，在详情弹窗「机器码」格显示「未绑定」。
4. IF 机器码原值长度不足 16 个字符 THEN THE SYSTEM SHALL 对实际长度做四位分组、末组允许不足 4 位，**不得补零、不得填充占位符**。
5. WHERE 机器码出现在列表行 THE SYSTEM SHALL 保持单行渲染并以 `TextOverflow.ellipsis` 截断，不得换行撑高行高或挤歪相邻列。
6. WHERE 机器码出现在详情弹窗「基本信息」网格 THE SYSTEM SHALL 继续使用 `SelectableText` + 等宽字体（`AppConst.fontMono`），使管理员可手动选中复制。
7. THE SYSTEM SHALL 不在管理端任何界面渲染全长 64 位机器码，也不渲染旧的 `前4…后4` 形态。

## User Story 2 - 用户版授权卡显示与授权码同构的打码机器码 (Priority: P1)

用户在自己的授权卡上看到的机器码，与紧邻的授权码行样式一致；报障时口述的字符可与管理员在卡页面看到的 16 位明文逐字对照。

### Acceptance Criteria

1. WHEN 用户版引擎在 `/api/cardkey/status` 与 `/api/cardkey/activate` 出参中渲染 `machine_hash` THEN THE SYSTEM SHALL 输出 `XXXX-****-****-XXXX` 形态：取优先值（`device_id` 非空取 `device_id`，否则取 `machine_hash`）转大写后的**第 1-4 位** + 字面量 `-****-****-` + **第 13-16 位**。
2. WHEN 用户版授权卡渲染机器码行 THEN THE SYSTEM SHALL 与同一张卡上的授权码行（`ABCD-****-****-NPQR`）呈现完全一致的分组与打码结构。
3. IF 机器码原值长度不足 16 个字符 THEN THE SYSTEM SHALL 输出 `****`（长度不足以支撑「首段+末段」语义时不猜测形态）。
4. WHEN 用户版处于未激活或查询失败状态 THEN THE SYSTEM SHALL 不渲染机器码行（与现状一致，不新增空态文案）。
5. THE SYSTEM SHALL 保证 `/api/cardkey/*` 出参中的机器码**不可反推全长**，且 Flutter 层收到的值仍为「已脱敏、不可用于再请求」（`src/user_client/frontend/lib/cardkey.dart:9,13` 契约不放宽）。
6. WHERE 授权卡在 236px 侧栏内渲染 THE SYSTEM SHALL 保证机器码行不换行、不溢出卡片边界（必要时以 `maxLines: 1` + `ellipsis` 保护）。

## User Story 3 - 管理端可用 16 位机器码筛选同机全部授权码 (Priority: P1)

界面上不再出现全长机器码后，「机器码」筛选框必须仍是一个可用功能：管理员从列表或详情复制 16 位分组串粘进去，即可筛出同一台机器绑定过的所有卡。

### Acceptance Criteria

1. WHEN 服务端收到 `GET /admin/cards?machine=<值>` THEN THE SYSTEM SHALL 先归一化该值：去空白、去所有 `-`、转大写，再参与匹配。
2. WHEN 归一化后的筛选值参与匹配 THEN THE SYSTEM SHALL 对每张卡的 `device_id` **与** `machine_hash` 分别做大写**前缀匹配**，任一命中即视为命中。
3. WHEN 筛选值为完整 64 位 hex THEN THE SYSTEM SHALL 的前缀匹配语义等价于全串精确匹配，**既有全长筛选行为不回归**。
4. WHEN 筛选值为空串 THEN THE SYSTEM SHALL 不施加机器码过滤（与现状一致）。
5. IF 筛选值含非 hex 字符或长度异常 THEN THE SYSTEM SHALL 返回空结果集，**不得**抛 `BAD_REQUEST`、不得返回 500。
6. THE SYSTEM SHALL 不因本故事修改 `CardFilter` 的其它筛选维度（`status`/`batch`/`key_prefix`/`from`/`to`）语义。
7. WHERE 管理端筛选输入框渲染 THE SYSTEM SHALL 保持标签文案为「机器码」（不得改回「机器码前缀」），并把输入框宽度调整到可完整容纳 19 字符分组串。

## User Story 4 - 审计明细的机器码与卡页面同构 (Priority: P2)

管理员在授权码详情弹窗的审计区、以及独立审计页看到的机器码，形态与卡页面一致，可直接对照。

### Acceptance Criteria

1. WHEN 服务端写入审计 Detail 中的 `machine=` 或 `device=` 字段 THEN THE SYSTEM SHALL 使用与 FR-2 AC 2.1 完全相同的分组打码规则（`XXXX-****-****-XXXX`），不再输出 ASCII 三点形态。
2. WHEN 管理端授权码详情弹窗渲染审计明细 THEN THE SYSTEM SHALL 原样显示服务端新形态，不做二次改写。
3. WHEN 管理端详情弹窗遇到**历史审计行**中残留的旧形态（`前4...后4` ASCII 三点，或更旧的 `前8` 形态） THEN THE SYSTEM SHALL 用该卡当前的全长机器码重算为新分组打码形态后显示，使新旧行视觉一致。
4. IF 历史审计行的旧形态前 4 位与该卡全长机器码的前 4 位不匹配 THEN THE SYSTEM SHALL 保留原文不改写（避免把不属于本卡的机器码错改成本卡的）。
5. WHEN 审计 Detail 中 `machine=` 与 `device=` 取值完全相同 THEN THE SYSTEM SHALL 沿用现有去重逻辑，只保留 `machine=` 段。
6. THE SYSTEM SHALL 在独立审计页（`src/admin_client/lib/pages/audit_page.dart`）原样显示服务端返回值；该页不持有全长机器码，故**历史行在此页保持旧形态**——此为已接受的兼容性限制，须在 design.md 中记录。

## User Story 5 - 底层协议与存储保持全长机器码 (Priority: P1)

本次是纯展示层改造。授权、绑定、换绑、迁移、解包全链路的机器码语义与字节必须零变化。

### Acceptance Criteria

1. THE SYSTEM SHALL 继续在 DynamoDB 卡行中以全长 64 位大写 hex 存储 `machine_hash` 与 `device_id`。
2. THE SYSTEM SHALL 继续在信封入口以 `NormalizeMachineHash` 强制校验 64 位 hex 形态；收到 16 位分组串时返回 `BAD_REQUEST`（**这是预期行为，不是缺陷**）。
3. THE SYSTEM SHALL 继续在 `activate` / `verify` / `migrate-device` 的绑定比对中代入全长值（`machine.go:54,57,64,153,160,167,347,350,362,365`）。
4. THE SYSTEM SHALL 继续以全长机器码参与 `ReactivateProof`、`WrapAAD`、`ParamAAD`、`DeviceTranscript`、`DeviceMigrationTranscript` 的计算。
5. WHEN 已激活的存量用户版客户端在改造后重新校验授权 THEN THE SYSTEM SHALL 保证校验通过，**不需要用户重新激活**。
6. THE SYSTEM SHALL 保证 `src/user_client/backend/internal/cardkey/cardkey_test.go:433` 的 `len(kf.DeviceID) != 64` 断言继续通过。

## User Story 6 - 本地日志脱敏覆盖大写机器码 (Priority: P2)

改造过程中核验出的既有缺口：日志脱敏正则只认小写 hex，而机器码全程大写，导致 64 位机器码从不被 hash 规则命中、反被 base64 规则吞成无语义的 `[b64]`。

### Acceptance Criteria

1. WHEN 本地日志落盘遇到 64 位**大写** hex 机器码 THEN THE SYSTEM SHALL 以 hash 脱敏规则命中并替换为「前 8 位 + 省略号」形态，而非 `[b64]`。
2. WHEN 本地日志落盘遇到 64 位**小写** hex 串 THEN THE SYSTEM SHALL 保持现有命中与替换结果不回归。
3. THE SYSTEM SHALL 对授权码分组串的脱敏（`$1-****-****-$2`）保持逐字节不变。
4. WHERE 该脱敏实现在用户版与开发版各有一份逐字节副本 THE SYSTEM SHALL 同步修改两份，并保持修改后两份仍逐字节一致（三端代码共用同步纪律）。
5. THE SYSTEM SHALL 保证脱敏后的日志文本中不出现任何完整的 64 位机器码或完整的 16 符号授权码。

---

## 验收总口径

- 三端 `flutter analyze` 与 `go vet` 零告警；`card_server`、`user_client/backend`、`dev_client/backend` 全部 Go 单测通过；`admin_client`、`user_client/frontend` widget 测试通过（含重新生成的 golden 基线）。
- 管理端 Windows 安装版实测：列表行、详情弹窗、审计区、筛选框四处形态一致，筛选粘 16 位可正确返回同机全部卡。
- 用户版 Windows 安装版实测：授权卡机器码行与授权码行同构，236px 侧栏内不溢出不换行。
- 开发版实测：确认无机器码界面、无回归。
- 存量已激活卡无需重新激活即可通过校验。
