package config

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/user/store"
	"fengshen-slicer/engine/highlight/domain"
)

// 升级前保存的文件不含任何新字段；omitempty 必须保证 canonical 字节不变。
var newStreamJSONKeys = []string{
	`"max_candidates_per_episode"`,
	`"stream_window_sec"`, `"stream_step_sec"`, `"stream_stable_rounds"`,
	`"stream_timestamp_tolerance_sec"`, `"stream_finalize_delay_sec"`,
	`"vad_noise_floor_percentile"`, `"vad_enter_offset_db"`, `"vad_exit_offset_db"`,
	`"vad_absolute_enter_dbfs"`, `"vad_absolute_exit_dbfs"`, `"vad_enter_frames"`, `"vad_exit_frames"`,
	`"vad_min_speech_duration_sec"`, `"vad_merge_speech_gap_sec"`, `"vad_pause_threshold_sec"`,
	`"pitch_min_hz"`, `"pitch_max_hz"`, `"pitch_min_rms"`, `"pitch_min_confidence"`, `"pitch_max_zero_crossing_rate"`,
	`"overlap_min_consecutive_frames"`, `"overlap_min_confidence"`,
	`"whisper_stream_cli_path"`,
}

func validStreamHighlightConfig() HighlightConfig {
	config := DefaultHighlightConfig()
	config.Scoring.Model = "qwen2.5:7b"
	return config
}

func savedAudioTextV1Config() HighlightConfig {
	config := DefaultHighlightConfig()
	config.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
	config.Analysis = DefaultHighlightCore().Analysis
	config.Scoring.Model = "qwen2.5:7b"
	config.Version = 3
	return config
}

func TestFreshInstallDefaultsToStreamChain(t *testing.T) {
	config := DefaultHighlightConfig()
	if config.AnalysisChain != string(domain.AnalysisChainAudioTextStreamV1) || config.AudioFeatureSchema != domain.AudioFeatureSchemaV1 || config.PromptVersion != domain.AudioTextPromptV1 {
		t.Fatalf("全新安装默认链错误: %+v", config)
	}
	want := DefaultHighlightStreamAnalysis(DefaultHighlightCore().Analysis)
	if config.Analysis != want {
		t.Fatalf("流式默认值与公开契约不一致: %+v", config.Analysis)
	}
	if config.Analysis.MinHighlightsPerEpisode != 1 || config.Analysis.StreamWindowSec != 30 || config.Analysis.StreamStepSec != 2 || config.Analysis.StreamStableRounds != 2 || config.Analysis.StreamTimestampToleranceSec != 0.20 || config.Analysis.StreamFinalizeDelaySec != 2 || config.Analysis.MaxCandidatesPerEpisode != 0 {
		t.Fatalf("流式默认值错误: %+v", config.Analysis)
	}
	if err := validStreamHighlightConfig().Validate(); err != nil {
		t.Fatalf("全新流式默认配置必须合法: %v", err)
	}

	manager := NewHighlightConfigManager(t.TempDir(), newCountingHighlightSecretStore())
	initial, set, err := manager.Load(context.Background())
	if err != nil || set || initial.Version != 0 || initial.AnalysisChain != string(domain.AnalysisChainAudioTextStreamV1) {
		t.Fatalf("未保存文件时默认应为流式链: %+v set=%t err=%v", initial, set, err)
	}
	if _, err := manager.Snapshot(context.Background()); err == nil {
		t.Fatal("未保存的流式默认配置不得启动任务")
	}
}

