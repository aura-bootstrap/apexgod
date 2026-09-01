# 峰神引擎-切片生成器

短剧视频去重批量生成工具：把按集命名的 mp4 素材按序拼接（自动检测并去除相邻集重复段），
再批量生成 28 维深度去重版本的成片。Go 引擎 + Flutter 桌面壳，全部参数界面配置，不依赖 Python。

## 目录结构

- `backend/` — Go 引擎（`cmd/fengshen-engine` + `internal/*`，HTTP/SSE 服务，隐身子进程）
- `frontend/` — Flutter 桌面壳（任务/运行/配置/编码页，自动拉起引擎）
- `installer/` — Inno Setup 安装包脚本（`setup.iss` + `make.ps1` 一键出包）
- `designs/` — 界面设计稿（HTML 原型）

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
# 一键:Go 引擎 + Flutter 壳 → release\ 单目录包
powershell -ExecutionPolicy Bypass -File build.ps1

# 手动(需要 go1.25 + CGO gcc,推荐 w64devkit 便携包)
cd backend
go build -trimpath -ldflags="-s -w -H=windowsgui" -o ..\release\fengshen-engine.exe .\cmd\fengshen-engine
cd ..\frontend
flutter build windows --release
```

## 测试

```bash
cd backend && go test ./... && go test -race ./...
cd frontend && flutter test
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
