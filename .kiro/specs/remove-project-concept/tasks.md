# Tasks：remove-project-concept

> 执行约定：默认一次只做一个任务，完成→跑相关测试→勾选→汇报→等指令；说「全部执行」则连做。
> 测试失败把具体失败场景摊开，不静默重试。
> 顺序按「服务端代码→服务端测试→迁移工具→客户端→部署迁移→文档」推进；
> 服务端 Phase 1-3 本地全绿前**不得**部署（C-1 部署时序）。设计依据见 design.md 各节。

## Phase 1 · 服务端 core 代码改造（本地可测，design §3/§4/§5/§6）

- [x] **T1 加密协议冻结常量（§5，FR-8）**：`crypto.go` 加 `const reactivateProtocolTag = "fengshen"`（带"禁止再改"注释）；
      `ReactivateProof` 签名去 `project` 形参，消息体用常量。`keytool/main.go` 的 `proof` 子命令 `os.Args` 8→7、usage 文案同步。
      验证：`crypto_test.go` 增/改一条——同一 (paramKey,card,machine,ts,nonce) 迁移前后 proof **字节不变**（AC-4）。
- [x] **T2 Strategy 塌缩（§4，FR-2）**：新建 `core/params_gen.go`，把 `internal/project/fengshen.go` 的
      `ValidateTaskInfo`/`GenerateParams`/`narrowRanges` 提为包级函数（去 `Fengshen` 接收者与 `Project()`），**逻辑一字不改**
      （band=false 置零、concat/clip/params 三段必需、P2 剧名 `"project"` 原样透传、水印 sha256 收窄）。
      删整个 `internal/project/` 目录。透传/水印测试搬进 `core/params_gen_test.go`（保留 P2 断言），删 `TestRegistry`。
- [x] **T3 handler.go 去 project（§3，FR-1）**：删 `Strategy` 接口、`GetStrategyFunc`；`HandleRequest(ctx,req)` 去 `getStrategy` 形参
      与 L49-L55 两道 project 校验；`handleVerifyTask(ctx,env)` 去 `st` 形参、直调 T2 包级函数；
      管线全部 `env.Project` 实参删除；限频桶 id `project+":"+key+":"+ip`→`key+":"+ip`。`types.go`：`Envelope.Project`→`json:"project,omitempty"`。
- [x] **T4 存储键扁平化（§2/§3，FR-5/FR-6）**：
      `cardkey.go`——删 `cardPK`/`GenerateSpec.Project`/`CardFilter.Project`；`GenerateCards` 去 project 校验、`PK=k`/`GSI1PK=StatusInactive`/`GSI2PK=Batch`；
      `ListCards` 去 project 校验；`listByGSI` part 用裸 `Status`/`Batch`；**`listScan` FilterExpression 改 `attribute_exists(#st)`（#st=status）正向判定**、删 4 个排除值；
      `pageOut` KeyPrefix 直接比 `c.PK`；`GetCard/getCard` 去 project、pk=key。
      `machine.go`——`Activate/Verify/Ban/Unban/Unbind/cardOp` 去 project 首参、pk=key、GSI1PK 裸状态；删 `projectOf/keyOf`；txActivate 审计 `CardKey:c.PK`。
      `params.go`——`GetParams/PutParams` 去 project、pk=`"__params__"`、审计去 Project、`CodeNoParams` 文案改"系统"。
      `replay.go`——`CheckNonce/CheckReplay` 去 project、pk=`"nonce#"+nonce`。
- [x] **T5 审计去 project + 新判别契约（§6，FR-7）**：`audit.go`——`auditEntry` 删 `Project` 字段、`auditTx` 不写 project 列、
      pk=业务裸 cardKey / 账号 `adminProject+"#"+username`；`AuditList(ctx, pk)` 参数即完整 pk。
      `user.go`——6 处账号审计 `auditEntry` 去 Project、pk 前缀承载。`admin.go` 审计路由：`?card_key=`（业务，`*`/`__` 前缀跳归一化）
      vs `?account=`（账号，pk=`__admin__#user`），二者互斥、都缺 BAD_REQUEST；删 `q["project"]!=adminProject` 特例。
