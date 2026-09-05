# Requirements：管理端记住登录态（admin-remember-login）

## 背景

原始诉求为「登录页增加保存密码」。经三轮澄清改案为：**不存密码，改为持久化登录态**——
服务端签发长效「记住令牌」，客户端持久化它，启动时换发短会话。
沿用既有安全原则：密码只对服务端发送一次换取会话令牌，任何形式不落盘
（见 `src/admin_client/lib/pages/login_page.dart`、`token_store_io.dart` 注释）。

现状关键事实：

- 服务端会话令牌 TTL = 12h（`src/card_server/internal/core/user.go` `sessionTTL`）。
- 令牌 = HMAC-SHA256 签名 payload `{u, e(pass_epoch), exp}`（`crypto.go` SignSession/VerifySession）。
- `ResolveSession` 验签 + 验期 + 查库核 status/pass_epoch；登出/改密/重置/禁用均 bump pass_epoch 即时吊销。
- 客户端会话：桌面/Android = 进程内存；Web = sessionStorage。关进程/关标签即回登录页。
- 无刷新/续签端点。

## 目标

- 桌面/Android 登录成功后，关进程再打开**直进主界面**（免重输密码），
  直到：主动登出 / 改密 / 被重置 / 被禁用 / 记住令牌过期（30 天）。
- 密码仍只发送一次、不落盘、不进日志、不进剪贴板。

## 非目标

- Web 端行为完全不变：sessionStorage 现状、关标签即清、不写 localStorage、不提供记住登录态。
- 登录页**不加**「记住登录态」勾选框（总是记住）。
- 不保存密码；不引入系统钥匙串（flutter_secure_storage）。
- 不改服务端 12h 会话 TTL；不新增吊销存储表。

## 功能需求

- **FR-1 长效记住令牌**：`/admin/login` 成功后响应额外携带 `remember_token`
  （30 天有效；与会话令牌同签名体系，payload 增 `kind=r` 标记 + pass_epoch）。
  普通会话令牌维持 12h 不变。
- **FR-2 kind 隔离**：会话校验（ResolveSession）拒绝 `kind=r` 令牌（记住令牌不得直接当会话用）；
  renew 端点只接受 `kind=r`。存量在途旧令牌（无 kind 字段）视为普通会话，兼容窗口 ≤12h 自然过期。
- **FR-3 换发端点**：`POST /admin/renew`，Bearer 记住令牌；验签 + 验期 + 查库核 status/pass_epoch；
  通过则签发新 12h 会话令牌 + **新 30d 记住令牌（旋转）**，返回 username/role。不做审计写入（例行操作）。
- **FR-4 客户端持久化**：桌面/Android 将 `{remember_token, username, role, base_url, saved_at}`
  写入应用私有目录（application support，Windows=%APPDATA% 子目录、Android=应用私有目录）
  单文件 `remember.json`；仅存一条记录（最近一次登录覆盖）。读/写/解析任何失败一律降级为
  「无记住记录」，不抛异常、不影响登录主流程。
- **FR-5 启动还原**：启动时存在记住记录 → 显示居中加载态（不闪登录页/主界面），后台 renew；
  成功 → 直进主界面并续走既有 resume 流程（me 验令牌 + 刷新角色 + admin 拉项目清单）；
  失败 401/403 → 清除持久化并落登录页；网络类失败 → **保留**持久化、落登录页（下次启动再试）。
- **FR-6 总是记住**：每次登录成功无条件覆盖写入持久化（Web 端写入为 no-op）。
- **FR-7 清除时机**：主动登出（无论服务端吊销成功与否）、改密成功后（经登出路径）、
  renew/recover 返回 401/403 → 清除持久化。
- **FR-8 在途会话 401 自愈**：app 连续开启超 12h 致会话过期 401 时，若存在记住令牌：
  后台异步 renew（并发去重），成功则替换会话并**吞掉本次 401**（调用方不显示错误，用户重试即成功）；
  失败按 FR-7 清除并本地登出。`handleUnauthorized` 保持同步签名，页面 12 处调用零改动。
- **FR-9 吊销即时性**：登出/改密/重置/禁用/删除仍经 pass_epoch bump 使记住令牌即时失效
  （payload 含 epoch，验签后查库核对），不新增吊销表。
- **FR-10 启动加载态**：booting 期间（有会话或有记住记录且 resume 未完成）home 显示居中
  CircularProgressIndicator；resume 结束（含失败）必须复位 booting 并 notifyListeners。

## 验收标准

- **AC-1** 登录 → 杀进程 → 重启 → 直进主界面，侧栏用户名/角色正确（截图留证）。
- **AC-2** 登出 → 重启 → 登录页；`remember.json` 不存在或内容已清空。
- **AC-3** 改密成功 → 重启 → 登录页。
- **AC-4** 账号被 root 禁用后，该端重启 → 登录页且持久化已清。
- **AC-5** 记住令牌过期（>30d 或手工篡改）→ 重启 → 登录页且持久化已清。
- **AC-6** Web 构建冒烟：不写 localStorage，关标签会话即清（行为与现状一致）。
- **AC-7** 在途会话过期 401（测试注入过期令牌）→ 下一次操作经 renew 自愈，不弹登录页、不显示错误条。
- **AC-8** 既有测试全绿：`flutter test`、`go test ./...`（card_server）、smoke 脚本。

## 约束

- **C-1** 密码不落盘/不进日志/不进剪贴板（继承既有原则，本需求不得回退）。
- **C-2** 记住令牌只存应用私有目录，不漫游、不放公共目录、不放工程目录。
- **C-3** 服务端向后兼容：login 响应仅**增字段**；旧客户端（不调 renew）行为不变；
  在途旧会话令牌自然过期前可用。
- **C-4** 服务端改动需重新部署 Lambda（`installer/card_server/deploy.ps1` 不带 `-First`）。
- **C-5** 新增客户端依赖仅 `path_provider`（官方 federated 插件）；不引入其他插件。
