package highlight

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"

	"fengshen-slicer/engine/highlight/domain"
	integration "fengshen-slicer/engine/modelclient"
)

const (
	// ConfigTrack 是传统高光执行档的引用轨道名。
	ConfigTrack = "traditional"
)

// LocalConfig 是旧版本地媒体与字幕设置的兼容读取结构。新任务统一使用 Media；
// 转写/评分/视觉模型一律经客户端模型中心,本机不再承载模型路径、线程数或缓存目录。
type LocalConfig struct {
	SubtitleEnabled bool    `json:"subtitle_enabled"`
	SceneThreshold  float64 `json:"scene_threshold"`
}

// QualityConfig 高光质量评分与每集选取限额分组,与服务端存储域 highlight.quality
// 及管理版质量卡片逐字段同构。
type QualityConfig struct {
	MinHighlightScore    float64 `json:"min_highlight_score"`
	MinCompletenessScore float64 `json:"min_completeness_score"`
	// 每集保底不省略:0 是合法值(不保底),须显式写入,省略会被默认值合并补回 1。
	MinHighlightsPerEpisode int `json:"min_highlights_per_episode"`
	MaxHighlightsPerEpisode int `json:"max_highlights_per_episode"`
	MaxCandidatesPerEpisode int `json:"max_candidates_per_episode,omitempty"`
	CandidateWorkers        int `json:"candidate_workers"`
	// ScoringSelectionDisabled 是本机执行模式开关：true 时跳过 llama 评分，把候选
	// 窗口直裁当高光；总目标、每集上限与去重仍生效。候选窗口上下限统一由导出时长
	// 区间推算。反向 bool + omitempty 使零值(开启评分)不写入。
	ScoringSelectionDisabled bool `json:"scoring_selection_disabled,omitempty"`
}

// WindowConfig 候选窗口、边界余量与文本边界概率分组,同 highlight.window。
type WindowConfig struct {
	CandidateMinSec            float64 `json:"candidate_min_sec"`
	CandidateTargetSec         float64 `json:"candidate_target_sec"`
	CandidateMaxSec            float64 `json:"candidate_max_sec"`
	LongShotStepSec            float64 `json:"long_shot_step_sec"`
	MinCandidateStartGapSec    float64 `json:"min_candidate_start_gap_sec"`
	StatementPauseSec          float64 `json:"statement_pause_sec"`
	MaxContextExpansionSec     float64 `json:"max_context_expansion_sec"`
	MaxEventDurationSec        float64 `json:"max_event_duration_sec"`
	MaxLeadSec                 float64 `json:"max_lead_sec"`
	MaxTrailSec                float64 `json:"max_trail_sec"`
	MinMeanWordProbability     float64 `json:"min_mean_word_probability"`
	MinBoundaryWordProbability float64 `json:"min_boundary_word_probability"`
	DuplicateOverlapRatio      float64 `json:"duplicate_overlap_ratio"`
}

// StreamConfig 流式转写窗口分组,同 highlight.stream;全字段 omitempty。
type StreamConfig struct {
	StreamWindowSec             float64 `json:"stream_window_sec,omitempty"`
	StreamStepSec               float64 `json:"stream_step_sec,omitempty"`
	StreamStableRounds          int     `json:"stream_stable_rounds,omitempty"`
	StreamTimestampToleranceSec float64 `json:"stream_timestamp_tolerance_sec,omitempty"`
	StreamFinalizeDelaySec      float64 `json:"stream_finalize_delay_sec,omitempty"`
}

