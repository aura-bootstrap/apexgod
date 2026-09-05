# Design：admin-remember-login（根因与方案）

## 1. 现状与根因分析

「关进程即回登录页」的根因链（已真读代码定位）：

1. `src/card_server/internal/core/user.go:27` `sessionTTL = 12 * time.Hour`——会话令牌短命。
2. `crypto.go:339-351` 令牌 payload 仅 `{u, e, exp}`，无类型标记；`SignSession/VerifySession` 为唯一签发/验签入口。
3. `user.go:170` `ResolveSession` 是所有认证路由的唯一入口校验；无独立「长效令牌」通道。
4. `admin.go:42` 路由表仅 `login` 免认证，其余一律走 `ResolveSession`；无 renew/refresh 端点。
5. 客户端 `token_store_io.dart` 会话仅进程内存；`state.dart:28-36` 构造时 `loadAuth()` 为 null 即未登录；
   `main.dart:58` resume 仅在 `AdminShell.initState` 调用——未登录时无人触发启动还原。

故「记住登录态」必须同时动三处：**新令牌类型（kind）+ renew 端点 + 客户端持久化与启动还原**。

## 2. 修复/实现方案

### 2.1 服务端 card_server（Go）

**crypto.go**
- `sessionPayload` 增字段 `K string \`json:"k,omitempty"\``：空=普通会话（兼容在途旧令牌），`"r"`=记住令牌。
- 新增 `SignRemember(secret []byte, user string, epoch, exp int64) (string, error)`：与 SignSession 同构，仅 K="r"。
- `VerifySession` 不变（返回含 K 的 payload）。

**user.go**
- 常量 `rememberTTL = 30 * 24 * time.Hour`。
- `IssueRemember(u *User) (string, error)`：`SignRemember(s.SessionKey, u.Username, u.PassEpoch, now+rememberTTL)`。
- 抽取私有 `resolveUser(pl sessionPayload) (*User, error)`：查库核 status=active + pass_epoch 一致
  （原 ResolveSession 的查库段搬入，两路共用）。
- `ResolveSession` 增一行：`pl.K == "r"` → CodeUnauthorized（FR-2 隔离）。
- 新增 `ResolveRemember(ctx, authHeader) (*User, error)`：验签 + `pl.K != "r"` 拒绝 + 验期 + `resolveUser`。

**admin.go**
- `handleLogin` 成功响应 message JSON 增 `remember_token` 字段（IssueRemember；FR-1，仅增字段 C-3）。
- 路由分支（置于 `seg == "login"` 之后、会话中间件之前）：
  `case seg == "renew" && req.Method == "POST"` → `handleRenew`：
  `ResolveRemember` → `IssueSession` + `IssueRemember` → 返回
  `{token, remember_token, username, role}`（FR-3 旋转）。失败统一 `toResp(err)` → 401。

### 2.2 客户端 admin_client（Flutter）

**新增 remember_store 三件套**（沿用 `token_store.dart` 条件导入模式）
- `remember_store.dart`：`typedef Remembered = ({String token, String username, String role, String baseUrl, int savedAt});`
  + `export 'remember_store_io.dart' if (dart.library.js_interop) 'remember_store_web.dart';`
- `remember_store_io.dart`：
  - 模块级 `Directory? _dir; Remembered? _cached;`
  - `Future<void> rememberInit({String? overrideDirPath})`：解析目录（override 优先，否则
    `path_provider getApplicationSupportDirectory()`）→ 读 `remember.json` 入 `_cached`；
    任何异常 → `_dir=null/_cached=null`（降级，FR-4）。
  - `Remembered? loadRemembered()` 同步读 `_cached`。
  - `Future<void> saveRemembered(Remembered r)` / `clearRemembered()`：懒解析目录 + 写/删文件 + 更新 `_cached`；
    异常吞掉（降级 no-op）。测试经 `overrideDirPath` 注入临时目录，**不依赖插件通道**。
- `remember_store_web.dart`：全部 no-op（init 空、load null、save/clear 空）→ Web 行为零变化（非目标）。

**api.dart**
- `Session` 增第四位置参数 `this.rememberToken = ''`（const 兼容，_FakeApi 无需改）。
- `login()` 解析 `remember_token`。
- 新增 `Future<Session> renew()`：`_req('POST', '/admin/renew')`——Bearer 头复用构造参数 session
  （调用方以记住令牌构造临时 AdminApi：`(apiFactory ?? AdminApi.new)(baseUrl, rememberToken).renew()`）。

