; 挂载生成器(用户版) Windows 安装包(Inno Setup 6)
; 构建: 先组装 release\user_client\, 再跑本目录 make.ps1
; 产物: installer\user_client\output\挂载生成器-用户版-v3.0.0-installer.exe(+ -1.bin…-N.bin 分卷)

#define MyAppName "挂载生成器(用户版)"
#define MyAppVersion "3.13.18"
#define MyAppBuild "32"
#define MyAppPublisher "峰神引擎"
#define MyAppExeName "fengshen-slicer-ui.exe"
#define MyAssetsRoot "{app}\assets"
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
DefaultDirName={localappdata}\Programs\FengshenSlicerUser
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
SetupIconFile=src\user_client\windows\runner\resources\app_icon.ico
UninstallDisplayIcon={app}\{#MyAppExeName}
; 源目录:发布包 release\user_client\(相对本脚本所在 installer\user_client\ 目录上溯两级到仓根)
SourceDir=..\..

[Languages]
Name: "chinesesimplified"; MessagesFile: "installer\user_client\ChineseSimplified.isl"

[Tasks]
Name: "desktopicon"; Description: "创建桌面快捷方式"; GroupDescription: "附加任务:"

[Files]
; 排除运行时产物(锁/配置/批次库/缓存/日志/已生成视频)与本地授权文件
; (cardkey.json/device_identity.json及其迁移备份/license.json 是本机身份与激活态,DPAPI 绑定机器;打进安装包会污染全体用户)
; Inno 的 Excludes 裸文件名与 dir\* 模式匹配任意深度,故通配项只放运行期产物。
; 共享资源目录必须用前导反斜杠锚定发布根(\assets,\assets\*):裸名 assets 会把
; data\flutter_assets\assets(应用内 LOGO 等 Flutter 资产)一并排除,已实测验证。
; 音色 sidecar 已不再随客户端分发(权重与运行时归外部模型中心)。Excludes 与 InstallDelete 只服务历史包:
; 发布目录若残留 sidecar 不进包,2026-11-10 之前装过的用户升级时清掉遗留负载(约 8.4GB)。
Source: "{#MyReleaseDir}\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs; \
  Excludes: "app.lock,config.json,ui_settings.json,batches.db*,tasks.db*,cardkey.json,device_identity.json,device_identity.json.v2-migration-backup,*.v2-migration.tmp,license.json,generation-config.json,repository.json,development.key,remember.json,remember-sandbox.json,assets_manifest.json,highlight-config.json,workspace\*,output\*,work\*,cache\*,.cache\*,logs\*,v3-data\*,v3\*,highlight-secrets\*,*.log,*.subtitle-report.json,*.subtitle-tmp.mp4,.subtitle-input.ass,.git,*\.git\*,sidecar,sidecar\*,\assets,\assets\*"

; 所有资源直接装入用户选择的程序目录 assets 子目录;卸载时保留,供重装继续使用。
Source: "{#MyReleaseDir}\assets\*"; DestDir: "{#MyAssetsRoot}"; Flags: ignoreversion recursesubdirs createallsubdirs uninsneveruninstall; \
  Excludes: "models,models\*"

; 模型权重走独立条目:主程序条目的裸名 config.json 会匹配任意深度,误杀 HF snapshot 内
; 实存的 config.json。权重树已核实仅根级 manifest.json/manifest.json.bak 是死清单
; (new_path 指向已删除的仓外 hub),故本条目只排除这两个名字。
Source: "{#MyReleaseDir}\assets\models\*"; DestDir: "{#MyAssetsRoot}\models"; Flags: ignoreversion recursesubdirs createallsubdirs uninsneveruninstall; \
  Excludes: "manifest.json,manifest.json.bak"

; 升级安装不删除旧版本遗留的文件:旧包里的中心与交付清单必须清掉,
; 否则升级用户会一直留着几十 MB 的死二进制。sidecar 只在带音色负载的旧包里存在。
[InstallDelete]
; 引擎可执行文件已更名为 engine.exe，升级时删除旧名，避免同时存在两个引擎。
Type: files; Name: "{app}\fengshen-engine.exe"
Type: filesandordirs; Name: "{app}\model-center"
Type: filesandordirs; Name: "{app}\assets\runtime_bins\model-center\components\model-center"
Type: filesandordirs; Name: "{app}\assets\runtime_bins\model-center\components\haar-consumer"
Type: filesandordirs; Name: "{app}\assets\runtime_bins\model-center\components\whisper-batch"
Type: filesandordirs; Name: "{app}\assets\runtime_bins\model-center\components\whisper-stream"
Type: filesandordirs; Name: "{app}\assets\runtime_bins\model-center\components\llama-runtime"
Type: filesandordirs; Name: "{app}\assets\runtime_bins\model-center\components\vsr-runner"
Type: files; Name: "{app}\delivery.json"
Type: files; Name: "{app}\resource-layout.json"
Type: files; Name: "{app}\toolchain.json"
Type: files; Name: "{app}\build-results.json"
Type: files; Name: "{app}\source-inputs.lock.json"
Type: files; Name: "{app}\compiler-inputs.lock.json"
Type: filesandordirs; Name: "{app}\sidecar"
; 2026-11-18 资源布局迁往 assets\<类别>(voices/fonts/template_fusion/runtime_bins),
; 升级时清掉旧布局根目录残留,避免双份负载与引擎按旧清单找到过期资源。
Type: filesandordirs; Name: "{app}\voices"
Type: filesandordirs; Name: "{app}\fonts"
Type: filesandordirs; Name: "{app}\data\template_fusion"
Type: filesandordirs; Name: "{app}\bin"

[Icons]
Name: "{group}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"
Name: "{group}\卸载 {#MyAppName}"; Filename: "{uninstallexe}"
Name: "{autodesktop}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; Tasks: desktopicon

[Run]
Filename: "{app}\{#MyAppExeName}"; Description: "立即运行 {#MyAppName}"; Flags: nowait postinstall skipifsilent

; ssPostInstall 先于 postinstall [Run] 执行,保证首次启动前统一资源清单已写入用户目录。
; 写入器失败不静默放行:弹窗给出退出码与日志路径,由用户决定是否继续。
[Code]
procedure CurStepChanged(CurStep: TSetupStep);
var
  ResultCode: Integer;
  ConfigRoot, LogPath, Params, AppRoot, AssetsRoot: String;
begin
  if CurStep <> ssPostInstall then
    Exit;
  AppRoot := ExpandConstant('{app}');
  AssetsRoot := ExpandConstant('{#MyAssetsRoot}');
  ConfigRoot := GetEnv('FENGSHEN_DATA_DIR');
  if ConfigRoot = '' then
    ConfigRoot := GetEnv('USERPROFILE') + '\.fengshen\slicer\user';
  LogPath := ConfigRoot + '\logs\write_install_manifests-user.log';
  Params := '-NoProfile -ExecutionPolicy Bypass -File "' + AssetsRoot +
    '\migrate_assets_layout.ps1" -AppRoot "' + AppRoot + '" -AssetsRoot "' + AssetsRoot + '" -Channel user';
  if not Exec('powershell.exe', Params, '', SW_HIDE, ewWaitUntilTerminated, ResultCode) then
  begin
    MsgBox('无法启动安装清单写入器(powershell)。请检查日志: ' + LogPath, mbError, MB_OK);
    Exit;
  end;
  if ResultCode <> 0 then
    MsgBox('安装清单写入失败(退出码 ' + IntToStr(ResultCode) + ')。模型/资源路径可能不可用,请检查日志: ' + LogPath, mbError, MB_OK);
end;

// 卸载只清 exeDir 运行期锁;配置/凭据/日志已迁往用户目录 ~/.fengshen/slicer/user,
// 不在 {app} 下,卸载自动保留=重装继承(身份/激活态/偏好不丢)。
[UninstallDelete]
Type: files; Name: "{app}\v3-data\app.lock"
Type: files; Name: "{app}\app.lock"

