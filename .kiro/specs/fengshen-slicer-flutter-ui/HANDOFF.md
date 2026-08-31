# 交接文档：Flutter 商用 UI 改造(2026-08-31)

> 换电脑续做时先读这份。规格三件套装在同目录(requirements.md / design.md / tasks.md),tasks.md 复选框是最新进度。

## 当前状态

- 任务 1-6 全部完成并验证;任务 7 仅剩 **7.3 release 打包完整跑一遍** 未做
- 合成素材端到端已跑通:2 片出片成功、SSE 事件齐全、运行期零控制台窗口
- `go test ./...`(全绿)、`flutter analyze`(零问题)、`flutter test`(7 项全过)

## 新机器环境搭建(一次性)

1. **Go**:解压到 `W:\tools\goroot`(或任意位置,加 PATH)。仓库约定见 [[repo-url-to-local-path]]:克隆到 `W:\github.com\aura-bootstrap\video_slicer`
2. **Flutter SDK**:stable zip 解压到 `W:\tools\flutter`,`W:\tools\flutter\bin` 加 PATH
3. **VS 生成工具 2022**:VCTools 工作负载(MSVC v143 + Windows SDK)。`flutter doctor` 里 Visual Studio 项打勾即可
4. **开发者模式**:必须开(设置 → 系统 → 开发者选项 → 开发人员模式),否则 `flutter build windows` 报"Building with plugins requires symlink support"。无管理员时可弹 UAC 提权写注册表 `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\AppModelUnlock\AllowDevelopmentWithoutDevLicense=1`(脚本参考旧机 `W:\tools\enable-devmode-elevated.ps1`)
5. **w64devkit**(可选):旧 Fyne UI(`cmd/fengshen-slicer`)是 CGO 的,编译/跑全量 `go test` 需要 gcc;纯引擎 `cmd/fengshen-engine` 不需要
6. **网络**:下载大文件走本机代理([[network-proxy-fallback]])

## 剩余步骤(换机后)

```powershell
cd W:\github.com\aura-bootstrap\video_slicer
# 7.3 一键发布(引擎 windowsgui + flutter release + 组装 release\)
powershell -ExecutionPolicy Bypass -File build.ps1
# 验收:双击 release\fengshen-slicer-ui.exe,跑一遍出片,确认无弹窗
```

- 真实素材回归:`W:\localhost\video_workflow` 在旧机上已不存在,素材就位后把项目页"素材目录"指向真实目录跑一次
- 本机无 N 卡时把编码页 codec 改为 `libx264`(nvenc 报 Cannot load cuMemAllocAsync)

## 关键设计决策(为什么这么写)

- **引擎隐身**:`fengshen-engine.exe` 用 `-ldflags='-H=windowsgui'` 构建(Windows GUI 子系统,OS 不给它建控制台);ffmpeg/ffprobe 经 `internal/ffmpeg/proc_windows.go` 的 `hiddenCommand()`(CREATE_NO_WINDOW)。Dart `Process.start` 没有 windowHidden 参数,别加回去
- **窗口标题中文**:`frontend/windows/runner/main.cpp` 是无 BOM 的 UTF-8,MSVC 按系统代码页(936)解码会炸。**中文必须写 `\uXXXX` 转义**,文件里别留任何非 ASCII 字符(C4819 警告被当错误)
- **最小窗口**:`win32_window.cpp` 的 `WM_GETMINMAXINFO` 限 1100×700
- **字段数量**:Go Config 反射叶子键 54 个 = 配置页 52 + 运行页 2,Dart 定义已与之 diff 对齐;规格里旧的"41 字段"是过时数字
- **license**:桩在 `internal/license`,读 exe 旁 license.json,缺失返回 trial;激活/验签 TODO 已标注,UI 卡片固定侧边栏左下角
