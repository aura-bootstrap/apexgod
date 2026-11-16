package highlight

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"

	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/highlight/domain"
)

const (
	// ConfigTrack 是传统高光执行档的引用轨道名。
	ConfigTrack = "traditional"
)

// LocalConfig 仅包含本机媒体与字幕设置。转写/评分/视觉模型一律经客户端模型
// 中心,本机不再承载任何模型路径、线程数或缓存目录。
type LocalConfig struct {
	SubtitleEnabled bool    `json:"subtitle_enabled"`
	SceneThreshold  float64 `json:"scene_threshold"`
}

// AnalysisConfig 与 highlightapi.PublicConfig / billing HighlightConfig 的公开
// 字段集一一对应。流式与本地音频分析字段全部使用 omitempty：旧配置（这些
// 字段为零值）的 canonical JSON 字节与升级前完全一致，因此旧任务快照与目录
// 中保存的公开 Ref() 哈希在升级后仍可校验通过。显式零值由“默认值 + JSON
// 字段存在性覆盖”的合并语义保留，不依赖 struct 是否为零。
type AnalysisConfig struct {
	MinHighlightScore          float64 `json:"min_highlight_score"`
	MinCompletenessScore       float64 `json:"min_completeness_score"`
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
	// 每集保底不带 omitempty:0 是合法值(不保底),被省略后 decodeStored 会按
	// "缺项=旧档"补 1,显式 0 就丢了。旧视觉档由 MarshalJSON 显式省略该字段,
	// canonical 字节与 Ref() 身份保持不变。
	MinHighlightsPerEpisode int `json:"min_highlights_per_episode"`
	MaxHighlightsPerEpisode int `json:"max_highlights_per_episode"`
	CandidateWorkers        int `json:"candidate_workers"`
	// ScoringSelectionDisabled 是本机执行模式开关：true 时跳过 llama 评分，把候选
	// 窗口直裁当高光；总目标、每集上限与去重仍生效。候选窗口上下限统一由导出时长
	// 区间推算。反向 bool + omitempty 保证旧配置
	// （零值=开启评分选择）的 canonical 字节与公开 Ref() 哈希不变。
	ScoringSelectionDisabled bool `json:"scoring_selection_disabled,omitempty"`

	MaxCandidatesPerEpisode     int     `json:"max_candidates_per_episode,omitempty"`
	StreamWindowSec             float64 `json:"stream_window_sec,omitempty"`
	StreamStepSec               float64 `json:"stream_step_sec,omitempty"`
	StreamStableRounds          int     `json:"stream_stable_rounds,omitempty"`
	StreamTimestampToleranceSec float64 `json:"stream_timestamp_tolerance_sec,omitempty"`
	StreamFinalizeDelaySec      float64 `json:"stream_finalize_delay_sec,omitempty"`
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
	if d.Min < 3 || d.Min > d.Default || d.Default > d.Max || d.Max > 60 {
		return fieldError("export.export_duration_seconds", "整数秒须满足 3 <= min <= default <= max <= 60")
	}
	return nil
}

// Config is a versioned, non-secret local highlight execution snapshot.
type Config struct {
	Version            int64          `json:"version"`
	Local              LocalConfig    `json:"local"`
	Analysis           AnalysisConfig `json:"analysis"`
	Export             *ExportConfig  `json:"export,omitempty"`
	SecretRevision     string         `json:"secret_revision"`
	AnalysisChain      string         `json:"analysis_chain,omitempty"`
	AudioFeatureSchema string         `json:"audio_feature_schema,omitempty"`
	PromptVersion      string         `json:"prompt_version,omitempty"`
	ModelExecution     string         `json:"model_execution,omitempty"`
	ScoreRoute         string         `json:"score_route,omitempty"`
	// Contract storage only; old execution entrypoints must fail closed.
	CenterExecution *FrozenCenterExecution `json:"center_execution,omitempty"`
}

// legacyAnalysisWire 只服务"旧视觉档 + 保底为 0"这一种组合:nil 指针在嵌入遮蔽
// 下让该字段整体缺席,其余字段顺序逐字不变。保底非 0 时走原始结构体,字段留在原位。
type legacyAnalysisWire struct {
	AnalysisConfig
	MinHighlightsPerEpisode *int `json:"min_highlights_per_episode,omitempty"`
}

