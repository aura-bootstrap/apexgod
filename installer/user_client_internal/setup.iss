; 峰神引擎-切片生成器(内部版)Windows 安装包(Inno Setup 6)—— 内部版(全参数面板可调,不连服务器)
; 构建: 先组装 release\user_client_internal\, 再跑本目录 make.ps1
; 产物: installer\user_client_internal\output\峰神引擎-切片生成器-内部版-Setup-2.9.0.exe

#define MyAppName "峰神引擎-切片生成器(内部版)"
#define MyAppVersion "2.9.0"
#define MyAppPublisher "峰神引擎"
#define MyAppExeName "fengshen-slicer-ui.exe"

[Setup]
; 与用户版不同的 AppId:两版可并存安装
AppId={{C9F3B2D5-4A6E-5F9B-AD7C-3E2F1B9D8C4D}
AppName={#MyAppName}
AppVersion={#MyAppVersion}
AppPublisher={#MyAppPublisher}
; 免管理员:装到用户目录(与用户版不同目录,可并存)
DefaultDirName={localappdata}\Programs\FengshenSlicerInternal
DefaultGroupName={#MyAppName}
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
OutputDir=installer\user_client_internal\output
OutputBaseFilename=峰神引擎-切片生成器-内部版-Setup-{#MyAppVersion}
Compression=lzma2/max
SolidCompression=yes
WizardStyle=modern
SetupIconFile=src\user_client_internal\frontend\windows\runner\resources\app_icon.ico
UninstallDisplayIcon={app}\{#MyAppExeName}
; 源目录:发布包 release\user_client_internal\(相对本脚本所在 installer\user_client_internal\ 目录上溯两级到仓根)
SourceDir=..\..

[Languages]
Name: "chinesesimplified"; MessagesFile: "installer\user_client_internal\ChineseSimplified.isl"

[Tasks]
Name: "desktopicon"; Description: "创建桌面快捷方式"; GroupDescription: "附加任务:"

[Files]
; 排除运行时产物(锁/配置/批次库/缓存/已生成视频)
Source: "release\user_client_internal\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs; \
  Excludes: "app.lock,config.json,ui_settings.json,batches.db*,tasks.db*,workspace\*,output\*,*.log"

[Icons]
Name: "{group}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"
Name: "{group}\卸载 {#MyAppName}"; Filename: "{uninstallexe}"
Name: "{autodesktop}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; Tasks: desktopicon

[Run]
Filename: "{app}\{#MyAppExeName}"; Description: "立即运行 {#MyAppName}"; Flags: nowait postinstall skipifsilent

; 卸载时清掉运行时锁文件(用户产物 output/workspace 与配置保留)
[UninstallDelete]
Type: files; Name: "{app}\app.lock"
