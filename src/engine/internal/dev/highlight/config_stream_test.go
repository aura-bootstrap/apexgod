package highlight

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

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
}

func validStreamTestConfig() Config {
	return DefaultConfig()
}

// savedAudioTextV1TestConfig 是升级前保存的批处理音频文本档,执行身份已收敛中心,
// 因此仍可运行。历史 local/loopback 身份另由 golden 线型夹具钉住。
func savedAudioTextV1TestConfig() Config {
	config := DefaultConfig()
	config.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
	config.Analysis = LegacyAnalysisDefaults()
	config.Version = 3
	return config
}

func TestFreshInstallDefaultsToStreamChain(t *testing.T) {
	config := DefaultConfig()
	if config.AnalysisChain != string(domain.AnalysisChainAudioTextStreamV1) || config.AudioFeatureSchema != domain.AudioFeatureSchemaV1 || config.PromptVersion != domain.AudioTextPromptV1 || config.ModelExecution != "center" || config.ScoreRoute != "center" {
		t.Fatalf("全新安装默认链错误: %+v", config)
	}
	if config.Analysis != StreamAnalysisDefaults() {
		t.Fatalf("流式默认值与公开契约不一致: %+v", config.Analysis)
	}
	if config.Analysis.MinHighlightsPerEpisode != 1 || config.Analysis.StreamWindowSec != 30 || config.Analysis.StreamStepSec != 2 || config.Analysis.StreamStableRounds != 2 || config.Analysis.StreamTimestampToleranceSec != 0.20 || config.Analysis.StreamFinalizeDelaySec != 2 || config.Analysis.MaxCandidatesPerEpisode != 0 {
		t.Fatalf("流式默认值错误: %+v", config.Analysis)
	}
	if err := validStreamTestConfig().Validate(); err != nil {
		t.Fatalf("全新流式默认配置必须合法: %v", err)
	}

	manager := NewConfigManager(t.TempDir(), NewMemorySecretStore())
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
	manager := NewConfigManager(t.TempDir(), NewMemorySecretStore())
	saved := savedAudioTextV1TestConfig()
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
	seedManagerConfig(t, manager, data)
	loaded, _, err := manager.Load(ctx)
	if err != nil {
		t.Fatalf("已保存 audio_text_v1 配置加载失败: %v", err)
	}
	if loaded.AnalysisChain != string(domain.AnalysisChainAudioTextV1) {
		t.Fatalf("已有显式配置被静默迁移: %+v", loaded)
	}
	if loaded.Analysis != LegacyAnalysisDefaults() {
		t.Fatalf("旧配置继承了流式默认值: %+v", loaded.Analysis)
	}
	if err := loaded.Validate(); err != nil {
		t.Fatalf("升级后旧 audio_text_v1 配置必须仍然合法: %v", err)
	}
	if _, err := manager.Snapshot(ctx); err != nil {
		t.Fatalf("旧 audio_text_v1 配置不能用于新任务: %v", err)
	}

	legacy := legacyConfigDefaults()
	legacy.Version = 7
	legacy.Scoring.Model = "ep-existing-cloud"
	legacyData, _ := json.Marshal(legacy)
	seedManagerConfig(t, manager, legacyData)
	loadedLegacy, _, err := manager.Load(ctx)
	if err != nil || loadedLegacy.AnalysisChain != "" || loadedLegacy.ModelExecution != "cloud" || loadedLegacy.ScoreRoute != "direct" {
		t.Fatalf("legacy 配置被迁移: %+v err=%v", loadedLegacy, err)
	}
	legacyAnalysis := LegacyAnalysisDefaults()
	legacyAnalysis.MinHighlightsPerEpisode = 0
	if loadedLegacy.Analysis != legacyAnalysis {
		t.Fatalf("legacy 配置继承了音频文本默认值: %+v", loadedLegacy.Analysis)
	}
	if _, err := manager.Snapshot(ctx); err == nil {
		t.Fatal("legacy 配置不得直接启动新任务")
	}
	if _, _, err := manager.Save(ctx, loadedLegacy, "sk-legacy"); err == nil {
		t.Fatal("legacy 配置被静默保存为新任务")
	}
}

