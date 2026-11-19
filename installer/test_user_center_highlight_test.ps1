[CmdletBinding()]
param()
$ErrorActionPreference='Stop'
Set-StrictMode -Version Latest
# 默认离线：仅解析 AST、加载纯 helper、创建私有临时 fixture；不加载任务入口或网络函数。
$scriptPath=Join-Path $PSScriptRoot 'test_user_center_highlight.ps1'
$tokens=$null; $errors=$null
$ast=[Management.Automation.Language.Parser]::ParseFile($scriptPath,[ref]$tokens,[ref]$errors)
if (@($errors).Count -ne 0) { Write-Output 'FAIL: script_ast_invalid'; exit 1 }
$selfTokens=$null; $selfErrors=$null
$null=[Management.Automation.Language.Parser]::ParseFile($PSCommandPath,[ref]$selfTokens,[ref]$selfErrors)
if (@($selfErrors).Count -ne 0) { Write-Output 'FAIL: test_ast_invalid'; exit 1 }
$allowed=@('HC-EngineURL','HC-SafeLabel','HC-Under','HC-Existing','HC-NaturalKey','HC-Sources','HC-JsonSpace','HC-JsonString','HC-JsonValue','HC-Json','HC-Fields','HC-Integer','HC-SHA','HC-Policy','HC-Snapshot','HC-SnapshotHash','HC-Decimal','HC-Probe','HC-Output')
$definitions=@($ast.FindAll({param($node) $node -is [Management.Automation.Language.FunctionDefinitionAst]},$true))
foreach ($name in $allowed) {
    $definition=@($definitions | Where-Object {$_.Name -ceq $name})
    if ($definition.Count -ne 1) { Write-Output 'FAIL: pure_helper_missing'; exit 1 }
    . ([scriptblock]::Create($definition[0].Extent.Text))
}
$script:checks=0
function Check([bool]$Condition,[string]$Name) {
    if (-not $Condition) { throw ('assertion_failed_'+$Name) }
    $script:checks++
}
function Reject([scriptblock]$Action,[string]$Name) {
    $caught=$false
    try { $null=& $Action } catch { $caught=$true }
    Check $caught $Name
}
function ProbeFixture {
    # 仅探针解析器输入，不是视频、不触发模型，也不作为真实验收证据。
    return [ordered]@{format=[ordered]@{start_time='0.000000';duration='60.000000'}; streams=@(
        [ordered]@{codec_type='video';codec_name='h264';start_time='0.000000';duration='60.000000';avg_frame_rate='25/1';nb_read_frames='1500'},
        [ordered]@{codec_type='audio';codec_name='aac';start_time='0.000000';duration='60.000000';sample_rate='48000';nb_read_frames='2813'}
    )}
}
function ProbeJSON($Fixture) { return ConvertTo-Json -InputObject $Fixture -Depth 12 -Compress }
function PolicyFixture([int]$Min=20,[int]$Default=60,[int]$Max=120) {
    $canonical='{"schema":1,"export_duration_seconds":{"min":'+$Min+',"max":'+$Max+',"default":'+$Default+'}}'
    return HC-Json ('{"policy":'+$canonical+',"policy_ref":{"kind":"highlight_export","version":1,"sha256":"'+(HC-SHA $canonical)+'"}}')
}
try {
    foreach ($path in @($scriptPath,$PSCommandPath)) {
        $bytes=[IO.File]::ReadAllBytes($path)
        Check ($bytes.Length -gt 3 -and $bytes[0] -eq 239 -and $bytes[1] -eq 187 -and $bytes[2] -eq 191) 'utf8_bom'
    }
    $text=$ast.Extent.Text
    $gate=@($ast.EndBlock.Statements | Where-Object {$_ -is [Management.Automation.Language.IfStatementAst]})[0]
    Check ($gate.Clauses[0].Item1.Extent.Text -eq '-not $Run') 'explicit_run_gate'
    Check (@($gate.FindAll({param($n) $n -is [Management.Automation.Language.ReturnStatementAst]},$true)).Count -eq 1) 'gate_returns'
    $firstFunction=($definitions | Sort-Object {$_.Extent.StartOffset} | Select-Object -First 1).Extent.StartOffset
    Check ($gate.Extent.EndOffset -lt $firstFunction) 'gate_precedes_helpers_and_io'
    Check ($text.IndexOf('[IO.File]::ReadAllText($TokenFile)') -gt $gate.Extent.EndOffset) 'gate_precedes_token_read'
    Check ($text -notmatch '(?i)Invoke-(RestMethod|WebRequest)|Start-Process|Stop-Process|Remove-Item|Set-Content|Out-File|/api/cardkey/(activate|reconcile)|POST.+/api/mode') 'no_forbidden_operations'
    Check ($text.Contains('$handler.UseProxy=$false') -and $text.Contains('$handler.AllowAutoRedirect=$false')) 'transport_no_proxy_redirect'
    Check ($text.Contains('run_now=$false') -and $text.IndexOf("'task-id.json'") -lt $text.IndexOf("'run-intent.json'")) 'id_persisted_before_run'
    Check ($text.Contains('playback=''not_verified''')) 'playback_not_claimed'
    Check (-not (Get-Command HC-Request -ErrorAction SilentlyContinue)) 'network_helper_not_loaded'
    Check ((HC-SafeLabel 'http_status_403_request_rejected_no_retry') -ceq 'http_status_403_request_rejected_no_retry') 'stable_http_status_only'
    foreach ($message in @('body token=private','{"error":{"message":"private"}}',"stable_code`n",'private_token_value')) {
        Check ((HC-SafeLabel $message 'private_token_value') -ceq 'local_validation_or_io_failed') 'error_no_body_or_secret'
    }

    foreach ($url in @('http://127.0.0.1:1','http://127.0.0.1:65535','http://127.0.0.1:18999')) { Check ((HC-EngineURL $url) -ceq $url) 'literal_loopback' }
    foreach ($url in @('','http://localhost:80','http://127.1:80','http://2130706433:80','http://0177.0.0.1:80','http://127.0.0.2:80','http://[::1]:80','https://127.0.0.1:80','http://127.0.0.1','http://127.0.0.1:0','http://127.0.0.1:65536','http://127.0.0.1:080','http://user@127.0.0.1:80','http://127.0.0.1:80/','http://127.0.0.1:80/a','http://127.0.0.1:80?x=1','http://127.0.0.1:80#x',' http://127.0.0.1:80',"http://127.0.0.1:80`n",'http://127.0.0.1:80\@evil.example')) { Reject { HC-EngineURL $url } 'reject_nonliteral_url' }

    foreach ($bad in @('',' ','{}{}','{} true','{"a":1,}','[1,]','{"x":01}','{"x":NaN}','{"x":Infinity}','{"x":1e}','{"a":1,"a":2}','{"a":1,"\u0061":2}','{"a":{"b":1,"b":2}}','{"x":"\q"}',"{`"x`":`"a`nb`"}")) { Reject { HC-Json $bad } 'strict_json_rejects' }
    $parsed=HC-Json ' {"x":[true,false,null,1,-2,1.5,2e1,"转写"],"y":{}} '
    Check ($parsed.x.Count -eq 8 -and $parsed.x[7] -ceq '转写') 'strict_json_accepts_unicode'
    Reject { HC-Json ('{"x":"'+('a'*100)+'"}') 32 } 'json_size_bound'
    Reject { HC-Json (('['*66)+'0'+(']'*66)) } 'json_depth_bound'
    foreach ($bad in @('60',60.0,$true,$null,0,601)) { Reject { HC-Integer $bad 1 600 } 'integer_no_coercion' }
    Check ((HC-Integer 60 1 600) -eq 60) 'integer_accepts'
    $policy=PolicyFixture; Check ((HC-Policy $policy).policy.export_duration_seconds.default -eq 60) 'published_policy_hash'
    $changed=PolicyFixture 25 900 900; Check ((HC-Policy $changed).policy.export_duration_seconds.default -eq 900) 'published_default_not_hardcoded'
    $policy.policy_ref.sha256='0'*64; Reject { HC-Policy $policy } 'policy_hash_mismatch'
    $policy=PolicyFixture; $policy.policy.export_duration_seconds.default='60'; Reject { HC-Policy $policy } 'policy_string_default'
    $policy=PolicyFixture; $policy.policy_ref.kind='other'; Reject { HC-Policy $policy } 'policy_ref_kind'
    Reject { HC-Policy ([pscustomobject]@{}) } 'missing_policy_no_fallback'

    $fixture=ProbeFixture; $measure=HC-Probe 0 (ProbeJSON $fixture) 60
    Check ($measure.video_seconds -eq 60 -and $measure.video_frames -eq 1500 -and $measure.av_duration_difference -eq 0) 'probe_measurements_only'
    Reject { HC-Probe 1 (ProbeJSON $fixture) 60 } 'probe_nonzero_exit'
    Reject { HC-Probe 0 ((ProbeJSON $fixture)+'{}') 60 } 'probe_trailing_json'
    Reject { HC-Probe 0 '{"streams":[],"format":{}}' 60 } 'probe_no_tracks'
    foreach ($field in @('duration','start_time','avg_frame_rate','nb_read_frames')) {
        $f=ProbeFixture; $f.streams[0].Remove($field); Reject { HC-Probe 0 (ProbeJSON $f) 60 } 'probe_video_field_missing'
    }
    foreach ($bad in @('N/A','NaN','Infinity','-1','0','1e9999')) {
        $f=ProbeFixture; $f.streams[0].duration=$bad; Reject { HC-Probe 0 (ProbeJSON $f) 60 } 'probe_invalid_duration'
    }
    foreach ($bad in @('0/1','25/0','N/A','25','1/100','1001/1')) {
        $f=ProbeFixture; $f.streams[0].avg_frame_rate=$bad; Reject { HC-Probe 0 (ProbeJSON $f) 60 } 'probe_invalid_fps'
    }
    $f=ProbeFixture; $f.streams[0].codec_name='hevc'; Reject { HC-Probe 0 (ProbeJSON $f) 60 } 'probe_video_codec'
    $f=ProbeFixture; $f.streams[1].codec_name='mp3'; Reject { HC-Probe 0 (ProbeJSON $f) 60 } 'probe_audio_codec'
    $f=ProbeFixture; $f.streams+=@($f.streams[1]); Reject { HC-Probe 0 (ProbeJSON $f) 60 } 'probe_extra_track'
    $f=ProbeFixture; $f.streams[0].nb_read_frames='1'; Reject { HC-Probe 0 (ProbeJSON $f) 60 } 'probe_frames_duration'
    $f=ProbeFixture; $f.streams[1].nb_read_frames='0'; Reject { HC-Probe 0 (ProbeJSON $f) 60 } 'probe_audio_empty'
    $f=ProbeFixture; $f.streams[1].sample_rate='0'; Reject { HC-Probe 0 (ProbeJSON $f) 60 } 'probe_sample_invalid'
    $f=ProbeFixture; $f.format.duration='60.062'; Reject { HC-Probe 0 (ProbeJSON $f) 60 } 'probe_outside_frame_plus_aac'
    $f=ProbeFixture; $f.streams[1].duration='60.061'; Check ((HC-Probe 0 (ProbeJSON $f) 60).audio_seconds -eq [decimal]60.061) 'probe_inside_frame_plus_aac'
    $f=ProbeFixture; $f.streams[0].duration='59.95'; $f.streams[0].nb_read_frames='1499'; $f.streams[1].duration='60.05'; Reject { HC-Probe 0 (ProbeJSON $f) 60 } 'probe_strict_point_one_drift'
    $f=ProbeFixture; $f.streams[0].start_time='0.041'; Reject { HC-Probe 0 (ProbeJSON $f) 60 } 'probe_video_start'
    $f=ProbeFixture; $f.streams[1].start_time='0.022'; Reject { HC-Probe 0 (ProbeJSON $f) 60 } 'probe_audio_start'
    $f=ProbeFixture; $f.format.start_time='-0.001'; Reject { HC-Probe 0 (ProbeJSON $f) 60 } 'probe_negative_start'

    # 所有文件系统断言只操作本次 GUID 命名的临时目录；不访问真实素材/权重/消费者配置。
    $tempParent=[IO.Path]::GetTempPath()
    $fixtureRoot=Join-Path $tempParent ('fengshen-highlight-offline-'+[Guid]::NewGuid().ToString('N'))
    $null=New-Item -ItemType Directory -Path $fixtureRoot
    $source=Join-Path $fixtureRoot 'source'; $output=Join-Path $fixtureRoot 'output'
    $null=New-Item -ItemType Directory -Path $source; $null=New-Item -ItemType Directory -Path $output
    foreach ($name in @('第10集.mp4','第2集.mkv','第01集.MP4','第3集_切片.mp4','第4集_highlight.mp4','第5集_output.mp4','第6集_clip.mp4','第7集.txt','第9集.ts')) { [IO.File]::WriteAllText((Join-Path $source $name),'boundary fixture, not media') }
    $nested=Join-Path $source '第8集'; $null=New-Item -ItemType Directory -Path $nested
    [IO.File]::WriteAllText((Join-Path $nested '第8集.mp4'),'nested fixture')
    $ordered=@(HC-Sources $source)
    Check (($ordered.episode -join ',') -ceq '1,2,10') 'source_natural_episodes_top_level_only'
    Check ((HC-NaturalKey 'ep2') -clt (HC-NaturalKey 'ep10')) 'natural_key'
    [IO.File]::WriteAllText((Join-Path $source '第2集.mov'),'duplicate')
    Reject { HC-Sources $source } 'source_duplicate_episode'
    $ambiguous=Join-Path $fixtureRoot 'ambiguous'; $null=New-Item -ItemType Directory -Path $ambiguous
    [IO.File]::WriteAllText((Join-Path $ambiguous 'S01E02.mp4'),'ambiguous')
    Reject { HC-Sources $ambiguous } 'source_multi_number_fail_closed'
    $unsupported=Join-Path $fixtureRoot 'unsupported-name'; $null=New-Item -ItemType Directory -Path $unsupported
    [IO.File]::WriteAllText((Join-Path $unsupported '素材12.mp4'),'unsupported by actual engine')
    Reject { HC-Sources $unsupported } 'source_number_engine_contract'
    Check (HC-Under (Join-Path $output 'sub\a.mp4') $output) 'inside_output'
    Check (-not (HC-Under ($output+'-sibling\a.mp4') $output)) 'sibling_prefix_forbidden'
    Check (-not (HC-Under (Join-Path $output '..\escape.mp4') $output)) 'dotdot_escape_forbidden'
    Reject { HC-Existing 'relative.exe' $false } 'relative_path_forbidden'
    Reject { HC-Existing '\\server\share\input.exe' $false } 'unc_forbidden'
    Reject { HC-Existing ($scriptPath+':stream') $false } 'ads_forbidden'
    Reject { HC-Existing ($source+'.') $true } 'trailing_dot_alias_forbidden'
    Reject { HC-Output $output } 'empty_output'
    $empty=Join-Path $fixtureRoot 'empty-output'; $null=New-Item -ItemType Directory -Path $empty
    [IO.File]::WriteAllBytes((Join-Path $empty 'zero.mp4'),[byte[]]@())
    Reject { HC-Output $empty } 'zero_byte_output'
    $sub=Join-Path $output 'sub'; $null=New-Item -ItemType Directory -Path $sub
    $one=Join-Path $sub 'only.MP4'; [IO.File]::WriteAllText($one,'not real media; boundary test only')
    Check ((HC-Output $output) -ieq $one) 'single_nested_output_boundary_only'
    [IO.File]::WriteAllText((Join-Path $output 'second.mp4'),'second boundary fixture')
    Reject { HC-Output $output } 'extra_mp4_any_depth'
    # junction 不需要管理员权限；若平台禁止创建，则测试失败而非假装通过。
    $linked=Join-Path $fixtureRoot 'linked-output'; $null=New-Item -ItemType Directory -Path $linked
    $null=New-Item -ItemType Junction -Path (Join-Path $linked 'escape') -Target $source
    Reject { HC-Output $linked } 'junction_output_escape'
    Reject { HC-Existing (Join-Path $linked 'escape\第10集.mp4') $false } 'junction_ancestor_escape'

    # schema2 allowlist：只用内存结构测试安全投影，不模拟任务/模型作业成功。
    $policy=PolicyFixture
    $binding=[ordered]@{binding=[ordered]@{scene='highlight.transcribe';revision=1;sha256=('a'*64)};component=[ordered]@{id='whisper-batch';version='test1';manifest_sha256=('b'*64);protocol='fengshen.whispercpp.batch/v1'}}
    $score=[ordered]@{binding=[ordered]@{scene='highlight.score';revision=1;sha256=('c'*64)};component=[ordered]@{id='llama-runtime';version='test1';manifest_sha256=('d'*64);protocol='llama.cpp.server.http/b12182'}}
    $snap=[ordered]@{schema=2;analysis_chain='audio_text_v1';audio_feature_schema='audio_features_v1';prompt_version='audio_text_v1';model_execution='center';score_route='center';analysis=[ordered]@{candidate_min_sec=20};media=[ordered]@{subtitle_enabled=$false;scene_threshold=0.3};vad_enabled=$false;vision_enabled=$false;bindings=@($binding,$score);export=[ordered]@{duration_sec=60;policy=$policy.policy;policy_ref=$policy.policy_ref}}
    $params=[ordered]@{old_config=[ordered]@{secret='must-not-export'};highlight_center_execution=$snap}
    $safe=HC-Snapshot (ConvertTo-Json -InputObject $params -Depth 24 -Compress)
    Check ((ConvertTo-Json -InputObject $safe -Depth 24 -Compress) -notmatch 'must-not-export|old_config') 'snapshot_only_projection'
    $rawSnap=ConvertTo-Json -InputObject $snap -Depth 24 -Compress
    Check ((HC-SnapshotHash ('{"highlight_center_execution":'+$rawSnap+',"old_config":{"secret":"never persist"}}')) -ceq (HC-SHA $rawSnap)) 'snapshot_exact_embedded_hash'
    $score.component.protocol='wrong/v1'; Reject { HC-Snapshot (ConvertTo-Json -InputObject $params -Depth 24 -Compress) } 'snapshot_wrong_protocol'
    $score.component.protocol='llama.cpp.server.http/b12182'
    $snap.vision_enabled=$true; Reject { HC-Snapshot (ConvertTo-Json -InputObject $params -Depth 24 -Compress) } 'snapshot_enabled_vision_missing_binding'
    $snap.vision_enabled=$false
    $snap['unexpected_secret']='do-not-copy'; Reject { HC-Snapshot (ConvertTo-Json -InputObject $params -Depth 24 -Compress) } 'snapshot_unknown_field'
    $snap.Remove('unexpected_secret'); $snap.analysis['weight_path']='D:\private\weight.gguf'
    Reject { HC-Snapshot (ConvertTo-Json -InputObject $params -Depth 24 -Compress) } 'snapshot_analysis_secret'
    $snap.analysis.Remove('weight_path'); $params['highlight_execution']=@{}
    Reject { HC-Snapshot (ConvertTo-Json -InputObject $params -Depth 24 -Compress) } 'mixed_legacy_snapshot'

    Write-Output ('PASS offline checks='+$script:checks+'; AST/pure helpers only; network=0; real inference=not_run; playback=not_verified')
    Write-Output ('Private fixtures retained: '+$fixtureRoot)
    exit 0
} catch {
    Write-Output ('FAIL offline checks='+$script:checks+'; '+$_.Exception.Message)
    Write-Output ('Location: '+$_.InvocationInfo.ScriptLineNumber)
    exit 1
}
