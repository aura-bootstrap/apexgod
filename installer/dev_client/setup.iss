; 峰神引擎-切片生成器(开发版)Windows 安装包(Inno Setup 6)—— 开发版(全参数面板可调,不连服务器)
; 构建: 先组装 release\dev_client\, 再跑本目录 make.ps1
; 产物: installer\dev_client\output\峰神引擎-切片生成器-开发版-v3.0.0-installer.exe

#define MyAppName "峰神引擎-切片生成器(开发版)"
#define MyAppVersion "3.5.0"
#define MyAppBuild "6"
#define MyAppPublisher "峰神引擎"
#define MyAppExeName "fengshen-slicer-ui.exe"
#ifndef MyReleaseDir
#define MyReleaseDir "release\dev_client"
#endif
#ifndef MyOutputDir
#define MyOutputDir "installer\dev_client\output"
#endif

[Setup]
; 与用户版不同的 AppId:两版可并存安装
AppId={{C9F3B2D5-4A6E-5F9B-AD7C-3E2F1B9D8C4D}
AppName={#MyAppName}
AppVersion={#MyAppVersion}
VersionInfoVersion={#MyAppVersion}.{#MyAppBuild}
VersionInfoProductVersion={#MyAppVersion}.{#MyAppBuild}
AppPublisher={#MyAppPublisher}
; 免管理员:装到用户目录(与用户版不同目录,可并存)
DefaultDirName={localappdata}\Programs\FengshenSlicerInternal
DefaultGroupName={#MyAppName}
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
OutputDir={#MyOutputDir}
OutputBaseFilename=峰神引擎-切片生成器-开发版-v{#MyAppVersion}-installer
Compression=lzma2/max
SolidCompression=yes
; 音色 sidecar(venv+seed-vc 模型约 8.6GB)进包后超单 exe 4.2GB 上限,必须分卷;
; 2GB/卷同时兼顾 GitHub Release 单资产 2GB 上限。负载小(无 sidecar)时仍只产单 exe。
DiskSpanning=yes
DiskSliceSize=2000000000
WizardStyle=modern
SetupIconFile=src\dev_client\frontend\windows\runner\resources\app_icon.ico
UninstallDisplayIcon={app}\{#MyAppExeName}
; 源目录:发布包 release\dev_client\(相对本脚本所在 installer\dev_client\ 目录上溯两级到仓根)
SourceDir=..\..

[Languages]
Name: "chinesesimplified"; MessagesFile: "installer\dev_client\ChineseSimplified.isl"

[Tasks]
Name: "desktopicon"; Description: "创建桌面快捷方式"; GroupDescription: "附加任务:"

[Files]
; 排除运行时产物(锁/配置/批次库/缓存/已生成视频)
; Inno 的 Excludes 裸文件名与 dir\* 模式匹配任意深度,会误伤 sidecar 依赖树
; (prompt_toolkit\output\*、hydra\conf\hydra\output\*、各模型 config.json),故 sidecar 交给下面单独一条。
Source: "{#MyReleaseDir}\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs; \
  Excludes: "app.lock,config.json,ui_settings.json,batches.db*,tasks.db*,workspace\*,output\*,*.log,.git,*\.git\*,sidecar,sidecar\*"
; sidecar 是第三方依赖树与模型权重,只排 .git(只读 packfile 会让 Inno 替换失败并整体回滚)
Source: "{#MyReleaseDir}\sidecar\*"; DestDir: "{app}\sidecar"; Flags: ignoreversion recursesubdirs createallsubdirs skipifsourcedoesntexist; \
  Excludes: ".git,*\.git\*"

[Icons]
Name: "{group}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"
Name: "{group}\卸载 {#MyAppName}"; Filename: "{uninstallexe}"
Name: "{autodesktop}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; Tasks: desktopicon

[Run]
Filename: "{app}\{#MyAppExeName}"; Description: "立即运行 {#MyAppName}"; Flags: nowait postinstall skipifsilent

; 卸载清理 V3 数据根与 V2 根锁,不删除配置或授权数据
[UninstallDelete]
Type: files; Name: "{app}\v3\app.lock"
Type: files; Name: "{app}\app.lock"
