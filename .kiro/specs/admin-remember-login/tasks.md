# Tasks：admin-remember-login

> 执行约定：默认一次只做一个任务，完成→跑相关测试→勾选→汇报→等指令；说「全部执行」则连做。
> 测试失败把具体失败场景摊开，不静默重试。

## 服务端 card_server

- [x] **T1 crypto.go 记住令牌签名**：`sessionPayload` 增 `K string \`json:"k,omitempty"\``；
      新增 `SignRemember`（K="r"，其余与 SignSession 同构）。
      测试（user_test.go 或 crypto 测试）：签/验往返 ok、K 字段往返、篡改签名 verify=false。
- [x] **T2 user.go 校验双通道**：`rememberTTL=30d` 常量；`IssueRemember`；抽 `resolveUser(pl)` 共用查库段；
      `ResolveSession` 拒绝 K="r"；新增 `ResolveRemember`（仅 K="r"）。
- [x] **T3 admin.go 路由**：`handleLogin` 响应 message 增 `remember_token`；
      新增 `seg=="renew" && POST` 分支（login 之后、会话中间件之前）→ `handleRenew`
      （ResolveRemember → IssueSession + IssueRemember → `{token, remember_token, username, role}`）。
- [x] **T4 Go 测试（P2/P3）**：
      ① renew 成功且记住令牌旋转（新旧 remember_token 不同、均可验签）；
      ② bump pass_epoch（登出/改密）后 renew → 401；
      ③ 禁用账号 renew → 401；④ 过期记住令牌 renew → 401；
      ⑤ 普通会话令牌调 renew → 401；⑥ 记住令牌调 /admin/me → 401（FR-2 双向隔离）；
      ⑦ 旧格式令牌（无 k 字段）调 /admin/me → 仍通过（兼容 C-3）。
      跑 `go test ./...`（card_server 目录）全绿。
- [x] **T5 本地联调**：`devlocal` 起服务，curl 走 login → 取 remember_token → renew → 新 token 调 me；
      并确认旧客户端解析路径（只读 token/username/role）不受增字段影响。

## 客户端 admin_client

- [x] **T6 依赖**：pubspec 增 `path_provider: ^2.1.0`；`flutter pub get`。
- [x] **T7 remember_store 三件套**：`remember_store.dart`（typedef Remembered + 条件导出）、
      `remember_store_io.dart`（rememberInit({overrideDirPath})/load/save/clear，全路径 try-catch 降级）、
      `remember_store_web.dart`（全 no-op）。
      单测（新文件 remember_store_test.dart 或并入 admin_test）：临时目录 save→load 往返、
      clear→load null、损坏 JSON→load null 不抛、web impl 不测（no-op 由 T14 冒烟）。
- [x] **T8 api.dart**：`Session` 增第四位置参数 rememberToken（默认 ''）；login 解析 remember_token；
      新增 `renew()`。_FakeApi 增 `renewError`/`lastRenewToken`/可配置返回（记住令牌旋转模拟）。
- [x] **T9 state.dart**：构造读 remembered + baseUrl 优先级 + booting 初值；resume 还原分支（含旋转回写、
      401 清/网络保留、finally 复位 booting）；login 存；logout 清；
      handleUnauthorized 同步签名 + `_recoverViaRemember()` 单飞自愈（FR-8）。
- [x] **T10 main.dart**：AdminApp 改 StatefulWidget（initState 统一 resume）；home 三分支（Shell/booting splash/Login）；
      移除 AdminShell.initState 的 resume；main() 增 `await rememberInit()`。
- [x] **T11 Flutter 测试（P2）**：
      ① 启动直进：seed remember 记录（overrideDir 临时目录）→ pump AdminApp → splash 后 Shell，renew 被调且新令牌回写；
      ② renew 401 → 登录页 + 持久化已清；③ 登出 → 持久化已清；
      ④ 在途 401 自愈：登录后注入 meError=401 + resume/操作触发 handleUnauthorized → renew 成功 → 仍 loggedIn、会话已换；
      ⑤ 网络失败启动：renew 抛 NETWORK → 登录页但持久化保留；
      ⑥ 既有 15 个测试全绿（P3，_FakeApi 默认 rememberToken='' 时 login 不存记录→行为同现状）。
      跑 `flutter test` + `flutter analyze` 干净。
- [x] **T12 桌面实机（AC-1/AC-2/AC-5）**：Debug 构建运行 → 登录 → 杀进程 → 重启直进主界面（截图）；
      登出 → 重启回登录页 + 检查 remember.json 已删；截图存
      `C:\Users\User\Documents\Claude\screenshots\fengshen-slicer\`。

## 发布与回归

- [x] **T13 部署 Lambda**：`powershell -File installer\card_server\deploy.ps1`（不带 -First，仅更新代码）；
      部署后线上 smoke（test/smoke.sh 或手动）：login/renew/me 链路 + 旧客户端兼容抽验。
- [x] **T14 Web 冒烟（AC-6）**：`flutter build web` 起本地服务 → 登录 → DevTools 确认无 localStorage 写入、
      关标签会话即清；行为与现状一致。
- [x] **T15 收尾**：spec 三件套随代码一并提交（提交规约见记忆：Git 提交与推送规约，等用户指令再提交）；
      更新 README（admin_client）登录态说明一段。
