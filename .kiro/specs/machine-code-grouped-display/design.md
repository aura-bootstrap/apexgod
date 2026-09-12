# Design：machine-code-grouped-display

## 1. Overview

本次是**纯展示层**改造：机器码在协议、存储、密码学绑定中保持全长 64 位大写 hex 逐字节不变，只在「渲染给人看」和「写进审计/日志」两类边界上换成与授权码同构的四段分组形态。

核心洞察是字符集天然兼容：Crockford base32 字母表 `0123456789ABCDEFGHJKMNPQRSTVWXYZ` 完整包含 hex 的 `0-9A-F`，所以「取前 16 位 + 四位一分组」不需要任何转码或映射，产出的字符串与授权码在视觉上无法区分格式。

改造引入**两条**新的格式化规则，并在三处落地（沿用本仓库既有的「手工镜像」纪律，无共享包）：

| 规则 | 形态 | 落地位置 | 消费方 |
|---|---|---|---|
| `groupMachine16` | `XXXX-XXXX-XXXX-XXXX`（明文） | `src/admin_client/lib/util.dart`（Dart，新建） | 管理端列表行、详情弹窗 |
| `maskMachine16` | `XXXX-****-****-XXXX`（打码） | `src/card_server/internal/core/types.go`（Go，改写 `MaskMachine`）<br>`src/user_client/backend/cmd/fengshen-engine/cardkey_api.go`（Go，改写 `hashMask`） | 服务端审计 Detail、用户版授权卡 |

连带修复两处既有缺陷：管理端机器码筛选只比 `machine_hash` 而展示优先 `device_id`（口径不一致），以及日志脱敏正则只认小写 hex 而机器码全程大写（规则从不命中）。

## 2. 现状数据流与改造边界

```mermaid
flowchart TD
    subgraph GEN["生成（不变）"]
        A["MachineID()<br/>machine.go:40-52<br/>SHA256(MAC|磁盘序列号)"] --> H["64 位大写 hex"]
        B["deviceID(pubkey)<br/>identity.go:33-36<br/>SHA256(Ed25519 公钥)"] --> H
    end

    subgraph WIRE["协议 / 存储 / 密码学（不变，全长）"]
        H --> N["NormalizeMachineHash<br/>crypto.go:243-257<br/>强制 64 位 hex 闸"]
        N --> DB[("DynamoDB Card<br/>machine_hash / device_id<br/>全长入库")]
        H --> P["ReactivateProof / WrapAAD / ParamAAD<br/>DeviceTranscript / MigrationProof<br/>全长代入"]
    end

    DB -->|"/admin/cards 投影<br/>cardListAttrs 全长下发"| AD

    subgraph ADMIN["管理端 admin_client"]
        AD["machineLabel<br/>api.dart:111-115（改写）"] -->|"groupMachine16<br/>前 16 位明文"| A1["列表行 cards_page.dart:374"]
        AD --> A2["详情弹窗 _cell cards_page.dart:802"]
        AD -->|"筛选值原样上行<br/>（不归一化，服务端处理）"| F["CardFilter.toQuery<br/>api.dart:218"]
    end

    DB -->|"/api/cardkey/status<br/>本地引擎出口"| UE
    subgraph USER["用户版 user_client"]
        UE["hashMask<br/>cardkey_api.go:27-33（改写）"] -->|"maskMachine16<br/>前 16 位打码"| U1["LicenseCard<br/>license_card.dart:81"]
    end

    DB --> AU["审计 Detail<br/>machine.go:226,247,280"]
    AU -->|"MaskMachine（改写）<br/>分组打码"| AU1["详情弹窗审计区<br/>（新行原样显示 / 旧行改写）"]
    AU --> AU2["独立审计页<br/>audit_page.dart:135-142<br/>原样显示"]

    F -->|"machine=<16 位分组串>"| SK["CardFilter.skip<br/>cardkey.go:359-373（改写）<br/>去横杠+大写+前缀匹配<br/>device_id 与 machine_hash 双比"]
    SK --> DB

    style AD fill:#e8f0fe
    style UE fill:#e8f0fe
    style AU fill:#e8f0fe
    style SK fill:#e8f0fe
    style N fill:#fce8e6
    style DB fill:#fce8e6
    style P fill:#fce8e6
```

