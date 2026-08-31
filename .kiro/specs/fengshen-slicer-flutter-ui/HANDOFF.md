# 交接文档：Flutter 商用 UI 改造(2026-08-31)

> 换电脑续做时先读这份。规格三件套装在同目录(requirements.md / design.md / tasks.md),tasks.md 复选框是最新进度。

## 当前状态

- **全部完成（含 7.3）**。release\ 已一键构建并验收：UI 双击启动自动拉起引擎、引擎/子进程零窗口、真素材（捕蟹王 52 集）回归出片成功（980s、484MB、色带+文字正常）
- `go test ./...`(全绿)、`flutter analyze`(零问题)、`flutter test`(7 项全过)
- 本机（RTX 4060 Ti）验收补充：真素材回归用默认 h264_nvenc 正常；产物音频尾部比视频短 ~0.9s 是 AAC 帧粒度既有现象（工作流文档已注明），非本次回归引入

## 本机环境差异（相对旧机）

- Go：系统级 go1.25.5（GOTOOLCHAIN 钉住），不在 `W:\tools\goroot`；build.ps1 的 PATH 前置不存在会自动落到系统 Go，无需改
- Flutter SDK：`C:\flutter`（不在 `W:\tools\flutter`），跑 build.ps1 前 `PATH` 前置 `C:\flutter\bin` 即可
- 开发者模式：已开（HKLM AppModelUnlock\AllowDevelopmentWithoutDevLicense=1，经 UAC 提权写入）
- 工作副本在 `W:\localhost\fengshen-slicer`（非约定的 `W:\github.com\aura-bootstrap\video_slicer`，origin 已配好可直接 push）
- ffmpeg：本机驱动 596.49 只能用 n8.0 构建（9.x/8.1 要驱动≥610）；release\bin\ 已放好

## 新机器环境搭建(一次性)

1. **Go**:解压到 `W:\tools\goroot`(或任意位置,加 PATH)。仓库约定见 [[repo-url-to-local-path]]:克隆到 `W:\github.com\aura-bootstrap\video_slicer`
2. **Flutter SDK**:stable zip 解压到 `W:\tools\flutter`,`W:\tools\flutter\bin` 加 PATH
3. **VS 生成工具 2022**:VCTools 工作负载(MSVC v143 + Windows SDK)。`flutter doctor` 里 Visual Studio 项打勾即可
4. **开发者模式**:必须开(设置 → 系统 → 开发者选项 → 开发人员模式),否则 `flutter build windows` 报"Building with plugins requires symlink support"。无管理员时可弹 UAC 提权写注册表 `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\AppModelUnlock\AllowDevelopmentWithoutDevLicense=1`
5. **w64devkit**(可选):旧 Fyne UI(`cmd/fengshen-slicer`)是 CGO 的,编译/跑全量 `go test` 需要 gcc;纯引擎 `cmd/fengshen-engine` 不需要
6. **网络**:下载大文件走本机代理([[network-proxy-fallback]])

## 关键设计决策(为什么这么写)

- **引擎隐身**:`fengshen-engine.exe` 用 `-ldflags='-H=windowsgui'` 构建(Windows GUI 子系统,OS 不给它建控制台);ffmpeg/ffprobe 经 `internal/ffmpeg/proc_windows.go` 的 `hiddenCommand()`(CREATE_NO_WINDOW)。Dart `Process.start` 没有 windowHidden 参数,别加回去
- **窗口标题中文**:`frontend/windows/runner/main.cpp` 是无 BOM 的 UTF-8,MSVC 按系统代码页(936)解码会炸。**中文必须写 `\uXXXX` 转义**,文件里别留任何非 ASCII 字符(C4819 警告被当错误)
- **最小窗口**:`win32_window.cpp` 的 `WM_GETMINMAXINFO` 限 1100×700
- **字段数量**:Go Config 反射叶子键 54 个 = 配置页 52 + 运行页 2,Dart 定义已与之 diff 对齐;规格里旧的"41 字段"是过时数字
- **license**:桩在 `internal/license`,读 exe 旁 license.json,缺失返回 trial;激活/验签 TODO 已标注,UI 卡片固定侧边栏左下角
