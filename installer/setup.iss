; 峰神引擎-切片生成器 Windows 安装包(Inno Setup 6)
; 构建: 先跑 build.ps1 产出 release\, 再 ISCC installer\setup.iss
; 产物: installer\output\峰神引擎-切片生成器-Setup-2.3.0.exe

#define MyAppName "峰神引擎-切片生成器"
#define MyAppVersion "2.9.0"
#define MyAppPublisher "峰神引擎"
#define MyAppExeName "fengshen-slicer-ui.exe"

[Setup]
AppId={{B7E2A1C4-3F5D-4E8A-9C6B-2D1F0A8E7B3C}
AppName={#MyAppName}
AppVersion={#MyAppVersion}
AppPublisher={#MyAppPublisher}
; 免管理员:装到用户目录
DefaultDirName={localappdata}\Programs\FengshenSlicer
DefaultGroupName={#MyAppName}
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
OutputDir=installer\output
OutputBaseFilename=峰神引擎-切片生成器-Setup-{#MyAppVersion}
Compression=lzma2/max
SolidCompression=yes
WizardStyle=modern
SetupIconFile=src\user_client\frontend\windows\runner\resources\app_icon.ico
UninstallDisplayIcon={app}\{#MyAppExeName}
; 源目录:发布包 release\user\(相对本脚本所在 installer\ 目录)
SourceDir=..

[Languages]
Name: "chinesesimplified"; MessagesFile: "installer\ChineseSimplified.isl"

[Tasks]
Name: "desktopicon"; Description: "创建桌面快捷方式"; GroupDescription: "附加任务:"

[Files]
; 排除运行时产物(锁/配置/批次库/缓存/已生成视频)
Source: "release\user\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs; \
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