红色区块（`NormalizeMachineHash`、DynamoDB、密码学绑定）**绝对不动** —— 这是 FR-5 的物理保障。蓝色区块是本次全部改动面。

## 3. 格式化契约（唯一真值来源）

两条规则的行为必须逐字节一致，Dart 与 Go 各写一份。

### 3.1 `groupMachine16(raw) -> string`（明文分组）

```
s = raw.trim().toUpperCase()
if s.isEmpty: return ''
n = min(16, len(s))
p = s[0:n]
在 p 的每第 4 个字符后插入 '-'（末位之后不插）
return 结果
```

### 3.2 `maskMachine16(raw) -> string`（分组打码）

```
s = raw.trim().toUpperCase()
if len(s) < 16: return '****'
return s[0:4] + '-****-****-' + s[12:16]
```

`****` 的语义是「原值短到无法支撑首段+末段」，与授权码 `cardKeyMask` 的 `"****"` 兜底同调；现实路径永远走不到（机器码恒为 64 位），仅为防御与测试夹具服务。

### 3.3 真值表（测试断言基准）

| 输入 | `groupMachine16` | `maskMachine16` |
|---|---|---|
| `22FD51223344556677889900AABBEE5D`（32 hex，device_test 夹具） | `22FD-5122-3344-5566` | `22FD-****-****-5566` |
| `cda717b2e3f4a5b6c7d8e9f0`（24 hex 小写，admin_test 夹具） | `CDA7-17B2-E3F4-A5B6` | `CDA7-****-****-A5B6` |
| `f70e111122223333444455556666392c`（32 hex 小写，admin_test 夹具） | `F70E-1111-2222-3333` | `F70E-****-****-3333` |
| `0123456789abcdef0123456789abcdef`（32 hex 小写，cardkey_api_test 夹具） | `0123-4567-89AB-CDEF` | `0123-****-****-CDEF` |
| 64 位真值 `AAAA…`（首16=`1234567890ABCDEF`） | `1234-5678-90AB-CDEF` | `1234-****-****-CDEF` |
| `12345678`（8 位，短于 16） | `1234-5678` | `****` |
| `AB1`（3 位，不足一组） | `AB1` | `****` |
| `''`（未绑定） | `''` | `****` |
| `  ab12cd34ef56  `（带空白/小写） | `AB12-CD34-EF56` | `****`（trim 后 14 < 16） |

## 4. Components and Interfaces

### 4.1 `src/card_server/internal/core/types.go`（Go 服务端）

改写 `MaskMachine`（当前 `:113-118`）为 `maskMachine16` 语义：

```go
// MaskMachine 机器码审计脱敏:取前 16 位按授权码同构形态打码 → XXXX-****-****-XXXX,
// 与管理端卡页面的 16 位分组明文首末段可逐字对照。短于 16 位无从支撑首末段,统一 ****。
func MaskMachine(h string) string {
	s := strings.ToUpper(strings.TrimSpace(h))
	if len(s) < 16 {
		return "****"
	}
	return s[:4] + "-****-****-" + s[12:16]
}
```

`MaskCard`（`:106-111`）**不动** —— 它只在 `handler.go:196` 一行 param_key 解封失败日志里使用，与机器码口径无关。函数上方 `:105` 的「均只保留前4后4(需求 13.4 / 6.3)」注释须改写，说明机器码改走分组打码、授权码保持前4后4。

### 4.2 `src/card_server/internal/core/cardkey.go`（Go 服务端，筛选）

`CardFilter.skip`（当前 `:359-373`）的机器码分支从「`EqualFold(c.MachineHash, f.Machine)` 单字段全串精确」改为「归一化后对 `device_id` 与 `machine_hash` 双字段前缀匹配」：

```go
// machineHit 管理端机器码筛选。界面只展示前 16 位分组串,故归一化(去空白/去横杠/大写)
// 后按前缀匹配;64 位全长值的前缀匹配等价于精确匹配,既有行为不回归。
// 展示优先 device_id、回退 machine_hash,筛选必须同则,否则有 device_id 的卡永远筛不出来。
func machineHit(c *Card, filter string) bool {
	f := normalizeMachineFilter(filter)
	if f == "" {
		return true
	}
	return strings.HasPrefix(strings.ToUpper(c.DeviceID), f) ||
		strings.HasPrefix(strings.ToUpper(c.MachineHash), f)
}

func normalizeMachineFilter(v string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "", "\t", "").Replace(v))
}
```

