; 挂载生成器(管理版) Windows 安装包(Inno Setup 6)
; 构建: 先组装 release\admin_client\windows\, 再跑本目录 make.ps1
; 产物: installer\admin_client\output\挂载生成器-管理版-v3.0.0-installer.exe

#define MyAppName "挂载生成器(管理版)"
#define MyAppVersion "3.13.3"
#define MyAppBuild "17"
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
DefaultDirName={localappdata}\Programs\FengShenSlicerAdmin
DefaultGroupName={#MyAppName}
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
OutputDir={#MyOutputDir}
OutputBaseFilename=挂载生成器-管理版-v{#MyAppVersion}-installer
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
; 管理端服务地址固定线上；会话仅存内存，记住令牌与用户信息落用户目录 ~/.fengshen/slicer/admin，不存密码。
; 排除运行期残留(记住令牌/UI 偏好/资产索引/日志),避免本机凭据打进安装包污染全体用户。
; 配置/凭据/日志在用户目录而非 {app},卸载自动保留=重装继承。
Source: "{#MyReleaseDir}\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs; \
  Excludes: "app.lock,config.json,ui_settings.json,remember.json,remember-sandbox.json,assets_manifest.json,highlight-config.json,logs\*,*.log,.git,*\.git\*"

; 升级安装不删除旧版本遗留的文件:模型中心已外置,旧包里的中心与交付清单必须清掉,
; 否则升级用户会一直留着几十 MB 的死二进制。sidecar 只在带音色负载的旧包里存在。
[InstallDelete]
; 引擎可执行文件已更名为 engine.exe，升级时删除旧名，避免同时存在两个引擎。
Type: files; Name: "{app}\fengshen-engine.exe"
Type: filesandordirs; Name: "{app}\model-center"
Type: files; Name: "{app}\delivery.json"
Type: files; Name: "{app}\resource-layout.json"
Type: files; Name: "{app}\toolchain.json"
Type: files; Name: "{app}\build-results.json"
Type: files; Name: "{app}\source-inputs.lock.json"
Type: files; Name: "{app}\compiler-inputs.lock.json"

[Icons]
Name: "{group}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"
Name: "{group}\卸载 {#MyAppName}"; Filename: "{uninstallexe}"
Name: "{autodesktop}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; Tasks: desktopicon

[Run]
Filename: "{app}\{#MyAppExeName}"; Description: "立即运行 {#MyAppName}"; Flags: nowait postinstall skipifsilent