func TestStreamConfigHashStabilityAndSecretExclusion(t *testing.T) {
	old := savedAudioTextV1TestConfig()
	canonical, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range newStreamJSONKeys {
		if strings.Contains(string(canonical), key) {
			t.Fatalf("零值新字段进入 canonical 哈希字节 %s: %s", key, canonical)
		}
	}

	stream := validStreamTestConfig()
	stream.Version = 2
	baseline := stream.Ref().SHA256
	stream.SecretRevision = "sr_local_revision"
	if stream.Ref().SHA256 != baseline {
		t.Fatal("秘密修订进入公开 Ref() 哈希")
	}
	if stream.Ref().SecretRevision != "sr_local_revision" {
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
	thresholdChanged := stream
	thresholdChanged.Local.SceneThreshold = 0.4
	if thresholdChanged.Ref().SHA256 == baseline {
		t.Fatal("本机场景阈值未纳入 Ref() 哈希")
	}
	if !stream.Ref().Matches(stream) {
		t.Fatal("Matches 必须对秘密修订不敏感")
	}
}

func TestStreamTaskSnapshotKeepsLocalMediaIdentity(t *testing.T) {
	// 开发版任务快照就是冻结的 Config 本体:本机媒体设置必须随快照冻结,
	// 秘密修订只以不透明引用携带,不进入公开 Ref() 哈希。
	saved := validStreamTestConfig()
	saved.Version = 4
	saved.Analysis.MinHighlightsPerEpisode = 2
	saved.Local = LocalConfig{SubtitleEnabled: false, SceneThreshold: 0.42}
	saved.SecretRevision = "sr-frozen-revision"
	if err := saved.Validate(); err != nil {
		t.Fatalf("携带本机媒体设置的历史配置必须合法: %v", err)
	}
	encoded, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	var restored Config
	if err := json.Unmarshal(encoded, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.Local != saved.Local {
		t.Fatalf("本机媒体快照身份丢失: %+v", restored.Local)
	}
	if restored.Analysis.MinHighlightsPerEpisode != 2 {
		t.Fatalf("每集最少高光数未通过 JSON 往返: %+v", restored.Analysis)
	}
	if err := restored.Validate(); err != nil {
		t.Fatal(err)
	}
	// 全局后续轮换秘密修订不影响已冻结快照的公开哈希。
	rotated := saved
	rotated.SecretRevision = "sr-rotated-revision"
	if rotated.Ref().SHA256 != restored.Ref().SHA256 {
		t.Fatal("秘密修订轮换破坏了已冻结公开哈希")
	}
	if restored.AnalysisChain != string(domain.AnalysisChainAudioTextStreamV1) || !domain.IsAudioTextAnalysis(domain.AnalysisChain(restored.AnalysisChain)) {
		t.Fatalf("流式执行身份未固化: %+v", restored)
	}
}

func TestExplicitZeroStreamValuesSurviveMergeAndReload(t *testing.T) {
	ctx := context.Background()
	manager := NewConfigManager(t.TempDir(), NewMemorySecretStore())
	incoming := validStreamTestConfig()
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
	body := []byte(`{"analysis":{"stream_timestamp_tolerance_sec":0.5,"candidate_workers":3}}`)
	merged := loaded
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
		mutate func(*AnalysisConfig)
		field  string
	}{
		{"window too small", func(a *AnalysisConfig) { a.StreamWindowSec = 4 }, "stream_window_sec"},
		{"window too large", func(a *AnalysisConfig) { a.StreamWindowSec = 121 }, "stream_window_sec"},
		{"step too small", func(a *AnalysisConfig) { a.StreamStepSec = 0.4 }, "stream_window_sec"},
		{"step too large", func(a *AnalysisConfig) { a.StreamStepSec = 11 }, "stream_window_sec"},
		{"step above window", func(a *AnalysisConfig) { a.StreamWindowSec = 5; a.StreamStepSec = 6 }, "stream_window_sec"},
		{"stable rounds zero", func(a *AnalysisConfig) { a.StreamStableRounds = 0 }, "stream_stable_rounds"},
		{"stable rounds above max", func(a *AnalysisConfig) { a.StreamStableRounds = 6 }, "stream_stable_rounds"},
		{"tolerance above max", func(a *AnalysisConfig) { a.StreamTimestampToleranceSec = 2.5 }, "stream_timestamp_tolerance_sec"},
		{"tolerance negative", func(a *AnalysisConfig) { a.StreamTimestampToleranceSec = -0.1 }, "stream_timestamp_tolerance_sec"},
		{"finalize above max", func(a *AnalysisConfig) { a.StreamFinalizeDelaySec = 11 }, "stream_finalize_delay_sec"},
		{"noise percentile zero", func(a *AnalysisConfig) { a.VADNoiseFloorPercentile = 0 }, "vad_noise_floor_percentile"},
		{"noise percentile hundred", func(a *AnalysisConfig) { a.VADNoiseFloorPercentile = 100 }, "vad_noise_floor_percentile"},
		{"enter offset above max", func(a *AnalysisConfig) { a.VADEnterOffsetDB = 121 }, "vad_enter_offset_db"},
		{"exit offset above enter", func(a *AnalysisConfig) { a.VADEnterOffsetDB = 10; a.VADExitOffsetDB = 11 }, "vad_enter_offset_db"},
		{"absolute enter below min", func(a *AnalysisConfig) { a.VADAbsoluteEnterDBFS = -121 }, "vad_absolute_enter_dbfs"},
		{"absolute exit above enter", func(a *AnalysisConfig) { a.VADAbsoluteEnterDBFS = -50; a.VADAbsoluteExitDBFS = -40 }, "vad_absolute_enter_dbfs"},
		{"enter frames zero", func(a *AnalysisConfig) { a.VADEnterFrames = 0 }, "vad_enter_frames"},
		{"exit frames above max", func(a *AnalysisConfig) { a.VADExitFrames = 1001 }, "vad_enter_frames"},
		{"min speech negative", func(a *AnalysisConfig) { a.VADMinSpeechDurationSec = -1 }, "vad_min_speech_duration_sec"},
		{"pitch min below floor", func(a *AnalysisConfig) { a.PitchMinHz = 49 }, "pitch_min_hz"},
		{"pitch bounds equal", func(a *AnalysisConfig) { a.PitchMinHz = 350 }, "pitch_min_hz"},
		{"pitch max above ceiling", func(a *AnalysisConfig) { a.PitchMaxHz = 501 }, "pitch_min_hz"},
		{"pitch rms zero", func(a *AnalysisConfig) { a.PitchMinRMS = 0 }, "pitch_min_rms"},
		{"pitch confidence above one", func(a *AnalysisConfig) { a.PitchMinConfidence = 1.5 }, "pitch_min_confidence"},
		{"zero crossing above one", func(a *AnalysisConfig) { a.PitchMaxZeroCrossingRate = 1.2 }, "pitch_max_zero_crossing_rate"},
		{"overlap confidence zero", func(a *AnalysisConfig) { a.OverlapMinConfidence = 0 }, "overlap_min_confidence"},
		{"overlap frames zero", func(a *AnalysisConfig) { a.OverlapMinConsecutiveFrames = 0 }, "overlap_min_consecutive_frames"},
		{"overlap frames above max", func(a *AnalysisConfig) { a.OverlapMinConsecutiveFrames = 101 }, "overlap_min_consecutive_frames"},
		{"long shot above target", func(a *AnalysisConfig) { a.LongShotStepSec = 61 }, "long_shot_step_sec"},
		{"candidates negative", func(a *AnalysisConfig) { a.MaxCandidatesPerEpisode = -1 }, "max_candidates_per_episode"},
		{"candidates above max", func(a *AnalysisConfig) { a.MaxCandidatesPerEpisode = 10000 }, "max_candidates_per_episode"},
		{"minimum negative", func(a *AnalysisConfig) { a.MinHighlightsPerEpisode = -1 }, "min_highlights_per_episode"},
		{"minimum above max range", func(a *AnalysisConfig) { a.MinHighlightsPerEpisode = 10000 }, "min_highlights_per_episode"},
		{"minimum exceeds maximum", func(a *AnalysisConfig) { a.MinHighlightsPerEpisode = a.MaxHighlightsPerEpisode + 1 }, "min_highlights_per_episode"},
	} {
		t.Run(test.name, func(t *testing.T) {
			candidate := validStreamTestConfig()
			test.mutate(&candidate.Analysis)
			err := candidate.Validate()
			if err == nil || !strings.Contains(err.Error(), test.field) {
				t.Fatalf("error=%v, want field %s", err, test.field)
			}
		})
	}

	edge := validStreamTestConfig()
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
	noMinimum := validStreamTestConfig()
	noMinimum.Analysis.MinHighlightsPerEpisode = 0
	if err := noMinimum.Validate(); err != nil {
		t.Fatalf("保底 0 被拒绝: %v", err)
	}

	// audio_text_v1 不做流式校验，旧值不被拒绝或迁移。
	batch := savedAudioTextV1TestConfig()
	batch.Version = 0
	if err := batch.Validate(); err != nil {
		t.Fatalf("旧批处理链配置被流式规则拒绝: %v", err)
	}
}

func TestStreamChainKeyStorageAndSnapshotGate(t *testing.T) {
	ctx := context.Background()

	// 空 Key：无秘密修订、无秘密存储也能保存并冻结快照，Ref 仍可校验。
	manager := NewConfigManager(t.TempDir(), nil)
	empty := validStreamTestConfig()
	saved, set, err := manager.Save(ctx, empty, "")
	if err != nil || set || saved.SecretRevision != "" {
		t.Fatalf("空 Key 流式保存错误: %+v set=%t err=%v", saved, set, err)
	}
	snapshot, err := manager.Snapshot(ctx)
	if err != nil {
		t.Fatalf("空 Key 流式快照被拒绝: %v", err)
	}
	if snapshot.SecretRevision != "" {
		t.Fatalf("空 Key 凭空产生了秘密修订: %q", snapshot.SecretRevision)
	}
	if err := snapshot.Ref().Validate(); err != nil {
		t.Fatalf("空秘密修订的公开引用无效: %v", err)
	}

	// 非空 Key：安全存储为不可变修订，公开文件与哈希不含明文。
	securedManager := NewConfigManager(t.TempDir(), NewMemorySecretStore())
	secured, set, err := securedManager.Save(ctx, empty, "sk-stream-secret")
	if err != nil || !set || secured.SecretRevision == "" {
		t.Fatalf("非空 Key 流式保存错误: %+v set=%t err=%v", secured, set, err)
	}
	disk, err := os.ReadFile(securedManager.Path())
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
	// 明文解析归中心:配置管理器只写修订与查状态,绝不读取明文。
	if _, set, err := securedManager.LoadStatus(ctx); err != nil || !set {
		t.Fatalf("修订状态不可查: set=%t err=%v", set, err)
	}
}