// LocalAudioConfig 本地音频分析(VAD/音高/重叠检测)分组,同 highlight.local_audio。
type LocalAudioConfig struct {
	VADNoiseFloorPercentile     float64 `json:"vad_noise_floor_percentile,omitempty"`
	VADEnterOffsetDB            float64 `json:"vad_enter_offset_db,omitempty"`
	VADExitOffsetDB             float64 `json:"vad_exit_offset_db,omitempty"`
	VADAbsoluteEnterDBFS        float64 `json:"vad_absolute_enter_dbfs,omitempty"`
	VADAbsoluteExitDBFS         float64 `json:"vad_absolute_exit_dbfs,omitempty"`
	VADEnterFrames              int     `json:"vad_enter_frames,omitempty"`
	VADExitFrames               int     `json:"vad_exit_frames,omitempty"`
	VADMinSpeechDurationSec     float64 `json:"vad_min_speech_duration_sec,omitempty"`
	VADMergeSpeechGapSec        float64 `json:"vad_merge_speech_gap_sec,omitempty"`
	VADPauseThresholdSec        float64 `json:"vad_pause_threshold_sec,omitempty"`
	PitchMinHz                  float64 `json:"pitch_min_hz,omitempty"`
	PitchMaxHz                  float64 `json:"pitch_max_hz,omitempty"`
	PitchMinRMS                 float64 `json:"pitch_min_rms,omitempty"`
	PitchMinConfidence          float64 `json:"pitch_min_confidence,omitempty"`
	PitchMaxZeroCrossingRate    float64 `json:"pitch_max_zero_crossing_rate,omitempty"`
	OverlapMinConsecutiveFrames int     `json:"overlap_min_consecutive_frames,omitempty"`
	OverlapMinConfidence        float64 `json:"overlap_min_confidence,omitempty"`
}

// HighlightAnalysisCfg 是公开高光配置的四分组聚合。schema2 冻结契约的 analysis 键与
// 本地执行档 Config 共用这一嵌套形态,与服务端存储域 highlight.{quality,window,
// stream,local_audio} 逐字段同构:全链直读同一原始 JSON 路径,无扁平投影。
type HighlightAnalysisCfg struct {
	Quality    QualityConfig    `json:"quality"`
	Window     WindowConfig     `json:"window"`
	Stream     StreamConfig     `json:"stream"`
	LocalAudio LocalAudioConfig `json:"local_audio"`
}

// ExportConfig 镜像管理版 highlight.export 子域：成片时长上下限（整数秒），
// default 取上限（管理版界面不提供默认时长选项，保存时取 max）。指针 +
// omitempty 保证旧配置（无此域）的 canonical 字节与公开 Ref() 哈希不变。
type ExportConfig struct {
	ExportDurationSeconds domain.ExportDurationSeconds `json:"export_duration_seconds"`
}

func DefaultExportConfig() ExportConfig {
	return ExportConfig{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 60, Default: 60}}
}

func (e ExportConfig) Validate() error {
	d := e.ExportDurationSeconds
	if d.Min < 3 || d.Min > d.Default || d.Default > d.Max || d.Max > 900 {
		return fieldError("export.export_duration_seconds", "整数秒须满足 3 <= min <= default <= max <= 900")
	}
	return nil
}

// Config is a versioned, non-secret local highlight execution snapshot.
// 内联 HighlightAnalysisCfg 使 config.json 的 highlight 域顶级即 quality/window/stream/
// local_audio 四分组,与服务端存储域同构;media 独立为媒体与字幕分组,version/local/
// export/secret_revision 等本地执行字段并列,服务端域是其公开子集。canonical 字节与
// Ref() 身份直接基于这一嵌套形态,不再需要旧扁平兼容线型。
type Config struct {
	Version int64             `json:"version"`
	Local   LocalConfig       `json:"local"`
	Media   CenterMediaConfig `json:"media"`
	HighlightAnalysisCfg
	Export             *ExportConfig `json:"export,omitempty"`
	SecretRevision     string        `json:"secret_revision"`
	AnalysisChain      string        `json:"analysis_chain,omitempty"`
	AudioFeatureSchema string        `json:"audio_feature_schema,omitempty"`
	PromptVersion      string        `json:"prompt_version,omitempty"`
	ModelExecution     string        `json:"model_execution,omitempty"`
	ScoreRoute         string        `json:"score_route,omitempty"`
	// Contract storage only; old execution entrypoints must fail closed.
	CenterExecution *FrozenCenterExecution `json:"center_execution,omitempty"`
}

