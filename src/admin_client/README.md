# fengshen_admin_client

挂载生成器(管理版)（Flutter + 本地 Go 引擎）。两级管理员：root 拥有所有功能管理权（账号 + 业务），admin 只管业务。

## 引擎与登录态

- Flutter 只连接同目录 `engine.exe` 暴露的回环地址，所有管理后端请求、上游会话与记住令牌均由引擎承载；Flutter 只持有随机本地会话句柄。
- **绝不存密码**。引擎将记住令牌持久化到引擎 exe 旁（客户端安装目录）`remember.json`；沙盒运行环境使用独立 `remember-sandbox.json`；旧 `%APPDATA%\FengshenCardAdmin` 记录在启动时自动迁移。
- **启动还原与在途自愈**：引擎使用记住令牌换发上游会话；业务请求遇到 401 时，由引擎续期并重放原请求。最终鉴权失败才由 Flutter 清理本地登录界面。
- **登出**：主动登出由引擎吊销上游会话并清除记住令牌；最终 401 的本地清理不重复请求上游。
- 配置写入冲突由引擎读取最新版本并随冲突响应返回，Flutter 不另行补偿请求。

## Getting Started

This project is a starting point for a Flutter application.

A few resources to get you started if this is your first Flutter project:

- [Learn Flutter](https://docs.flutter.dev/get-started/learn-flutter)
- [Write your first Flutter app](https://docs.flutter.dev/get-started/codelab)
- [Flutter learning resources](https://docs.flutter.dev/reference/learning-resources)

For help getting started with Flutter development, view the
[online documentation](https://docs.flutter.dev/), which offers tutorials,
samples, guidance on mobile development, and a full API reference.
