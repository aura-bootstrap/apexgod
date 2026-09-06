# Requirements：去掉「项目（project）」多租户概念（remove-project-concept）

## 背景

`card_server` 目前把 `project`（项目号，唯一实际值 `"fengshen"`）当作**多租户主键**，深入到
请求信封、DynamoDB 分区键、admin API、加密协议、管理端 UI 与客户端。既然本管理器与数据库是
`fengshen` **单一项目专用**，多租户抽象是纯负担，需在**所有地方**去掉。

现状关键事实（已只读盘点线上 ap-east-1 三张表确认）：

- **注册表只有一个 entry**：`internal/project/registry.go` 的 `strategies` 仅 `"fengshen": Fengshen{}`；
  `Fengshen` 是零字段无状态 struct，`Project()` 纯身份标签，`GenerateParams`/`narrowRanges`
  **只依赖 cardKey，不依赖 project**（泄露溯源水印与 project 无关）。
- **DB 主键把 project 焊死为前缀**：卡行 `fengshen#<KEY>`、参数行 `fengshen#__params__`、
  nonce 行 `fengshen#nonce#<n>`、审计行 `fengshen#<KEY>`、`GSI1PK=fengshen#<status>`、
  `GSI2PK=fengshen#<batch>`；限频行 `rl#…` **本就无 project 前缀**；管理员账户行 pk=`username` 无 project。
- **加密协议里嵌了 project**：`ReactivateProof = HMAC-SHA256(paramKey, "reactivate|fengshen|card|machine|ts|nonce")`
  （`crypto.go` ↔ 客户端 `unpack.go` 逐字节同式）；而 `ParamAAD`/`WrapAAD` **不含 project**，param_key 密文本身不受影响。
- **线上真实数据量极小**：cardkey 表 18 行 = 12 张 fengshen 卡（**3 张已激活**：`EZEY-…`/`KK93-…`/`MHZP-…`）
  \+ 1 个 fengshen 参数行 + 3 行 `smk490435#`（随机测试项目残留）+ 2 行 `rl#`；audit 21 行；admin_user 2 行。
  → 需迁移的真实数据仅 **13 行 fengshen**。
- **已发布 12 个客户端安装包**（`warehouse/`：admin 1.0.0/1.0.1 + 切片器 2.1.0~2.10.0），
  wire 信封 `project` 为**必填**，服务端立即拒收会使老安装包全线 `BAD_REQUEST`。

**已定基调（用户拍板）：彻底移除 + 平滑迁移。** 即代码层面 project 概念全部消失；DB 主键去前缀 +
一次性迁移（param_key 密文逐字节保留，3 个已激活用户无感）；客户端 wire 的 project 改为**可选并忽略**；
HMAC 里的 `"fengshen"` **保留为冻结的内部协议常量**（不再有任何"项目"语义）。

## 目标

- 生产代码里 `project`（多租户义，代号 P1）作为**可见概念**全部消失：无 `/admin/projects` 路由、
  无 `PROJECT_UNKNOWN` 返回、无项目切换器 UI、无 `checkProject`、Strategy 注册表塌缩为 core 内直接函数。
- DB 主键去掉 `fengshen#` 前缀，键空间扁平化，但**不丢数据、不改 KeySchema**（pk 仍是 S 型单键）。
- **零破坏**：已发布的老安装包继续可用（服务端忽略 project 字段）；3 张已激活卡的客户端**无需重新激活**
  （param_key 密文与 ReactivateProof 协议均不变）。

## 非目标

- **不动 P2**：切片器「剧集/作品名」配置字段 `Config.Project`（值如 `"传奇捕蟹王…"`）及其派生
  `OutNameFromProject`、params payload 顶层 `"project"` 段（`fengshen.go` 原样透传、`fengshen_test.go` 断言透传）、
  `models.dart`/`config.go`/`task.go`/`engine.go` 里的剧名 project —— 与多租户无关，**一律保留不改名**。
- **不动 dev_client**：内部版无 cardkey 模块、不连 card_server，其 project 命中全是 P2。
- **不改 CloudFormation 表结构**：project 只活在 pk 的字符串**值**里，不进 KeySchema/环境变量，
  `template.yaml` 的三表定义与 Lambda 环境变量无需改动。
- **不引入协议版本协商 / 双算兼容期**：因 HMAC 常量冻结保留，无需协商。
- **不清空线上数据**：平滑迁移 = 保留并搬迁，不是推倒重来。
- **不动 batch/status/GSI 概念本身**：只改它们 pk 的前缀，不改语义。

## 功能需求

### A. 服务端 wire 与路由（向后兼容）

- **FR-1 信封 project 变可选且忽略**：`Envelope.Project` 改为 `json:"project,omitempty"`，服务端**不再校验其存在、
  不参与任何键/限频/nonce 计算**；老客户端发或不发均正常工作。`HandleRequest` 删除
  "缺 project→BAD_REQUEST" 与 "未注册→PROJECT_UNKNOWN" 两道校验。
