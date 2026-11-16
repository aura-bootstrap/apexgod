; 挂载生成器(开发版) Windows 安装包(Inno Setup 6)
; 构建: 先组装 release\dev_client\, 再跑本目录 make.ps1
; 产物: installer\dev_client\output\挂载生成器-开发版-v3.0.0-installer.exe

#define MyAppName "挂载生成器(开发版)"
#define MyAppVersion "3.13.1"
#define MyAppBuild "15"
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
OutputBaseFilename=挂载生成器-开发版-v{#MyAppVersion}-installer
Compression=lzma2/max
SolidCompression=yes
; 分卷设置保留:负载随资源包增长时仍可跨过单 exe 上限,小负载时 ISCC 只产单 exe。
; 2GB/卷同时兼顾 GitHub Release 单资产 2GB 上限。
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
; 排除运行时产物(锁/配置/批次库/缓存/已生成视频)与本地授权/身份文件
; (development.key/license.json/device_identity.json/generation-config.json 是本机开发凭据与配置,打进安装包会污染全体用户)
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

; 卸载只清 exeDir 运行期锁;配置/凭据/日志已迁往用户目录 ~/.fengshen/slicer/dev,
; 不在 {app} 下,卸载自动保留=重装继承(身份/激活态/偏好不丢)。
[UninstallDelete]
Type: files; Name: "{app}\v3\app.lock"
Type: files; Name: "{app}\app.lock"