**state.dart**
- 新字段：`String? _rememberToken; bool booting;` 构造时 `booting = loadAuth() != null || loadRemembered() != null`；
  无会话时读 remembered → `_rememberToken`，且 baseUrl 优先级改为
  `env > loadBaseUrl() > remembered.baseUrl > onlineBaseUrl`。
- `resume()` 头部新增还原分支：`if (!loggedIn && _rememberToken != null)` → renew；
  成功：写回 `_session/_username/_role/_api=null` + `saveAuth` + `saveRemembered`(旋转新令牌) → 续走既有 me/项目流程；
  401/403：`clearRemembered() + _rememberToken=null`；其他异常：保留记住令牌；
  `finally { booting = false; notifyListeners(); }`（FR-5/FR-10）。无会话也无记住：`booting=false` 直接返回。
- `login()` 成功后：`saveRemembered((token: s.rememberToken, username:..., role:..., baseUrl: baseUrl, savedAt: now))`（FR-6）。
- `logout()`：增 `clearRemembered(); _rememberToken = null;`（FR-7）。
- `handleUnauthorized` **保持同步签名**（页面 12 处调用零改动）：
  401 且 `_rememberToken` 存在 → 启动 `_recoverViaRemember()`（异步、`_recovering` Future 去重）并 return true（吞本次失败，FR-8）；
  recover 内部：renew 成功 → 替换会话 + saveAuth + saveRemembered + notify；
  401/403 → clearRemembered + 本地登出；网络失败 → 仅本地登出（**保留**记住令牌，下次启动再试）。
  401 且无记住令牌 → 现状 `logout(revoke: false)`。

**main.dart**
- `AdminApp` 改 StatefulWidget：`initState` 统一 `st.resume().catchError((_) {})`；
  **移除** `AdminShell.initState` 的 resume 调用（避免双发；Web 刷新=应用重启，覆盖原场景）。
- home builder 三分支：`loggedIn → AdminShell`；`booting → Scaffold(body: Center(CircularProgressIndicator))`；
  否则 `LoginPage`（FR-10）。

**pubspec.yaml**：dependencies 增 `path_provider: ^2.1.0`（C-5）。

### 2.3 备选与取舍

| 备选 | 结论 | 理由 |
|---|---|---|
| 滑动续签 12h（refresh 端点） | 否 | 间隔 >12h（周末/长假）即失效，体验断裂（澄清轮已否） |
| 仅客户端持久化 12h 令牌 | 否 | 隔天首启必输密码，不达「保存密码」等效体验（澄清轮已否） |
| 记住令牌入系统钥匙串 | 否 | 令牌可吊销+30d 上限+私有目录，风险可控；避免原生插件（澄清轮已否） |
| 记住令牌独立 DynamoDB 表 | 否 | payload 含 pass_epoch 即免费获得全吊销路径，零存储零迁移 |
| handleUnauthorized 改 Future<bool> 自愈 | 否 | 波及 6 文件 12 处调用；同步签名+后台 recover 等价且零波及 |
| renew 写审计 | 否 | 每次启动一行审计噪声大；renew 不产生权限变化（FR-3 注明） |

## 3. 需验证的三性质

- **P1 复现现状**：改动前「关进程重启必回登录页」——由既有测试 `登录门禁` 等覆盖基线。
- **P2 修复正确**：AC-1..AC-7 逐条对应测试（见 tasks T4/T11/T13）。
- **P3 未改动行为不回归**：
  - Web sessionStorage 语义、不写 localStorage（T14 + web impl no-op 单测断言 load 恒 null）；
  - 12h 会话 TTL 与 ResolveSession 语义（既有 Go 测试 TestResolveSessionExpiry 等全绿）；
  - 登出吊销/乐观锁/角色分流（既有 flutter test 全绿，_FakeApi 无需改即证明 Session 兼容）；
  - 旧客户端兼容：login 响应仅增字段（T5 curl 双验：旧解析路径不受影响）。

## 4. 风险与边界

- 记住令牌失窃窗口 ≤30d，且每次 renew 旋转 + pass_epoch 全吊销兜底；文件仅用户私有目录。
- 离线启动：renew 网络失败 → 登录页（手动登录离线同样失败，与现状等效，FR-5 注明保留持久化）。
- 测试环境无 path_provider 插件：io impl 全路径 try/catch 降级 + `overrideDirPath` 注入，双保险。
- 并发 renew：`_recovering` 单飞；启动 renew 与 recover 不会并发（booting 期间页面不可操作）。