`skip` 内改为 `if f.Machine != "" && !machineHit(c, f.Machine) { return true }`。`CardFilter.Machine` 的字段注释（`:210`）从「绑定机器码精确」改为「绑定机器码前缀(16 位分组串或 64 位全长)」。

`admin.go:163` 的 query 透传**不动**（归一化收在 core 层，API 消费者与客户端同等受益）。

> **注意**：`NormalizeMachineHash`（`crypto.go:243-257`）继续只管信封入口的 `Auth.MachineHash`，**不得**复用到筛选路径上 —— 筛选值合法形态是 16 位分组串，过 64 位闸必然 `BAD_REQUEST`。两者职责严格分离。

### 4.3 `src/admin_client/lib/util.dart`（Dart 管理端）

新增两个纯函数（`util.dart` 现仅 `fmtTs`/`fmtDay`/`statusLabel` 三个函数，是自然归属地）：

```dart
/// 机器码展示:取前 16 位按 XXXX-XXXX-XXXX-XXXX 分组(与授权码同构)。
/// 不足 16 位则按实际长度分组、末组可短;空串返回空串。
String groupMachine16(String raw) { ... }

/// 机器码脱敏:取前 16 位 → XXXX-****-****-XXXX;短于 16 位返回 '****'。
/// 仅用于把历史审计行里的旧「前4...后4」形态改写为与卡页面一致的形态。
String maskMachine16(String raw) { ... }
```

`groupMachine16` 的分组循环体与 `src/user_client/frontend/lib/widgets/activate_dialog.dart:8-26` 的 `CardKeyFormatter` 同构（`i > 0 && i % 4 == 0` 时插横杠），但**不抽公共包** —— 三端零 path 依赖是既定事实，且 `CardKeyFormatter` 绑死在 `TextInputFormatter` 上，抽取收益低于 churn 成本。

### 4.4 `src/admin_client/lib/api.dart`（Dart 管理端）

`machineMasked` getter（当前 `:111-115`）**重命名为 `machineLabel`** 并改实现。重命名是刻意的：新形态是明文，沿用 `Masked` 会持续误导后来者。

```dart
/// 机器码展示值:优先稳定 device_id、回退 machine_hash(与用户版同则),
/// 取前 16 位分组明文;未绑定返回空串。全长 64 位值仅用于审计改写与筛选,不外显。
String get machineLabel =>
    groupMachine16(deviceId.isNotEmpty ? deviceId : machineHash);
```

两处调用点跟随改名：`cards_page.dart:374`（列表行）、`cards_page.dart:802`（详情 `_cell`，`未绑定` 空值判定不变）。`CardFilter.toQuery()`（`:214-221`）**不动** —— 归一化在服务端做。

### 4.5 `src/admin_client/lib/pages/cards_page.dart`（Dart 管理端）

1. **列表行**（`:371-380`）：`c.machineMasked` → `c.machineLabel`，保留 `maxLines: 1` + `TextOverflow.ellipsis` + `fontSize: 12`。**机器码列 flex 由 2 提到 3**（表头 `:303` 与行同步），从备注列借宽度。

   > **初稿结论「列宽常量不动」经实测被推翻。** 初稿漏算了 `Responsive.contentMaxWidth`（`lib/responsive.dart:6`）：窗口 ≥1500px 时内容区被限宽到 **1100px**，全屏反而是表格最窄的常见工况。用一次性 widget 探针实测各窗口宽度下机器码列的 `RenderBox` 宽度（`RenderBox` 宽度由 flex 分配决定、与测试用 Ahem 字体无关，故该测法可靠）：
   >
   > | 窗口宽 | flex 2（改前） | flex 3（改后） | 19 字符 @12px Consolas 需 |
   > |---|---|---|---|
   > | 900 | 52.8px | 66.0px | ~125.4px |
   > | 1000 | 92.8px | 116.0px | ~125.4px |
   > | 1100 | 132.8px | **166.0px** | ~125.4px |
   > | 1280 | 204.8px | **256.0px** | ~125.4px |
   > | ≥1500（限宽 1100） | 132.8px | **166.0px** | ~125.4px |
   >
   > flex 2 下全屏只剩 **7.4px** 余量 —— Consolas 缺失时字体回退必然截断，故必须改。flex 3 后全屏余量升到 40.6px（32%），可承受字体回退。
   >
   > **代价**：备注列全屏下由 132.8px 降到 ~110.7px。备注是可变长文本且本就带 ellipsis，可接受。
   >
   > **仍存在的窄窗降级**：窗口 ≤1000px 时机器码列仍会截断（116px < 125.4px）。但该工况下批次列仅 ~38.7px、备注 ~77px，整表在改造前就已退化（旧 9 字符机器码在 900px 窗口下同样放不下 52.8px 列宽），且详情弹窗始终完整展示 19 字符，故不在本次范围内进一步重构表格几何。