- **FR-2 塌缩 Strategy 注册表**：删除整个 `internal/project` 包、`core.Strategy` 接口、`core.GetStrategyFunc`
  类型、`HandleRequest`/`handleAdmin` 的 `getStrategy` 参数、`Server.Projects` 字段；把
  `ValidateTaskInfo`、`GenerateParams`、`narrowRanges` 及其依赖的 `band=false` 置零、`concat/clip/params`
  三段必需校验、其余段（含 P2 的 `"project"` 剧名）原样透传逻辑**原封搬进 `core` 包**（水印语义不得改变）。
- **FR-3 移除项目路由与错误码**：删除 `GET /admin/projects` 路由及角色闸里的 `"projects"` case；
  删除 `CodeProjectUnknown` 常量与两处 `statusOf` 映射；`checkProject` 闭包及其 7 处调用全部删除。
- **FR-4 admin API 去 project 参数**：`AdminReq.Project`、`GenerateSpec.Project`、`CardFilter.Project` 字段删除；
  `/admin/cards`(generate/list/get/ban/unban/unbind)、`/admin/params`(get/put)、`/admin/audit`
  不再接收/要求 `project`（收到也忽略，兼容老管理端）。

### B. 服务端存储键扁平化

- **FR-5 主键去前缀**：卡行 pk `<KEY>`、参数行 `__params__`、nonce 行 `nonce#<n>`、审计行 pk `<KEY>`；
  `GSI1PK=<status>`、`GSI2PK=<batch>`；`rl#…` 行不变。删除 `cardPK`、`projectOf`、`keyOf` 三个拼/解前缀工具。
- **FR-6 Scan 过滤改正向判定**：卡列表的 Scan 从"排除法"（`begins_with fengshen#` + 4 个 `NOT`）
  改为**正向识别卡行**（如 `attribute_exists(status)`——仅卡行有 status，nonce/params/rl 行没有），
  确保扁平命名空间下 `rl#`/`nonce#`/`__params__` 行**绝不**混入卡列表；单卡 `GetCard` 也须校验命中行确为卡行。
- **FR-7 审计去 project 列 + 账号审计新判据**：审计行删除独立 `project` 属性列；`AuditList(cardKey)` 按裸 pk 查；
  账号管理审计（原 `project=__admin__` 特例）需**新的判别维度**（如 `card_key` 以 `__` 前缀或独立 scope 参数）
  以在无 project 后仍能区分"业务卡审计"与"账号管理审计"（具体机制在 design.md 定）。

### C. 加密协议（冻结常量）

- **FR-8 ReactivateProof 保留 fengshen 字面量**：服务端 `crypto.go` 与客户端 `unpack.go` 的 HMAC 消息体
  **逐字节保持** `"reactivate|fengshen|card|machine|ts|nonce"`；把 `"fengshen"` 提为**具名冻结协议常量**
  （如 `reactivateProtocolTag`）并加注释说明"此为协议版本常量、非租户项目号、不得随 project 移除而改"。
  `keytool proof` 子命令的 CLI 签名去掉 `<project>` 位置参数，内部改用同一常量。

### D. 数据迁移（一次性、幂等、IAM 友好）

- **FR-9 卡/参数行迁移**：提供一次性迁移工具（如 `cmd/migratepk`），对 13 行 fengshen 数据 Delete+Put
  重写为去前缀 pk，**所有属性逐字节保留**（尤其 `param_key_enc`、`gen`、`machine_hash`、`activated_at`、
  `expires_at`、`valid_days`、`batch`、`note`）；工具须幂等（重跑不产生重复/不破坏已迁移行）、迁移前可 dry-run 打印计划。
- **FR-10 审计行迁移（append-only 约束内）**：audit 表 IAM 仅 Put/Query（无 Delete/Update），故采用
  **回填式**：把 21 行旧审计以去前缀 pk **Put 一份新行**（旧 `fengshen#` 行无害留存，或后续单独放宽 IAM 清理）；
  保证迁移后按裸 cardKey 能查到历史审计链。
- **FR-11 测试残留处理**：3 行 `smk490435#`（含其 `__params__`）为测试残留，迁移工具**顺带删除**（cardkey 表有 CRUD 权限）；
  2 行 `rl#` 限频行**保留不动**。

### E. 管理端 admin_client

- **FR-12 状态与 API 去 project**：删除 `AdminState` 的 `project`/`projects`/`projectsError`/`_loadProjects`/
  `retryProjects`/`selectProject`；`api.dart` 删除 `projects()` 方法，`cards/card/generate/cardOp/params/putParams/audit`
  去掉 `project` 首参、不再拼进 query/body；`Card.key` getter 简化为直接返回 `pk`（不再剥 `project#`）。
