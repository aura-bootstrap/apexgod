; 挂载生成器(用户版) Windows 安装包(Inno Setup 6)
; 构建: 先组装 release\user_client\, 再跑本目录 make.ps1
; 产物: installer\user_client\output\挂载生成器-用户版-v3.0.0-installer.exe(+ -1.bin…-N.bin 分卷)

#define MyAppName "挂载生成器(用户版)"
#define MyAppVersion "3.13.0"
#define MyAppBuild "14"
#define MyAppPublisher "峰神引擎"
#define MyAppExeName "fengshen-slicer-ui.exe"
#ifndef MyReleaseDir
#define MyReleaseDir "release\user_client"
#endif
#ifndef MyOutputDir
#define MyOutputDir "installer\user_client\output"
#endif

[Setup]
AppId={{C3A91E64-72B5-4E6F-9E43-9D0E0C62A8F1}
AppName={#MyAppName}
AppVersion={#MyAppVersion}
VersionInfoVersion={#MyAppVersion}.{#MyAppBuild}
VersionInfoProductVersion={#MyAppVersion}.{#MyAppBuild}
AppPublisher={#MyAppPublisher}
; 免管理员:装到 V3 独立用户目录,与 V2 共存且卸载互不影响
DefaultDirName={localappdata}\Programs\FengshenSlicerV3
DefaultGroupName={#MyAppName}
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
OutputDir={#MyOutputDir}
OutputBaseFilename=挂载生成器-用户版-v{#MyAppVersion}-installer
Compression=lzma2/max
SolidCompression=yes
; 分卷设置保留:负载随资源包增长时仍可跨过单 exe 上限,小负载时 ISCC 只产单 exe。
; 2GB/卷同时兼顾 GitHub Release 单资产 2GB 上限。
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
; Inno 的 Excludes 裸文件名与 dir\* 模式匹配任意深度,故通配项只放运行期产物。
; 音色 sidecar 已不再随客户端分发(权重与运行时归外部模型中心)。Excludes 与 InstallDelete 只服务历史包:
; 发布目录若残留 sidecar 不进包,2026-11-10 之前装过的用户升级时清掉遗留负载(约 8.4GB)。
Source: "{#MyReleaseDir}\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs; \
  Excludes: "app.lock,config.json,ui_settings.json,batches.db*,tasks.db*,cardkey.json,device_identity.json,license.json,generation-config.json,repository.json,development.key,remember.json,remember-sandbox.json,assets_manifest.json,highlight-config.json,workspace\*,output\*,logs\*,v3-data\*,v3\*,highlight-secrets\*,*.log,.git,*\.git\*,sidecar,sidecar\*"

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
Type: filesandordirs; Name: "{app}\sidecar"

[Icons]
Name: "{group}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"
Name: "{group}\卸载 {#MyAppName}"; Filename: "{uninstallexe}"
Name: "{autodesktop}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; Tasks: desktopicon

[Run]
Filename: "{app}\{#MyAppExeName}"; Description: "立即运行 {#MyAppName}"; Flags: nowait postinstall skipifsilent

; 卸载只清 exeDir 运行期锁;配置/凭据/日志已迁往用户目录 ~/.fengshen/slicer/user,
; 不在 {app} 下,卸载自动保留=重装继承(身份/激活态/偏好不丢)。
[UninstallDelete]
Type: files; Name: "{app}\v3-data\app.lock"
Type: files; Name: "{app}\app.lock"