type CenterExecutionBinding struct {
	Binding   integration.ExecutionBindingRef   `json:"binding"`
	Component integration.ExecutionComponentRef `json:"component"`
}

type CenterMediaConfig = domain.CenterMediaConfig

type FrozenCenterExecution domain.FrozenCenterExecution[HighlightAnalysisCfg, CenterExecutionBinding]

func (s FrozenCenterExecution) Validate() error {
	return domain.FrozenCenterExecution[HighlightAnalysisCfg, CenterExecutionBinding](s).Validate(func(a HighlightAnalysisCfg) error {
		// Reuse established analysis validation without copying URL/path fields
		// into schema2. These fixed legacy values exist only in this local probe.
		probe := DefaultConfig()
		probe.HighlightAnalysisCfg = a
		probe.AnalysisChain = s.AnalysisChain
		probe.AudioFeatureSchema = s.AudioFeatureSchema
		probe.PromptVersion = s.PromptVersion
		return probe.Validate()
	}, func(b CenterExecutionBinding) (string, string, string, error) {
		if err := b.Binding.Validate(); err != nil {
			return "", "", "", err
		}
		return b.Binding.Scene, b.Component.ID, b.Component.Protocol, b.Component.Validate(b.Binding.Scene)
	})
}

func MarshalFrozenCenterExecution(snapshot FrozenCenterExecution) ([]byte, error) {
	if err := snapshot.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(snapshot)
}

func DecodeFrozenCenterExecution(data []byte) (FrozenCenterExecution, error) {
	var snapshot FrozenCenterExecution
	err := json.Unmarshal(data, &snapshot)
	return snapshot, err
}

// Preserve strict schema2 validation even inside the legacy Config wrapper.
func (s *FrozenCenterExecution) UnmarshalJSON(data []byte) error {
	type wire FrozenCenterExecution
	var decoded wire
	if err := domain.DecodeCenterJSON(data, &decoded); err != nil {
		return err
	}
	candidate := FrozenCenterExecution(decoded)
	if err := candidate.Validate(); err != nil {
		return err
	}
	*s = candidate
	return nil
}

type ConfigRef struct {
	Track          string `json:"track"`
	Version        int64  `json:"version"`
	SHA256         string `json:"sha256"`
	SecretRevision string `json:"secret_revision"`
}

// LegacyAnalysisDefaults 返回 audio_text_v1 与 legacy 链共用的候选分析默认
// 值，逐项对齐管理版/服务端默认表（admin highlight_params.dart、billing
// params_defaults.json）；流式与本地音频分组保持零值，已保存的 audio_text_v1
// 配置不会隐式继承流式默认值。
func LegacyAnalysisDefaults() HighlightAnalysisCfg {
	return HighlightAnalysisCfg{
		Quality: QualityConfig{
			MinHighlightScore: 0.60, MinCompletenessScore: 0.70,
			MinHighlightsPerEpisode: 1, MaxHighlightsPerEpisode: 5, CandidateWorkers: 2,
		},
		Window: WindowConfig{
			CandidateMinSec: 10, CandidateTargetSec: 12, CandidateMaxSec: 15,
			LongShotStepSec: 10, MinCandidateStartGapSec: 5,
			StatementPauseSec: 0.6, MaxContextExpansionSec: 8,
			MaxEventDurationSec: 136, MaxLeadSec: 0.12, MaxTrailSec: 0.20,
			MinMeanWordProbability: 0.5, MinBoundaryWordProbability: 0.35,
			DuplicateOverlapRatio: 0.5,
		},
	}
}

// StreamAnalysisDefaults 在 legacy 候选分析默认值之上叠加流式与本地音频分析
// 默认值，逐项对齐 highlightapi.DefaultStreamPublicConfig。仅用于构建新的
// audio_text_stream_v1 配置；已保存的旧链配置不被补写或迁移。
func StreamAnalysisDefaults() HighlightAnalysisCfg {
	return streamAnalysisDefaults(LegacyAnalysisDefaults())
}

