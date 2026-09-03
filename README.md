# 峰神引擎-切片生成器

短剧视频去重批量生成工具：把按集命名的 mp4 素材按序拼接（自动检测并去除相邻集重复段），
再批量生成 28 维深度去重版本的成片。Go 引擎 + Flutter 桌面壳，全部参数界面配置，不依赖 Python。

## 目录结构

- `src/user_client/backend/` — Go 引擎（`cmd/fengshen-engine` + `internal/*`，HTTP/SSE 服务，隐身子进程）
- `src/user_client/frontend/` — Flutter 桌面壳（任务/运行/配置/编码页，自动拉起引擎）
- `src/card_server/` — 卡密授权与参数下发服务（Go 单 Lambda，provided.al2023 + DynamoDB 双表）
- `src/admin_client/` — 卡密管理端（Flutter 单代码库，Windows/Web/Android 三端）
- `installer/` — Inno Setup 安装包脚本（`setup.iss` + `make.ps1` 一键出包）
- `designs/` — 界面设计稿（HTML 原型）

## 授权与激活

- 首次启动需输入卡密激活（四段 `XXXX-XXXX-XXXX-XXXX`，输入自动分组大写）；未激活不能创建/运行任务。
- 激活绑定本机机器码，一卡一机；换机先在管理端解绑。
- 核心参数（拼接/切割/去重秘方）不落本机：每次运行任务时由服务器按任务加密下发到内存，本地配置页这三组为只读说明。
- 断网时任务拒绝启动并给出重试提示；卡密到期/被封禁时错误提示含中文自救指引。
- 管理端使用见 `src/admin_client/`（生成/封卡/解绑/审计/参数更新）；给最终用户的说明见 `docs/卡密一页纸.md`。

## 功能

- 素材扫描（正则匹配集数、数字排序）、时长探测缓存
- 相邻两集重叠段自动检测（抽帧 aHash + 后缀=前缀对齐）
- 拼接母带（分段重编码 + concat 重编码重建时间轴，断点复用）
- 28 维参数去重（画面微调/色带/顶部文字/滚动字幕/音频微调），参数哈希+内容哈希全局查重
- 任务体系：多任务队列自动逐个运行，单实例多协程并行出片，进度实时显示，断点续跑
- 容器声明时长改写（MP4/MOV box 改写，对齐浅层检测）
- ffmpeg 内置（n8.0），免手动下载
- 无界面模式：`fengshen-engine.exe -headless -target N`

## 构建

```powershell
# 一键:Go 引擎 + Flutter 壳 → release\user\ 单目录包(默认用户版;internal 版在 release\internal\)
powershell -ExecutionPolicy Bypass -File build.ps1

# 手动(需要 go1.25 + CGO gcc,推荐 w64devkit 便携包)
cd src\user_client\backend
go build -trimpath -ldflags="-s -w -H=windowsgui" -o ..\..\..\release\user\fengshen-engine.exe .\cmd\fengshen-engine
cd ..\frontend
flutter build windows --release
```

### 构建变体(flavor)

- **用户版(默认发布物)**:仅 INFO 级进度日志,debug 条目编译期丢弃,用户不可自行切换。
- **内部版(排障用)**:引擎加 `-X fengshen-slicer/internal/build.Flavor=internal` ldflags 注入,
  保留 DEBUG 级完整日志;启动时 SSE/日志文件可见一条「构建变体: internal」debug 记录。

```powershell
# 内部版引擎
go build -trimpath -ldflags="-s -w -H=windowsgui -X fengshen-slicer/internal/build.Flavor=internal" -o ..\..\..\release\internal\fengshen-engine.exe .\cmd\fengshen-engine
```

两种 flavor 的日志均经脱敏(卡密前4后4、机器码前8、密钥/IV 不出现),
本地滚动日志在 `<exe目录>\logs\` (4MB 滚动,留 10 个)。

### 版本号

单一来源为仓根 `VERSION` 文件;改版本号后跑 `tools/sync_version.sh`
同步 installer/pubspec/UI 常量三处。

### cardserver(授权服务)

```powershell
cd src\card_server
# 交叉编译 provided.al2023 arm64 静态二进制并打包 zip(发布=zip 直传 update-function-code)
$env:GOOS='linux'; $env:GOARCH='arm64'; $env:CGO_ENABLED='0'
go build -trimpath -ldflags="-s -w" -o dist\bootstrap .\cmd\cardserver
```

本地开发:`go run ./cmd/mktables` 建表(DynamoDB Local)+ `go run ./cmd/devlocal` 起 :18090。

## 测试

```bash
cd src/user_client/backend && go test ./... && go test -race ./...
cd src/user_client/frontend && flutter test
```

## 安装包（Windows installer）

```powershell
# 一键:构建 release\ + 编译安装包(需 Inno Setup 6, ISCC 在 PATH 或 W:\localhost\tools\InnoSetup6)
powershell -ExecutionPolicy Bypass -File installer\make.ps1
# 产物: installer\output\峰神引擎-切片生成器-Setup-<版本>.exe
```

安装包为中文向导（欢迎→目录→快捷方式→完成），免管理员装到用户目录（`%LOCALAPPDATA%\Programs\FengshenSlicer`），
含桌面/开始菜单快捷方式与卸载器。脚本：`installer\setup.iss`。

## 工作流

完整流程与参数说明见 `C:\Users\User\Documents\Claude\.kiro\specs\fengshen-slicer\`（requirements.md / design.md / tasks.md）。