2. **详情弹窗**（`:799-805`）：`c.machineMasked` → `c.machineLabel`，`hl`/`mono` 参数不变。19 字符 @14px w700 Cascadia Code ≈ 160px，cell 宽 ≈ 270px，**放得下，网格布局不动**。
3. **筛选框**（`:188`）：`_filterField(_machine, '机器码', 170)` 宽度 170 → **190**（19 字符 @13px ≈ 148px + 内边距）。标签文案保持「机器码」。`:57` 的 `machine: _machine.text.trim().toUpperCase()` 保持不变（去横杠交服务端）。**不加输入格式化器** —— 筛选框必须同时接受 16 位分组串与 64 位全长串，加 `CardKeyFormatter` 只会给全长串插入无意义横杠（服务端反正会去掉），零收益。
4. **`_auditDetail`**（`:483-516`）重写。服务端新形态无需改写，故只保留「历史行兼容改写」职责：

```dart
/// 审计明细兼容改写:服务端新行已是 XXXX-****-****-XXXX 分组形态,原样显示;
/// 历史行残留旧「前4...后4」ASCII 形态,用本卡全长机器码重算为新形态。
/// 前 4 位不匹配则保留原文,避免把不属于本卡的机器码错改成本卡的。
String _auditDetail(String detail) {
  var out = detail;
  // device= 与 machine= 同值属同机重复(激活审计两字段),先于改写去重
  final dup = RegExp(r'machine=(\S+)\s+device=\1(?=\s|$)').firstMatch(out);
  if (dup != null) {
    out = out.replaceFirst(' device=${dup.group(1)}', '');
  }
  // 旧形态两种:「前4...后4」(当前) 与「前8」(更旧);group(3) 存在而 group(4) 缺失即后者
  out = out.replaceAllMapped(
    RegExp(r'(^|\s)(machine|device)=([0-9A-Fa-f]{4})([0-9A-Fa-f]{4})?\.\.\.([0-9A-Fa-f]{4})?(?=\s|$)'),
    (m) {
      final field = m.group(2)!;
      final full = (field == 'device' ? c.deviceId : c.machineHash).toUpperCase();
      if (full.length < 16 || !full.startsWith(m.group(3)!.toUpperCase())) {
        return m.group(0)!;
      }
      return '${m.group(1)}$field=${maskMachine16(full)}';
    },
  );
  return out;
}
```

   相比旧实现，`legacyMatches`/`currentMatches` 双判定塌缩为一条 `startsWith(前4位)` 守卫：两种旧形态的可见信息都只有「前 4 位」是可靠的（旧「前8」形态的后 4 位是第 5-8 位，不是末 4 位），新形态又完全由全长值重算，因此只需校验前 4 位归属即可。改写目标统一为 `maskMachine16(full)`，两种旧形态产出同一结果，逻辑反而更简单。

   **`device=` 也纳入改写**是本次新增：旧实现只改 `machine=`，导致同一行里 `machine=` 是新形态、`device=` 还是 ASCII 三点。

### 4.6 `src/admin_client/lib/pages/audit_page.dart`（Dart 管理端）

`:135-142` **不动**。该页渲染全局审计、不持有任一卡的全长机器码，物理上无法重算历史行。已接受的兼容性限制：**改造上线后，历史审计行在独立审计页仍显示旧 ASCII 形态，新行显示分组形态**；在授权码详情弹窗内则新旧一致。此差异写入 design.md 备查，不做数据迁移。

### 4.7 `src/user_client/backend/cmd/fengshen-engine/cardkey_api.go`（Go 用户版引擎）