func streamAnalysisDefaults(base HighlightAnalysisCfg) HighlightAnalysisCfg {
	a := base
	a.Window.CandidateMinSec = 10
	a.Window.CandidateTargetSec = 12
	a.Window.CandidateMaxSec = 15
	a.Window.LongShotStepSec = 10
	a.Window.MinCandidateStartGapSec = 5
	a.Quality.MaxCandidatesPerEpisode = 0
	a.Stream = StreamConfig{
		StreamWindowSec: 30, StreamStepSec: 2, StreamStableRounds: 2,
		StreamTimestampToleranceSec: 0.20, StreamFinalizeDelaySec: 2,
	}
	a.LocalAudio = LocalAudioConfig{
		VADNoiseFloorPercentile: 20, VADEnterOffsetDB: 10, VADExitOffsetDB: 6,
		VADAbsoluteEnterDBFS: -50, VADAbsoluteExitDBFS: -55,
		VADEnterFrames: 2, VADExitFrames: 3,
		VADMinSpeechDurationSec: 0.06, VADMergeSpeechGapSec: 0.20, VADPauseThresholdSec: 0.35,
		PitchMinHz: 70, PitchMaxHz: 350, PitchMinRMS: 0.003,
		PitchMinConfidence: 0.55, PitchMaxZeroCrossingRate: 0.30,
		OverlapMinConsecutiveFrames: 3, OverlapMinConfidence: 0.60,
	}
	return a
}

func DefaultConfig() Config {
	export := DefaultExportConfig()
	return Config{
		Local:                LocalConfig{SubtitleEnabled: true, SceneThreshold: 0.3},
		Media:                CenterMediaConfig{SubtitleEnabled: true, SceneThreshold: 0.3},
		HighlightAnalysisCfg: StreamAnalysisDefaults(),
		Export:               &export,
		AnalysisChain:        string(domain.AnalysisChainAudioTextStreamV1),
		AudioFeatureSchema:   domain.AudioFeatureSchemaV1,
		PromptVersion:        domain.AudioTextPromptV1,
		ModelExecution:       string(domain.ModelExecutionCenter),
		ScoreRoute:           string(domain.ScoreRouteCenter),
	}
}

// Ref 返回 canonical 公开版本身份。秘密修订被有意排除在哈希之外；其余公开执行
// 设定仍被覆盖，opaque revision 是独立的身份字段。
func (c Config) Ref() ConfigRef {
	copy := c
	revision := copy.SecretRevision
	copy.SecretRevision = ""
	encoded, _ := json.Marshal(copy)
	digest := sha256.Sum256(encoded)
	return ConfigRef{Track: ConfigTrack, Version: c.Version, SHA256: hex.EncodeToString(digest[:]), SecretRevision: revision}
}

var (
	configSHA256Pattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	configRevisionPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
)

func (r ConfigRef) Validate() error {
	if r.Track != ConfigTrack || r.Version < 1 || !configSHA256Pattern.MatchString(r.SHA256) || (r.SecretRevision != "" && !configRevisionPattern.MatchString(r.SecretRevision)) {
		return fmt.Errorf("传统高光执行引用无效")
	}
	return nil
}

func (r ConfigRef) Matches(config Config) bool {
	other := config.Ref()
	return r.Track == other.Track && r.Version == other.Version && r.SHA256 == other.SHA256 && r.SecretRevision == other.SecretRevision
}

type FieldError struct {
	Field string
	Msg   string
}

func (e FieldError) Error() string { return e.Field + ": " + e.Msg }

func fieldError(field, msg string) error { return FieldError{Field: field, Msg: msg} }

