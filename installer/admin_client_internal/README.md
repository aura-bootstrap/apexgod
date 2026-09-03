# admin_client_internal 安装包(Windows)

admin_client_internal 是管理端(admin_client)的内部版,源码由 admin_client 照抄而来。Flutter 三端(Windows/Web/Android)。Windows 端用 Inno Setup 打安装包;Web 端为静态文件直接托管;Android apk 缺 SDK 后补。

## Windows 安装包

- 独立 AppId,免管理员装到 `{localappdata}\Programs\FengshenCardAdminInternal`,与管理端正式版(admin_client)可并存。
- 安装包名带 `-内部版` 后缀以区分正式版;exe 二进制名仍为 `fengshen_card_admin.exe`(不改名,与正式版一致)。
- 管理端运行时不落盘(口令/服务地址仅存内存,导出走系统保存对话框),故 `[Files]` 无排除项、无 `[UninstallDelete]`。

构建流程:

1. 组装发布包:在 `src/admin_client_internal/` 下 `flutter build windows --release`,把 `build/windows/x64/runner/Release/` 产物拷入 `release/admin_client_internal/windows/`(exe 名即 `fengshen_card_admin.exe`,不改名)。
2. 编译:跑本目录 `make.ps1`(调 ISCC 编译 `setup.iss`)。
3. 产物:`installer/admin_client_internal/output/峰神卡密管理端-内部版-Setup-1.0.0.exe`,归集到仓根 `warehouse/`。

## 其余两端

- Web:`flutter build web --release` → 产物拷入 `release/admin_client_internal/web/`,静态托管,无安装包。
- Android:`flutter build apk --release`,本机缺 Android SDK,后补。
