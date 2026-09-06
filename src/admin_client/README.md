# fengshen_admin_client

峰神授权码管理端（Flutter，桌面 / Web 双端）。两级管理员：root 拥有所有功能管理权（账号 + 业务），admin 只管业务。

## 登录态与「记住登录」

- **绝不存密码**。桌面端持久化的是一枚服务端签发的**记住令牌**（kind=r，30 天有效，含 pass_epoch），
  落在应用私有目录 `remember.json`（Windows 为 `%APPDATA%\com.fengshen\fengshen_card_admin\`）；
  会话令牌（12h）只进内存与 `Authorization` 头，不落盘。
- **启动还原**：无内存会话但有记住令牌时，启动先显示加载页并调用 `POST /admin/renew`
  用记住令牌换发新会话并旋转新记住令牌，成功后直进主界面；记住令牌失效（过期 / 登出 / 改密 / 禁用）→ 回登录页并清除持久化；网络失败则保留持久化下次再试。
- **登出**：服务端吊销会话（bump pass_epoch，该账号所有在途令牌立即失效）并删除本地 `remember.json`。
- **在途自愈**：会话中途 401 且持有记住令牌时，后台单飞 renew 换发新会话，不掉登录。
- **Web 端**：记住登录态为非目标——`remember_store_web` 全 no-op，不写 localStorage；会话存 sessionStorage，关标签页即清，行为与引入本特性前一致。

## Getting Started

This project is a starting point for a Flutter application.

A few resources to get you started if this is your first Flutter project:

- [Learn Flutter](https://docs.flutter.dev/get-started/learn-flutter)
- [Write your first Flutter app](https://docs.flutter.dev/get-started/codelab)
- [Flutter learning resources](https://docs.flutter.dev/reference/learning-resources)

For help getting started with Flutter development, view the
[online documentation](https://docs.flutter.dev/), which offers tutorials,
samples, guidance on mobile development, and a full API reference.
