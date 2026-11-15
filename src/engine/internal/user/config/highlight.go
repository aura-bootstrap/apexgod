package config

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/url"
	"regexp"
	"strings"

	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/highlight/domain"
)

// HighlightLocalCfg 仅包含用户设备上的媒体、字幕、转写与缓存设置。
// 模型 Provider 凭据永远不属于该结构，也不会进入用户版任务快照。
type HighlightLocalCfg struct {
	SubtitleEnabled    bool   `json:"subtitle_enabled"`
	TranscriptCacheDir string `json:"transcript_cache_dir"`
	WhisperCLIPath     string `json:"whisper_cli_path"`
	// WhisperStreamCLIPath 指向 audio_text_stream_v1 链专用的流式 whisper.cpp
	// CLI；whisper_cli_path 继续仅供批处理转写。它是本机路径：不进入公开
	// Ref() 哈希，也不进入任何服务器快照，仅随本机任务快照冻结供检查点恢复
	// 校验流式后端与模型身份。omitempty 保证旧配置的 canonical 哈希不变。
	WhisperStreamCLIPath string  `json:"whisper_stream_cli_path,omitempty"`
	WhisperModelPath     string  `json:"whisper_model_path"`
	VADModelPath         string  `json:"vad_model_path"`
	WhisperThreads       int     `json:"whisper_threads"`
	SceneThreshold       float64 `json:"scene_threshold"`
}

