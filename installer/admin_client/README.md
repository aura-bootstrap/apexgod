# admin_client 安装包(Windows)

admin_client 是 Flutter 三端管理端(Windows/Web/Android)。Windows 端用 Inno Setup 打安装包;Web 端为静态文件直接托管;Android apk 缺 SDK 后补。

## Windows 安装包

- 独立 AppId,免管理员装到 `{localappdata}\Programs\FengShenSlicerAdmin`,与用户版可并存。
- 登录用「用户名 + 密码」换无状态会话令牌(两级:root 只管账号、admin 只管业务);运行时不落盘(会话令牌/用户名/角色/服务地址仅存内存,不存密码;导出走系统保存对话框),故 `[Files]` 无排除项、无 `[UninstallDelete]`。

构建流程:

1. 组装发布包:在 `src/admin_client/` 下 `flutter build windows --release`,把 `build/windows/x64/runner/Release/` 产物拷入 `release/admin_client/windows/`(exe 名即 `fengshen_card_admin.exe`,不改名)。
2. 编译:跑本目录 `make.ps1`(调 ISCC 编译 `setup.iss`)。
3. 产物:`installer/admin_client/output/挂载生成器-管理版-v<版本>-installer.exe`,归集到仓根 `warehouse/`。

## 其余两端

- Web:`flutter build web --release` → 产物拷入 `release/admin_client/web/`,静态托管,无安装包。
- Android:`flutter build apk --release`,本机缺 Android SDK,后补。