改写 `hashMask`（当前 `:27-33`）为 `maskMachine16` 语义：

```go
// hashMask 机器码脱敏:取前 16 位按授权码同构形态打码 → XXXX-****-****-XXXX
// (源头已大写,ToUpper 仅为幂等保险)。短于 16 位无从支撑首末段,统一 ****。
func hashMask(h string) string {
	s := strings.ToUpper(strings.TrimSpace(h))
	if len(s) < 16 {
		return "****"
	}
	return s[:4] + "-****-****-" + s[12:16]
}
```

> 短值分支与服务端 `MaskMachine` **完全同则**（均返回 `****`），两份 Go 副本行为逐字节一致，规则只剩一条。
>
> **实施中的决策修正**：本节初稿曾设计为「短值原样返回」，理由是 Flutter 层拿到的本就是脱敏值。落地时该理由被证伪——既有测试夹具 `MachineHash: "legacy-machine"`（14 字符）会被原样渲染到授权卡上，直接违反 `cardkey.dart:9` 声明的「出参已脱敏」契约，也与 FR-2 AC 2.3 矛盾。故改为 `****`。
>
> 该测试夹具同时换成真实 64 位值：`MachineHash: strings.Repeat("cda717b2e3f4a5b6", 4)`（小写，兼验 `ToUpper` 归一化）、`DeviceID: strings.Repeat("F70E111122223333", 4)`。原夹具 `strings.Repeat("D", 60) + "BEEF"` 的前 16 位全是 `D`，无法区分首末段，本就验不出打码是否正确。

`cardKeyMask`（`:15-25`）**不动** —— 授权码已是目标形态，`hashMask` 向它看齐。文件头注释 `:4`「机器码前8」改为「机器码取前 16 位分组打码」。`cardkeyActiveJSON`（`:36-51`）的 `device_id` 优先/`machine_hash` 回退顺序**不动**。

### 4.8 `src/user_client/frontend/lib/widgets/license_card.dart`（Dart 用户版）

`:81` 的 `.toUpperCase()` 变为冗余（Go 侧已大写），但**保留** —— 它对已大写的值幂等，且是「界面统一大写」既有约定的显式表达（`license_card_test.dart:44` 注释固化了这一点）。仅补溢出保护：

```dart
Text('机器码 ${ck.machineHash.toUpperCase()}',
    style: TextStyle(fontSize: 11, color: t.dim),
    maxLines: 1,
    overflow: TextOverflow.ellipsis),
```

宽度核算：侧栏 236px（`app_shell.dart:274`）− `EdgeInsets.all(14)`×2 = 208px 内容宽；`机器码 XXXX-****-****-XXXX` = 3 CJK + 1 空格 + 19 latin @11px ≈ 152px，**放得下**。同时给相邻的授权码行、有效期行补同款保护（同宽度量级，属同一处 UI 的防御一致性，非范围扩张）。

`src/user_client/frontend/lib/cardkey.dart:4,9,13` 三处注释里的「前8」「前4…后4」形态描述须同步为 `XXXX-****-****-XXXX`。**字段与解析逻辑不动**（契约仍是「出参已脱敏」）。

### 4.9 `src/user_client/backend/internal/logfile/logfile.go` + `src/dev_client/backend/internal/logfile/logfile.go`（Go，两份逐字节副本）

`reHash`（user 版 `:30-42` 区块内）当前为 `` `\b([0-9a-f]{8})[0-9a-f]{56}\b` `` —— **只匹配小写**，而机器码全程大写（`machine.go:48,51`、`identity.go:35`、`hardware.go:83` 均 `ToUpper`）。后果：64 位大写机器码从不被 `reHash` 命中，转而落入 `reB64`（`[A-Za-z0-9+/]{40,}={0,2}`）被整体吞成 `[b64]`，脱敏语义丢失。

改为大小写通吃：

```go
reHash = regexp.MustCompile(`\b([0-9a-fA-F]{8})[0-9a-fA-F]{56}\b`)
```

`reCardKey`、`reB64` **不动**。两份副本用 `cp` 同步，改完 `diff` 校验仍逐字节一致。

> 规则次序无须调整：`Sanitize` 中 `reCardKey` → `reHash` → `reB64` 依次替换，`reHash` 现在会先于 `reB64` 吃掉大写机器码，正是期望行为。

