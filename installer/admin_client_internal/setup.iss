; 峰神卡密管理端(内部版)Windows 安装包(Inno Setup 6)—— 管理端内部版(卡密/参数/审计后台,连 card_server)
; 构建: 先组装 release\admin_client_internal\windows\, 再跑本目录 make.ps1
; 产物: installer\admin_client_internal\output\峰神卡密管理端-内部版-Setup-1.0.0.exe

#define MyAppName "峰神卡密管理端(内部版)"
#define MyAppVersion "1.0.0"
#define MyAppPublisher "峰神引擎"
#define MyAppExeName "fengshen_card_admin.exe"

[Setup]
; 独立 AppId:与管理端正式版(admin_client)可并存安装
AppId={{E87BC279-D0DA-4DC3-80E7-56EBA6F8246D}
AppName={#MyAppName}
AppVersion={#MyAppVersion}
AppPublisher={#MyAppPublisher}
; 免管理员:装到用户目录(与正式版不同目录,可并存)
DefaultDirName={localappdata}\Programs\FengshenCardAdminInternal
DefaultGroupName={#MyAppName}
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
OutputDir=installer\admin_client_internal\output
OutputBaseFilename=峰神卡密管理端-内部版-Setup-{#MyAppVersion}
Compression=lzma2/max
SolidCompression=yes
WizardStyle=modern
SetupIconFile=src\admin_client_internal\windows\runner\resources\app_icon.ico
UninstallDisplayIcon={app}\{#MyAppExeName}
; 源目录:发布包 release\admin_client_internal\windows\(相对本脚本所在 installer\admin_client_internal\ 目录上溯两级到仓根)
SourceDir=..\..

[Languages]
Name: "chinesesimplified"; MessagesFile: "installer\admin_client_internal\ChineseSimplified.isl"

[Tasks]
Name: "desktopicon"; Description: "创建桌面快捷方式"; GroupDescription: "附加任务:"

[Files]
; 管理端运行时不落盘(口令/服务地址仅存内存,导出走系统保存对话框),无需排除运行时产物
Source: "release\admin_client_internal\windows\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs

[Icons]
Name: "{group}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"
Name: "{group}\卸载 {#MyAppName}"; Filename: "{uninstallexe}"
Name: "{autodesktop}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; Tasks: desktopicon

[Run]
Filename: "{app}\{#MyAppExeName}"; Description: "立即运行 {#MyAppName}"; Flags: nowait postinstall skipifsilent