func TestSavedAudioTextAndLegacyConfigsAreNotMigrated(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	manager := NewHighlightConfigManager(root, newCountingHighlightSecretStore())
	saved := savedAudioTextV1Config()
	data, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range newStreamJSONKeys {
		if strings.Contains(string(data), key) {
			t.Fatalf("旧 audio_text_v1 序列化不得出现新字段 %s: %s", key, data)
		}
	}
	// 模拟 min_highlights_per_episode 加入前保存的 audio_text_v1 文件。
	data = []byte(strings.Replace(string(data), `"min_highlights_per_episode":1,`, "", 1))
	if strings.Contains(string(data), "min_highlights_per_episode") {
		t.Fatalf("历史 audio_text_v1 fixture 仍包含每集保底字段: %s", data)
	}
	if err := os.WriteFile(filepath.Join(root, "highlight-config.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, _, err := manager.Load(ctx)
	if err != nil {
		t.Fatalf("已保存 audio_text_v1 配置加载失败: %v", err)
	}
	if loaded.AnalysisChain != string(domain.AnalysisChainAudioTextV1) {
		t.Fatalf("已有显式配置被静默迁移: %+v", loaded)
	}
	if loaded.Analysis != DefaultHighlightCore().Analysis {
		t.Fatalf("旧配置继承了流式默认值: %+v", loaded.Analysis)
	}
	if err := loaded.Validate(); err != nil {
		t.Fatalf("升级后旧 audio_text_v1 配置必须仍然合法: %v", err)
	}
	if _, err := manager.Snapshot(ctx); err != nil {
		t.Fatalf("旧 audio_text_v1 配置不能用于新任务: %v", err)
	}

	legacy := legacyHighlightConfigDefaults()
	legacy.Version = 7
	legacy.Scoring.Model = "legacy-cloud-model"
	legacyData, _ := json.Marshal(legacy)
	// 另一份历史档案用独立根目录:迁移会把模型固化进 config.json,
	// 同根再投档案会被当作残留清除而非重新读取。
	legacyRoot := t.TempDir()
	legacyManager := NewHighlightConfigManager(legacyRoot, newCountingHighlightSecretStore())
	if err := os.WriteFile(filepath.Join(legacyRoot, "highlight-config.json"), legacyData, 0o600); err != nil {
		t.Fatal(err)
	}
	loadedLegacy, _, err := legacyManager.Load(ctx)
	if err != nil || loadedLegacy.AnalysisChain != "" || loadedLegacy.ModelExecution != string(domain.ModelExecutionCloud) {
		t.Fatalf("legacy 配置被迁移: %+v err=%v", loadedLegacy, err)
	}
	legacyAnalysis := DefaultHighlightCore().Analysis
	legacyAnalysis.MinHighlightsPerEpisode = 0
	if loadedLegacy.Analysis != legacyAnalysis {
		t.Fatalf("legacy 配置继承了音频文本默认值: %+v", loadedLegacy.Analysis)
	}
	if _, err := legacyManager.Snapshot(ctx); err == nil {
		t.Fatal("legacy 配置不得直接启动新任务")
	}
}

func TestStreamConfigHashStabilityAndStreamPathExclusion(t *testing.T) {
	// 旧快照哈希稳定性：流式字段为零时 canonical JSON 与升级前字节一致。
	old := savedAudioTextV1Config()
	canonical, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range newStreamJSONKeys {
		if strings.Contains(string(canonical), key) {
			t.Fatalf("零值新字段进入 canonical 哈希字节 %s: %s", key, canonical)
		}
	}

	stream := validStreamHighlightConfig()
	stream.Version = 2
	baseline := stream.Ref().SHA256
	stream.Local.WhisperStreamCLIPath = `W:\private\whisper-stream-cli.exe`
	stream.Local.WhisperCLIPath = `W:\private\whisper-cli.exe`
	stream.Local.WhisperModelPath = `W:\private\ggml-small.bin`
	stream.Local.VADModelPath = `W:\private\ggml-silero.bin`
	stream.SecretRevision = "sr-local-revision"
	stream.LocalVision.SecretRevision = "sr-vision-revision"
	if stream.Ref().SHA256 != baseline {
		t.Fatal("本机流式 CLI 路径或秘密修订进入公开 Ref() 哈希")
	}
	if stream.Ref().SecretRevision != "sr-local-revision" {
		t.Fatal("Ref 必须单独携带不透明秘密修订身份")
	}
	windowChanged := stream
	windowChanged.Analysis.StreamWindowSec = 45
	if windowChanged.Ref().SHA256 == baseline {
		t.Fatal("流式公开参数未纳入 Ref() 哈希")
	}
	minimumChanged := stream
	minimumChanged.Analysis.MinHighlightsPerEpisode = 2
	if minimumChanged.Ref().SHA256 == baseline {
		t.Fatal("每集最少高光数未纳入 Ref() 哈希")
	}
}

func TestStreamSnapshotFreezesLocalStreamCLIPath(t *testing.T) {
	saved := validStreamHighlightConfig()
	saved.Version = 4
	saved.Analysis.MinHighlightsPerEpisode = 2
	saved.Local.WhisperStreamCLIPath = `W:\private\whisper-stream-cli.exe`
	saved.Local.WhisperModelPath = `W:\private\ggml-small.bin`
	if err := saved.Validate(); err != nil {
		t.Fatalf("携带流式 CLI 的本地配置必须合法: %v", err)
	}
	params, err := MarshalTaskSnapshot(DefaultLocal(), store.TaskModeHighlight, 2)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := WithLocalHighlightExecution(string(params), saved)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(updated, "whisper-stream-cli.exe") {
		t.Fatalf("本机流式 CLI 路径未冻结进任务快照: %s", updated)
	}
	snapshot, err := HighlightExecutionFromTask(updated)
	if err != nil || snapshot == nil {
		t.Fatalf("流式任务快照不可读: %+v err=%v", snapshot, err)
	}
	if snapshot.AnalysisChain != string(domain.AnalysisChainAudioTextStreamV1) || snapshot.Local.WhisperStreamCLIPath != saved.Local.WhisperStreamCLIPath {
		t.Fatalf("流式执行身份未固化: %+v", snapshot)
	}
	if snapshot.Analysis.MinHighlightsPerEpisode != 2 {
		t.Fatalf("每集最少高光数未通过执行快照 JSON 往返: %+v", snapshot.Analysis)
	}
	if snapshot.LocalConfigSHA256 != snapshot.ConfigRef.SHA256 || snapshot.LocalConfigVersion != saved.Version {
		t.Fatalf("本地流式快照哈希边界错误: %+v", snapshot)
	}
	// 全局后续修改流式 CLI 路径不影响已冻结快照校验（路径不进哈希）。
	rotated := saved
	rotated.Local.WhisperStreamCLIPath = `W:\other\whisper-stream-cli.exe`
	if rotated.Ref().SHA256 != snapshot.ConfigRef.SHA256 {
		t.Fatal("流式 CLI 路径轮换破坏了已冻结公开哈希")
	}

	// 云端流式快照同样接受流式链，并保持云端边界。
	cloud := validStreamHighlightConfig()
	cloud.ModelExecution = string(domain.ModelExecutionCloud)
	cloud.ScoreRoute = string(domain.ScoreRouteHighlightAPI)
	cloud.Scoring.Provider = HighlightProviderDeepSeek
	cloud.Scoring.BaseURL = "https://api.deepseek.com/v1"
	cloud.Scoring.Model = "deepseek-chat"
	cloud.LocalVision = HighlightLocalVisionCfg{}
	ref := HighlightConfigRef{Track: "traditional", Version: 9, SHA256: strings.Repeat("cd", 32), SecretRevision: "server-revision-9"}
	cloudJSON, err := WithCloudHighlightExecution(string(params), cloud, saved.Local, ref)
	if err != nil {
		t.Fatalf("云端流式快照被拒绝: %v", err)
	}
	cloudSnapshot, err := HighlightExecutionFromTask(cloudJSON)
	if err != nil || cloudSnapshot == nil || cloudSnapshot.AnalysisChain != string(domain.AnalysisChainAudioTextStreamV1) {
		t.Fatalf("云端流式快照身份错误: %+v err=%v", cloudSnapshot, err)
	}
}

func TestExplicitZeroStreamValuesSurviveMergeAndReload(t *testing.T) {
	ctx := context.Background()
	manager := NewHighlightConfigManager(t.TempDir(), newCountingHighlightSecretStore())
	incoming := validStreamHighlightConfig()
	incoming.Analysis.StreamTimestampToleranceSec = 0
	incoming.Analysis.StreamFinalizeDelaySec = 0
	incoming.Analysis.MaxCandidatesPerEpisode = 0
	saved, _, err := manager.Save(ctx, incoming, "")
	if err != nil {
		t.Fatalf("显式零值流式配置保存失败: %v", err)
	}
	if saved.Analysis.StreamTimestampToleranceSec != 0 || saved.Analysis.StreamFinalizeDelaySec != 0 {
		t.Fatalf("保存路径覆盖了显式零值: %+v", saved.Analysis)
	}
	loaded, _, err := manager.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Analysis.StreamTimestampToleranceSec != 0 || loaded.Analysis.StreamFinalizeDelaySec != 0 || loaded.Analysis.MaxCandidatesPerEpisode != 0 {
		t.Fatalf("重载后显式零值被默认值覆盖: %+v", loaded.Analysis)
	}
	if loaded.Analysis.StreamWindowSec != 30 || loaded.Analysis.StreamStableRounds != 2 {
		t.Fatalf("非零流式默认值丢失: %+v", loaded.Analysis)
	}

	// PUT 合并语义：请求体按 JSON 字段存在性覆盖既有配置，显式零保留，
	// 缺失字段不被默认值重写。
	existing := loaded
	body := []byte(`{"analysis":{"stream_timestamp_tolerance_sec":0.5,"candidate_workers":3}}`)
	merged := existing
	if err := json.Unmarshal(body, &merged); err != nil {
		t.Fatal(err)
	}
	if merged.Analysis.StreamTimestampToleranceSec != 0.5 || merged.Analysis.CandidateWorkers != 3 {
		t.Fatalf("存在性合并未覆盖显式字段: %+v", merged.Analysis)
	}
	if merged.Analysis.StreamFinalizeDelaySec != 0 || merged.Analysis.StreamWindowSec != 30 {
		t.Fatalf("存在性合并重写了缺失字段: %+v", merged.Analysis)
	}
	zeroBody := []byte(`{"analysis":{"stream_timestamp_tolerance_sec":0}}`)
	zeroed := merged
	if err := json.Unmarshal(zeroBody, &zeroed); err != nil {
		t.Fatal(err)
	}
	if zeroed.Analysis.StreamTimestampToleranceSec != 0 || zeroed.Analysis.CandidateWorkers != 3 {
		t.Fatalf("显式零值合并被默认值覆盖: %+v", zeroed.Analysis)
	}
}

func TestStreamAnalysisValidationBoundaries(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*HighlightAnalysisCfg)
		field  string
	}{
		{"window too small", func(a *HighlightAnalysisCfg) { a.StreamWindowSec = 4 }, "stream_window_sec"},
		{"window too large", func(a *HighlightAnalysisCfg) { a.StreamWindowSec = 121 }, "stream_window_sec"},
		{"step too small", func(a *HighlightAnalysisCfg) { a.StreamStepSec = 0.4 }, "stream_window_sec"},
		{"step too large", func(a *HighlightAnalysisCfg) { a.StreamStepSec = 11 }, "stream_window_sec"},
		{"step above window", func(a *HighlightAnalysisCfg) { a.StreamWindowSec = 5; a.StreamStepSec = 6 }, "stream_window_sec"},
		{"stable rounds zero", func(a *HighlightAnalysisCfg) { a.StreamStableRounds = 0 }, "stream_stable_rounds"},
		{"stable rounds above max", func(a *HighlightAnalysisCfg) { a.StreamStableRounds = 6 }, "stream_stable_rounds"},
		{"tolerance above max", func(a *HighlightAnalysisCfg) { a.StreamTimestampToleranceSec = 2.5 }, "stream_timestamp_tolerance_sec"},
		{"tolerance negative", func(a *HighlightAnalysisCfg) { a.StreamTimestampToleranceSec = -0.1 }, "stream_timestamp_tolerance_sec"},
		{"finalize above max", func(a *HighlightAnalysisCfg) { a.StreamFinalizeDelaySec = 11 }, "stream_finalize_delay_sec"},
		{"noise percentile zero", func(a *HighlightAnalysisCfg) { a.VADNoiseFloorPercentile = 0 }, "vad_noise_floor_percentile"},
		{"noise percentile hundred", func(a *HighlightAnalysisCfg) { a.VADNoiseFloorPercentile = 100 }, "vad_noise_floor_percentile"},
		{"enter offset above max", func(a *HighlightAnalysisCfg) { a.VADEnterOffsetDB = 121 }, "vad_enter_offset_db"},
		{"exit offset above enter", func(a *HighlightAnalysisCfg) { a.VADEnterOffsetDB = 10; a.VADExitOffsetDB = 11 }, "vad_enter_offset_db"},
		{"absolute enter below min", func(a *HighlightAnalysisCfg) { a.VADAbsoluteEnterDBFS = -121 }, "vad_absolute_enter_dbfs"},
		{"absolute exit above enter", func(a *HighlightAnalysisCfg) { a.VADAbsoluteEnterDBFS = -50; a.VADAbsoluteExitDBFS = -40 }, "vad_absolute_enter_dbfs"},
		{"enter frames zero", func(a *HighlightAnalysisCfg) { a.VADEnterFrames = 0 }, "vad_enter_frames"},
		{"exit frames above max", func(a *HighlightAnalysisCfg) { a.VADExitFrames = 1001 }, "vad_enter_frames"},
		{"min speech negative", func(a *HighlightAnalysisCfg) { a.VADMinSpeechDurationSec = -1 }, "vad_min_speech_duration_sec"},
		{"pitch min below floor", func(a *HighlightAnalysisCfg) { a.PitchMinHz = 49 }, "pitch_min_hz"},
		{"pitch bounds equal", func(a *HighlightAnalysisCfg) { a.PitchMinHz = 350 }, "pitch_min_hz"},
		{"pitch max above ceiling", func(a *HighlightAnalysisCfg) { a.PitchMaxHz = 501 }, "pitch_min_hz"},
		{"pitch rms zero", func(a *HighlightAnalysisCfg) { a.PitchMinRMS = 0 }, "pitch_min_rms"},
		{"pitch confidence above one", func(a *HighlightAnalysisCfg) { a.PitchMinConfidence = 1.5 }, "pitch_min_confidence"},
		{"zero crossing above one", func(a *HighlightAnalysisCfg) { a.PitchMaxZeroCrossingRate = 1.2 }, "pitch_max_zero_crossing_rate"},
		{"overlap confidence zero", func(a *HighlightAnalysisCfg) { a.OverlapMinConfidence = 0 }, "overlap_min_confidence"},
		{"overlap frames zero", func(a *HighlightAnalysisCfg) { a.OverlapMinConsecutiveFrames = 0 }, "overlap_min_consecutive_frames"},
		{"overlap frames above max", func(a *HighlightAnalysisCfg) { a.OverlapMinConsecutiveFrames = 101 }, "overlap_min_consecutive_frames"},
		{"long shot above target", func(a *HighlightAnalysisCfg) { a.LongShotStepSec = 61 }, "long_shot_step_sec"},
		{"candidates negative", func(a *HighlightAnalysisCfg) { a.MaxCandidatesPerEpisode = -1 }, "max_candidates_per_episode"},
		{"candidates above max", func(a *HighlightAnalysisCfg) { a.MaxCandidatesPerEpisode = 10000 }, "max_candidates_per_episode"},
		{"minimum negative", func(a *HighlightAnalysisCfg) { a.MinHighlightsPerEpisode = -1 }, "min_highlights_per_episode"},
		{"minimum above max range", func(a *HighlightAnalysisCfg) { a.MinHighlightsPerEpisode = 10000 }, "min_highlights_per_episode"},
		{"minimum exceeds maximum", func(a *HighlightAnalysisCfg) { a.MinHighlightsPerEpisode = a.MaxHighlightsPerEpisode + 1 }, "min_highlights_per_episode"},
	} {
		t.Run(test.name, func(t *testing.T) {
			candidate := validStreamHighlightConfig()
			test.mutate(&candidate.Analysis)
			err := candidate.Validate()
			if err == nil || !strings.Contains(err.Error(), test.field) {
				t.Fatalf("error=%v, want field %s", err, test.field)
			}
		})
	}

	// 合法边界值必须通过。
	edge := validStreamHighlightConfig()
	edge.Analysis.StreamWindowSec = 5
	edge.Analysis.StreamStepSec = 0.5
	edge.Analysis.StreamStableRounds = 5
	edge.Analysis.StreamTimestampToleranceSec = 0
	edge.Analysis.StreamFinalizeDelaySec = 0
	edge.Analysis.VADNoiseFloorPercentile = 99.9
	edge.Analysis.VADEnterOffsetDB = 120
	edge.Analysis.VADExitOffsetDB = 120
	edge.Analysis.VADAbsoluteEnterDBFS = 0
	edge.Analysis.VADAbsoluteExitDBFS = -120
	edge.Analysis.VADEnterFrames = 1000
	edge.Analysis.VADExitFrames = 1
	edge.Analysis.MaxCandidatesPerEpisode = 9999
	edge.Analysis.MinHighlightsPerEpisode = edge.Analysis.MaxHighlightsPerEpisode
	edge.Analysis.LongShotStepSec = 12
	if err := edge.Validate(); err != nil {
		t.Fatalf("合法流式边界值被拒绝: %v", err)
	}

	// 保底 0 = 不保底,是合法下界。
	noMinimum := validStreamHighlightConfig()
	noMinimum.Analysis.MinHighlightsPerEpisode = 0
	if err := noMinimum.Validate(); err != nil {
		t.Fatalf("保底 0 被拒绝: %v", err)
	}

	// audio_text_v1 不做流式校验，旧值不被拒绝或迁移。
	batch := savedAudioTextV1Config()
	batch.Version = 0
	if err := batch.Validate(); err != nil {
		t.Fatalf("旧批处理链配置被流式规则拒绝: %v", err)
	}
}

