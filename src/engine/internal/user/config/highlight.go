package config

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"

	"fengshen-slicer/engine/highlight/domain"
	integration "fengshen-slicer/engine/modelclient"
)

// HighlightLocalCfg 是旧版本地媒体设置的兼容读取结构。新任务不再以它为真值源；
// 字幕与镜头阈值统一由服务器 highlight.media 下发并冻结进执行快照。
type HighlightLocalCfg struct {
	SubtitleEnabled bool    `json:"subtitle_enabled"`
	SceneThreshold  float64 `json:"scene_threshold"`
}

// HighlightMediaCfg 是服务器统一管理、在用户设备执行的媒体与字幕参数。
type HighlightMediaCfg struct {
	SubtitleEnabled bool    `json:"subtitle_enabled"`
	SceneThreshold  float64 `json:"scene_threshold"`
}

// HighlightAnalysisCfg 与 highlightapi.PublicConfig / billing HighlightConfig
// 的公开字段集一一对应:quality/window/stream/local_audio 嵌套分组与服务端
// 存储、下发 wire 同构,全链直读同一 JSON 路径,不做扁平化投影。流式与本地
// 音频分组字段使用 omitempty,批处理链的零值分组不产生多余字节。显式零值由
// “默认值 + JSON 字段存在性覆盖”的合并语义保留,不依赖 struct 是否为零。
type HighlightAnalysisCfg struct {
	Quality    HighlightQualityCfg    `json:"quality"`
	Window     HighlightWindowCfg     `json:"window"`
	Stream     HighlightStreamCfg     `json:"stream"`
	LocalAudio HighlightLocalAudioCfg `json:"local_audio"`
}

type HighlightQualityCfg struct {
	MinHighlightScore    float64 `json:"min_highlight_score"`
	MinCompletenessScore float64 `json:"min_completeness_score"`
	// 每集保底不带 omitempty:0 是合法值(不保底),序列化省略会把显式 0 丢掉。
	MinHighlightsPerEpisode int `json:"min_highlights_per_episode"`
	MaxHighlightsPerEpisode int `json:"max_highlights_per_episode"`
	CandidateWorkers        int `json:"candidate_workers"`
	// ScoringSelectionDisabled 由管理版 highlight.quality 下发，本地显式覆盖恒胜：
	// true 时跳过 llama 评分，把候选窗口直裁当高光；总目标、每集上限与去重仍生效；
	// 候选窗口上下限统一由导出时长区间推算。
	ScoringSelectionDisabled bool `json:"scoring_selection_disabled,omitempty"`
	MaxCandidatesPerEpisode  int  `json:"max_candidates_per_episode,omitempty"`
}