### 4.10 开发版前端

**零改动**（已核验：无 `cardkey.dart`、无 `license_card.dart`、无 `activate_dialog.dart`，`app_shell.dart:39,245`、`app_state.dart:38`、`pages/tasks_page.dart:182` 均明确「内部版无授权闸门」）。开发版唯一涉及面是 §4.9 的 `logfile.go` 副本。

## 5. Data Models

**完全不变。** DynamoDB `dynamo_fengshen_cardkey` 的 `machine_hash`、`device_id`、`device_public_key`、`hardware_fingerprints`、`device_version`、`degraded`、`vm_hint` 全部保持全长原值；`cardListAttrs` 投影清单（`cardkey.go:224-229`）不变；`Card` 结构体（`cardkey.go:24-51`）不变；`KeyFile`（`user_client/backend/internal/cardkey/keyfile.go:21-30`）不变；`Envelope.Auth`（`types.go:25-44`）不变。无迁移、无回填、无 schema 变更。

## 6. Error Handling

| 场景 | 处理 | 依据 |
|---|---|---|
| 未绑定卡（`device_id` 与 `machine_hash` 均空） | 列表行空白；详情弹窗「未绑定」；`groupMachine16('')` → `''` | FR-1 AC 1.3，沿用现状 |
| 机器码短于 16 位（仅测试夹具/异常数据） | `groupMachine16` 按实际长度分组、末组可短；`maskMachine16`、服务端 `MaskMachine`、用户版 `hashMask` 三者一致 → `****` | FR-1 AC 1.4、FR-2 AC 2.3 |
| 筛选值含非 hex 字符或异常长度 | 前缀匹配自然返回空结果集，**不抛错** | FR-3 AC 3.5 |
| 筛选值含横杠/空格/小写 | 服务端 `normalizeMachineFilter` 归一化后匹配 | FR-3 AC 3.1 |
| 16 位分组串被误送进信封 `Auth.MachineHash` | `NormalizeMachineHash` 返回 `BAD_REQUEST`「机器码形态非法(须 64 位十六进制,当前 19 字符)」—— **预期行为**，分组形态不得进协议 | FR-5 AC 5.2 |
| 历史审计行旧形态前 4 位与本卡机器码不符 | 保留原文不改写 | FR-4 AC 4.4 |
| 独立审计页遇历史行 | 原样显示旧形态（无全长值可重算），已接受限制 | FR-4 AC 4.6 |

## 7. 兼容性与上线时序

- **存量已激活客户端**：`hashMask` 只影响 `/api/cardkey/*` 的展示字段，不参与任何签名/校验；`param_key` 解封、`ReactivateProof` 重算全走全长值。老安装包（Go 引擎内置旧 `hashMask`）与新服务端并存时，仅审计 Detail 形态与客户端展示形态可能不一致，**功能零影响**。
- **上线顺序**：服务端先部署（新审计形态 + 筛选前缀匹配），再发管理端与用户版安装包。反序亦不致错：老服务端 + 新管理端时，筛选 16 位串会走旧的全串精确匹配而查不到（功能降级但不报错），故仍推荐服务端先行。
- **部署是不可逆的共享环境操作**，须在执行前单独取得用户确认，不随代码提交自动进行。

## 8. Testing Strategy

### 8.1 Go 单测

