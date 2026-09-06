# Design：remove-project-concept（键空间重映射与平滑迁移方案）

> 对应 requirements.md 的 FR-1~16 / AC-1~8 / C-1~6。基调：**彻底移除 + 平滑迁移**。
> 本文所有"删/改"均已真读代码定位到文件行，可照着实现。

## 1. 现状耦合分析（代码级）

`project` 以三种形态存在，难度递增：

1. **纯代码间接层（易拆）**：`Strategy` 接口 + `GetStrategyFunc` 注入 + `Server.Projects` +
   `internal/project` 包（注册表只有 `"fengshen": Fengshen{}` 一个 entry，`Fengshen` 零字段无状态）；
   `checkProject` 闭包 + `PROJECT_UNKNOWN` + `/admin/projects` 路由；管理端项目切换器 UI。
2. **存储键前缀（需数据迁移）**：`project` 作为 pk 命名空间前缀焊死在 5 类行里（见 §2 表）。
   DynamoDB pk 不可原地改 → 每行 Delete+Put 重建。
3. **密码学协议字节（冻结保留）**：`ReactivateProof` 的 HMAC 消息体
   `"reactivate|fengshen|card|machine|ts|nonce"`（[crypto.go#L197-L200](file:///w:/github.com/aura-bootstrap/fengshen-slicer/src/card_server/internal/core/crypto.go#L197)
   ↔ [unpack.go#L61-L64](file:///w:/github.com/aura-bootstrap/fengshen-slicer/src/user_client/backend/internal/cardkey/unpack.go#L61)）。
   **按基调 C-3 冻结为协议常量，不删字节**——这是 3 个已激活用户"无感"的关键。

关键安全事实：`ParamAAD`/`WrapAAD` **不含 project**（[crypto.go#L204](file:///w:/github.com/aura-bootstrap/fengshen-slicer/src/card_server/internal/core/crypto.go#L204)、
[handler.go#L200](file:///w:/github.com/aura-bootstrap/fengshen-slicer/src/card_server/internal/core/handler.go#L200)）→ param_key 密文与参数包加解密**完全不受迁移影响**，
只要 `param_key_enc` 属性逐字节搬迁即可。

## 2. 键空间重映射（迁移规格表）

| 行类型 | 表 | 旧 pk | 新 pk | 旧 gsi1pk | 新 gsi1pk | 旧 gsi2pk | 新 gsi2pk | 其他 |
|---|---|---|---|---|---|---|---|---|
| 授权码行 | cardkey | `fengshen#<KEY>` | `<KEY>` | `fengshen#<status>` | `<status>` | `fengshen#<batch>` | `<batch>` | 其余属性逐字节保留 |
| 参数库行 | cardkey | `fengshen#__params__` | `__params__` | — | — | — | — | version/payload 原样 |
| nonce 行 | cardkey | `fengshen#nonce#<n>` | `nonce#<n>` | — | — | — | — | 有 TTL,**不迁移**,任其 10min 自然过期 |
| 限频行 | cardkey | `rl#…` | `rl#…`（不变） | — | — | — | — | 本就无前缀,不动 |
| 测试残留 | cardkey | `smk490435#…`（3 行） | **删除** | — | — | — | — | cardkey 表有 Delete 权限 |
| 业务审计行 | audit | `fengshen#<KEY>` | `<KEY>` | — | — | — | — | **删除 `project` 属性列** |
| 账号审计行 | audit | `__admin__#<user>` | `__admin__#<user>`（不变） | — | — | — | — | 删 `project` 列 |
| 管理员账户行 | admin_user | `<username>` | 不变 | — | — | — | — | 本就无 project |

**扁平命名空间无碰撞证明**：授权码 pk 恒为 Crockford base32 `XXXX-XXXX-XXXX-XXXX`
（[crypto.go#L49-L74](file:///w:/github.com/aura-bootstrap/fengshen-slicer/src/card_server/internal/core/crypto.go#L49) 强制字母表 `0-9A-Z\{I,L,O,U}` + 16 位定长），
不含 `#`/`_`；而 `__params__`/`nonce#…`/`rl#…`/`__admin__#…` 均含 `#` 或 `_` → **两类 pk 集合不相交**。
故 `GetCard(<KEY>)` 与审计 `pk=<KEY>` 永不会误命中辅助行。

## 3. 服务端 core 逐文件改动

**types.go**：`Envelope.Project` → `json:"project,omitempty"`（FR-1，收到即忽略）；删 `CodeProjectUnknown` 常量（[L66]）。

**handler.go**：
- 删 `Strategy` 接口（L29-L35）、`GetStrategyFunc`（L37-L38）。
- `HandleRequest(ctx, req)` 去掉 `getStrategy` 形参；删 L49-L55 的 project 空校验与 getStrategy 解析。
- `handleVerifyTask(ctx, env)` 去掉 `st Strategy` 形参，直接调包级 `ValidateTaskInfo`/`GenerateParams`（§4）。
- 管线里所有 `env.Project` 实参删除：`getCard(ctx, key, true)`、`envelopeRateLimit(ctx, action, key, ip)`、
  `CheckNonce(ctx, env.Auth)`、`Activate/Verify(ctx, env.Auth…)`、`GetParams(ctx)`。
- `envelopeRateLimit` 限频桶 id 从 `project+":"+key+":"+ip` 改为 `key+":"+ip`（L130/L137）。

**cardkey.go**：
- 删 `cardPK`（L47）、`GenerateSpec.Project`（L56）、`CardFilter.Project`（L140）。
- `GenerateCards`：删 L72-L73 project 空校验；`Card.PK=k`、`GSI1PK=StatusInactive`、`GSI2PK=spec.Batch`（L102-L106）；
  审计 `auditEntry` 去 Project（L119）。
- `ListCards`：删 L158-L160 project 校验。
- `listByGSI`：`part = f.Status`（gsi1）/ `f.Batch`（gsi2），去前缀（L175-L177）。
- `listScan`（**FR-6 核心**）：FilterExpression 从排除法改为**正向判定** `attribute_exists(#st)`
  （`#st=status`，仅卡行有 status）；删 4 个 ExpressionAttributeValues（`:p/:nonce/:params/:rl`）。
- `pageOut`：KeyPrefix 过滤用 `c.PK` 直接比对，删 `TrimPrefix(…, f.Project+"#")`（L245）。
- `GetCard`/`getCard`：签名去 project，pk = `key`（L270/L283/L287）。

**machine.go**：
- `Activate/Verify/Ban/Unban/Unbind/cardOp` 全部去掉 `project` 首参；pk = `key`；
  GSI1PK 用裸 `StatusBound/StatusBanned/StatusInactive`（L132/L204/L229/L243）。
- 删 `projectOf`/`keyOf`（L281-L297）；txActivate 审计 `CardKey: c.PK`（L138）。
- `Activate` 里 `ReactivateProof(cur, a.CardKey, a.MachineHash, a.TS, a.Nonce)`（去 project 实参，L58）。

**params.go**：`GetParams(ctx)`/`PutParams(ctx, payload, actor, baseVersion)` 去 project；
pk = `"__params__"`（L25/L72）；审计 `CardKey:"__params__"` 去 Project（L78）；
`CodeNoParams` 文案"该项目"→"系统"（L31）。

**replay.go**：`CheckNonce(ctx, a)`/`CheckReplay(ctx, a)` 去 project；pk = `"nonce#"+a.Nonce`（L41）。

**audit.go**：
- `auditEntry` 删 `Project` 字段（L21）；`auditTx` 不写 `project` 列（L44），pk = `e.CardKey`（业务）
  或 `adminProject+"#"+e.CardKey`（账号，见 §6）。
- `AuditList(ctx, pk string)`：参数即完整 pk，`KeyConditionExpression pk=:p` 用 pk 原值（L66/L74）。

**server.go**：删 `Projects func() []string` 字段（L26-L28）。表名默认值 `dynamo_fengshen_*` **保留**
（表名是物理资源名，非 project 概念；改表名 = 重建表 = 违背平滑迁移）。

**crypto.go**：见 §5。

**user.go**：`adminProject = "__admin__"` 常量**保留**（账号审计 pk 前缀，见 §6）；6 处账号审计
`auditEntry` 去 `Project`、改由 pk 前缀承载（L161/L270/L332/L374/L408/L463）。

## 4. Strategy 塌缩（FR-2）

- 新建 **`core/params_gen.go`**：把 [fengshen.go](file:///w:/github.com/aura-bootstrap/fengshen-slicer/src/card_server/internal/project/fengshen.go) 的
  `ValidateTaskInfo`、`GenerateParams`、`narrowRanges` 提为**包级函数**（去掉 `Fengshen` 接收者与 `Project()`）。
  逻辑**一字不改**：`band=false` 置零 `bar_alpha/bar_height`、`concat/clip/params` 三段必需、
  其余段（含 **P2 剧名 `"project"`**）原样透传、`narrowRanges` 水印按 `sha256("wm|"+cardKey+"|"+name)` 收窄。
- 删除整个 `internal/project/` 目录（registry.go + fengshen.go + fengshen_test.go）。
- `fengshen_test.go` 的**透传/水印测试搬进** `core/params_gen_test.go`（保留 P2 剧名透传断言）；
  **删** `TestRegistry`（`GetStrategy`/`ListProjects`/`Project()` 断言）。

## 5. 加密协议冻结常量（FR-8 / C-3）

**crypto.go**：
```go
// reactivateProtocolTag 是 ReactivateProof 的冻结协议版本常量,**非租户项目号**。
// 历史遗留:去 project 重构( remove-project-concept )保留此字节以不使已激活客户端的重激活证明失配。
// 任何人不得以"清理 project"为名修改它——改动 = 全体已激活用户被迫重新激活。
const reactivateProtocolTag = "fengshen"

func ReactivateProof(paramKey []byte, cardKey, machineHash string, ts int64, nonce string) string {
    mac := hmac.New(sha256.New, paramKey)
    fmt.Fprintf(mac, "reactivate|%s|%s|%s|%d|%s", reactivateProtocolTag, cardKey, machineHash, ts, nonce)
    return hex.EncodeToString(mac.Sum(nil))
}
```
**unpack.go**（客户端）：同款常量 + 同式，签名去 project。**keytool/main.go**：`proof` 子命令
`os.Args` 由 8→7（去 `<project>` 位置参数），usage 文案同步；内部用同一常量。

## 6. 审计判别新契约（FR-7）

去 project 后，审计路由需新维度区分"业务卡审计"与"账号管理审计"（原靠 `project==__admin__`）：

- **业务**：`GET /admin/audit?card_key=<KEY>` → `AuditList(ctx, NormalizeCardKey(KEY))`，pk=裸 `<KEY>`。
  `card_key` 为 `*`（生成审计）或 `__` 前缀（`__params__`）时跳过归一化（沿用 [admin.go#L248] 逻辑）。
- **账号**：`GET /admin/audit?account=<username>` → `AuditList(ctx, adminProject+"#"+username)`，pk=`__admin__#<username>`。
- 二者互斥；都缺 → BAD_REQUEST。删除 [admin.go#L238-L254] 的 `q["project"]!=adminProject` 特例。
- **落地核对**：确认 admin_client 是否有账号审计查询入口（users_page 或 audit_page）；
  若仅测试用到，则改测试即可（`admin_test.go` L244/L262/L313 的 `project=__admin__` → `account=<user>`）。

## 7. 数据迁移工具 `cmd/migratepk`（FR-9/10/11，C-2/C-4）

独立一次性 Go 命令，**操作原始 `map[string]types.AttributeValue`**（不经 Card struct 往返，
确保 `param_key_enc` 等所有属性逐字节保留、不丢未知属性）。

**算法**：
1. Scan cardkey 表全量原始 item。
2. 分派：
   - `begins_with "fengshen#"` 且**非** `#nonce#` → 计算新 pk（剥前缀）+ 新 gsi1pk/gsi2pk（剥前缀，若存在）
     → 事务 `{Put 新行(cond attribute_not_exists(pk)), Delete 旧行(cond attribute_exists(pk))}`。
   - `fengshen#nonce#…` → 跳过（TTL 自然过期）。
   - `smk490435#…` → Delete（测试残留）。
   - `rl#…` / 已是裸 pk → 跳过。
3. Scan audit 表：`begins_with "fengshen#"` → Put 新行（pk 剥前缀、**REMOVE `project` 属性**），
   **不删旧行**（IAM append-only，C-4）；旧行无害留存、新 `AuditList` 不可见。
4. `--dry-run`（默认）：只打印每条计划操作与行数统计，不写；`--apply` 才执行。
5. **幂等**：Put 带 `attribute_not_exists(pk)` → 重跑时已迁移行触发条件失败即跳过（记为 already-migrated）。
6. 结束打印校验：迁移后 cardkey 表 `begins_with fengshen#` 计数应为 0（nonce 除外）、3 张已激活卡
   的 `param_key_enc` 迁移前后 SHA256 一致（工具内自校验并打印）。

**迁移时序（C-1，见 §9）**：工具在新服务端部署后运行。

## 8. 客户端与入口改动

**admin_client**（FR-12/13）：
- `state.dart`：删 `project/projects/projectsError` 字段、`_loadProjects/retryProjects/selectProject`、
  `resume()/login()` 里拉项目清单的分支、`logout()` 清理行。
- `api.dart`：删 `projects()`；`cards/card/generate/cardOp/params/putParams/audit` 去 `project` 首参与 query/body 拼装；
  `audit` 增 `account` 可选参数（§6）；`Card.key` getter → `pk`（不再 split `#`）。
- `cards_page.dart`：删项目切换器（L129-L140）、项目错误条+重试（L155-L172）；`_loadSeq` 竞态守卫若仅服务
  项目切换则删，否则保留但去 project 触发。
- `params_page.dart`/`audit_page.dart`：删 `_onProject` 监听、项目错误条、文案里"项目 ${st.project}"；
  **保留** `kReferenceConfig` 顶层 `"project"` 剧名（P2）。
- `admin_test.dart`：删 `projectsList/projectsError`、各 Fake 方法的 project 入参、L203 项目清单失败测试。

**user_client**（FR-14）：
- `client.go`：删 `Client.Project` 字段、本地 `envelope.Project` 字段（不再发送）、L265 `PROJECT_UNKNOWN` 文案；
  `reactivateProof(…)` 调用去 project 实参（L191）。
- `guard.go`：删两处 `Project:"fengshen"`（L51/L72）。
- `unpack.go`：`reactivateProof` 按 §5 保留 fengshen 常量、签名去 project。
- `cksmoke/main.go`：删 `Project:"fengshen"`（L47）、generate/params 请求体的 project 字段（L94/L111）。
- `frontend/lib/cardkey.dart`：删 L57 `PROJECT_UNKNOWN` 文案。
- **不动** P2：`config.go`/`task.go`/`engine.go`/`models.dart` 的剧名 project、`config_test.go`。

**cmd 入口**：`cardserver/main.go` 删 `internal/project` import、`srv.Projects=…`（L30）、
`HandleRequest(…, project.GetStrategy)` 的实参（L53）、statusOf 的 `CodeProjectUnknown`（L110）；
`devlocal/main.go` 同款三处。

## 9. 部署与迁移时序（C-1）

**推荐：短维护窗（correctness 最稳）**
1. `deploy.ps1`（不带 `-First`）部署**新服务端**（读裸 pk）。此刻旧数据仍是 `fengshen#` → 卡短暂 `CARD_NOT_FOUND`。
2. **立即**运行 `migratepk --apply`（13 行,秒级完成）。
3. 卡恢复可见。窗口 = 部署到迁移完成之间的数秒~1 分钟；期间 verify-task 返回瞬时错误,客户端重试即恢复
   （`FetchCore` 网络/业务错误不触发 `ErrReactivate`,不清本地授权）。

**备选：双写零停机**（若一秒中断都不可接受）
1. 先 `migratepk --copy-only`（Put 裸 pk 副本,旧行保留）→ 2. 部署新服务端（读裸副本）→ 3. `migratepk --delete-old`。
   风险：copy 与 deploy 之间若有卡被激活,裸副本会 stale → 缓解：copy 后**立刻** deploy（秒级间隔）,
   且迁移工具对 3 张已激活卡做 param_key_enc 一致性自校验（§7.6）。

> 维护窗 vs 双写为**设计门禁待确认项**；本设计默认走**短维护窗**（数据量 13 行、3 张激活卡,数秒窗口代价可接受,
> 且无 stale 正确性风险）。

## 10. 备选与取舍

| 决策点 | 采用 | 备选 | 理由 |
|---|---|---|---|
| HMAC 里的 fengshen | 冻结为协议常量 | 一并删除 + 协议版本协商 | 删除逼 3 用户重激活 + 12 安装包失配;冻结零成本零风险(基调已定) |
| 迁移时序 | 短维护窗 Delete+Put | 双写 copy→cutover→delete | 13 行数据,数秒窗口;维护窗无 stale 正确性风险,双写需处理激活竞态 |
| Scan 卡行判定 | 正向 `attribute_exists(status)` | 保留排除法(4 个 NOT) | 扁平命名空间下正向判定更稳,且 pk 字符集已证不碰撞 |
| 审计账号/业务判别 | `card_key` vs `account` 双参数 | `scope=business\|account` 单参数 | 双参数语义直观,兼容既有 `card_key` 调用 |
| 表名 `dynamo_fengshen_*` | 保留不改 | 改名为去 fengshen | 改表名=重建表=违背平滑迁移;表名是物理资源名非 project 概念 |
| 客户端 envelope project | 直接删字段 | 保留 omitempty 空发 | 服务端已忽略,删字段更干净;老客户端仍发,服务端照样忽略 |
| audit 旧行 | 留存不清理 | 临时放宽 IAM 删除 | append-only IAM 不删更省事;旧行对新 AuditList 不可见,无害 |

## 11. 需验证的三性质

- **P1 现状基线**：改动前 project 无处不在——由既有测试刻画（`TestMultiProjectIsolation` 跨项目隔离、
  `TestRegistry`、`admin_test.go` 的 ghost/rl `PROJECT_UNKNOWN` 断言、smoke 的 `project=ghost|rl` 断言）。
  这些测试**将被删除/改造**，删除前确认它们当前为绿（基线存在）。
- **P2 移除正确**：AC-1~AC-8 逐条对应 tasks 的测试与验证（迁移自校验、Scan 不泄漏、协议不变、概念 grep 清空、UI 无切换器）。
- **P3 未改动行为不回归**：
  - **P2 剧名透传**：`params_gen_test.go`（原 fengshen_test 透传段）+ `config_test.go` 全绿。
  - **泄露溯源水印**：`narrowRanges` 逻辑一字未改，水印测试绿。
  - **限频/防重放/乐观锁/状态机 gen fencing/会话+记住登录态**：既有 core 测试全绿（这些不含 project 语义,仅实参签名变）。
  - **param_key 加解密**：`ParamAAD/WrapAAD` 未动，activate→verify-task 全链绿。
  - **老客户端兼容**：服务端忽略 project 字段，老信封（带 project）照常工作（AC-2）。

## 12. 风险与边界

- **迁移正确性**：`param_key_enc` 逐字节搬迁是 3 个已激活用户"无感"的命门 → 工具用原始 map 操作 + SHA256 自校验（§7.6）。
- **维护窗中断**：数秒级 verify-task 瞬时失败，客户端重试自愈，不清本地授权、不触发重激活。
- **审计历史**：旧 `fengshen#` 审计行迁移后不可见（新 AuditList 查裸 pk）；已回填裸 pk 副本保证连续性；旧行留存无害。
- **stale 双写风险**（若选双写）：copy→deploy 间隔的新激活会 stale → 默认不选双写以规避。
- **P2 误伤**：`Config.Project`（剧名）与 params 顶层 `"project"` 段严禁触碰；实现时以"是否含 `PROJECT_UNKNOWN`/`project#`/多租户语义"二次甄别。
- **文档滞后**：FR-16 约 30 个 .md 作为独立收尾阶段，代码合并后分批重写，避免与代码改动混在一轮放大 diff。