func TestStreamCLIPathPairingRules(t *testing.T) {
	config := validStreamHighlightConfig()
	config.Local.WhisperStreamCLIPath = `W:\tools\whisper-stream-cli.exe`
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "whisper_model_path") {
		t.Fatalf("无模型路径的流式 CLI 未被拒绝: %v", err)
	}
	config.Local.WhisperModelPath = `W:\models\ggml-small.bin`
	if err := config.Validate(); err != nil {
		t.Fatalf("流式 CLI + 模型路径组合被拒绝: %v", err)
	}
	config.Local.VADModelPath = `W:\models\ggml-silero.bin`
	if err := config.Validate(); err != nil {
		t.Fatalf("仅流式 CLI 时 VAD 模型被拒绝: %v", err)
	}
	config.Local.WhisperStreamCLIPath = ""
	config.Local.WhisperCLIPath = ""
	config.Local.WhisperModelPath = ""
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "配置 VAD 前") {
		t.Fatalf("无任何 Whisper CLI 的 VAD 路径未被拒绝: %v", err)
	}
}

func TestStreamChainKeepsLocalModelSecurityRules(t *testing.T) {
	ctx := context.Background()

	// 本地 Provider 仅允许回环地址。
	nonLoopback := validStreamHighlightConfig()
	nonLoopback.Scoring.BaseURL = "http://192.168.1.10:11434/v1"
	if err := nonLoopback.Validate(); err == nil || !strings.Contains(err.Error(), "回环") {
		t.Fatalf("流式链本地模型接受了非回环地址: %v", err)
	}
	// URL 不得携带凭据、query 或 fragment。
	credentialed := validStreamHighlightConfig()
	credentialed.Scoring.BaseURL = "http://user:pass@127.0.0.1:11434/v1"
	if err := credentialed.Validate(); err == nil || !strings.Contains(err.Error(), "base_url") {
		t.Fatalf("流式链接受了携带凭据的 URL: %v", err)
	}
	queryURL := validStreamHighlightConfig()
	queryURL.Scoring.BaseURL = "http://127.0.0.1:11434/v1?key=abc"
	if err := queryURL.Validate(); err == nil {
		t.Fatal("流式链接受了携带 query 的 URL")
	}
	// 非回环云端地址必须 HTTPS。
	cloud := validStreamHighlightConfig()
	cloud.ModelExecution = string(domain.ModelExecutionCloud)
	cloud.ScoreRoute = string(domain.ScoreRouteHighlightAPI)
	cloud.Scoring.Provider = HighlightProviderDeepSeek
	cloud.Scoring.Model = "deepseek-chat"
	cloud.LocalVision = HighlightLocalVisionCfg{}
	cloud.Scoring.BaseURL = "http://api.deepseek.com/v1"
	if err := cloud.Validate(); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("流式链云端接受了明文 HTTP: %v", err)
	}
	cloud.Scoring.BaseURL = "https://api.deepseek.com/v1"
	if err := cloud.Validate(); err != nil {
		t.Fatalf("流式链云端 HTTPS 配置被拒绝: %v", err)
	}
	// 音频文本链禁止视觉输入，本地执行必须 local Provider。
	vision := validStreamHighlightConfig()
	vision.Scoring.VisionEnabled = true
	if err := vision.Validate(); err == nil {
		t.Fatal("流式链接受了视觉输入")
	}

	// 空 Key：无 Authorization 身份、无秘密修订、不触碰秘密存储。
	secrets := newCountingHighlightSecretStore()
	manager := NewHighlightConfigManager(t.TempDir(), secrets)
	empty := validStreamHighlightConfig()
	saved, set, err := manager.Save(ctx, empty, "")
	if err != nil || set || saved.SecretRevision != "" {
		t.Fatalf("空 Key 流式保存错误: %+v set=%t err=%v", saved, set, err)
	}
	if secrets.puts != 0 {
		t.Fatal("空 Key 写入了秘密存储")
	}
	plaintext, err := manager.ResolveSecret(ctx, saved)
	if err != nil || plaintext != nil {
		t.Fatalf("空 Key 不得产生 Authorization 材料: %q err=%v", plaintext, err)
	}

	// 非空 Key：安全存储为不可变修订，公开文件与哈希不含明文。
	secured, set, err := manager.Save(ctx, empty, "sk-stream-secret")
	if err != nil || !set || secured.SecretRevision == "" {
		t.Fatalf("非空 Key 流式保存错误: %+v set=%t err=%v", secured, set, err)
	}
	disk, err := os.ReadFile(manager.Path())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(disk), "sk-stream-secret") || strings.Contains(string(disk), "api_key") {
		t.Fatalf("公开配置泄漏秘密: %s", disk)
	}
	withoutRevision := secured
	withoutRevision.SecretRevision = ""
	if secured.Ref().SHA256 != withoutRevision.Ref().SHA256 {
		t.Fatal("秘密修订进入公开哈希")
	}
	plaintext, err = manager.ResolveSecret(ctx, secured)
	if err != nil || string(plaintext) != "sk-stream-secret" {
		t.Fatalf("固定流式秘密不可解析: %q err=%v", plaintext, err)
	}
	clear(plaintext)

	// 流式链保存/快照门禁：legacy 配置仍被拒绝。
	legacy := legacyHighlightConfigDefaults()
	legacy.Version = 2
	legacy.Scoring.Model = "legacy-cloud-model"
	if _, _, err := manager.Save(ctx, legacy, ""); err == nil {
		t.Fatal("legacy 配置被静默保存为新任务")
	}
}