func (c Config) Validate() error {
	if c.CenterExecution != nil {
		if err := c.CenterExecution.Validate(); err != nil {
			return err
		}
	}
	// 执行身份是代码常量:模型推理一律经客户端模型中心,历史直连档不再可表达。
	if c.ModelExecution != string(domain.ModelExecutionCenter) || c.ScoreRoute != string(domain.ScoreRouteCenter) {
		return fieldError("model_execution", "模型推理只允许经客户端模型中心执行")
	}
	if c.Version < 0 {
		return fieldError("version", "不能为负数")
	}
	if !finite(c.Media.SceneThreshold) || c.Media.SceneThreshold < 0.05 || c.Media.SceneThreshold > 0.95 {
		return fieldError("media.scene_threshold", "须为 0.05..0.95 的有限数")
	}
	q, w := c.Quality, c.Window
	for field, value := range map[string]float64{
		"quality.min_highlight_score":          q.MinHighlightScore,
		"quality.min_completeness_score":       q.MinCompletenessScore,
		"window.statement_pause_sec":           w.StatementPauseSec,
		"window.max_lead_sec":                  w.MaxLeadSec,
		"window.max_trail_sec":                 w.MaxTrailSec,
		"window.min_mean_word_probability":     w.MinMeanWordProbability,
		"window.min_boundary_word_probability": w.MinBoundaryWordProbability,
		"window.duplicate_overlap_ratio":       w.DuplicateOverlapRatio,
	} {
		if !finite(value) || value < 0 {
			return fieldError(field, "须为有限非负数")
		}
	}
	for field, value := range map[string]float64{
		"quality.min_highlight_score":          q.MinHighlightScore,
		"quality.min_completeness_score":       q.MinCompletenessScore,
		"window.min_mean_word_probability":     w.MinMeanWordProbability,
		"window.min_boundary_word_probability": w.MinBoundaryWordProbability,
		"window.duplicate_overlap_ratio":       w.DuplicateOverlapRatio,
	} {
		if value > 1 {
			return fieldError(field, "不能大于 1")
		}
	}
	if !finite(w.CandidateMinSec) || !finite(w.CandidateTargetSec) || !finite(w.CandidateMaxSec) || w.CandidateMinSec <= 0 || w.CandidateMinSec > w.CandidateTargetSec || w.CandidateTargetSec > w.CandidateMaxSec || w.CandidateMaxSec > 900 {
		return fieldError("window.candidate_target_sec", "候选窗口须满足 0 < min <= target <= max <= 900")
	}
	if !finite(w.LongShotStepSec) || w.LongShotStepSec < 1 || w.LongShotStepSec > w.CandidateMaxSec {
		return fieldError("window.long_shot_step_sec", "须为 1..candidate_max_sec")
	}
	if !finite(w.MinCandidateStartGapSec) || w.MinCandidateStartGapSec < 0 || w.MinCandidateStartGapSec > w.CandidateMaxSec {
		return fieldError("window.min_candidate_start_gap_sec", "须为 0..candidate_max_sec")
	}
	if !finite(w.StatementPauseSec) || w.StatementPauseSec > 10 {
		return fieldError("window.statement_pause_sec", "须为 0..10")
	}
	if !finite(w.MaxContextExpansionSec) || w.MaxContextExpansionSec > 60 {
		return fieldError("window.max_context_expansion_sec", "须为 0..60")
	}
	if !finite(w.MaxEventDurationSec) || w.MaxEventDurationSec < w.CandidateMaxSec || w.MaxEventDurationSec > 900 {
		return fieldError("window.max_event_duration_sec", "须为 candidate_max_sec..900")
	}
	if !finite(w.MaxLeadSec) || w.MaxLeadSec > 5 || !finite(w.MaxTrailSec) || w.MaxTrailSec > 5 {
		return fieldError("window.max_lead_sec", "前后余量须为 0..5")
	}
	if q.MaxHighlightsPerEpisode < 1 || q.MaxHighlightsPerEpisode > 9999 || q.CandidateWorkers < 1 || q.CandidateWorkers > 4 {
		return fieldError("quality.candidate_workers", "每集限额须为 1..9999，candidate_workers 须为 1..4")
	}
	if domain.IsAudioTextAnalysis(domain.AnalysisChain(c.AnalysisChain)) {
		if q.MinHighlightsPerEpisode < 0 || q.MinHighlightsPerEpisode > 9999 {
			return fieldError("quality.min_highlights_per_episode", "须为 0..9999 的整数(0=不保底)")
		}
		if q.MinHighlightsPerEpisode > q.MaxHighlightsPerEpisode {
			return fieldError("quality.min_highlights_per_episode", "不得大于 max_highlights_per_episode")
		}
	}
	if q.MaxCandidatesPerEpisode < 0 || q.MaxCandidatesPerEpisode > 9999 {
		return fieldError("quality.max_candidates_per_episode", "须为 0..9999 的整数(0=不限)")
	}
	if c.Export != nil {
		if err := c.Export.Validate(); err != nil {
			return err
		}
	}
	switch domain.AnalysisChain(c.AnalysisChain) {
	case domain.AnalysisChainAudioTextV1, domain.AnalysisChainAudioTextStreamV1:
		if err := domain.ValidateAnalysisVersions(domain.AnalysisChain(c.AnalysisChain), c.AudioFeatureSchema, c.PromptVersion); err != nil {
			return fieldError("analysis_chain", "音频文本链、特征 schema 或提示词版本无效")
		}
		if domain.AnalysisChain(c.AnalysisChain) == domain.AnalysisChainAudioTextStreamV1 {
			if err := validateStreamAnalysis(c.HighlightAnalysisCfg); err != nil {
				return err
			}
		}
		if err := domain.ValidateExecutionRoute(domain.ModelExecution(c.ModelExecution), domain.ScoreRoute(c.ScoreRoute)); err != nil {
			return fieldError("model_execution", "模型推理只允许经客户端模型中心执行")
		}
	default:
		return fieldError("analysis_chain", "未知分析链")
	}
	return nil
}

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

