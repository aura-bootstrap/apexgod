; 峰神授权码管理端 Windows 安装包(Inno Setup 6)—— 管理端(授权码/参数/审计后台,连 billing_server)
; 构建: 先组装 release\admin_client\windows\, 再跑本目录 make.ps1
; 产物: installer\admin_client\output\峰神引擎-切片生成器-管理版-v3.0.0-installer.exe

#define MyAppName "峰神授权码管理端"
#define MyAppVersion "3.2.0"
#define MyAppBuild "3"
#define MyAppPublisher "峰神引擎"
#define MyAppExeName "fengshen_card_admin.exe"
#ifndef MyReleaseDir
#define MyReleaseDir "release\admin_client\windows"
#endif
#ifndef MyOutputDir
#define MyOutputDir "installer\admin_client\output"
#endif

[Setup]
; 独立 AppId:与用户版可并存安装
AppId={{BEE84E37-6BB7-4846-8EF6-61DB9CEDCFF0}
AppName={#MyAppName}
AppVersion={#MyAppVersion}
VersionInfoVersion={#MyAppVersion}.{#MyAppBuild}
VersionInfoProductVersion={#MyAppVersion}.{#MyAppBuild}
AppPublisher={#MyAppPublisher}
; 免管理员:装到用户目录(与用户版不同目录,可并存)
DefaultDirName={localappdata}\Programs\FengshenCardAdmin
DefaultGroupName={#MyAppName}
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
OutputDir={#MyOutputDir}
OutputBaseFilename=峰神引擎-切片生成器-管理版-v{#MyAppVersion}-installer
Compression=lzma2/max
SolidCompression=yes
WizardStyle=modern
SetupIconFile=src\admin_client\windows\runner\resources\app_icon.ico
UninstallDisplayIcon={app}\{#MyAppExeName}
; 源目录:发布包 release\admin_client\windows\(相对本脚本所在 installer\admin_client\ 目录上溯两级到仓根)
SourceDir=..\..

[Languages]
Name: "chinesesimplified"; MessagesFile: "installer\admin_client\ChineseSimplified.isl"

[Tasks]
Name: "desktopicon"; Description: "创建桌面快捷方式"; GroupDescription: "附加任务:"

[Files]
; 管理端服务地址固定线上；会话仅存内存，记住令牌与用户信息落应用私有目录，不存密码
Source: "{#MyReleaseDir}\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs

[Icons]
Name: "{group}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"
Name: "{group}\卸载 {#MyAppName}"; Filename: "{uninstallexe}"
Name: "{autodesktop}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; Tasks: desktopicon

[Run]
Filename: "{app}\{#MyAppExeName}"; Description: "立即运行 {#MyAppName}"; Flags: nowait postinstall skipifsilent