// legacyConfigWire 逐字镜像 Config 的字段顺序,只把 analysis 换成省略保底的线型。
type legacyConfigWire struct {
	Version            int64                  `json:"version"`
	Local              LocalConfig            `json:"local"`
	Analysis           legacyAnalysisWire     `json:"analysis"`
	Export             *ExportConfig          `json:"export,omitempty"`
	SecretRevision     string                 `json:"secret_revision"`
	AnalysisChain      string                 `json:"analysis_chain,omitempty"`
	AudioFeatureSchema string                 `json:"audio_feature_schema,omitempty"`
	PromptVersion      string                 `json:"prompt_version,omitempty"`
	ModelExecution     string                 `json:"model_execution,omitempty"`
	ScoreRoute         string                 `json:"score_route,omitempty"`
	CenterExecution    *FrozenCenterExecution `json:"center_execution,omitempty"`
}

// MarshalJSON 让音频文本链恒输出每集保底(0 是合法值,省略会被 decodeStored 补回
// 1)。旧视觉档沿用零值省略:保底为 0 时整字段缺席,非 0 时留在原位。
func (c Config) MarshalJSON() ([]byte, error) {
	type plainConfig Config
	if domain.IsAudioTextAnalysis(domain.AnalysisChain(c.AnalysisChain)) || c.Analysis.MinHighlightsPerEpisode != 0 {
		return json.Marshal(plainConfig(c))
	}
	return json.Marshal(legacyConfigWire{
		Version: c.Version, Local: c.Local,
		Analysis:           legacyAnalysisWire{AnalysisConfig: c.Analysis},
		Export:             c.Export,
		SecretRevision:     c.SecretRevision,
		AnalysisChain:      c.AnalysisChain,
		AudioFeatureSchema: c.AudioFeatureSchema,
		PromptVersion:      c.PromptVersion,
		ModelExecution:     c.ModelExecution,
		ScoreRoute:         c.ScoreRoute,
		CenterExecution:    c.CenterExecution,
	})
}

type CenterExecutionBinding struct {
	Binding   integration.ExecutionBindingRef   `json:"binding"`
	Component integration.ExecutionComponentRef `json:"component"`
}

type CenterMediaConfig = domain.CenterMediaConfig

type FrozenCenterExecution domain.FrozenCenterExecution[AnalysisConfig, CenterExecutionBinding]

