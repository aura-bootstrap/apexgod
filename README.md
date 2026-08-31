# 峰神引擎-切片生成器

短剧视频去重批量生成工具：把按集命名的 mp4 素材按序拼接（自动检测并去除相邻集重复段），
再批量生成 28 维深度去重版本的成片。Go + Fyne 单 exe 桌面软件，全部参数界面配置，不依赖 Python。

## 功能

- 素材扫描（正则匹配集数、数字排序）、时长探测缓存
- 相邻两集重叠段自动检测（抽帧 aHash + 后缀=前缀对齐）
- 拼接母带（分段重编码 + concat 重编码重建时间轴，断点复用）
- 28 维参数去重（画面微调/色带/顶部文字/滚动字幕/音频微调），参数哈希+内容哈希全局查重
- 单实例多协程并行出片，进度实时显示，断点续跑
- ffmpeg 界面内置下载（n8.0/9.x 两档，注明驱动要求）
- 无界面模式：`峰神引擎-切片生成器.exe -headless -target N`

## 构建

```bat
:: 需要 go1.25 + CGO gcc（推荐 w64devkit 便携包）
go build -trimpath -ldflags="-s -w -H=windowsgui" -o fengshen-slicer.exe ./cmd/fengshen-slicer
:: 带 Explorer 图标资源：
fyne package -os windows -icon internal/ui/assets/icon.png -name 峰神引擎-切片生成器 -src cmd/fengshen-slicer
```

## 测试

```bat
go test ./...
go test -race ./...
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