func configInRange(value, min, max float64) bool {
	return finite(value) && value >= min && value <= max
}

// validateStreamAnalysis 逐字段镜像服务端公开配置的范围与交叉规则，仅在
// audio_text_stream_v1 链上生效；旧链的保存值不做流式校验。
func validateStreamAnalysis(a HighlightAnalysisCfg) error {
	w, s, la := a.Window, a.Stream, a.LocalAudio
	if w.LongShotStepSec > w.CandidateTargetSec {
		return fieldError("window.long_shot_step_sec", "流式链须不大于 candidate_target_sec")
	}
	finites := []struct {
		field string
		value float64
	}{
		{"stream.stream_window_sec", s.StreamWindowSec},
		{"stream.stream_step_sec", s.StreamStepSec},
		{"stream.stream_timestamp_tolerance_sec", s.StreamTimestampToleranceSec},
		{"stream.stream_finalize_delay_sec", s.StreamFinalizeDelaySec},
		{"local_audio.vad_noise_floor_percentile", la.VADNoiseFloorPercentile},
		{"local_audio.vad_enter_offset_db", la.VADEnterOffsetDB},
		{"local_audio.vad_exit_offset_db", la.VADExitOffsetDB},
		{"local_audio.vad_absolute_enter_dbfs", la.VADAbsoluteEnterDBFS},
		{"local_audio.vad_absolute_exit_dbfs", la.VADAbsoluteExitDBFS},
		{"local_audio.vad_min_speech_duration_sec", la.VADMinSpeechDurationSec},
		{"local_audio.vad_merge_speech_gap_sec", la.VADMergeSpeechGapSec},
		{"local_audio.vad_pause_threshold_sec", la.VADPauseThresholdSec},
		{"local_audio.pitch_min_hz", la.PitchMinHz},
		{"local_audio.pitch_max_hz", la.PitchMaxHz},
		{"local_audio.pitch_min_rms", la.PitchMinRMS},
		{"local_audio.pitch_min_confidence", la.PitchMinConfidence},
		{"local_audio.pitch_max_zero_crossing_rate", la.PitchMaxZeroCrossingRate},
		{"local_audio.overlap_min_confidence", la.OverlapMinConfidence},
	}
	for _, item := range finites {
		if !finite(item.value) {
			return fieldError(item.field, "须为有限数")
		}
	}
	if !configInRange(s.StreamWindowSec, 5, 120) || !configInRange(s.StreamStepSec, 0.5, 10) || s.StreamStepSec > s.StreamWindowSec {
		return fieldError("stream.stream_window_sec", "流式窗口须为 5..120 秒，步进须为 0.5..10 秒且不大于窗口")
	}
	if s.StreamStableRounds < 1 || s.StreamStableRounds > 5 {
		return fieldError("stream.stream_stable_rounds", "须为 1..5 的整数")
	}
	if !configInRange(s.StreamTimestampToleranceSec, 0, 2) {
		return fieldError("stream.stream_timestamp_tolerance_sec", "须为 0..2 秒")
	}
	if !configInRange(s.StreamFinalizeDelaySec, 0, 10) {
		return fieldError("stream.stream_finalize_delay_sec", "须为 0..10 秒")
	}
	if la.VADNoiseFloorPercentile <= 0 || la.VADNoiseFloorPercentile >= 100 {
		return fieldError("local_audio.vad_noise_floor_percentile", "须为 (0,100) 的百分位")
	}
	if !configInRange(la.VADEnterOffsetDB, 0, 120) || la.VADExitOffsetDB < 0 || la.VADExitOffsetDB > la.VADEnterOffsetDB {
		return fieldError("local_audio.vad_enter_offset_db", "进入偏移须为 0..120dB，退出偏移须为 0..进入偏移")
	}
	if !configInRange(la.VADAbsoluteEnterDBFS, -120, 0) || la.VADAbsoluteExitDBFS < -120 || la.VADAbsoluteExitDBFS > la.VADAbsoluteEnterDBFS {
		return fieldError("local_audio.vad_absolute_enter_dbfs", "绝对进入门限须为 -120..0dBFS，退出门限不得高于进入门限")
	}
	if la.VADEnterFrames < 1 || la.VADEnterFrames > 1000 || la.VADExitFrames < 1 || la.VADExitFrames > 1000 {
		return fieldError("local_audio.vad_enter_frames", "VAD 迟滞帧数须为 1..1000 的整数")
	}
	if !configInRange(la.VADMinSpeechDurationSec, 0, 86400) || !configInRange(la.VADMergeSpeechGapSec, 0, 86400) || !configInRange(la.VADPauseThresholdSec, 0, 86400) {
		return fieldError("local_audio.vad_min_speech_duration_sec", "VAD 时长参数须为 0..86400 秒")
	}
	if la.PitchMinHz < 50 || la.PitchMinHz >= la.PitchMaxHz || la.PitchMaxHz > 500 {
		return fieldError("local_audio.pitch_min_hz", "音高频率须满足 50<=min<max<=500")
	}
	for _, item := range []struct {
		field string
		value float64
	}{
		{"local_audio.pitch_min_rms", la.PitchMinRMS},
		{"local_audio.pitch_min_confidence", la.PitchMinConfidence},
		{"local_audio.pitch_max_zero_crossing_rate", la.PitchMaxZeroCrossingRate},
		{"local_audio.overlap_min_confidence", la.OverlapMinConfidence},
	} {
		if item.value <= 0 || item.value > 1 {
			return fieldError(item.field, "须为 (0,1] 的有限数")
		}
	}
	if la.OverlapMinConsecutiveFrames < 1 || la.OverlapMinConsecutiveFrames > 100 {
		return fieldError("local_audio.overlap_min_consecutive_frames", "须为 1..100 的整数")
	}
	return nil
}

func (c Config) String() string {
	return fmt.Sprintf("{Version:%d AnalysisChain:%s SecretRevision:%s}", c.Version, c.AnalysisChain, c.SecretRevision)
}
