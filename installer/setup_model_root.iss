[Code]
procedure CurStepChanged(CurStep: TSetupStep);
var
  Center, Sidecar, Roots, Param, Profile, ConfigPath: String;
  Code: Integer;
begin
  if CurStep <> ssPostInstall then
    Exit;
  // Only channels that bundle the model center get a user model manifest.
  Center := ExpandConstant('{app}\model-center\fengshen-model-center.exe');
  if not FileExists(Center) then
    Exit;
  Param := Trim(ExpandConstant('{param:ModelRoot|}'));
  Sidecar := ExpandConstant('{app}\sidecar\seed-vc\checkpoints');
  Profile := GetEnv('USERPROFILE');
  if Profile = '' then
    Profile := ExtractFileDir(ExtractFileDir(ExpandConstant('{userappdata}')));
  ConfigPath := Profile + '\.fengshen\model_manifest.json';
  // Upgrades without an explicit parameter must not overwrite the user's manifest.
  if (Param = '') and FileExists(ConfigPath) then
    Exit;
  Roots := '';
  if Param <> '' then
    Roots := Param;
  if DirExists(Sidecar) then
  begin
    if Roots <> '' then
      Roots := Roots + ';';
    Roots := Roots + Sidecar;
  end;
  if Roots = '' then
    Exit;
  // The center owns recognition and manifest format; the installer only supplies roots.
  if not Exec(Center, '--write-model-manifest "' + Roots + '"', '', SW_HIDE, ewWaitUntilTerminated, Code) then
    RaiseException('无法运行模型清单生成器');
  if Code <> 0 then
    RaiseException(Format('模型清单生成失败（退出码 %d）', [Code]));
end;