- **FR-13 UI 去项目切换器**：删除 cards_page 的项目下拉/文本切换器、cards/params/audit 三页的"项目清单加载失败"
  错误条与重试按钮、params_page/audit_page 文案里的"项目 ${st.project}"字样、以及专为项目切换竞态而设的
  `_loadSeq`/`_rowsProject` 守卫（如仍服务于其他竞态则保留但去掉 project 触发）。**保留** params_page 里
  `kReferenceConfig` 顶层 `"project"` 剧名（P2）。

### F. 用户端 user_client

- **FR-14 客户端去 project**：删除 `Client.Project` 字段、本地 `envelope.Project` 字段（不再发送）、
  `guard.go` 两处 `Project:"fengshen"` 硬编码、`cksmoke` 里的 project 参数；`unpack.go` 的 `reactivateProof`
  按 FR-8 保留 fengshen 常量。前端 `cardkey.dart` 与后端 `client.go` 的 `PROJECT_UNKNOWN` 文案映射删除
  （服务端已不返回；删除不影响老服务端兼容，因老服务端场景不存在）。

### G. 测试与文档

- **FR-15 测试改造**：删除 `TestMultiProjectIsolation`、`TestRegistry`、`TestAdminMethodAndProjectGate` 中
  ghost/rl/`__admin__` 的 project 断言段；`newCard(t,s,project)`→`newCard(t,s)`；所有 `GenerateSpec`/`Envelope`/
  `AdminReq` 字面量去 Project；`smoke.sh`/`smoke_local.sh` 去 project 参数、去 `/admin/projects` 与
  `project=ghost|rl→PROJECT_UNKNOWN` 断言；`admin_test.dart` 去 `projectsList`/`projectsError`/project 入参。
  **保留** P2 相关测试（`config_test.go` 的剧名解析、`fengshen_test.go` 的剧名透传断言）。
- **FR-16 文档重写**：重写 `.qoder/repowiki` 中记录 project/`PROJECT_UNKNOWN`/`project#` 主键/Strategy/多项目的
  约 30 个 .md，优先最失真者：`信封格式规范.md`、`数据库设计.md`、`DynamoDB集成.md`、`云端服务架构.md`、
  `管理端API.md`、`错误代码参考.md`（文档量大，可作为独立收尾阶段分批推进）。

## 验收标准

- **AC-1（零破坏·已激活用户）**：迁移后，3 张已激活卡的 `param_key_enc`/`gen`/`machine_hash` 字节不变，
  pk 由 `fengshen#<KEY>` 变为 `<KEY>`；这些卡的 verify-task 链路在**不重新激活**前提下仍可用。
- **AC-2（零破坏·老安装包）**：老客户端（信封带 `project:"fengshen"`）打新服务端 → 正常激活/verify/verify-task；
  新客户端（信封不带 project）打新服务端 → 同样正常。
- **AC-3（无脏数据泄漏）**：`GET /admin/cards` 列表**只返回真实卡行**，`rl#`/`nonce#`/`__params__` 行一条都不出现。
- **AC-4（协议不变）**：对一张迁移后的已激活卡，用 `keytool proof`（新签名）算出的 ReactivateProof 与服务端校验一致。
- **AC-5（概念清除）**：生产代码 grep 无 `PROJECT_UNKNOWN`、无 `/admin/projects`、无 `project#` 主键拼接、
  无 `checkProject`、无 `internal/project`；仅剩 FR-8 的冻结协议常量与 P2 剧名字段。
- **AC-6（管理端 UI）**：管理端无项目切换器、无项目错误条；cards/params/audit 三页功能与迁移前一致（截图留证）。
- **AC-7（测试全绿）**：`go test ./...`（card_server）、`flutter test`+`flutter analyze`（admin_client）、
  `smoke_local.sh` 全绿；`smoke.sh` 改造后可对线上跑通。
- **AC-8（P2 未误伤）**：`config_test.go`（user/dev_client 剧名解析）与 `fengshen_test.go`（剧名透传）仍绿；
  params 下发的顶层 `"project"` 剧名字段原样保留。

## 约束

- **C-1 部署顺序**：先升级并部署**服务端**（忽略 project、兼容老 wire）→ 跑**数据迁移** → 再发**新客户端**。
  顺序颠倒会出现"新客户端打老服务端"或"迁移前新服务端读不到旧 pk"的窗口。
- **C-2 零数据丢失**：任何一步不得使已激活卡的 `param_key` 解不开；迁移工具须先 dry-run、可回滚（保留旧行或备份）。
- **C-3 HMAC 常量冻结**：`"fengshen"` 作为 ReactivateProof 协议常量被显式注释锁定，后续任何人不得以"去 project"为名再改它。
- **C-4 audit 表 append-only**：迁移在既有 IAM（Put/Query）内完成（回填式）；如需 purge 旧行须**显式、临时**放宽 IAM 并事后收回。
- **C-5 服务端改动需重新部署 Lambda**：`powershell -File installer/card_server/deploy.ps1`（不带 `-First`，仅更新代码）；
  迁移工具单独运行。
- **C-6 提交规约**：spec 三件套随代码提交，等用户明确指令再提交（见记忆：Git 提交与推送规约）。
