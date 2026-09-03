# admin_client 暂无安装包

admin_client 是 Flutter 三端管理端(Windows/Web/Android),目前直接以构建产物分发,未配 Inno 安装包。

- Windows 产物:`release/admin_client/windows/`(免安装,直接运行 fengshen_card_admin.exe)
- Web 产物:`release/admin_client/web/`
- Android apk:缺 Android SDK,后补

构建命令(在 `src/admin_client/` 下):`flutter build windows --release` / `flutter build web`