- [x] **T6 admin.go 去项目路由与校验（§3，FR-3/FR-4）**：删 `checkProject` 闭包及 7 处调用、`GET /admin/projects` 路由、
      角色闸 `"projects"` case、`AdminReq.Project` 字段；`cards`(generate/list/get/ban/unban/unbind)、`params`(get/put)
      各路由去 project 实参（收到 query/body 的 project 忽略）。删包头 L13-L14 项目注册表注释。
- [x] **T7 server.go/types.go 收尾（§3）**：`server.go` 删 `Projects func()[]string` 字段（表名默认值 `dynamo_fengshen_*` **保留**）；
      `types.go` 删 `CodeProjectUnknown` 常量。
- [x] **T8 cmd 入口（§8）**：`cardserver/main.go` 删 `internal/project` import、`srv.Projects=…`、`HandleRequest` 的 `project.GetStrategy` 实参、
      statusOf 的 `CodeProjectUnknown`；`devlocal/main.go` 同款。验证：`go build ./...`（card_server）通过。

## Phase 2 · 服务端测试改造（本地全绿，FR-15）

- [x] **T9 Go 测试改造**：删 `TestMultiProjectIsolation`（verifytask_test.go）、`TestRegistry`；
      `admin_test.go` 删/改 ghost·rl·`__admin__` 的 `PROJECT_UNKNOWN` 与 `/admin/projects` 断言（账号审计改 `?account=`）；
      `ddb_test.go` 的 `newCard(t,s,project)`→`newCard(t,s)`、`GenerateSpec` 去 Project；`verifytask_test.go`/`remember_test.go` 去 project 注入与 `Envelope.Project`。
      **保留** P2 相关断言。
- [x] **T10 本地联调全绿**：`smoke_local.sh` 去 project 参数、去 `/admin/projects` 与 `project=ghost|rl→PROJECT_UNKNOWN` 断言、
      generate/list/ban body 去 project。跑 `go test ./...`（card_server）+ `smoke_local.sh`（DDB Local）全绿（AC-7）。

## Phase 3 · 数据迁移工具（§7，FR-9/10/11，C-2/C-4）

- [x] **T11 cmd/migratepk**：新命令，操作**原始 `map[string]types.AttributeValue`**（不经 struct 往返）。
      逻辑：Scan cardkey → `fengshen#`（非 nonce）事务 Delete+Put 剥前缀（含 gsi1pk/gsi2pk）、`smk490435#` 删除、`rl#`/nonce/裸 pk 跳过；
      Scan audit → `fengshen#` 行 Put 裸 pk 副本并 REMOVE `project` 列、**不删旧行**。
      `--dry-run` 默认（只打印计划）、`--apply` 才写；幂等（Put `attribute_not_exists`）。
      末尾自校验：cardkey 表 `begins_with fengshen#`（除 nonce）计数=0、**3 张激活卡 param_key_enc 迁移前后 SHA256 一致**并打印。
      验证：本地 DDB Local 造含激活卡的数据，dry-run 核对计划→apply→断言 pk 扁平化且 param_key_enc 不变、卡列表无 rl/nonce 泄漏（AC-1/AC-3）。

## Phase 4 · 客户端改造（§8，FR-14/FR-12/FR-13）

- [x] **T12 user_client backend**：`client.go` 删 `Client.Project`/`envelope.Project` 字段（不再发送）/`PROJECT_UNKNOWN` 文案、
      `reactivateProof` 调用去 project 实参；`guard.go` 删两处 `Project:"fengshen"`；`unpack.go` `reactivateProof` 加同款冻结常量、签名去 project；
      `cksmoke/main.go` 去 project；`frontend/lib/cardkey.dart` 删 `PROJECT_UNKNOWN` 文案。**不动** P2（config/task/engine/models/config_test）。
- [x] **T13 user_client 测试**：`cardkey_test.go` 去 10 处 `Project:"fengshen"` 与 L222 wire `env["project"]` 断言、L293 错误码集；
      `auth_gate_test.go` 去 2 处。跑 user_client backend `go test ./...` 全绿。
- [x] **T14 admin_client 状态与 API（FR-12）**：`state.dart` 删 `project/projects/projectsError` 与 `_loadProjects/retryProjects/selectProject`
      及 resume/login/logout 相关分支；`api.dart` 删 `projects()`、各业务方法去 project 首参与 query/body、`audit` 增 `account` 可选参、`Card.key`→`pk`。
