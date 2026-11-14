[CmdletBinding()]
param(
    [switch]$Run,
    [string]$EngineURL = '',
    [string]$TokenFile = '',
    [string]$SourceDir = 'D:\一院烟火，岁岁向南',
    [string]$FFprobe = '',
    [string]$EvidenceParent = '',
    [string[]]$IntegrityFiles = @(),
    [ValidateRange(30,7200)][int]$DeadlineSeconds = 7200,
    [ValidateRange(2,60)][int]$PollSeconds = 5
)
$ErrorActionPreference = 'Stop'
# 必须在读取 token、网络访问和创建任何目录之前退出；默认不是实际验收。
if (-not $Run) {
    Write-Output 'NOT RUN: 仅显式 -Run 才创建一个真实中心高光任务；默认不读 token、不联网、不创建目录。'
    return
}
Set-StrictMode -Version Latest

# HC 前缀函数可由离线测试从 AST 单独提取；不得依赖运行入口。
function HC-EngineURL([string]$Value) {
    if ($Value -cnotmatch '^http://127\.0\.0\.1:([1-9][0-9]{0,4})\z') { throw 'engine_url_invalid' }
    $port = [int]$Matches[1]
    if ($port -gt 65535) { throw 'engine_url_invalid' }
    return $Value
}
function HC-SafeLabel([string]$Value, [string]$Secret = '') {
    if ($Value -cmatch '^[a-z][a-z0-9_]{2,159}\z' -and (-not $Secret -or -not $Value.Contains($Secret))) { return $Value }
    return 'local_validation_or_io_failed'
}
function HC-Under([string]$Path, [string]$Parent) {
    $p = [IO.Path]::GetFullPath($Path).TrimEnd('\','/')
    $r = [IO.Path]::GetFullPath($Parent).TrimEnd('\','/')
    return $p.Equals($r, [StringComparison]::OrdinalIgnoreCase) -or $p.StartsWith($r + [IO.Path]::DirectorySeparatorChar, [StringComparison]::OrdinalIgnoreCase)
}
function HC-Existing([string]$Path, [bool]$Directory) {
    if ($Path -notmatch '^[A-Za-z]:[\\/]' -or $Path -match '[\x00-\x1f]') { throw 'absolute_local_path_required' }
    if ($Path.Substring(2).Contains(':') -or $Path -match '[. ](?:[\\/]|\z)') { throw 'path_alias_or_ads_forbidden' }
    $full = [IO.Path]::GetFullPath($Path)
    $item = Get-Item -LiteralPath $full -Force
    if ($item.PSIsContainer -ne $Directory) { throw 'input_kind_invalid' }
    # 检查整个祖先链，拒绝 junction/symlink，不只检查最后一个路径段。
    $walk = $item
    while ($null -ne $walk) {
        if (($walk.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) { throw 'reparse_path_forbidden' }
        if ($walk -is [IO.DirectoryInfo]) { $walk = $walk.Parent } else { $walk = $walk.Directory }
    }
    return $item.FullName
}
function HC-NaturalKey([string]$Name) {
    $result = [Text.StringBuilder]::new()
    foreach ($m in [regex]::Matches($Name.ToLowerInvariant(), '[0-9]+|[^0-9]+')) {
        if ($m.Value -match '^[0-9]+$') {
            $n = $m.Value.TrimStart('0'); if ($n.Length -eq 0) { $n = '0' }
            [void]$result.Append(('~{0:D6}:{1}:{2:D6}' -f $n.Length, $n, $m.Value.Length))
        } else { [void]$result.Append($m.Value) }
    }
    return $result.ToString()
}
function HC-Sources([string]$Directory) {
    $files = @(Get-ChildItem -LiteralPath $Directory -Force -File | Where-Object {
        $_.Extension -imatch '^\.(mp4|mkv|mov|avi|m4v)$' -and
        $_.BaseName -notmatch '(?i)(切片|高光|验收|成片|输出|highlight|export|output|clip|slice)' -and
        ($_.Attributes -band ([IO.FileAttributes]::ReparsePoint -bor [IO.FileAttributes]::Hidden -bor [IO.FileAttributes]::System)) -eq 0
    } | Sort-Object @{Expression={ HC-NaturalKey $_.Name }}, @{Expression={$_.Name}})
    if ($files.Count -eq 0) { throw 'source_videos_missing' }
    # 集号必须来自文件名；不猜测中文数字、无集号或一名多集号的素材。
    $seen = @{}; $result = @()
    foreach ($file in $files) {
        $nums = [regex]::Matches($file.BaseName, '[0-9]+')
        if ($nums.Count -ne 1 -or $nums[0].Value.Length -gt 4) { throw 'source_episode_ambiguous' }
        if ($file.BaseName -notmatch '第[ \t]*[0-9]{1,4}[ \t]*集' -and $file.BaseName -notmatch '(?i)(?:ep|e|part)[ \t._-]*[0-9]{1,4}(?:[^0-9]|\z)' -and $file.BaseName -notmatch '^[0-9]{1,4}\z') { throw 'source_episode_unsupported_by_engine' }
        $episode = [int]$nums[0].Value
        if ($episode -lt 1 -or $seen.ContainsKey($episode)) { throw 'source_episode_ambiguous' }
        if ($file.Length -le 0) { throw 'source_video_empty' }
        $seen[$episode] = $true
        $result += [pscustomobject]@{ episode=$episode; path=$file.FullName; name=$file.Name }
    }
    return @($result | Sort-Object episode)
}

# ConvertFrom-Json(Windows PowerShell 5.1) 对重复键/尾随内容不够严格，先逐 token 验证。
function HC-JsonSpace($State) {
    while ($State.i -lt $State.text.Length -and " `t`r`n".Contains([string]$State.text[$State.i])) { $State.i++ }
}
function HC-JsonString($State) {
    $start = $State.i
    if ($State.text[$State.i] -ne '"') { throw 'json_invalid' }
    $State.i++
    while ($State.i -lt $State.text.Length) {
        $c = $State.text[$State.i]; $State.i++
        if ([int]$c -lt 32) { throw 'json_invalid' }
        if ($c -eq '"') { return (ConvertFrom-Json -InputObject ('[' + $State.text.Substring($start, $State.i-$start) + ']'))[0] }
        if ($c -eq '\') {
            if ($State.i -ge $State.text.Length) { throw 'json_invalid' }
            $c = $State.text[$State.i]; $State.i++
            if ($c -eq 'u') {
                if ($State.i + 4 -gt $State.text.Length -or $State.text.Substring($State.i,4) -cnotmatch '^[0-9a-fA-F]{4}$') { throw 'json_invalid' }
                $State.i += 4
            } elseif ('"\/bfnrt'.IndexOf($c) -lt 0) { throw 'json_invalid' }
        }
    }
    throw 'json_invalid'
}
function HC-JsonValue($State, [int]$Depth) {
    if ($Depth -gt 64) { throw 'json_depth_invalid' }
    HC-JsonSpace $State
    if ($State.i -ge $State.text.Length) { throw 'json_invalid' }
    $c = $State.text[$State.i]
    if ($c -eq '"') { $null = HC-JsonString $State; return }
    if ($c -eq '{' -or $c -eq '[') {
        $object = $c -eq '{'; $close = ']'; if ($object) { $close = '}' }
        $keys = @{}; $State.i++; HC-JsonSpace $State
        if ($State.i -lt $State.text.Length -and $State.text[$State.i] -eq $close) { $State.i++; return }
        while ($true) {
            if ($object) {
                HC-JsonSpace $State
                if ($State.i -ge $State.text.Length) { throw 'json_invalid' }
                $key = HC-JsonString $State
                if ($keys.ContainsKey($key)) { throw 'json_duplicate_key' }; $keys[$key]=$true
                HC-JsonSpace $State
                if ($State.i -ge $State.text.Length -or $State.text[$State.i] -ne ':') { throw 'json_invalid' }; $State.i++
            }
            HC-JsonValue $State ($Depth+1); HC-JsonSpace $State
            if ($State.i -ge $State.text.Length) { throw 'json_invalid' }
            $c = $State.text[$State.i]; $State.i++
            if ($c -eq $close) { return }
            if ($c -ne ',') { throw 'json_invalid' }
        }
    }
    $m = [regex]::Match($State.text.Substring($State.i), '^(?:true|false|null|-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?)')
    if (-not $m.Success) { throw 'json_invalid' }; $State.i += $m.Length
}
function HC-Json([string]$Text, [int]$MaxBytes = 4194304) {
    if ([Text.Encoding]::UTF8.GetByteCount($Text) -gt $MaxBytes) { throw 'json_size_invalid' }
    $state = @{text=$Text; i=0}; HC-JsonValue $state 0; HC-JsonSpace $state
    if ($state.i -ne $Text.Length) { throw 'json_trailing_data' }
    try { return ConvertFrom-Json -InputObject $Text -ErrorAction Stop } catch { throw 'json_invalid' }
}
function HC-Fields($Object, [string[]]$Names) {
    if ($null -eq $Object -or $Object -isnot [pscustomobject]) { throw 'object_invalid' }
    foreach ($p in $Object.PSObject.Properties) { if ($Names -cnotcontains $p.Name) { throw 'field_forbidden' } }
    foreach ($name in $Names) { if ($null -eq $Object.PSObject.Properties[$name] -or $null -eq $Object.$name) { throw 'field_missing' } }
}
function HC-Integer($Value, [long]$Min, [long]$Max) {
    if (($Value -isnot [int] -and $Value -isnot [long]) -or $Value -lt $Min -or $Value -gt $Max) { throw 'integer_invalid' }
    return [long]$Value
}
function HC-SHA([string]$Text) {
    $sha = [Security.Cryptography.SHA256]::Create()
    try { return ([BitConverter]::ToString($sha.ComputeHash([Text.Encoding]::UTF8.GetBytes($Text)))).Replace('-','').ToLowerInvariant() } finally { $sha.Dispose() }
}
function HC-Policy($Value) {
    HC-Fields $Value @('policy','policy_ref'); HC-Fields $Value.policy @('schema','export_duration_seconds')
    HC-Fields $Value.policy.export_duration_seconds @('min','max','default'); HC-Fields $Value.policy_ref @('kind','version','sha256')
    $null = HC-Integer $Value.policy.schema 1 1
    $d = $Value.policy.export_duration_seconds
    $min = HC-Integer $d.min 1 600; $max = HC-Integer $d.max $min 600; $def = HC-Integer $d.default $min $max
    $null = HC-Integer $Value.policy_ref.version 1 ([long]::MaxValue)
    if ($Value.policy_ref.kind -cne 'highlight_export' -or $Value.policy_ref.sha256 -cnotmatch '^[a-f0-9]{64}$') { throw 'policy_ref_invalid' }
    $canonical = '{"schema":1,"export_duration_seconds":{"min":' + $min + ',"max":' + $max + ',"default":' + $def + '}}'
    if ((HC-SHA $canonical) -cne $Value.policy_ref.sha256) { throw 'policy_hash_invalid' }
    return $Value
}
function HC-Snapshot([string]$ParamsJSON) {
    $params = HC-Json $ParamsJSON
    if ($null -ne $params.PSObject.Properties['highlight_execution']) { throw 'legacy_snapshot_forbidden' }
    $s = $params.highlight_center_execution
    $fields = @('schema','analysis_chain','audio_feature_schema','prompt_version','model_execution','score_route','analysis','media','vad_enabled','vision_enabled','bindings','export')
    if ($null -ne $s.PSObject.Properties['timbre']) { $fields += 'timbre' }
    HC-Fields $s $fields
    $null=HC-Integer $s.schema 2 2
    if ($s.model_execution -cne 'center' -or $s.score_route -cne 'center' -or @('audio_text_v1','audio_text_stream_v1') -cnotcontains $s.analysis_chain) { throw 'schema2_snapshot_required' }
    if ($s.analysis -isnot [pscustomobject] -or @($s.analysis.PSObject.Properties).Count -eq 0) { throw 'snapshot_analysis_invalid' }
    foreach ($key in @('analysis_chain','audio_feature_schema','prompt_version')) { if ($s.$key -cnotmatch '^[A-Za-z0-9_.:/-]{1,128}$') { throw 'snapshot_identity_invalid' } }
    HC-Fields $s.media @('subtitle_enabled','scene_threshold')
    if ($s.media.subtitle_enabled -isnot [bool] -or $s.vad_enabled -isnot [bool] -or $s.vision_enabled -isnot [bool]) { throw 'snapshot_boolean_invalid' }
    if ($null -ne $s.PSObject.Properties['timbre']) {
        HC-Fields $s.timbre @('separate','convert')
        if ($s.timbre.separate -isnot [bool] -or $s.timbre.convert -isnot [bool]) { throw 'snapshot_boolean_invalid' }
    }
    # 分析域只允许当前 Go DTO 中的数字字段；未知字符串、URL、路径或秘密不能落证据。
    $allowed = @('min_highlight_score','min_completeness_score','candidate_min_sec','candidate_target_sec','candidate_max_sec','long_shot_step_sec','min_candidate_start_gap_sec','statement_pause_sec','max_context_expansion_sec','max_event_duration_sec','max_lead_sec','max_trail_sec','min_mean_word_probability','min_boundary_word_probability','duplicate_overlap_ratio','max_highlights_per_episode','candidate_workers','max_candidates_per_episode','stream_window_sec','stream_step_sec','stream_stable_rounds','stream_timestamp_tolerance_sec','stream_finalize_delay_sec','vad_noise_floor_percentile','vad_enter_offset_db','vad_exit_offset_db','vad_absolute_enter_dbfs','vad_absolute_exit_dbfs','vad_enter_frames','vad_exit_frames','vad_min_speech_duration_sec','vad_merge_speech_gap_sec','vad_pause_threshold_sec','pitch_min_hz','pitch_max_hz','pitch_min_rms','pitch_min_confidence','pitch_max_zero_crossing_rate','overlap_min_consecutive_frames','overlap_min_confidence')
    # 评分选择开关是分析域唯一的布尔字段：管理版下发，只有显式开启才落快照。
    $allowedBool = @('scoring_selection_disabled')
    foreach ($p in $s.analysis.PSObject.Properties) {
        if ($allowedBool -ccontains $p.Name) {
            if ($p.Value -isnot [bool]) { throw 'snapshot_analysis_invalid' }
            continue
        }
        if ($allowed -cnotcontains $p.Name -or $p.Value -is [string] -or $p.Value -is [bool] -or $null -eq $p.Value) { throw 'snapshot_analysis_invalid' }
        $null = HC-Decimal $p.Value $false $true
    }
    $threshold=HC-Decimal $s.media.scene_threshold $true
    if ($threshold -lt [decimal]0.05 -or $threshold -gt [decimal]0.95) { throw 'snapshot_media_invalid' }
    $expected=@{'highlight.transcribe'=@('whisper-batch','fengshen.whispercpp.batch/v1'); 'highlight.score'=@('llama-runtime','llama.cpp.server.http/b12182')}
    if ($s.analysis_chain -ceq 'audio_text_stream_v1') { $expected['highlight.transcribe']=@('whisper-stream','fengshen.whispercpp.stream/v1') }
    if ($s.vision_enabled) { $expected['highlight.vision']=@('llama-runtime','llama.cpp.server.http/b12182') }
    if ($null -ne $s.PSObject.Properties['timbre']) {
        if ($s.timbre.convert -and -not $s.timbre.separate) { throw 'snapshot_timbre_invalid' }
        if ($s.timbre.separate) { $expected['timbre.separate']=@('demucs-runner','fengshen.demucs.cli/v1') }
        if ($s.timbre.convert) { $expected['timbre.convert']=@('seedvc-runner','fengshen.seedvc.cli/v1') }
    }
    $scenes = @{}
    foreach ($b in $s.bindings) {
        HC-Fields $b @('binding','component'); HC-Fields $b.binding @('scene','revision','sha256'); HC-Fields $b.component @('id','version','manifest_sha256','protocol')
        if (-not $expected.ContainsKey($b.binding.scene) -or $scenes.ContainsKey($b.binding.scene)) { throw 'snapshot_binding_invalid' }
        if ($b.component.id -cne $expected[$b.binding.scene][0] -or $b.component.protocol -cne $expected[$b.binding.scene][1]) { throw 'snapshot_component_protocol_invalid' }
        $scenes[$b.binding.scene]=$true
        $null = HC-Integer $b.binding.revision 1 ([long]::MaxValue)
        foreach ($digest in @($b.binding.sha256,$b.component.manifest_sha256)) { if ($digest -cnotmatch '^[a-f0-9]{64}$') { throw 'snapshot_binding_invalid' } }
        foreach ($text in @($b.component.id,$b.component.version,$b.component.protocol)) { if ($text -cnotmatch '^[A-Za-z0-9_.:/-]{1,128}$') { throw 'snapshot_component_invalid' } }
    }
    foreach ($scene in $expected.Keys) { if (-not $scenes.ContainsKey($scene)) { throw 'snapshot_binding_missing' } }
    HC-Fields $s.export @('duration_sec','policy','policy_ref')
    $null = HC-Policy ([pscustomobject]@{policy=$s.export.policy; policy_ref=$s.export.policy_ref})
    $null = HC-Integer $s.export.duration_sec $s.export.policy.export_duration_seconds.min $s.export.policy.export_duration_seconds.max
    return $s
}
function HC-SnapshotHash([string]$ParamsJSON) {
    # Go 将原始 schema2 struct 的紧凑字节嵌入 ParamsJSON；不要用 PowerShell 重编码冒充 Go canonical。
    $null=HC-Snapshot $ParamsJSON
    $state=@{text=$ParamsJSON; i=0}; HC-JsonSpace $state
    if ($state.text[$state.i] -ne '{') { throw 'snapshot_object_required' }; $state.i++
    while ($state.i -lt $state.text.Length) {
        HC-JsonSpace $state
        if ($state.text[$state.i] -eq '}') { break }
        $key=HC-JsonString $state; HC-JsonSpace $state; $state.i++; HC-JsonSpace $state
        $start=$state.i; HC-JsonValue $state 1
        if ($key -ceq 'highlight_center_execution') { return HC-SHA ($ParamsJSON.Substring($start,$state.i-$start)) }
        HC-JsonSpace $state
        if ($state.text[$state.i] -eq ',') { $state.i++ } else { break }
    }
    throw 'snapshot_missing'
}
function HC-Decimal($Value, [bool]$Positive, [bool]$Signed = $false) {
    $text = [Convert]::ToString($Value, [Globalization.CultureInfo]::InvariantCulture)
    if ($text.Length -gt 64 -or $text -cnotmatch '^-?[0-9]+(?:\.[0-9]+)?$') { throw 'probe_number_invalid' }
    $number = [decimal]::Parse($text, [Globalization.CultureInfo]::InvariantCulture)
    if ((-not $Signed -and $number -lt 0) -or ($Positive -and $number -le 0)) { throw 'probe_number_invalid' }
    return $number
}
function HC-Probe([int]$ExitCode, [string]$Text, [int]$Seconds) {
    if ($ExitCode -ne 0) { throw 'ffprobe_exit_nonzero' }
    $null = HC-Integer $Seconds 1 600
    $p = HC-Json $Text 65536
    if ($null -ne $p.PSObject.Properties['error'] -or @($p.streams).Count -ne 2) { throw 'probe_tracks_invalid' }
    $v = @($p.streams | Where-Object { $_.codec_type -ceq 'video' -and $_.codec_name -ceq 'h264' })
    $a = @($p.streams | Where-Object { $_.codec_type -ceq 'audio' -and $_.codec_name -ceq 'aac' })
    if ($v.Count -ne 1 -or $a.Count -ne 1) { throw 'probe_tracks_invalid' }
    $v=$v[0]; $a=$a[0]
    if ($v.avg_frame_rate -cnotmatch '^([1-9][0-9]{0,8})/([1-9][0-9]{0,8})$') { throw 'probe_fps_invalid' }
    $frame = [decimal]$Matches[2] / [decimal]$Matches[1]
    if ($frame -gt 1 -or $frame -lt ([decimal]1/1000)) { throw 'probe_fps_invalid' }
    $sample = HC-Decimal $a.sample_rate $true
    if ($sample -lt 8000 -or $sample -gt 384000 -or [decimal]::Truncate($sample) -ne $sample) { throw 'probe_sample_rate_invalid' }
    if ($v.nb_read_frames -cnotmatch '^[1-9][0-9]*$' -or $a.nb_read_frames -cnotmatch '^[1-9][0-9]*$') { throw 'probe_frames_missing' }
    $aac = [decimal]1024/$sample; $tol = $frame+$aac
    $starts=@(); $durations=@(); $index=0
    foreach ($track in @($p.format,$v,$a)) {
        $start=HC-Decimal $track.start_time $false; $duration=HC-Decimal $track.duration $true
        $bound=@($tol,$frame,$aac)[$index]
        if ($start -gt $bound -or [Math]::Abs($duration-$Seconds) -gt $tol) { throw 'probe_duration_invalid' }
        $starts += $start; $durations += $duration; $index++
    }
    $drift=[Math]::Abs($durations[1]-$durations[2]); $endDrift=[Math]::Abs(($starts[1]+$durations[1])-($starts[2]+$durations[2]))
    if ($drift -ge [decimal]0.1 -or $endDrift -ge [decimal]0.1) { throw 'probe_av_drift_invalid' }
    $frames=HC-Decimal $v.nb_read_frames $true
    if ([Math]::Abs($frames*$frame-$durations[1]) -gt $frame) { throw 'probe_frame_duration_invalid' }
    return [pscustomobject]@{requested_seconds=$Seconds; container_seconds=$durations[0]; video_seconds=$durations[1]; audio_seconds=$durations[2]; container_start=$starts[0]; video_start=$starts[1]; audio_start=$starts[2]; tolerance_seconds=$tol; av_duration_difference=$drift; av_end_difference=$endDrift; video_frames=$frames; audio_frames=$a.nb_read_frames; fps=([decimal]1/$frame); sample_rate=$sample}
}
function HC-Output([string]$Directory) {
    $root = HC-Existing $Directory $true
    $mp4 = @(); $pending = @($root)
    while ($pending.Count -gt 0) {
        $current=$pending[0]; $pending=@($pending | Select-Object -Skip 1)
        foreach ($item in Get-ChildItem -LiteralPath $current -Force) {
            if (($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0 -or -not (HC-Under $item.FullName $root)) { throw 'output_boundary_invalid' }
            if ($item.PSIsContainer) { $pending += $item.FullName }
            elseif ($item.Extension -ieq '.mp4') { $mp4 += $item }
        }
    }
    if ($mp4.Count -ne 1 -or $mp4[0].Length -le 0) { throw 'output_count_or_size_invalid' }
    return $mp4[0].FullName
}
function HC-Fingerprint([string[]]$Paths) {
    foreach ($path in $Paths) {
        $full=HC-Existing $path $false; $item=Get-Item -LiteralPath $full -Force
        $size=$item.Length; $ticks=$item.LastWriteTimeUtc.Ticks
        $hash=(Get-FileHash -LiteralPath $full -Algorithm SHA256).Hash.ToLowerInvariant()
        $item.Refresh()
        if ($size -ne $item.Length -or $ticks -ne $item.LastWriteTimeUtc.Ticks) { throw 'integrity_changed_during_hash' }
        [pscustomobject]@{path=$full; size=$size; mtime_utc=$item.LastWriteTimeUtc.ToString('o'); mtime_ticks=$ticks; sha256=$hash}
    }
}
function HC-NewJSON([string]$Path, $Object) {
    $json=ConvertTo-Json -InputObject $Object -Depth 64
    # 证据二次防漏：token 始终只在内存；禁止原始响应/旧 ParamsJSON 整包落盘。
    if ($script:hcToken -and $json.Contains($script:hcToken)) { throw 'evidence_secret_forbidden' }
    $bytes=[Text.UTF8Encoding]::new($false).GetBytes($json)
    $file=[IO.File]::Open($Path,[IO.FileMode]::CreateNew,[IO.FileAccess]::Write,[IO.FileShare]::Read)
    try { $file.Write($bytes,0,$bytes.Length) } finally { $file.Dispose() }
}
function HC-Request([string]$Method,[string]$Route,$Body=$null) {
    # 仅固定只读端点、创建与本次 ID 的显式 run；无重试、无代理、无重定向。
    if ($Method -eq 'GET') {
        if ($Route -notmatch '^/api/(mode|run/state|ffmpeg/status|cardkey/status|highlight-export-policy|tasks(?:/[1-9][0-9]*|\?limit=200&before_id=[0-9]+)?)$') { throw 'request_route_forbidden' }
    } elseif ($Method -ne 'POST' -or ($Route -ne '/api/tasks' -and $Route -ne ('/api/tasks/'+$script:hcTaskID+'/run'))) { throw 'request_route_forbidden' }
    $request=[Net.Http.HttpRequestMessage]::new([Net.Http.HttpMethod]::new($Method),$script:hcURL+$Route)
    $null=$request.Headers.TryAddWithoutValidation('X-Fengshen-Token',$script:hcToken)
    if ($null -ne $Body) { $request.Content=[Net.Http.StringContent]::new((ConvertTo-Json -InputObject $Body -Depth 32 -Compress),[Text.Encoding]::UTF8,'application/json') }
    $response=$null; $stream=$null; $memory=$null
    try {
        try { $response=$script:hcHTTP.SendAsync($request,[Net.Http.HttpCompletionOption]::ResponseHeadersRead).GetAwaiter().GetResult() } catch { throw 'http_status_0_network_unknown_no_retry' }
        $status=[int]$response.StatusCode
        # 错误不读 body，也不反射远端 message/code；只输出稳定本地码及 HTTP 状态。
        if ($status -lt 200 -or $status -ge 300) { throw ('http_status_'+$status+'_request_rejected_no_retry') }
        if ($null -eq $response.Content.Headers.ContentType -or $response.Content.Headers.ContentType.MediaType -ne 'application/json') { throw 'http_response_type_invalid' }
        $stream=$response.Content.ReadAsStreamAsync().GetAwaiter().GetResult(); $memory=[IO.MemoryStream]::new(); $buffer=New-Object byte[] 8192
        $readClock=[Diagnostics.Stopwatch]::StartNew()
        while ($true) {
            $remaining=30000-[int]$readClock.ElapsedMilliseconds
            if ($remaining -le 0) { throw 'http_status_0_read_unknown_no_retry' }
            $read=$stream.ReadAsync($buffer,0,$buffer.Length)
            if (-not $read.Wait([Math]::Min(15000,$remaining))) { throw 'http_status_0_read_unknown_no_retry' }
            $count=$read.GetAwaiter().GetResult(); if ($count -eq 0) { break }
            if ($memory.Length+$count -gt 16777216) { throw 'http_response_size_invalid' }
            $memory.Write($buffer,0,$count)
        }
        $responseText=[Text.UTF8Encoding]::new($false,$true).GetString($memory.ToArray())
        if ($responseText.Contains($script:hcToken)) { throw 'http_response_secret_forbidden' }
        return HC-Json $responseText 16777216
    } finally {
        if ($null -ne $memory) { $memory.Dispose() }; if ($null -ne $stream) { $stream.Dispose() }
        if ($null -ne $response) { $response.Dispose() }; $request.Dispose()
    }
}
function HC-Idle {
    if ((HC-Request GET '/api/mode').mode -cne 'traditional') { throw 'traditional_mode_required_no_switch' }
    $state=HC-Request GET '/api/run/state'
    if ($state.running -isnot [bool] -or $state.running -or $state.queued -ne 0 -or @($state.active_task_ids).Count -ne 0) { throw 'engine_not_idle' }
    # 全分页检查，避免首页 200 条之外有 queued/running；不保存其他任务的配置。
    $before=0; $pages=0
    do {
        $page=HC-Request GET ('/api/tasks?limit=200&before_id='+$before); $pages++
        foreach ($task in $page.tasks) { if ($task.status -in @('running','queued')) { throw 'other_task_active' } }
        if (-not $page.has_older) { break }
        if (@($page.tasks).Count -eq 0 -or $pages -gt 10000) { throw 'task_pagination_invalid' }
        $next=[long]$page.tasks[-1].id
        if ($next -le 0 -or ($before -gt 0 -and $next -ge $before)) { throw 'task_pagination_invalid' }; $before=$next
    } while ($true)
}
function HC-ReadJSONFile([string]$Path) {
    $full=HC-Existing $Path $false
    if ((Get-Item -LiteralPath $full).Length -gt 16777216) { throw 'evidence_input_size_invalid' }
    return HC-Json ([IO.File]::ReadAllText($full,[Text.UTF8Encoding]::new($false,$true))) 16777216
}
function HC-JobEvidence($Journal,[string]$TaskID,$Snapshot) {
    if ($Journal.schema -ne 1 -or $Journal.task_id -cne $TaskID -or $Journal.active -ne $false -or $Journal.snapshot_sha256 -cnotmatch '^[a-f0-9]{64}$' -or @($Journal.jobs).Count -eq 0) { throw 'job_evidence_invalid' }
    $jobs=@(); $scenes=@{}; $receipts=@($Journal.jobs)
    if ($null -ne $Journal.PSObject.Properties['media_requests']) {
        foreach ($media in $Journal.media_requests) {
            if ($null -eq $media.PSObject.Properties['Snapshot'] -or $null -eq $media.Snapshot) { throw 'media_job_outcome_unresolved' }
            $receipts += $media.Snapshot
        }
    }
    $seenJobs=@{}
    foreach ($j in $receipts) {
        if ($j.TaskID -cne $TaskID -or $j.ID -cnotmatch '^[A-Za-z0-9_-]{1,128}$' -or $j.RequestID -cnotmatch '^[A-Za-z0-9_-]{1,128}$' -or $j.BodySHA256 -cnotmatch '^[a-f0-9]{64}$' -or $j.State -cne 'succeeded') { throw 'job_not_succeeded_or_invalid' }
        $match=@($Snapshot.bindings | Where-Object { $_.binding.scene -ceq $j.Binding.scene -and $_.binding.revision -eq $j.Binding.revision -and $_.binding.sha256 -ceq $j.Binding.sha256 })
        if ($match.Count -ne 1) { throw 'job_binding_mismatch' }
        if ($seenJobs.ContainsKey($j.ID)) { throw 'job_duplicate_invalid' }; $seenJobs[$j.ID]=$true
        $null=HC-Integer $j.Cursor 1 ([long]::MaxValue)
        $created=[DateTimeOffset]::Parse($j.CreatedAt,[Globalization.CultureInfo]::InvariantCulture)
        $started=[DateTimeOffset]::Parse($j.StartedAt,[Globalization.CultureInfo]::InvariantCulture)
        $finished=[DateTimeOffset]::Parse($j.FinishedAt,[Globalization.CultureInfo]::InvariantCulture)
        if ($created.Year -lt 2020 -or $started -lt $created -or $finished -lt $started) { throw 'job_timestamps_invalid' }
        $scenes[$j.Binding.scene]=$true
        $jobs += [pscustomobject]@{id=$j.ID; request_id=$j.RequestID; task_id=$j.TaskID; binding=$match[0].binding; body_sha256=$j.BodySHA256; state=$j.State; created_at=$j.CreatedAt; started_at=$j.StartedAt; finished_at=$j.FinishedAt}
    }
    foreach ($b in $Snapshot.bindings) { if (-not $scenes.ContainsKey($b.binding.scene)) { throw 'job_capability_not_verified' } }
    return [pscustomobject]@{schema=1; task_id=$TaskID; snapshot_sha256=$Journal.snapshot_sha256; jobs=$jobs}
}

$script:hcToken=''; $script:hcTaskID=''; $script:hcHTTP=$null
$evidence=''; $out=''; $beforeSources=$null; $beforeIntegrity=$null; $sources=@(); $failure=''; $phase='preflight'; $success=$false
try {
    if ($env:OS -ne 'Windows_NT') { throw 'windows_required' }
    $script:hcURL=HC-EngineURL $EngineURL
    $repo=[IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
    $SourceDir=HC-Existing $SourceDir $true
    if ($SourceDir.TrimEnd('\') -ine 'D:\一院烟火，岁岁向南') { throw 'specified_source_only' }
    $EvidenceParent=HC-Existing $EvidenceParent $true
    if ((HC-Under $EvidenceParent $repo) -or (HC-Under $EvidenceParent $SourceDir)) { throw 'external_evidence_parent_required' }
    $FFprobe=HC-Existing $FFprobe $false
    if ([IO.Path]::GetExtension($FFprobe) -ine '.exe') { throw 'ffprobe_exe_required' }
    $TokenFile=HC-Existing $TokenFile $false
    if ((HC-Under $TokenFile $EvidenceParent) -or (HC-Under $TokenFile $SourceDir)) { throw 'token_outside_evidence_and_source_required' }
    if ((Get-Item -LiteralPath $TokenFile).Length -gt 4096) { throw 'token_file_invalid' }
    foreach ($path in $IntegrityFiles) {
        $full=HC-Existing $path $false
        if ($full -ieq $TokenFile -or [IO.Path]::GetFileName($full) -imatch '(cardkey|device.?key|token|secret)') { throw 'credential_integrity_input_forbidden' }
    }
    $script:hcToken=[IO.File]::ReadAllText($TokenFile).Trim()
    if ($script:hcToken -cnotmatch '^[A-Za-z0-9_-]{16,512}$') { throw 'token_file_invalid' }
    Add-Type -AssemblyName System.Net.Http
    $handler=[Net.Http.HttpClientHandler]::new(); $handler.UseProxy=$false; $handler.Proxy=$null; $handler.AllowAutoRedirect=$false; $handler.UseCookies=$false; $handler.UseDefaultCredentials=$false
    $script:hcHTTP=[Net.Http.HttpClient]::new($handler); $script:hcHTTP.Timeout=[TimeSpan]::FromSeconds(20)
    HC-Idle
    $ff=HC-Request GET '/api/ffmpeg/status'
    if ($ff.phase -cne 'ready' -or $ff.ready -ne $true) { throw 'ffmpeg_not_ready_no_download' }
    $auth=HC-Request GET '/api/cardkey/status'
    if ($auth.status -cne 'active' -or $auth.activated -ne $true) { throw 'device_authorization_required_no_activation' }
    $expiry=HC-Integer $auth.expires_at 0 ([long]::MaxValue)
    $nowUnix=[long][Math]::Floor(([DateTime]::UtcNow-[DateTime]::SpecifyKind([DateTime]'1970-01-01',[DateTimeKind]::Utc)).TotalSeconds)
    if ($expiry -gt 0 -and $expiry -le $nowUnix) { throw 'device_authorization_expired' }
    # status 是本机只读状态；有效服务端授权由 policy resolve 和创建/运行门禁再次核验。
    $policy=HC-Policy (HC-Request GET '/api/highlight-export-policy')
    $sources=@(HC-Sources $SourceDir)
    $beforeSources=@(HC-Fingerprint @($sources | ForEach-Object { $_.path }))
    $beforeIntegrity=@(HC-Fingerprint $IntegrityFiles)
    $runName='高光验收-'+[DateTime]::UtcNow.ToString('yyyyMMdd-HHmmss')+'-'+[Guid]::NewGuid().ToString('N')
    $evidenceCandidate=Join-Path $EvidenceParent $runName; $out=Join-Path $SourceDir $runName
    if ((Test-Path -LiteralPath $evidenceCandidate) -or (Test-Path -LiteralPath $out)) { throw 'fresh_directory_required' }
    $null=New-Item -ItemType Directory -Path $evidenceCandidate
    $evidence=$evidenceCandidate
    HC-NewJSON (Join-Path $evidence 'sources-before.json') $beforeSources
    HC-NewJSON (Join-Path $evidence 'integrity-before.json') $beforeIntegrity
    HC-NewJSON (Join-Path $evidence 'policy.json') $policy
    HC-NewJSON (Join-Path $evidence 'preflight.json') ([ordered]@{mode='traditional'; ffmpeg='ready'; local_device='active'; server_policy='authorized'; source_order=$sources; integrity_scope='Explicit IntegrityFiles only; unlisted weights/history are not_verified. No consumer config or key is copied.'; playback='not_verified'})
    $null=New-Item -ItemType Directory -Path $out
    HC-Idle
    $body=[ordered]@{task_mode='highlight'; name=$runName; src_dir=$SourceDir; episode_regex='([0-9]+)'; episode_files=@($sources | ForEach-Object {$_.path}); out_dir=$out; out_name='高光验收-{task}-{seq:03d}.mp4'; target=1; run_now=$false; model_execution='center'; export_duration_sec=$policy.policy.export_duration_seconds.default; export_policy_ref=$policy.policy_ref}
    HC-NewJSON (Join-Path $evidence 'create-intent.json') $body
    $phase='create_outcome_unknown_do_not_resubmit'
    $created=HC-Request POST '/api/tasks' $body
    $script:hcTaskID=[string](HC-Integer $created.task.id 1 ([long]::MaxValue))
    # 先独占落盘 ID，然后才允许 /run；写证据失败也不重发创建。
    HC-NewJSON (Join-Path $evidence 'task-id.json') ([ordered]@{task_id=$script:hcTaskID; out_dir=$out; workdir=$created.task.workdir; run_now=$false})
    $task=HC-Request GET ('/api/tasks/'+$script:hcTaskID)
    if ($task.status -cne 'created' -or $task.target -ne 1 -or $task.out_dir -ine $out -or $task.src_dir -ine $SourceDir) { throw 'created_task_mismatch' }
    $snapshot=HC-Snapshot $task.params_json
    if ($snapshot.export.duration_sec -ne $policy.policy.export_duration_seconds.default -or (ConvertTo-Json $snapshot.export.policy_ref -Compress) -cne (ConvertTo-Json $policy.policy_ref -Compress)) { throw 'frozen_policy_mismatch' }
    $snapshotText=ConvertTo-Json -InputObject $snapshot -Depth 64 -Compress
    $snapshotSHA=HC-SnapshotHash $task.params_json
    HC-NewJSON (Join-Path $evidence 'snapshot-identity.json') ([ordered]@{sha256=$snapshotSHA; scope='Exact embedded Go schema2 JSON bytes only; no legacy config persisted'})
    HC-NewJSON (Join-Path $evidence 'schema2-snapshot.json') $snapshot
    HC-Idle
    HC-NewJSON (Join-Path $evidence 'run-intent.json') ([ordered]@{task_id=$script:hcTaskID; method='POST'; route=('/api/tasks/'+$script:hcTaskID+'/run'); retry='never'})
    $phase='run_outcome_unknown_do_not_resubmit'
    $started=HC-Request POST ('/api/tasks/'+$script:hcTaskID+'/run') ([ordered]@{})
    if ([string]$started.task_id -cne $script:hcTaskID -or $started.status -cne 'started') { throw 'run_not_started_or_queued' }
    $phase='polling'; $clock=[Diagnostics.Stopwatch]::StartNew(); $poll=0
    do {
        if ($clock.Elapsed.TotalSeconds -ge $DeadlineSeconds) { throw 'task_deadline_unknown_no_stop_no_retry' }
        if ((HC-Request GET '/api/mode').mode -cne 'traditional') { throw 'mode_changed_task_unknown' }
        $task=HC-Request GET ('/api/tasks/'+$script:hcTaskID); $poll++
        if ([string]$task.id -cne $script:hcTaskID) { throw 'task_identity_invalid' }
        HC-NewJSON (Join-Path $evidence ('poll-{0:D6}.json' -f $poll)) ([ordered]@{task_id=$script:hcTaskID; status=$task.status; done=$task.done; failed=$task.failed; utc=[DateTime]::UtcNow.ToString('o')})
        if ($task.status -ceq 'done') { break }
        if ($task.status -notin @('running','queued')) { throw 'task_failed_stopped_or_unknown' }
        Start-Sleep -Seconds ([Math]::Min($PollSeconds,[Math]::Max(1,[int]($DeadlineSeconds-$clock.Elapsed.TotalSeconds))))
    } while ($true)
    if ($task.done -ne 1 -or $task.failed -ne 0 -or $task.target -ne 1) { throw 'task_exhausted_failed_or_shortfall' }
    if ($task.out_dir -ine $out -or (HC-SnapshotHash $task.params_json) -cne $snapshotSHA -or (ConvertTo-Json -InputObject (HC-Snapshot $task.params_json) -Depth 64 -Compress) -cne $snapshotText) { throw 'frozen_snapshot_changed' }
    $work=HC-Existing $task.workdir $true
    $journal=HC-JobEvidence (HC-ReadJSONFile (Join-Path $work 'highlight_center_jobs.json')) $script:hcTaskID $snapshot
    if ($journal.snapshot_sha256 -cne $snapshotSHA) { throw 'job_snapshot_hash_mismatch' }
    HC-NewJSON (Join-Path $evidence 'center-jobs.json') $journal
    $catalogName='highlight_catalog.json'; if ($snapshot.analysis_chain -ceq 'audio_text_stream_v1') { $catalogName='highlight_stream_catalog.json' }
    $catalog=HC-ReadJSONFile (Join-Path $work $catalogName)
    if ($catalog.task_id -cne $script:hcTaskID -or @($catalog.selected).Count -ne 1 -or $catalog.execution.model_execution -cne 'center' -or $catalog.execution.center.snapshot_sha256 -cne $journal.snapshot_sha256) { throw 'catalog_identity_invalid' }
    if ($catalog.analysis_summary.target_shortfall -ne 0 -or $catalog.analysis_summary.zero_output -ne $false) { throw 'catalog_exhausted_or_shortfall' }
    if ($catalogName -eq 'highlight_stream_catalog.json' -and $catalog.analysis.state -cne 'target_reached') { throw 'stream_exhausted_or_unknown' }
    $selected=$catalog.selected[0]
    if (@($sources | Where-Object {$_.path -ieq $selected.source_path -and $_.episode -eq $selected.episode}).Count -ne 1) { throw 'selected_source_outside_manifest' }
    $start=HC-Decimal $selected.start_sec $false; $end=HC-Decimal $selected.end_sec $true
    if ($end -le $start) { throw 'selected_range_invalid' }
    # 不复制转写全文；真实批处理转写由 journal 的 transcribe job 引用证明，不捏造未持久化的文本。
    $transcriptEvidence=[ordered]@{status='job_reference_only'; jobs=@($journal.jobs | Where-Object {$_.binding.scene -ceq 'highlight.transcribe'} | ForEach-Object {$_.id}); full_text='not_copied'; persistent_result='not_verified'}
    if ($catalogName -eq 'highlight_stream_catalog.json') {
        $checkpointFile=Join-Path $work 'highlight_stream_checkpoint.json'
        $checkpoint=HC-ReadJSONFile $checkpointFile
        if (@($checkpoint.stable_items).Count -eq 0 -or $checkpoint.source_identity -cnotmatch '^[a-f0-9]{64}$' -or $checkpoint.execution_sha256 -cnotmatch '^[a-f0-9]{64}$') { throw 'stream_transcript_evidence_missing' }
        $transcriptEvidence.status='stable_checkpoint_reference'; $transcriptEvidence['path']=$checkpointFile
        $transcriptEvidence['sha256']=(Get-FileHash -LiteralPath $checkpointFile -Algorithm SHA256).Hash.ToLowerInvariant()
        $transcriptEvidence['stable_items_count']=@($checkpoint.stable_items).Count
        $transcriptEvidence['committed_through_sec']=$checkpoint.committed_through_sec
        $transcriptEvidence.persistent_result='checkpoint_present'
    }
    HC-NewJSON (Join-Path $evidence 'transcript-reference.json') $transcriptEvidence
    HC-NewJSON (Join-Path $evidence 'selection.json') ([ordered]@{task_id=$script:hcTaskID; episode=$selected.episode; source_path=$selected.source_path; start_sec=$start; end_sec=$end; score=$selected.score; catalog_file=(Join-Path $work $catalogName); catalog_sha256=(Get-FileHash -LiteralPath (Join-Path $work $catalogName) -Algorithm SHA256).Hash.ToLowerInvariant(); analysis_summary_counts=@{candidates=$catalog.analysis_summary.candidates; accepted_events=$catalog.analysis_summary.accepted_events; selected_events=$catalog.analysis_summary.selected_events}})
    $exportFile=Join-Path $work 'highlight_export_0001.json'
    $export=HC-ReadJSONFile $exportFile
    if ($export.valid -ne $true -or $export.seq -ne 1 -or $export.requested_seconds -ne $snapshot.export.duration_sec -or (ConvertTo-Json $export.policy_ref -Compress) -cne (ConvertTo-Json $snapshot.export.policy_ref -Compress)) { throw 'engine_export_not_verified' }
    HC-NewJSON (Join-Path $evidence 'engine-export-reference.json') ([ordered]@{path=$exportFile; sha256=(Get-FileHash -LiteralPath $exportFile -Algorithm SHA256).Hash.ToLowerInvariant()})
    $video=HC-Output $out
    $phase='ffprobe'
    # FFprobe 只有文件路径参数，无 token；stderr 只写本次独占证据目录，不向控制台反射。
    $probeText=(& $FFprobe '-v' 'error' '-count_frames' '-show_entries' 'format=duration,start_time:stream=codec_type,codec_name,duration,start_time,avg_frame_rate,sample_rate,nb_read_frames' '-of' 'json' $video 2> (Join-Path $evidence 'ffprobe-stderr.txt')) -join "`n"
    $probeExit=$LASTEXITCODE
    $measurements=HC-Probe $probeExit $probeText $snapshot.export.duration_sec
    HC-NewJSON (Join-Path $evidence 'ffprobe.json') (HC-Json $probeText 65536)
    HC-NewJSON (Join-Path $evidence 'output.json') ([ordered]@{task_id=$script:hcTaskID; path=$video; sha256=(Get-FileHash -LiteralPath $video -Algorithm SHA256).Hash.ToLowerInvariant(); measurements=$measurements; playback='not_verified'})
    $phase='media_verified_playback_not_verified'; $success=$true
} catch {
    # 不打印异常对象/调用栈/HTTP body，意外系统异常统一稳定码。
    $failure=HC-SafeLabel $_.Exception.Message $script:hcToken
} finally {
    if ($evidence) {
        try {
            if ($null -ne $beforeSources) {
                $afterSources=@(HC-Fingerprint @($sources | ForEach-Object {$_.path}))
                HC-NewJSON (Join-Path $evidence 'sources-after.json') $afterSources
                $discovered=@(HC-Sources $SourceDir)
                if ((ConvertTo-Json -InputObject $beforeSources -Depth 8 -Compress) -cne (ConvertTo-Json -InputObject $afterSources -Depth 8 -Compress) -or (ConvertTo-Json -InputObject $sources -Depth 8 -Compress) -cne (ConvertTo-Json -InputObject $discovered -Depth 8 -Compress)) { $success=$false; $failure='source_integrity_changed' }
            }
            if ($null -ne $beforeIntegrity) {
                $afterIntegrity=@(HC-Fingerprint $IntegrityFiles)
                HC-NewJSON (Join-Path $evidence 'integrity-after.json') $afterIntegrity
                if ((ConvertTo-Json -InputObject $beforeIntegrity -Depth 8 -Compress) -cne (ConvertTo-Json -InputObject $afterIntegrity -Depth 8 -Compress)) { $success=$false; $failure='explicit_integrity_changed' }
            }
        } catch { $success=$false; $failure='post_integrity_verification_failed' }
        try { HC-NewJSON (Join-Path $evidence 'result.json') ([ordered]@{task_id=$script:hcTaskID; phase=$phase; media_verified=$success; code=$failure; playback='not_verified'; output_directory=$out; automatic_retry=$false; automatic_stop=$false; weights_and_history_scope='Explicit IntegrityFiles only; otherwise not_verified'; retained=$true}) } catch { $success=$false; $failure='result_evidence_write_failed' }
    }
    if ($null -ne $script:hcHTTP) { $script:hcHTTP.Dispose() }
    $script:hcToken=''
}
if (-not $success) {
    Write-Output ('FAILED code='+$failure+' phase='+$phase+' task_id='+$script:hcTaskID)
    Write-Output '保留本次证据和输出；未知创建/运行结果必须人工只读核查，禁止直接重跑创建。未停止任何任务。'
    exit 1
}
Write-Output ('MEDIA VERIFIED task_id='+$script:hcTaskID+'；播放检查 not_verified；本次证据：'+$evidence)
exit 0