| 文件 | 动作 |
|---|---|
| `card_server/internal/core/device_test.go:29-36` | `TestMaskMachineKeepsFirstAndLastFour` 重命名为 `TestMaskMachineGroupsFirstSixteen`，断言改按 §3.3 真值表（`22FD51223344556677889900AABBEE5D` → `22FD-****-****-5566`；`12345678` → `****`；补 `''` → `****`、64 位真值一例） |
| `card_server/internal/core/`（新增用例，落在既有 `admin_test.go` 或 `cardkey_test.go`） | `machineHit` 表驱动：16 位分组串命中 `device_id` / 命中 `machine_hash` / 两者都不命中；64 位全长精确命中；带横杠与空格与小写的归一化；空串不过滤；非 hex 串返回 false 且不 panic |
| `card_server/internal/core/crypto_test.go:170-182` | `TestNormalizeMachineHash` **不动**（64 位闸保持），补一条断言：19 字符分组串被拒 |
| `user_client/backend/cmd/fengshen-engine/cardkey_api_test.go:14-21` | `hashMask("0123456789abcdef0123456789abcdef")` → `0123-****-****-CDEF`；`cardKeyMask` 断言**不动** |
| `user_client/backend/cmd/fengshen-engine/cardkey_api_test.go:23-45` | `:44`「新卡应优先显示脱敏 device_id」的期望串按真值表更新 |
| `user_client/backend/internal/cardkey/cardkey_test.go:433` | **不动**（`len(kf.DeviceID) == 64` 是 FR-5 的守护断言） |
| `user_client/backend/internal/logfile/logfile_test.go` + `dev_client/.../logfile_test.go` | 各补一条：**大写** 64 位 hex 被 `reHash` 命中（不再变 `[b64]`）；既有小写用例与授权码用例断言不变；末尾全文 grep 断言敏感串不出现 |

### 8.2 Dart 测试

| 文件 | 动作 |
|---|---|
| `admin_client/test/admin_test.dart:325-357` | `machineMasked` → `machineLabel`；四条断言按真值表更新：`device_id` 优先 → `F70E-1111-2222-3333`；回退 `machine_hash` → `CDA7-17B2-E3F4-A5B6`；≤8 位 → `1234-5678`；空 → `''` |
| `admin_client/test/admin_test.dart:501-542` | `:517` `find.text('F70E…392C')` → `find.text('F70E-1111-2222-3333')`；**`:518-520` 必须反转**：`find.text('CDA7-17B2-E3F4-A5B6')` 改 `findsOneWidget`，同时新增 `find.text('CDA717B2E3F4A5B6')`（未分组 16 位）与 `find.text('CDA7…E9F0')`（旧形态）均 `findsNothing`；`:539` 详情弹窗 `findsNWidgets(2)` 期望串同步；`:540` `'machine=CDA7…E9F0 degraded=true'` → `'machine=CDA7-****-****-A5B6 degraded=true'` |
| `admin_client/test/admin_test.dart`（新增） | `groupMachine16` / `maskMachine16` 纯函数表驱动，逐行覆盖 §3.3 真值表全部 9 例 |
| `admin_client/test/admin_test.dart`（新增） | `_auditDetail` 三态：新分组形态原样透传；旧 ASCII「前4...后4」被改写；更旧「前8」形态被改写为同一结果；前 4 位不匹配时保留原文 |
| `admin_client/test/admin_test.dart:502,538` | `find.text('机器码前缀')` findsNothing **不动**（标签仍是「机器码」） |
| `user_client/frontend/test/license_card_test.dart:29-50` | `:41` 夹具 `'ab12…cd34'` → `'AB12-****-****-CD34'`；`:44` 断言 → `find.text('机器码 AB12-****-****-CD34')` |
| `user_client/frontend/test/models_test.dart:28-45` | `:35` 夹具 `'machine_hash': '01234567…'` → `'0123-****-****-CDEF'`；`:33,42` 授权码断言不动 |
| `user_client/frontend/test/cardkey_test.dart` | 核查并按需更新 `machineHash` 相关断言 |
| `user_client/frontend/test/texts_golden_test.dart`、`zz_ui_shots_test.dart` | 文案/截图 golden 基线重生成（授权卡机器码行字串变化必然打破基线） |
| `admin_client/test/`（golden，若有） | 同步重生成 |

### 8.3 静态检查与实窗验收

- `flutter analyze` 三端零告警；`go vet ./...` 三个 Go 模块零告警。
- `dart format` **全程不跑** —— 仓库基线是旧版格式风格，跑 format 会产生整文件 churn（既有纪律）。
- `gofmt -l` 在 Windows `core.autocrlf=true` 下会误报，核验改动须用 `git diff` 而非 `gofmt -l`（既有纪律）。
- 实窗验收按 `deploy-and-win-ui-verification-pitfalls` 执行：构建三 exe → 静默覆盖安装（须先按路径停旧实例）→ 截图到 `Documents\Claude\screenshots\fengshen-slicer\`。管理端验收须以 root 登录。
- 三端侧栏几何 parity 不受影响（授权卡内文字变长但卡片外框 Padding 12 与几何常量均不动），仍按既有像素扫描法抽验一次。