type HighlightWindowCfg struct {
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

type HighlightStreamCfg struct {
	StreamWindowSec             float64 `json:"stream_window_sec,omitempty"`
	StreamStepSec               float64 `json:"stream_step_sec,omitempty"`
	StreamStableRounds          int     `json:"stream_stable_rounds,omitempty"`
	StreamTimestampToleranceSec float64 `json:"stream_timestamp_tolerance_sec,omitempty"`
	StreamFinalizeDelaySec      float64 `json:"stream_finalize_delay_sec,omitempty"`
}

type HighlightLocalAudioCfg struct {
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

type HighlightCfg struct {
	AnalysisChain      string `json:"analysis_chain,omitempty"`
	AudioFeatureSchema string `json:"audio_feature_schema,omitempty"`
	// Local 仅用于读取旧 config.json；新任务执行使用 Media。
	Local HighlightLocalCfg `json:"local"`
	Media HighlightMediaCfg `json:"media"`
	HighlightAnalysisCfg
	Export *HighlightExportCfg `json:"export,omitempty"`
}

// HighlightLocalOverrideCfg 是用户版本地高光覆盖层,与服务端同路径嵌套:
// quality(每集选取数量 + 评分选择开关)与 window(音频候选窗口)的稀疏子集。
// 质量/完整度门槛不下放用户版,恒用服务器值,故不在覆盖层内。与剪辑页同款层级叠加:
// 运行时以服务器/base 高光配置为底,本地已设字段恒胜同名字段(见 MergeCore /
// ApplyHighlightLocalOverride);未设字段沿用底值。omitempty 保证未编辑
// 时不落盘、不改变既有配置字节。成片时长上下限另由 HighlightExportCfg 承载。
// 每集保底与快速模式开关用指针:0/false 都是合法显式覆盖,不能兼作"未覆盖"哨兵。
// 每集上限没有合法 0,仍用零值哨兵,保持既有"提交 0=沿用底值"语义。
type HighlightLocalOverrideCfg struct {
	Quality HighlightQualityOverrideCfg `json:"quality"`
	Window  HighlightWindowOverrideCfg  `json:"window"`
}

type HighlightQualityOverrideCfg struct {
	MinHighlightsPerEpisode  *int  `json:"min_highlights_per_episode,omitempty"`
	MaxHighlightsPerEpisode  int   `json:"max_highlights_per_episode,omitempty"`
	ScoringSelectionDisabled *bool `json:"scoring_selection_disabled,omitempty"`
}

func (q HighlightQualityOverrideCfg) IsZero() bool {
	return q.MinHighlightsPerEpisode == nil && q.MaxHighlightsPerEpisode == 0 && q.ScoringSelectionDisabled == nil
}

type HighlightWindowOverrideCfg struct {
	CandidateMinSec    float64 `json:"candidate_min_sec,omitempty"`
	CandidateTargetSec float64 `json:"candidate_target_sec,omitempty"`
	CandidateMaxSec    float64 `json:"candidate_max_sec,omitempty"`
}

func (w HighlightWindowOverrideCfg) IsZero() bool {
	return w.CandidateMinSec == 0 && w.CandidateTargetSec == 0 && w.CandidateMaxSec == 0
}

func (o HighlightLocalOverrideCfg) IsZero() bool {
	return o.Quality.IsZero() && o.Window.IsZero()
}

// ApplyHighlightLocalOverride 把本地覆盖层叠加到底分析配置上:仅已设本地字段
// 恒胜,其余沿用底值(宽松覆盖);快速模式是例外:未设置时本地默认关闭,只有用户
// 显式开启才使用 true,显式 false 保持关闭,避免服务器开启值静默触发批量直裁。
func ApplyHighlightLocalOverride(base HighlightAnalysisCfg, o HighlightLocalOverrideCfg) HighlightAnalysisCfg {
	if o.Window.CandidateMinSec != 0 {
		base.Window.CandidateMinSec = o.Window.CandidateMinSec
	}
	if o.Window.CandidateTargetSec != 0 {
		base.Window.CandidateTargetSec = o.Window.CandidateTargetSec
	}
	if o.Window.CandidateMaxSec != 0 {
		base.Window.CandidateMaxSec = o.Window.CandidateMaxSec
	}
	if o.Quality.MinHighlightsPerEpisode != nil {
		base.Quality.MinHighlightsPerEpisode = *o.Quality.MinHighlightsPerEpisode
	}
	if o.Quality.MaxHighlightsPerEpisode != 0 {
		base.Quality.MaxHighlightsPerEpisode = o.Quality.MaxHighlightsPerEpisode
	}
	if o.Quality.ScoringSelectionDisabled != nil {
		base.Quality.ScoringSelectionDisabled = *o.Quality.ScoringSelectionDisabled
	} else {
		base.Quality.ScoringSelectionDisabled = false
	}
	return base
}

// HighlightConfigRef 是传统高光轨道的不可变、非秘密执行引用。
type HighlightConfigRef struct {
	Track          string `json:"track"`
	Version        int64  `json:"version"`
	SHA256         string `json:"sha256"`
	SecretRevision string `json:"secret_revision"`
}

var highlightRevisionPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

func (r HighlightConfigRef) Validate() error {
	if r.Track != "traditional" {
		return fmt.Errorf("highlight_config_ref.track 必须为 traditional")
	}
	if r.Version < 1 {
		return fmt.Errorf("highlight_config_ref.version 必须大于 0")
	}
	hash, err := hex.DecodeString(r.SHA256)
	if err != nil || len(hash) != 32 || r.SHA256 != strings.ToLower(r.SHA256) {
		return fmt.Errorf("highlight_config_ref.sha256 必须为 64 位小写十六进制哈希")
	}
	if r.SecretRevision != "" && !highlightRevisionPattern.MatchString(r.SecretRevision) {
		return fmt.Errorf("highlight_config_ref.secret_revision 非法")
	}
	return nil
}

// HighlightExecutionSnapshot 是 resolve 后可公开持久化的完整执行快照。
// 它只能由已知非秘密字段构造；原子落库由 store.UpdateParamsJSON 负责。
type HighlightExecutionSnapshot struct {
	Local     HighlightLocalCfg    `json:"local"`
	Media     HighlightMediaCfg    `json:"media,omitzero"`
	Analysis  HighlightAnalysisCfg `json:"analysis"`
	ConfigRef HighlightConfigRef   `json:"config_ref"`

	AnalysisChain      string `json:"analysis_chain,omitempty"`
	AudioFeatureSchema string `json:"audio_feature_schema,omitempty"`
	PromptVersion      string `json:"prompt_version,omitempty"`
	ModelExecution     string `json:"model_execution,omitempty"`
	ScoreRoute         string `json:"score_route,omitempty"`
	// 本机配置身份翻档机制已删除,这两字段只为历史任务快照字节保留可读落点:
	// 新快照恒不写入,历史值原样解码留证,不参与任何运行判定。
	LocalConfigVersion int64  `json:"local_config_version,omitempty"`
	LocalConfigSHA256  string `json:"local_config_sha256,omitempty"`
}

// CenterExecutionBinding freezes opaque binding and component identities, not
// local paths, URLs or runtime credentials. VAD belongs to the transcribe binding.
type CenterExecutionBinding struct {
	Binding   integration.ExecutionBindingRef   `json:"binding"`
	Component integration.ExecutionComponentRef `json:"component"`
}

type CenterMediaConfig = domain.CenterMediaConfig

type FrozenCenterExecution domain.FrozenCenterExecution[HighlightAnalysisCfg, CenterExecutionBinding]

func (s FrozenCenterExecution) Validate() error {
	return domain.FrozenCenterExecution[HighlightAnalysisCfg, CenterExecutionBinding](s).Validate(func(a HighlightAnalysisCfg) error {
		if a.IsZero() {
			return domain.ErrCenterExecutionInvalid
		}
		cfg := Config{Highlight: HighlightCfg{HighlightAnalysisCfg: a}}
		if errs := cfg.validateHighlight(); len(errs) > 0 {
			return errs[0]
		}
		if s.AnalysisChain == string(domain.AnalysisChainAudioTextStreamV1) {
			return validateHighlightStreamAnalysis(a)
		}
		return nil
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

// Also enforce schema2 when embedded in another typed JSON document.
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

func MarshalHighlightExecution(snapshot HighlightExecutionSnapshot) ([]byte, error) {
	if err := snapshot.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(snapshot)
}

func DecodeHighlightExecution(data []byte) (HighlightExecutionSnapshot, error) {
	var snapshot HighlightExecutionSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return snapshot, err
	}
	if err := snapshot.Validate(); err != nil {
		return snapshot, err
	}
	return snapshot, nil
}

func DefaultHighlightLocal() HighlightLocalCfg {
	return HighlightLocalCfg{SubtitleEnabled: true, SceneThreshold: 0.3}
}

func DefaultHighlightMedia() HighlightMediaCfg {
	return HighlightMediaCfg{SubtitleEnabled: true, SceneThreshold: 0.3}
}

func DefaultHighlightCore() HighlightCfg {
	return HighlightCfg{
		Media: DefaultHighlightMedia(),
		HighlightAnalysisCfg: HighlightAnalysisCfg{
			Quality: HighlightQualityCfg{
				MinHighlightScore: 0.70, MinCompletenessScore: 0.80,
				MinHighlightsPerEpisode: 1, MaxHighlightsPerEpisode: 3, CandidateWorkers: 2,
			},
			Window: HighlightWindowCfg{
				CandidateMinSec: 20, CandidateTargetSec: 60, CandidateMaxSec: 120,
				LongShotStepSec: 30, MinCandidateStartGapSec: 20,
				StatementPauseSec: 0.6, MaxContextExpansionSec: 8,
				MaxEventDurationSec: 136, MaxLeadSec: 0.12, MaxTrailSec: 0.20,
				MinMeanWordProbability: 0.5, MinBoundaryWordProbability: 0.35,
				DuplicateOverlapRatio: 0.5,
			},
		},
	}
}

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

func (c *Config) validateHighlight() []FieldError {
	var errs []FieldError
	add := func(field, msg string) { errs = append(errs, FieldError{Field: field, Msg: msg}) }
	local := c.Highlight.Local
	if local != (HighlightLocalCfg{}) {
		if !finite(local.SceneThreshold) || local.SceneThreshold < 0.05 || local.SceneThreshold > 0.95 {
			add("highlight.local.scene_threshold", "镜头阈值须为 0.05..0.95 的有限数")
		}
	}
	media := c.Highlight.Media
	if media != (HighlightMediaCfg{}) {
		if !finite(media.SceneThreshold) || media.SceneThreshold < 0.05 || media.SceneThreshold > 0.95 {
			add("highlight.media.scene_threshold", "镜头阈值须为 0.05..0.95 的有限数")
		}
	}

	a := c.Highlight.HighlightAnalysisCfg
	if !a.IsZero() {
		probability := []struct {
			field string
			value float64
		}{
			{"highlight.quality.min_highlight_score", a.Quality.MinHighlightScore},
			{"highlight.quality.min_completeness_score", a.Quality.MinCompletenessScore},
			{"highlight.window.min_mean_word_probability", a.Window.MinMeanWordProbability},
			{"highlight.window.min_boundary_word_probability", a.Window.MinBoundaryWordProbability},
			{"highlight.window.duplicate_overlap_ratio", a.Window.DuplicateOverlapRatio},
		}
		for _, item := range probability {
			if !finite(item.value) || item.value < 0 || item.value > 1 {
				add(item.field, "须为 0..1 的有限数")
			}
		}
		if !finite(a.Window.CandidateMinSec) || !finite(a.Window.CandidateTargetSec) || !finite(a.Window.CandidateMaxSec) || a.Window.CandidateMinSec <= 0 || a.Window.CandidateMinSec > a.Window.CandidateTargetSec || a.Window.CandidateTargetSec > a.Window.CandidateMaxSec || a.Window.CandidateMaxSec > 900 {
			add("highlight.window.candidate_target_sec", "候选时长须满足 0<min<=target<=max<=900")
		}
		if !finite(a.Window.LongShotStepSec) || a.Window.LongShotStepSec < 1 || a.Window.LongShotStepSec > a.Window.CandidateMaxSec {
			add("highlight.window.long_shot_step_sec", "须为 1..candidate_max_sec 的有限秒数")
		}
		if !finite(a.Window.MinCandidateStartGapSec) || a.Window.MinCandidateStartGapSec < 0 || a.Window.MinCandidateStartGapSec > a.Window.CandidateMaxSec {
			add("highlight.window.min_candidate_start_gap_sec", "须为 0..candidate_max_sec 的有限秒数")
		}
		if !finite(a.Window.StatementPauseSec) || a.Window.StatementPauseSec < 0 || a.Window.StatementPauseSec > 10 {
			add("highlight.window.statement_pause_sec", "须为 0..10 的有限秒数")
		}
		if !finite(a.Window.MaxContextExpansionSec) || a.Window.MaxContextExpansionSec < 0 || a.Window.MaxContextExpansionSec > 60 {
			add("highlight.window.max_context_expansion_sec", "须为 0..60 的有限秒数")
		}
		if !finite(a.Window.MaxEventDurationSec) || a.Window.MaxEventDurationSec < a.Window.CandidateMaxSec || a.Window.MaxEventDurationSec > 900 {
			add("highlight.window.max_event_duration_sec", "须为 candidate_max_sec..900 的有限秒数")
		}
		if !finite(a.Window.MaxLeadSec) || a.Window.MaxLeadSec < 0 || a.Window.MaxLeadSec > 5 {
			add("highlight.window.max_lead_sec", "须为 0..5 的有限秒数")
		}
		if !finite(a.Window.MaxTrailSec) || a.Window.MaxTrailSec < 0 || a.Window.MaxTrailSec > 5 {
			add("highlight.window.max_trail_sec", "须为 0..5 的有限秒数")
		}
		if a.Quality.MaxHighlightsPerEpisode < 1 || a.Quality.MaxHighlightsPerEpisode > 9999 {
			add("highlight.quality.max_highlights_per_episode", "须为 1..9999 的整数")
		}
		if a.Quality.MinHighlightsPerEpisode < 0 || a.Quality.MinHighlightsPerEpisode > 9999 {
			add("highlight.quality.min_highlights_per_episode", "须为 0..9999 的整数(0=不保底)")
		} else if a.Quality.MinHighlightsPerEpisode > a.Quality.MaxHighlightsPerEpisode {
			add("highlight.quality.min_highlights_per_episode", "不得大于 max_highlights_per_episode")
		}
		if a.Quality.MaxCandidatesPerEpisode < 0 || a.Quality.MaxCandidatesPerEpisode > 9999 {
			add("highlight.quality.max_candidates_per_episode", "须为 0..9999 的整数(0=不限)")
		}
		if a.Quality.CandidateWorkers < 1 || a.Quality.CandidateWorkers > 4 {
			add("highlight.quality.candidate_workers", "须为 1..4 的整数")
		}
	}

	errs = append(errs, c.validateHighlightOverride()...)
	return errs
}

// validateHighlightOverride 校验用户版本地高光覆盖子集(管理版子集 + 成片时长)。
// 覆盖层为部分字段:仅校验已设(非零)字段,跨字段约束仅在两端都已设时生效。
func (c *Config) validateHighlightOverride() []FieldError {
	var errs []FieldError
	add := func(field, msg string) { errs = append(errs, FieldError{Field: field, Msg: msg}) }
	o := c.HighlightOverride
	for _, item := range []struct {
		field string
		value float64
	}{
		{"highlight.window.candidate_min_sec", o.Window.CandidateMinSec},
		{"highlight.window.candidate_target_sec", o.Window.CandidateTargetSec},
		{"highlight.window.candidate_max_sec", o.Window.CandidateMaxSec},
	} {
		if item.value != 0 && (!finite(item.value) || item.value <= 0 || item.value > 900) {
			add(item.field, "须为 0..900 的正有限秒数")
		}
	}
	if o.Window.CandidateMinSec != 0 && o.Window.CandidateTargetSec != 0 && o.Window.CandidateMinSec > o.Window.CandidateTargetSec {
		add("highlight.window.candidate_target_sec", "候选最短不得大于目标秒数")
	}
	if o.Window.CandidateTargetSec != 0 && o.Window.CandidateMaxSec != 0 && o.Window.CandidateTargetSec > o.Window.CandidateMaxSec {
		add("highlight.window.candidate_max_sec", "候选目标不得大于最长秒数")
	}
	if o.Quality.MinHighlightsPerEpisode != nil && (*o.Quality.MinHighlightsPerEpisode < 0 || *o.Quality.MinHighlightsPerEpisode > 9999) {
		add("highlight.quality.min_highlights_per_episode", "须为 0..9999 的整数(0=不保底)")
	}
	if o.Quality.MaxHighlightsPerEpisode != 0 && (o.Quality.MaxHighlightsPerEpisode < 1 || o.Quality.MaxHighlightsPerEpisode > 9999) {
		add("highlight.quality.max_highlights_per_episode", "须为 1..9999 的整数")
	}
	if o.Quality.MinHighlightsPerEpisode != nil && o.Quality.MaxHighlightsPerEpisode != 0 && *o.Quality.MinHighlightsPerEpisode > o.Quality.MaxHighlightsPerEpisode {
		add("highlight.quality.min_highlights_per_episode", "不得大于 max_highlights_per_episode")
	}
	if c.HighlightExportOverride != nil {
		if err := c.HighlightExportOverride.Validate(); err != nil {
			add("highlight.export.export_duration_seconds", err.Error())
		}
	}
	return errs
}

func (a HighlightAnalysisCfg) IsZero() bool { return a == (HighlightAnalysisCfg{}) }

func highlightInRange(value, min, max float64) bool {
	return finite(value) && value >= min && value <= max
}

// validateHighlightStreamAnalysis 逐字段镜像 highlightapi.PublicConfig 的
// validateStream 范围与交叉规则，仅在 audio_text_stream_v1 链上生效；旧链
// 的保存值不做流式校验，也不被静默迁移。
func validateHighlightStreamAnalysis(a HighlightAnalysisCfg) error {
	if a.Window.LongShotStepSec > a.Window.CandidateTargetSec {
		return FieldError{Field: "highlight.window.long_shot_step_sec", Msg: "流式链须不大于 candidate_target_sec"}
	}
	finites := []struct {
		field string
		value float64
	}{
		{"highlight.stream.stream_window_sec", a.Stream.StreamWindowSec},
		{"highlight.stream.stream_step_sec", a.Stream.StreamStepSec},
		{"highlight.stream.stream_timestamp_tolerance_sec", a.Stream.StreamTimestampToleranceSec},
		{"highlight.stream.stream_finalize_delay_sec", a.Stream.StreamFinalizeDelaySec},
		{"highlight.local_audio.vad_noise_floor_percentile", a.LocalAudio.VADNoiseFloorPercentile},
		{"highlight.local_audio.vad_enter_offset_db", a.LocalAudio.VADEnterOffsetDB},
		{"highlight.local_audio.vad_exit_offset_db", a.LocalAudio.VADExitOffsetDB},
		{"highlight.local_audio.vad_absolute_enter_dbfs", a.LocalAudio.VADAbsoluteEnterDBFS},
		{"highlight.local_audio.vad_absolute_exit_dbfs", a.LocalAudio.VADAbsoluteExitDBFS},
		{"highlight.local_audio.vad_min_speech_duration_sec", a.LocalAudio.VADMinSpeechDurationSec},
		{"highlight.local_audio.vad_merge_speech_gap_sec", a.LocalAudio.VADMergeSpeechGapSec},
		{"highlight.local_audio.vad_pause_threshold_sec", a.LocalAudio.VADPauseThresholdSec},
		{"highlight.local_audio.pitch_min_hz", a.LocalAudio.PitchMinHz},
		{"highlight.local_audio.pitch_max_hz", a.LocalAudio.PitchMaxHz},
		{"highlight.local_audio.pitch_min_rms", a.LocalAudio.PitchMinRMS},
		{"highlight.local_audio.pitch_min_confidence", a.LocalAudio.PitchMinConfidence},
		{"highlight.local_audio.pitch_max_zero_crossing_rate", a.LocalAudio.PitchMaxZeroCrossingRate},
		{"highlight.local_audio.overlap_min_confidence", a.LocalAudio.OverlapMinConfidence},
	}
	for _, item := range finites {
		if !finite(item.value) {
			return FieldError{Field: item.field, Msg: "须为有限数"}
		}
	}
	if !highlightInRange(a.Stream.StreamWindowSec, 5, 120) || !highlightInRange(a.Stream.StreamStepSec, 0.5, 10) || a.Stream.StreamStepSec > a.Stream.StreamWindowSec {
		return FieldError{Field: "highlight.stream.stream_window_sec", Msg: "流式窗口须为 5..120 秒，步进须为 0.5..10 秒且不大于窗口"}
	}
	if a.Stream.StreamStableRounds < 1 || a.Stream.StreamStableRounds > 5 {
		return FieldError{Field: "highlight.stream.stream_stable_rounds", Msg: "须为 1..5 的整数"}
	}
	if !highlightInRange(a.Stream.StreamTimestampToleranceSec, 0, 2) {
		return FieldError{Field: "highlight.stream.stream_timestamp_tolerance_sec", Msg: "须为 0..2 秒"}
	}
	if !highlightInRange(a.Stream.StreamFinalizeDelaySec, 0, 10) {
		return FieldError{Field: "highlight.stream.stream_finalize_delay_sec", Msg: "须为 0..10 秒"}
	}
	if a.LocalAudio.VADNoiseFloorPercentile <= 0 || a.LocalAudio.VADNoiseFloorPercentile >= 100 {
		return FieldError{Field: "highlight.local_audio.vad_noise_floor_percentile", Msg: "须为 (0,100) 的百分位"}
	}
	if !highlightInRange(a.LocalAudio.VADEnterOffsetDB, 0, 120) || a.LocalAudio.VADExitOffsetDB < 0 || a.LocalAudio.VADExitOffsetDB > a.LocalAudio.VADEnterOffsetDB {
		return FieldError{Field: "highlight.local_audio.vad_enter_offset_db", Msg: "进入偏移须为 0..120dB，退出偏移须为 0..进入偏移"}
	}
	if !highlightInRange(a.LocalAudio.VADAbsoluteEnterDBFS, -120, 0) || a.LocalAudio.VADAbsoluteExitDBFS < -120 || a.LocalAudio.VADAbsoluteExitDBFS > a.LocalAudio.VADAbsoluteEnterDBFS {
		return FieldError{Field: "highlight.local_audio.vad_absolute_enter_dbfs", Msg: "绝对进入门限须为 -120..0dBFS，退出门限不得高于进入门限"}
	}
	if a.LocalAudio.VADEnterFrames < 1 || a.LocalAudio.VADEnterFrames > 1000 || a.LocalAudio.VADExitFrames < 1 || a.LocalAudio.VADExitFrames > 1000 {
		return FieldError{Field: "highlight.local_audio.vad_enter_frames", Msg: "VAD 迟滞帧数须为 1..1000 的整数"}
	}
	if !highlightInRange(a.LocalAudio.VADMinSpeechDurationSec, 0, 86400) || !highlightInRange(a.LocalAudio.VADMergeSpeechGapSec, 0, 86400) || !highlightInRange(a.LocalAudio.VADPauseThresholdSec, 0, 86400) {
		return FieldError{Field: "highlight.local_audio.vad_min_speech_duration_sec", Msg: "VAD 时长参数须为 0..86400 秒"}
	}
	if a.LocalAudio.PitchMinHz < 50 || a.LocalAudio.PitchMinHz >= a.LocalAudio.PitchMaxHz || a.LocalAudio.PitchMaxHz > 500 {
		return FieldError{Field: "highlight.local_audio.pitch_min_hz", Msg: "音高频率须满足 50<=min<max<=500"}
	}
	for _, item := range []struct {
		field string
		value float64
	}{
		{"highlight.local_audio.pitch_min_rms", a.LocalAudio.PitchMinRMS},
		{"highlight.local_audio.pitch_min_confidence", a.LocalAudio.PitchMinConfidence},
		{"highlight.local_audio.pitch_max_zero_crossing_rate", a.LocalAudio.PitchMaxZeroCrossingRate},
		{"highlight.local_audio.overlap_min_confidence", a.LocalAudio.OverlapMinConfidence},
	} {
		if item.value <= 0 || item.value > 1 {
			return FieldError{Field: item.field, Msg: "须为 (0,1] 的有限数"}
		}
	}
	if a.LocalAudio.OverlapMinConsecutiveFrames < 1 || a.LocalAudio.OverlapMinConsecutiveFrames > 100 {
		return FieldError{Field: "highlight.local_audio.overlap_min_consecutive_frames", Msg: "须为 1..100 的整数"}
	}
	return nil
}