// HighlightAnalysisCfg 与 highlightapi.PublicConfig / billing HighlightConfig
// 的公开字段集一一对应。流式与本地音频分析字段全部使用 omitempty：旧配置
// （这些字段为零值）的 canonical JSON 字节与升级前完全一致，因此旧任务快照
// 的公开 Ref() 哈希在升级后仍可校验通过。显式零值由“默认值 + JSON 字段
// 存在性覆盖”的合并语义保留，不依赖 struct 是否为零。
type HighlightAnalysisCfg struct {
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
	// 每集保底不带 omitempty:0 是合法值(不保底),被省略后解码侧会按"缺项=旧
	// 配置"补 1,显式 0 就丢了。旧视觉快照由 MarshalHighlightExecution 显式省略
	// 该字段,字节与升级前一致。
	MinHighlightsPerEpisode int `json:"min_highlights_per_episode"`
	MaxHighlightsPerEpisode int `json:"max_highlights_per_episode"`
	CandidateWorkers        int `json:"candidate_workers"`
	// ScoringSelectionDisabled 由管理版 highlight.analysis 下发，本地覆盖层可再开启：
	// true 时跳过 llama 评分，把候选窗口直裁当高光；总目标、每集上限与去重仍生效；
	// 候选窗口上下限统一由导出时长区间推算。
	// 反向 bool + omitempty 保证旧配置（零值=开启评分选择）的 canonical 字节与
	// Ref() 哈希不变。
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

// HighlightScoringCfg 是服务器公开评分配置。密钥、SecretARN 和 SecretVersionID
// 有意不在用户版类型系统中出现。
type HighlightScoringCfg struct {
	Provider      string `json:"provider"`
	BaseURL       string `json:"base_url"`
	Model         string `json:"model"`
	TimeoutSec    int    `json:"timeout_sec"`
	VisionEnabled bool   `json:"vision_enabled"`
}

type HighlightCfg struct {
	Local    HighlightLocalCfg    `json:"local"`
	Analysis HighlightAnalysisCfg `json:"analysis"`
	Scoring  HighlightScoringCfg  `json:"scoring"`
}

// HighlightLocalOverrideCfg 是用户版本地高光覆盖层,取管理版 analysis 的子集
// (每集选取数量 + 音频候选窗口)外加评分选择开关。质量/完整度门槛不下放用户版,
// 恒用服务器值,故不在覆盖层内。与剪辑页同款层级叠加:
// 运行时以服务器/base 高光配置为底,本地已设字段恒胜同名字段(见 MergeCore /
// ApplyHighlightLocalOverride);未设字段沿用底值。omitempty 保证未编辑
// 时不落盘、不改变既有配置字节。成片时长上下限另由 HighlightExportCfg 承载。
// 每集保底用指针:0 是合法值(不保底),不能兼作"未覆盖"哨兵。每集上限没有合法
// 0,仍用零值哨兵,保持既有"提交 0=沿用底值"语义。
type HighlightLocalOverrideCfg struct {
	CandidateMinSec          float64 `json:"candidate_min_sec,omitempty"`
	CandidateTargetSec       float64 `json:"candidate_target_sec,omitempty"`
	CandidateMaxSec          float64 `json:"candidate_max_sec,omitempty"`
	MinHighlightsPerEpisode  *int    `json:"min_highlights_per_episode,omitempty"`
	MaxHighlightsPerEpisode  int     `json:"max_highlights_per_episode,omitempty"`
	ScoringSelectionDisabled bool    `json:"scoring_selection_disabled,omitempty"`
}

func (o HighlightLocalOverrideCfg) IsZero() bool {
	return o.CandidateMinSec == 0 && o.CandidateTargetSec == 0 && o.CandidateMaxSec == 0 &&
		o.MinHighlightsPerEpisode == nil && o.MaxHighlightsPerEpisode == 0 && !o.ScoringSelectionDisabled
}

// ApplyHighlightLocalOverride 把本地覆盖层叠加到底分析配置上:仅已设本地字段
// 恒胜,其余沿用底值(宽松覆盖)。评分开关取或:本地 true 恒胜,本地 false 不撤销
// 管理版已开启的直裁。
func ApplyHighlightLocalOverride(base HighlightAnalysisCfg, o HighlightLocalOverrideCfg) HighlightAnalysisCfg {
	if o.CandidateMinSec != 0 {
		base.CandidateMinSec = o.CandidateMinSec
	}
	if o.CandidateTargetSec != 0 {
		base.CandidateTargetSec = o.CandidateTargetSec
	}
	if o.CandidateMaxSec != 0 {
		base.CandidateMaxSec = o.CandidateMaxSec
	}
	if o.MinHighlightsPerEpisode != nil {
		base.MinHighlightsPerEpisode = *o.MinHighlightsPerEpisode
	}
	if o.MaxHighlightsPerEpisode != 0 {
		base.MaxHighlightsPerEpisode = o.MaxHighlightsPerEpisode
	}
	if o.ScoringSelectionDisabled {
		base.ScoringSelectionDisabled = true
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

var (
	highlightRevisionPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	highlightModelPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,255}$`)
)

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
	Analysis  HighlightAnalysisCfg `json:"analysis"`
	Scoring   HighlightScoringCfg  `json:"scoring"`
	ConfigRef HighlightConfigRef   `json:"config_ref"`

	AnalysisChain      string                  `json:"analysis_chain,omitempty"`
	AudioFeatureSchema string                  `json:"audio_feature_schema,omitempty"`
	PromptVersion      string                  `json:"prompt_version,omitempty"`
	ModelExecution     string                  `json:"model_execution,omitempty"`
	ScoreRoute         string                  `json:"score_route,omitempty"`
	LocalConfigVersion int64                   `json:"local_config_version,omitempty"`
	LocalConfigSHA256  string                  `json:"local_config_sha256,omitempty"`
	LocalVision        HighlightLocalVisionCfg `json:"local_vision"`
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
		cfg := Config{Highlight: HighlightCfg{Analysis: a}}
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
	var fields struct {
		Analysis map[string]json.RawMessage `json:"analysis"`
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if domain.IsAudioTextAnalysis(domain.AnalysisChain(decoded.AnalysisChain)) {
		if _, exists := fields.Analysis["min_highlights_per_episode"]; !exists {
			decoded.Analysis.MinHighlightsPerEpisode = 1
		}
	}
	candidate := FrozenCenterExecution(decoded)
	if err := candidate.Validate(); err != nil {
		return err
	}
	*s = candidate
	return nil
}

// legacyHighlightAnalysisWire 省略每集保底:该字段属音频文本链,不得写入旧视觉
// 执行快照。nil 指针在嵌入遮蔽下整字段消失,其余字段顺序与字节保持不变。
type legacyHighlightAnalysisWire struct {
	HighlightAnalysisCfg
	MinHighlightsPerEpisode *int `json:"min_highlights_per_episode,omitempty"`
}

// legacyHighlightExecutionWire 只含旧视觉快照实际携带的字段:audio_text 身份域
// 全为零值且带 omitempty,故字节与升级前逐字一致。
type legacyHighlightExecutionWire struct {
	Local       HighlightLocalCfg           `json:"local"`
	Analysis    legacyHighlightAnalysisWire `json:"analysis"`
	Scoring     HighlightScoringCfg         `json:"scoring"`
	ConfigRef   HighlightConfigRef          `json:"config_ref"`
	LocalVision HighlightLocalVisionCfg     `json:"local_vision"`
}

func MarshalHighlightExecution(snapshot HighlightExecutionSnapshot) ([]byte, error) {
	if err := snapshot.Validate(); err != nil {
		return nil, err
	}
	if IsLegacyHighlightExecution(snapshot) {
		snapshot.Analysis.MinHighlightsPerEpisode = 0
		return json.Marshal(legacyHighlightExecutionWire{
			Local: snapshot.Local, Analysis: legacyHighlightAnalysisWire{HighlightAnalysisCfg: snapshot.Analysis},
			Scoring: snapshot.Scoring, ConfigRef: snapshot.ConfigRef, LocalVision: snapshot.LocalVision,
		})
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
	return HighlightLocalCfg{
		SubtitleEnabled:    true,
		TranscriptCacheDir: "highlight-cache",
		WhisperThreads:     4,
		SceneThreshold:     0.3,
	}
}

func DefaultHighlightCore() HighlightCfg {
	return HighlightCfg{
		Analysis: HighlightAnalysisCfg{
			MinHighlightScore: 0.70, MinCompletenessScore: 0.80,
			CandidateMinSec: 20, CandidateTargetSec: 60, CandidateMaxSec: 120,
			LongShotStepSec: 30, MinCandidateStartGapSec: 20,
			StatementPauseSec: 0.6, MaxContextExpansionSec: 8,
			MaxEventDurationSec: 136, MaxLeadSec: 0.12, MaxTrailSec: 0.20,
			MinMeanWordProbability: 0.5, MinBoundaryWordProbability: 0.35,
			DuplicateOverlapRatio: 0.5, MinHighlightsPerEpisode: 1, MaxHighlightsPerEpisode: 3,
			CandidateWorkers: 2,
		},
		Scoring: HighlightScoringCfg{
			Provider: "volcano", BaseURL: "https://ark.cn-beijing.volces.com/api/v3",
			Model: "doubao-vision-pro-32k", TimeoutSec: 120, VisionEnabled: true,
		},
	}
}

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

// validateHighlightLocalPaths 校验本机 Whisper 路径配对。prefix 区分两个入口的
// 字段命名：config.json 用 highlight.local.，高光档案用 local.。
func validateHighlightLocalPaths(local HighlightLocalCfg, prefix string) []FieldError {
	cli := strings.TrimSpace(local.WhisperCLIPath)
	stream := strings.TrimSpace(local.WhisperStreamCLIPath)
	model := strings.TrimSpace(local.WhisperModelPath)
	var errs []FieldError
	add := func(field, msg string) { errs = append(errs, FieldError{Field: prefix + field, Msg: msg}) }
	if cli != "" && model == "" {
		add("whisper_cli_path", "Whisper CLI 与模型路径须同时填写")
	}
	if stream != "" && model == "" {
		add("whisper_stream_cli_path", "流式 Whisper CLI 需要同时填写 whisper_model_path")
	}
	if model != "" && cli == "" && stream == "" {
		add("whisper_model_path", "Whisper 模型路径须搭配批处理或流式 Whisper CLI")
	}
	if strings.TrimSpace(local.VADModelPath) != "" && cli == "" && stream == "" {
		add("vad_model_path", "配置 VAD 前须同时填写 Whisper CLI 与模型路径")
	}
	return errs
}

func (c *Config) validateHighlight() []FieldError {
	var errs []FieldError
	add := func(field, msg string) { errs = append(errs, FieldError{Field: field, Msg: msg}) }
	local := c.Highlight.Local
	if local != (HighlightLocalCfg{}) {
		if local.WhisperThreads < 0 || local.WhisperThreads > 64 {
			add("highlight.local.whisper_threads", "须为 0..64 的整数(0=自动)")
		}
		if !finite(local.SceneThreshold) || local.SceneThreshold < 0.05 || local.SceneThreshold > 0.95 {
			add("highlight.local.scene_threshold", "镜头阈值须为 0.05..0.95 的有限数")
		}
		errs = append(errs, validateHighlightLocalPaths(local, "highlight.local.")...)
	}

	a := c.Highlight.Analysis
	if !a.IsZero() {
		probability := []struct {
			field string
			value float64
		}{
			{"highlight.analysis.min_highlight_score", a.MinHighlightScore},
			{"highlight.analysis.min_completeness_score", a.MinCompletenessScore},
			{"highlight.analysis.min_mean_word_probability", a.MinMeanWordProbability},
			{"highlight.analysis.min_boundary_word_probability", a.MinBoundaryWordProbability},
			{"highlight.analysis.duplicate_overlap_ratio", a.DuplicateOverlapRatio},
		}
		for _, item := range probability {
			if !finite(item.value) || item.value < 0 || item.value > 1 {
				add(item.field, "须为 0..1 的有限数")
			}
		}
		if !finite(a.CandidateMinSec) || !finite(a.CandidateTargetSec) || !finite(a.CandidateMaxSec) || a.CandidateMinSec <= 0 || a.CandidateMinSec > a.CandidateTargetSec || a.CandidateTargetSec > a.CandidateMaxSec || a.CandidateMaxSec > 600 {
			add("highlight.analysis.candidate_target_sec", "候选时长须满足 0<min<=target<=max<=600")
		}
		if !finite(a.LongShotStepSec) || a.LongShotStepSec < 1 || a.LongShotStepSec > a.CandidateMaxSec {
			add("highlight.analysis.long_shot_step_sec", "须为 1..candidate_max_sec 的有限秒数")
		}
		if !finite(a.MinCandidateStartGapSec) || a.MinCandidateStartGapSec < 0 || a.MinCandidateStartGapSec > a.CandidateMaxSec {
			add("highlight.analysis.min_candidate_start_gap_sec", "须为 0..candidate_max_sec 的有限秒数")
		}
		if !finite(a.StatementPauseSec) || a.StatementPauseSec < 0 || a.StatementPauseSec > 10 {
			add("highlight.analysis.statement_pause_sec", "须为 0..10 的有限秒数")
		}
		if !finite(a.MaxContextExpansionSec) || a.MaxContextExpansionSec < 0 || a.MaxContextExpansionSec > 60 {
			add("highlight.analysis.max_context_expansion_sec", "须为 0..60 的有限秒数")
		}
		if !finite(a.MaxEventDurationSec) || a.MaxEventDurationSec < a.CandidateMaxSec || a.MaxEventDurationSec > 600 {
			add("highlight.analysis.max_event_duration_sec", "须为 candidate_max_sec..600 的有限秒数")
		}
		if !finite(a.MaxLeadSec) || a.MaxLeadSec < 0 || a.MaxLeadSec > 5 {
			add("highlight.analysis.max_lead_sec", "须为 0..5 的有限秒数")
		}
		if !finite(a.MaxTrailSec) || a.MaxTrailSec < 0 || a.MaxTrailSec > 5 {
			add("highlight.analysis.max_trail_sec", "须为 0..5 的有限秒数")
		}
		if a.MaxHighlightsPerEpisode < 1 || a.MaxHighlightsPerEpisode > 9999 {
			add("highlight.analysis.max_highlights_per_episode", "须为 1..9999 的整数")
		}
		if a.MinHighlightsPerEpisode < 0 || a.MinHighlightsPerEpisode > 9999 {
			add("highlight.analysis.min_highlights_per_episode", "须为 0..9999 的整数(0=不保底)")
		} else if a.MinHighlightsPerEpisode > a.MaxHighlightsPerEpisode {
			add("highlight.analysis.min_highlights_per_episode", "不得大于 max_highlights_per_episode")
		}
		if a.MaxCandidatesPerEpisode < 0 || a.MaxCandidatesPerEpisode > 9999 {
			add("highlight.analysis.max_candidates_per_episode", "须为 0..9999 的整数(0=不限)")
		}
		if a.CandidateWorkers < 1 || a.CandidateWorkers > 4 {
			add("highlight.analysis.candidate_workers", "须为 1..4 的整数")
		}
	}

	s := c.Highlight.Scoring
	if s != (HighlightScoringCfg{}) {
		if s.Provider != "volcano" && s.Provider != "deepseek" {
			add("highlight.scoring.provider", "只能是 volcano 或 deepseek")
		}
		if err := validateHighlightBaseURL(s.BaseURL); err != nil {
			add("highlight.scoring.base_url", err.Error())
		}
		if !highlightModelPattern.MatchString(s.Model) {
			add("highlight.scoring.model", "须为 1..256 位合法模型标识")
		}
		if s.TimeoutSec < 1 || s.TimeoutSec > 600 {
			add("highlight.scoring.timeout_sec", "须为 1..600 的整数")
		}
		if s.Provider == "deepseek" && s.VisionEnabled {
			add("highlight.scoring.vision_enabled", "DeepSeek 文本模型不能启用视觉输入")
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
		{"highlight.analysis.candidate_min_sec", o.CandidateMinSec},
		{"highlight.analysis.candidate_target_sec", o.CandidateTargetSec},
		{"highlight.analysis.candidate_max_sec", o.CandidateMaxSec},
	} {
		if item.value != 0 && (!finite(item.value) || item.value <= 0 || item.value > 600) {
			add(item.field, "须为 0..600 的正有限秒数")
		}
	}
	if o.CandidateMinSec != 0 && o.CandidateTargetSec != 0 && o.CandidateMinSec > o.CandidateTargetSec {
		add("highlight.analysis.candidate_target_sec", "候选最短不得大于目标秒数")
	}
	if o.CandidateTargetSec != 0 && o.CandidateMaxSec != 0 && o.CandidateTargetSec > o.CandidateMaxSec {
		add("highlight.analysis.candidate_max_sec", "候选目标不得大于最长秒数")
	}
	if o.MinHighlightsPerEpisode != nil && (*o.MinHighlightsPerEpisode < 0 || *o.MinHighlightsPerEpisode > 9999) {
		add("highlight.analysis.min_highlights_per_episode", "须为 0..9999 的整数(0=不保底)")
	}
	if o.MaxHighlightsPerEpisode != 0 && (o.MaxHighlightsPerEpisode < 1 || o.MaxHighlightsPerEpisode > 9999) {
		add("highlight.analysis.max_highlights_per_episode", "须为 1..9999 的整数")
	}
	if o.MinHighlightsPerEpisode != nil && o.MaxHighlightsPerEpisode != 0 && *o.MinHighlightsPerEpisode > o.MaxHighlightsPerEpisode {
		add("highlight.analysis.min_highlights_per_episode", "不得大于 max_highlights_per_episode")
	}
	if c.HighlightExportOverride != nil {
		if err := c.HighlightExportOverride.Validate(); err != nil {
			add("highlight.export.export_duration_seconds", err.Error())
		}
	}
	return errs
}

func validateHighlightBaseURL(raw string) error {
	if raw == "" || len(raw) > 2048 || strings.TrimSpace(raw) != raw {
		return fmt.Errorf("须为合法 HTTPS 地址")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("须为合法 HTTPS 地址")
	}
	if parsed.Scheme == "http" && (net.ParseIP(parsed.Hostname()).IsLoopback() || strings.EqualFold(parsed.Hostname(), "localhost")) {
		return nil
	}
	if parsed.Scheme != "https" {
		return fmt.Errorf("须为合法 HTTPS 地址")
	}
	return nil
}

func (a HighlightAnalysisCfg) IsZero() bool { return a == (HighlightAnalysisCfg{}) }

func highlightInRange(value, min, max float64) bool {
	return finite(value) && value >= min && value <= max
}

// validateHighlightStreamAnalysis 逐字段镜像 highlightapi.PublicConfig 的
// validateStream 范围与交叉规则，仅在 audio_text_stream_v1 链上生效；旧链
// 的保存值不做流式校验，也不被静默迁移。
func validateHighlightStreamAnalysis(a HighlightAnalysisCfg) error {
	if a.LongShotStepSec > a.CandidateTargetSec {
		return FieldError{Field: "highlight.analysis.long_shot_step_sec", Msg: "流式链须不大于 candidate_target_sec"}
	}
	finites := []struct {
		field string
		value float64
	}{
		{"highlight.analysis.stream_window_sec", a.StreamWindowSec},
		{"highlight.analysis.stream_step_sec", a.StreamStepSec},
		{"highlight.analysis.stream_timestamp_tolerance_sec", a.StreamTimestampToleranceSec},
		{"highlight.analysis.stream_finalize_delay_sec", a.StreamFinalizeDelaySec},
		{"highlight.analysis.vad_noise_floor_percentile", a.VADNoiseFloorPercentile},
		{"highlight.analysis.vad_enter_offset_db", a.VADEnterOffsetDB},
		{"highlight.analysis.vad_exit_offset_db", a.VADExitOffsetDB},
		{"highlight.analysis.vad_absolute_enter_dbfs", a.VADAbsoluteEnterDBFS},
		{"highlight.analysis.vad_absolute_exit_dbfs", a.VADAbsoluteExitDBFS},
		{"highlight.analysis.vad_min_speech_duration_sec", a.VADMinSpeechDurationSec},
		{"highlight.analysis.vad_merge_speech_gap_sec", a.VADMergeSpeechGapSec},
		{"highlight.analysis.vad_pause_threshold_sec", a.VADPauseThresholdSec},
		{"highlight.analysis.pitch_min_hz", a.PitchMinHz},
		{"highlight.analysis.pitch_max_hz", a.PitchMaxHz},
		{"highlight.analysis.pitch_min_rms", a.PitchMinRMS},
		{"highlight.analysis.pitch_min_confidence", a.PitchMinConfidence},
		{"highlight.analysis.pitch_max_zero_crossing_rate", a.PitchMaxZeroCrossingRate},
		{"highlight.analysis.overlap_min_confidence", a.OverlapMinConfidence},
	}
	for _, item := range finites {
		if !finite(item.value) {
			return FieldError{Field: item.field, Msg: "须为有限数"}
		}
	}
	if !highlightInRange(a.StreamWindowSec, 5, 120) || !highlightInRange(a.StreamStepSec, 0.5, 10) || a.StreamStepSec > a.StreamWindowSec {
		return FieldError{Field: "highlight.analysis.stream_window_sec", Msg: "流式窗口须为 5..120 秒，步进须为 0.5..10 秒且不大于窗口"}
	}
	if a.StreamStableRounds < 1 || a.StreamStableRounds > 5 {
		return FieldError{Field: "highlight.analysis.stream_stable_rounds", Msg: "须为 1..5 的整数"}
	}
	if !highlightInRange(a.StreamTimestampToleranceSec, 0, 2) {
		return FieldError{Field: "highlight.analysis.stream_timestamp_tolerance_sec", Msg: "须为 0..2 秒"}
	}
	if !highlightInRange(a.StreamFinalizeDelaySec, 0, 10) {
		return FieldError{Field: "highlight.analysis.stream_finalize_delay_sec", Msg: "须为 0..10 秒"}
	}
	if a.VADNoiseFloorPercentile <= 0 || a.VADNoiseFloorPercentile >= 100 {
		return FieldError{Field: "highlight.analysis.vad_noise_floor_percentile", Msg: "须为 (0,100) 的百分位"}
	}
	if !highlightInRange(a.VADEnterOffsetDB, 0, 120) || a.VADExitOffsetDB < 0 || a.VADExitOffsetDB > a.VADEnterOffsetDB {
		return FieldError{Field: "highlight.analysis.vad_enter_offset_db", Msg: "进入偏移须为 0..120dB，退出偏移须为 0..进入偏移"}
	}
	if !highlightInRange(a.VADAbsoluteEnterDBFS, -120, 0) || a.VADAbsoluteExitDBFS < -120 || a.VADAbsoluteExitDBFS > a.VADAbsoluteEnterDBFS {
		return FieldError{Field: "highlight.analysis.vad_absolute_enter_dbfs", Msg: "绝对进入门限须为 -120..0dBFS，退出门限不得高于进入门限"}
	}
	if a.VADEnterFrames < 1 || a.VADEnterFrames > 1000 || a.VADExitFrames < 1 || a.VADExitFrames > 1000 {
		return FieldError{Field: "highlight.analysis.vad_enter_frames", Msg: "VAD 迟滞帧数须为 1..1000 的整数"}
	}
	if !highlightInRange(a.VADMinSpeechDurationSec, 0, 86400) || !highlightInRange(a.VADMergeSpeechGapSec, 0, 86400) || !highlightInRange(a.VADPauseThresholdSec, 0, 86400) {
		return FieldError{Field: "highlight.analysis.vad_min_speech_duration_sec", Msg: "VAD 时长参数须为 0..86400 秒"}
	}
	if a.PitchMinHz < 50 || a.PitchMinHz >= a.PitchMaxHz || a.PitchMaxHz > 500 {
		return FieldError{Field: "highlight.analysis.pitch_min_hz", Msg: "音高频率须满足 50<=min<max<=500"}
	}
	for _, item := range []struct {
		field string
		value float64
	}{
		{"highlight.analysis.pitch_min_rms", a.PitchMinRMS},
		{"highlight.analysis.pitch_min_confidence", a.PitchMinConfidence},
		{"highlight.analysis.pitch_max_zero_crossing_rate", a.PitchMaxZeroCrossingRate},
		{"highlight.analysis.overlap_min_confidence", a.OverlapMinConfidence},
	} {
		if item.value <= 0 || item.value > 1 {
			return FieldError{Field: item.field, Msg: "须为 (0,1] 的有限数"}
		}
	}
	if a.OverlapMinConsecutiveFrames < 1 || a.OverlapMinConsecutiveFrames > 100 {
		return FieldError{Field: "highlight.analysis.overlap_min_consecutive_frames", Msg: "须为 1..100 的整数"}
	}
	return nil
}