func (s FrozenCenterExecution) Validate() error {
	return domain.FrozenCenterExecution[AnalysisConfig, CenterExecutionBinding](s).Validate(func(a AnalysisConfig) error {
		// Reuse established analysis validation without copying URL/path fields
		// into schema2. These fixed legacy values exist only in this local probe.
		probe := DefaultConfig()
		probe.Analysis = a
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
// params_defaults.json）；全部流式字段保持为零，因此已保存的 audio_text_v1
// 配置不会隐式继承流式默认值，其已存储的公开 Ref() 哈希在升级后仍可校验。
func LegacyAnalysisDefaults() AnalysisConfig {
	return AnalysisConfig{
		MinHighlightScore: 0.60, MinCompletenessScore: 0.70,
		CandidateMinSec: 10, CandidateTargetSec: 12, CandidateMaxSec: 15,
		LongShotStepSec: 10, MinCandidateStartGapSec: 5,
		StatementPauseSec: 0.6, MaxContextExpansionSec: 8,
		MaxEventDurationSec: 136, MaxLeadSec: 0.12, MaxTrailSec: 0.20,
		MinMeanWordProbability: 0.5, MinBoundaryWordProbability: 0.35,
		DuplicateOverlapRatio: 0.5, MinHighlightsPerEpisode: 1, MaxHighlightsPerEpisode: 5, CandidateWorkers: 2,
	}
}

// StreamAnalysisDefaults 在 legacy 候选分析默认值之上叠加流式与本地音频分析
// 默认值，逐项对齐 highlightapi.DefaultStreamPublicConfig。仅用于构建新的
// audio_text_stream_v1 配置；已保存的旧链配置不被补写或迁移。
func StreamAnalysisDefaults() AnalysisConfig {
	return streamAnalysisDefaults(LegacyAnalysisDefaults())
}

func streamAnalysisDefaults(base AnalysisConfig) AnalysisConfig {
	a := base
	a.CandidateMinSec = 10
	a.CandidateTargetSec = 12
	a.CandidateMaxSec = 15
	a.LongShotStepSec = 10
	a.MinCandidateStartGapSec = 5
	a.MaxCandidatesPerEpisode = 0
	a.StreamWindowSec = 30
	a.StreamStepSec = 2
	a.StreamStableRounds = 2
	a.StreamTimestampToleranceSec = 0.20
	a.StreamFinalizeDelaySec = 2
	a.VADNoiseFloorPercentile = 20
	a.VADEnterOffsetDB = 10
	a.VADExitOffsetDB = 6
	a.VADAbsoluteEnterDBFS = -50
	a.VADAbsoluteExitDBFS = -55
	a.VADEnterFrames = 2
	a.VADExitFrames = 3
	a.VADMinSpeechDurationSec = 0.06
	a.VADMergeSpeechGapSec = 0.20
	a.VADPauseThresholdSec = 0.35
	a.PitchMinHz = 70
	a.PitchMaxHz = 350
	a.PitchMinRMS = 0.003
	a.PitchMinConfidence = 0.55
	a.PitchMaxZeroCrossingRate = 0.30
	a.OverlapMinConsecutiveFrames = 3
	a.OverlapMinConfidence = 0.60
	return a
}

func DefaultConfig() Config {
	export := DefaultExportConfig()
	return Config{
		Local:              LocalConfig{SubtitleEnabled: true, SceneThreshold: 0.3},
		Analysis:           StreamAnalysisDefaults(),
		Export:             &export,
		AnalysisChain:      string(domain.AnalysisChainAudioTextStreamV1),
		AudioFeatureSchema: domain.AudioFeatureSchemaV1,
		PromptVersion:      domain.AudioTextPromptV1,
		ModelExecution:     string(domain.ModelExecutionCenter),
		ScoreRoute:         string(domain.ScoreRouteCenter),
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
	if !finite(c.Local.SceneThreshold) || c.Local.SceneThreshold < 0.05 || c.Local.SceneThreshold > 0.95 {
		return fieldError("local.scene_threshold", "须为 0.05..0.95 的有限数")
	}
	a := c.Analysis
	for field, value := range map[string]float64{
		"analysis.min_highlight_score":           a.MinHighlightScore,
		"analysis.min_completeness_score":        a.MinCompletenessScore,
		"analysis.statement_pause_sec":           a.StatementPauseSec,
		"analysis.max_lead_sec":                  a.MaxLeadSec,
		"analysis.max_trail_sec":                 a.MaxTrailSec,
		"analysis.min_mean_word_probability":     a.MinMeanWordProbability,
		"analysis.min_boundary_word_probability": a.MinBoundaryWordProbability,
		"analysis.duplicate_overlap_ratio":       a.DuplicateOverlapRatio,
	} {
		if !finite(value) || value < 0 {
			return fieldError(field, "须为有限非负数")
		}
	}
	for field, value := range map[string]float64{
		"analysis.min_highlight_score":           a.MinHighlightScore,
		"analysis.min_completeness_score":        a.MinCompletenessScore,
		"analysis.min_mean_word_probability":     a.MinMeanWordProbability,
		"analysis.min_boundary_word_probability": a.MinBoundaryWordProbability,
		"analysis.duplicate_overlap_ratio":       a.DuplicateOverlapRatio,
	} {
		if value > 1 {
			return fieldError(field, "不能大于 1")
		}
	}
	if !finite(a.CandidateMinSec) || !finite(a.CandidateTargetSec) || !finite(a.CandidateMaxSec) || a.CandidateMinSec <= 0 || a.CandidateMinSec > a.CandidateTargetSec || a.CandidateTargetSec > a.CandidateMaxSec || a.CandidateMaxSec > 600 {
		return fieldError("analysis.candidate_target_sec", "候选窗口须满足 0 < min <= target <= max <= 600")
	}
	if !finite(a.LongShotStepSec) || a.LongShotStepSec < 1 || a.LongShotStepSec > a.CandidateMaxSec {
		return fieldError("analysis.long_shot_step_sec", "须为 1..candidate_max_sec")
	}
	if !finite(a.MinCandidateStartGapSec) || a.MinCandidateStartGapSec < 0 || a.MinCandidateStartGapSec > a.CandidateMaxSec {
		return fieldError("analysis.min_candidate_start_gap_sec", "须为 0..candidate_max_sec")
	}
	if !finite(a.StatementPauseSec) || a.StatementPauseSec > 10 {
		return fieldError("analysis.statement_pause_sec", "须为 0..10")
	}
	if !finite(a.MaxContextExpansionSec) || a.MaxContextExpansionSec > 60 {
		return fieldError("analysis.max_context_expansion_sec", "须为 0..60")
	}
	if !finite(a.MaxEventDurationSec) || a.MaxEventDurationSec < a.CandidateMaxSec || a.MaxEventDurationSec > 600 {
		return fieldError("analysis.max_event_duration_sec", "须为 candidate_max_sec..600")
	}
	if !finite(a.MaxLeadSec) || a.MaxLeadSec > 5 || !finite(a.MaxTrailSec) || a.MaxTrailSec > 5 {
		return fieldError("analysis.max_lead_sec", "前后余量须为 0..5")
	}
	if a.MaxHighlightsPerEpisode < 1 || a.MaxHighlightsPerEpisode > 9999 || a.CandidateWorkers < 1 || a.CandidateWorkers > 4 {
		return fieldError("analysis.candidate_workers", "每集限额须为 1..9999，candidate_workers 须为 1..4")
	}
	if domain.IsAudioTextAnalysis(domain.AnalysisChain(c.AnalysisChain)) {
		if a.MinHighlightsPerEpisode < 0 || a.MinHighlightsPerEpisode > 9999 {
			return fieldError("analysis.min_highlights_per_episode", "须为 0..9999 的整数(0=不保底)")
		}
		if a.MinHighlightsPerEpisode > a.MaxHighlightsPerEpisode {
			return fieldError("analysis.min_highlights_per_episode", "不得大于 max_highlights_per_episode")
		}
	}
	if a.MaxCandidatesPerEpisode < 0 || a.MaxCandidatesPerEpisode > 9999 {
		return fieldError("analysis.max_candidates_per_episode", "须为 0..9999 的整数(0=不限)")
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
			if err := validateStreamAnalysis(a); err != nil {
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

// validateStreamAnalysis 逐字段镜像 highlightapi.PublicConfig 的
// validateStream 范围与交叉规则，仅在 audio_text_stream_v1 链上生效；旧链
// 的保存值不做流式校验，也不被静默迁移。
func validateStreamAnalysis(a AnalysisConfig) error {
	if a.LongShotStepSec > a.CandidateTargetSec {
		return fieldError("analysis.long_shot_step_sec", "流式链须不大于 candidate_target_sec")
	}
	finites := []struct {
		field string
		value float64
	}{
		{"analysis.stream_window_sec", a.StreamWindowSec},
		{"analysis.stream_step_sec", a.StreamStepSec},
		{"analysis.stream_timestamp_tolerance_sec", a.StreamTimestampToleranceSec},
		{"analysis.stream_finalize_delay_sec", a.StreamFinalizeDelaySec},
		{"analysis.vad_noise_floor_percentile", a.VADNoiseFloorPercentile},
		{"analysis.vad_enter_offset_db", a.VADEnterOffsetDB},
		{"analysis.vad_exit_offset_db", a.VADExitOffsetDB},
		{"analysis.vad_absolute_enter_dbfs", a.VADAbsoluteEnterDBFS},
		{"analysis.vad_absolute_exit_dbfs", a.VADAbsoluteExitDBFS},
		{"analysis.vad_min_speech_duration_sec", a.VADMinSpeechDurationSec},
		{"analysis.vad_merge_speech_gap_sec", a.VADMergeSpeechGapSec},
		{"analysis.vad_pause_threshold_sec", a.VADPauseThresholdSec},
		{"analysis.pitch_min_hz", a.PitchMinHz},
		{"analysis.pitch_max_hz", a.PitchMaxHz},
		{"analysis.pitch_min_rms", a.PitchMinRMS},
		{"analysis.pitch_min_confidence", a.PitchMinConfidence},
		{"analysis.pitch_max_zero_crossing_rate", a.PitchMaxZeroCrossingRate},
		{"analysis.overlap_min_confidence", a.OverlapMinConfidence},
	}
	for _, item := range finites {
		if !finite(item.value) {
			return fieldError(item.field, "须为有限数")
		}
	}
	if !configInRange(a.StreamWindowSec, 5, 120) || !configInRange(a.StreamStepSec, 0.5, 10) || a.StreamStepSec > a.StreamWindowSec {
		return fieldError("analysis.stream_window_sec", "流式窗口须为 5..120 秒，步进须为 0.5..10 秒且不大于窗口")
	}
	if a.StreamStableRounds < 1 || a.StreamStableRounds > 5 {
		return fieldError("analysis.stream_stable_rounds", "须为 1..5 的整数")
	}
	if !configInRange(a.StreamTimestampToleranceSec, 0, 2) {
		return fieldError("analysis.stream_timestamp_tolerance_sec", "须为 0..2 秒")
	}
	if !configInRange(a.StreamFinalizeDelaySec, 0, 10) {
		return fieldError("analysis.stream_finalize_delay_sec", "须为 0..10 秒")
	}
	if a.VADNoiseFloorPercentile <= 0 || a.VADNoiseFloorPercentile >= 100 {
		return fieldError("analysis.vad_noise_floor_percentile", "须为 (0,100) 的百分位")
	}
	if !configInRange(a.VADEnterOffsetDB, 0, 120) || a.VADExitOffsetDB < 0 || a.VADExitOffsetDB > a.VADEnterOffsetDB {
		return fieldError("analysis.vad_enter_offset_db", "进入偏移须为 0..120dB，退出偏移须为 0..进入偏移")
	}
	if !configInRange(a.VADAbsoluteEnterDBFS, -120, 0) || a.VADAbsoluteExitDBFS < -120 || a.VADAbsoluteExitDBFS > a.VADAbsoluteEnterDBFS {
		return fieldError("analysis.vad_absolute_enter_dbfs", "绝对进入门限须为 -120..0dBFS，退出门限不得高于进入门限")
	}
	if a.VADEnterFrames < 1 || a.VADEnterFrames > 1000 || a.VADExitFrames < 1 || a.VADExitFrames > 1000 {
		return fieldError("analysis.vad_enter_frames", "VAD 迟滞帧数须为 1..1000 的整数")
	}
	if !configInRange(a.VADMinSpeechDurationSec, 0, 86400) || !configInRange(a.VADMergeSpeechGapSec, 0, 86400) || !configInRange(a.VADPauseThresholdSec, 0, 86400) {
		return fieldError("analysis.vad_min_speech_duration_sec", "VAD 时长参数须为 0..86400 秒")
	}
	if a.PitchMinHz < 50 || a.PitchMinHz >= a.PitchMaxHz || a.PitchMaxHz > 500 {
		return fieldError("analysis.pitch_min_hz", "音高频率须满足 50<=min<max<=500")
	}
	for _, item := range []struct {
		field string
		value float64
	}{
		{"analysis.pitch_min_rms", a.PitchMinRMS},
		{"analysis.pitch_min_confidence", a.PitchMinConfidence},
		{"analysis.pitch_max_zero_crossing_rate", a.PitchMaxZeroCrossingRate},
		{"analysis.overlap_min_confidence", a.OverlapMinConfidence},
	} {
		if item.value <= 0 || item.value > 1 {
			return fieldError(item.field, "须为 (0,1] 的有限数")
		}
	}
	if a.OverlapMinConsecutiveFrames < 1 || a.OverlapMinConsecutiveFrames > 100 {
		return fieldError("analysis.overlap_min_consecutive_frames", "须为 1..100 的整数")
	}
	return nil
}

func (c Config) String() string {
	return fmt.Sprintf("{Version:%d AnalysisChain:%s SecretRevision:%s}", c.Version, c.AnalysisChain, c.SecretRevision)
}