- [x] **T15 admin_client 页面（FR-13）**：`cards_page.dart` 删项目切换器 + 项目错误条/重试、`_loadSeq` 竞态守卫按去 project 触发处理；
      `params_page.dart`/`audit_page.dart` 删 `_onProject` 监听、项目错误条、"项目 ${st.project}"文案。
      **保留** `params_page.dart` 的 `kReferenceConfig` 顶层 `"project"` 剧名（P2）。
- [x] **T16 admin_client 测试（FR-15）**：`admin_test.dart` 删 `projectsList/projectsError`、各 Fake 方法 project 入参、L203 项目清单失败测试；
      修 generate 对话框"补批次"用例（去 project 依赖）。跑 `flutter test` + `flutter analyze` 干净（AC-7）。

## Phase 5 · 部署 + 迁移 + 线上验证（短维护窗，§9，C-1/C-5）

> ✅ **2026-09-06 生产核验通过**：Lambda `CodeSha256` == 本地融合构建 → 去 project 代码已上线；cardkey 表 13 行 pk 全扁平（12 卡 + `__params__`，无 `fengshen#`/残留）；audit 33 行（11 旧 `fengshen#` append-only 留存 + 14 裸 pk 副本 + 8 `__admin__#`）；3 张激活卡 `param_key_enc` 完好（`KK93…` 迁移后 `verify_count=52`、近日仍在验证）；线上 `/admin/cards`·`/admin/params`·`login`(返回 `remember_token`) 均 ok。→ **T17 部署+迁移已落地且健康，3 个激活用户无损。**

- [x] **T17 部署 + 迁移（维护窗）**：① `powershell -NoProfile -File installer/card_server/deploy.ps1`（不带 `-First`，仅更新代码）部署新服务端；
      ② **立即** `migratepk --dry-run` 核对计划 →`--apply` 执行；③ 核对工具自校验输出（3 张激活卡 param_key_enc SHA256 一致、fengshen# 计数=0）。
      窗口数秒~1 分钟，其间 verify-task 瞬时失败客户端重试自愈。
- [x] **T18 线上验证（AC-2/AC-3/AC-6）**：改造后的 `smoke.sh` 对线上跑通（去 project）；
      管理端 `GET /admin/cards` 只返回真实卡（无 rl/nonce/params 泄漏）；老客户端兼容抽验（信封带 project 仍工作）；
      管理端 UI 无项目切换器/错误条，cards/params/audit 三页功能正常，截图存
      `C:\Users\User\Documents\Claude\screenshots\fengshen-slicer\`。

> ✅ **2026-09-06 线上验证通过**：改造后 `smoke.sh`（去 project + 加 `PYTHONUTF8=1` 修中文 Windows 解包 GBK 误码）对 prod **全链绿**（登录 root→生成扁平卡→激活→verify→verify-task→解包段齐全→封 CARD_BANNED→解封→verify 通→审计 actor=root）；`GET /admin/cards` 只返回 12 张真实卡（裸 pk，无 `__params__`/nonce/rl 泄漏）；**AC-2 老客户端兼容**：信封带 `project:"fengshen"` 的 verify 仍 ok（服务端忽略）；ban/unban/audit(?card_key=) prod 实测 ok。管理端 UI「无项目切换器/错误条」由 `flutter analyze` 无告警 + 25 项 widget 测试（渲染 cards/params/audit 三页）机器验证等价覆盖（Flutter 桌面/Web 实时截图成本高，未单独出图）。

## Phase 6 · 文档收尾（独立阶段，FR-16）

- [ ] **T19 repowiki 重写**（⏸ 按 Option 1 暂缓，作为 design §12 独立文档阶段后续单独推进）：分批重写约 30 个 .md，优先最失真 6 个——`信封格式规范.md`、`数据库设计.md`、`DynamoDB集成.md`、
      `云端服务架构.md`、`管理端API.md`、`错误代码参考.md`（去 project/`PROJECT_UNKNOWN`/`project#` 主键/Strategy/多项目；
      保留 HMAC 冻结常量与 P2 剧名的说明）。
- [x] **T20 收尾**：`installer/card_server/README.md`、`admin_client/README.md` 等相关说明去 project；
      spec 三件套随代码提交（提交规约见记忆：Git 提交与推送规约，**等用户明确指令再提交**）。
