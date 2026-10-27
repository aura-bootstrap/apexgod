; 峰神引擎-切片生成器 Windows 安装包(Inno Setup 6)—— 用户版(授权码鉴权,核心参数服务端下发)
; 构建: 先组装 release\user_client\, 再跑本目录 make.ps1
; 产物: installer\user_client\output\峰神引擎-切片生成器-用户版-v3.0.0-installer.exe(+ -1.bin…-N.bin 分卷)

#define MyAppName "峰神引擎-切片生成器"
#define MyAppVersion "3.0.0"
#define MyAppBuild "1"
#define MyAppPublisher "峰神引擎"
#define MyAppExeName "fengshen-slicer-ui.exe"
#ifndef MyReleaseDir
#define MyReleaseDir "release\user_client"
#endif
#ifndef MyOutputDir
#define MyOutputDir "installer\user_client\output"
#endif

[Setup]
AppId={{B7E2A1C4-3F5D-4E8A-9C6B-2D1F0A8E7B3C}
AppName={#MyAppName}
AppVersion={#MyAppVersion}
VersionInfoVersion={#MyAppVersion}.{#MyAppBuild}
VersionInfoProductVersion={#MyAppVersion}.{#MyAppBuild}
AppPublisher={#MyAppPublisher}
; 免管理员:装到用户目录
DefaultDirName={localappdata}\Programs\FengshenSlicer
DefaultGroupName={#MyAppName}
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
OutputDir={#MyOutputDir}
OutputBaseFilename=峰神引擎-切片生成器-用户版-v{#MyAppVersion}-installer
Compression=lzma2/max
SolidCompression=yes
; 音色 sidecar(venv+seed-vc 模型约 8.6GB)进包后超单 exe 4.2GB 上限,必须分卷;
; 2GB/卷同时兼顾 GitHub Release 单资产 2GB 上限。负载小(无 sidecar)时仍只产单 exe。
DiskSpanning=yes
DiskSliceSize=2000000000
WizardStyle=modern
SetupIconFile=src\user_client\frontend\windows\runner\resources\app_icon.ico
UninstallDisplayIcon={app}\{#MyAppExeName}
; 源目录:发布包 release\user_client\(相对本脚本所在 installer\user_client\ 目录上溯两级到仓根)
SourceDir=..\..

[Languages]
Name: "chinesesimplified"; MessagesFile: "installer\user_client\ChineseSimplified.isl"

[Tasks]
Name: "desktopicon"; Description: "创建桌面快捷方式"; GroupDescription: "附加任务:"

[Files]
; 排除运行时产物(锁/配置/批次库/缓存/日志/已生成视频)与本地授权文件
; (cardkey.json/device_identity.json/license.json 是本机身份与激活态,DPAPI 绑定机器;打进安装包会污染全体用户)
Source: "{#MyReleaseDir}\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs; \
  Excludes: "app.lock,config.json,ui_settings.json,batches.db*,tasks.db*,cardkey.json,device_identity.json,license.json,workspace\*,output\*,logs\*,*.log,.git,*\.git\*"

[Icons]
Name: "{group}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"
Name: "{group}\卸载 {#MyAppName}"; Filename: "{uninstallexe}"
Name: "{autodesktop}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; Tasks: desktopicon

[Run]
Filename: "{app}\{#MyAppExeName}"; Description: "立即运行 {#MyAppName}"; Flags: nowait postinstall skipifsilent

; 卸载时清掉运行时锁文件(用户产物 output/workspace 与配置保留)
[UninstallDelete]
Type: files; Name: "{app}\app.lock"
