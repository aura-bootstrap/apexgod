package highlight

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"regexp"
	"strings"

	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/highlight/domain"
)

const (
	ProviderLocal    = "local"
	ProviderVolcano  = "volcano"
	ProviderDeepSeek = "deepseek"

	// 两个云端 endpoint 只服务 legacyConfigDefaults 的历史档解码兼容(A6):
	// 保存入口经 convergeHighlightIdentity 恒收敛本地回环,新建/编辑不得落到云端。
	LocalBaseURL    = "http://127.0.0.1:11434/v1"
	VolcanoBaseURL  = "https://ark.cn-beijing.volces.com/api/v3"
	DeepSeekBaseURL = "https://api.deepseek.com/v1"
	DefaultTimeout  = 120
	ConfigTrack     = "traditional"
)

type LocalConfig struct {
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

// ScoringConfig is the public execution configuration. API keys intentionally
// have no field in this type and therefore cannot enter task snapshots.
type ScoringConfig struct {
	Provider      string `json:"provider"`
	BaseURL       string `json:"base_url"`
	Model         string `json:"model"`
	TimeoutSec    int    `json:"timeout_sec"`
	VisionEnabled bool   `json:"vision_enabled"`
}

// LocalVisionConfig 是历史独立本地视觉档：代码默认关闭,字段只为解码旧快照保留,
// 界面与 API 均不接受改写。SecretRevision 只是本机 DPAPI 凭据指针,不是配置值,
// 也绝不指向服务器秘密。
type LocalVisionConfig struct {
	Enabled        bool   `json:"enabled"`
	BaseURL        string `json:"base_url"`
	Model          string `json:"model"`
	TimeoutSec     int    `json:"timeout_sec"`
	SecretRevision string `json:"secret_revision"`
}

func DefaultLocalVisionConfig() LocalVisionConfig {
	return LocalVisionConfig{BaseURL: LocalBaseURL, TimeoutSec: DefaultTimeout}
}

func (c LocalVisionConfig) PublicSHA256() string {
	canonical := c
	canonical.SecretRevision = ""
	encoded, _ := json.Marshal(canonical)
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:])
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
	Version            int64             `json:"version"`
	Local              LocalConfig       `json:"local"`
	Analysis           AnalysisConfig    `json:"analysis"`
	Export             *ExportConfig     `json:"export,omitempty"`
	Scoring            ScoringConfig     `json:"scoring"`
	SecretRevision     string            `json:"secret_revision"`
	AnalysisChain      string            `json:"analysis_chain,omitempty"`
	AudioFeatureSchema string            `json:"audio_feature_schema,omitempty"`
	PromptVersion      string            `json:"prompt_version,omitempty"`
	ModelExecution     string            `json:"model_execution,omitempty"`
	ScoreRoute         string            `json:"score_route,omitempty"`
	LocalVision        LocalVisionConfig `json:"local_vision"`
	// Contract storage only; old execution entrypoints must fail closed.
	CenterExecution *FrozenCenterExecution `json:"center_execution,omitempty"`
}

var ErrCenterExecutionNotIntegrated = errors.New("highlight_center_execution_not_integrated")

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
	Scoring            ScoringConfig          `json:"scoring"`
	SecretRevision     string                 `json:"secret_revision"`
	AnalysisChain      string                 `json:"analysis_chain,omitempty"`
	AudioFeatureSchema string                 `json:"audio_feature_schema,omitempty"`
	PromptVersion      string                 `json:"prompt_version,omitempty"`
	ModelExecution     string                 `json:"model_execution,omitempty"`
	ScoreRoute         string                 `json:"score_route,omitempty"`
	LocalVision        LocalVisionConfig      `json:"local_vision"`
	CenterExecution    *FrozenCenterExecution `json:"center_execution,omitempty"`
}

// MarshalJSON 让音频文本链恒输出每集保底(0 是合法值,省略会被 decodeStored 补回
// 1)。旧视觉档沿用零值省略:保底为 0 时整字段缺席,非 0 时留在原位,历史档的
// canonical 字节与 Ref() 身份都不被改写。
func (c Config) MarshalJSON() ([]byte, error) {
	type plainConfig Config
	if domain.IsAudioTextAnalysis(domain.AnalysisChain(c.AnalysisChain)) || c.Analysis.MinHighlightsPerEpisode != 0 {
		return json.Marshal(plainConfig(c))
	}
	return json.Marshal(legacyConfigWire{
		Version: c.Version, Local: c.Local,
		Analysis:           legacyAnalysisWire{AnalysisConfig: c.Analysis},
		Export:             c.Export,
		Scoring:            c.Scoring,
		SecretRevision:     c.SecretRevision,
		AnalysisChain:      c.AnalysisChain,
		AudioFeatureSchema: c.AudioFeatureSchema,
		PromptVersion:      c.PromptVersion,
		ModelExecution:     c.ModelExecution,
		ScoreRoute:         c.ScoreRoute,
		LocalVision:        c.LocalVision,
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
		probe.Scoring.Model = "center-validation"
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
		Local: LocalConfig{
			SubtitleEnabled:    true,
			TranscriptCacheDir: "highlight-cache",
			WhisperThreads:     4,
			SceneThreshold:     0.3,
		},
		Analysis: StreamAnalysisDefaults(),
		Export:   &export,
		Scoring: ScoringConfig{
			Provider: ProviderLocal, BaseURL: LocalBaseURL,
			TimeoutSec: DefaultTimeout, VisionEnabled: false,
		},
		AnalysisChain:      string(domain.AnalysisChainAudioTextStreamV1),
		AudioFeatureSchema: domain.AudioFeatureSchemaV1,
		PromptVersion:      domain.AudioTextPromptV1,
		ModelExecution:     string(domain.ModelExecutionLocal),
		ScoreRoute:         string(domain.ScoreRouteLoopback),
		LocalVision:        DefaultLocalVisionConfig(),
	}
}

// legacyConfigDefaults 是历史视觉档的解码基线,不是可运行默认值(运行默认见
// DefaultConfig)。覆写集是解码兼容必需的最小集,分两类:旧档不存在的键(export/
// analysis_chain/audio_feature_schema/prompt_version/model_execution/score_route
// 与 analysis 内的流式/VAD/每集保底新字段)由基线补齐,退回 DefaultConfig 会让
// 历史档解码出不同的 Ref 哈希,破坏 A6 与 V2 wire 纯新增;scoring 旧档恒带,
// 覆写只为基线自身过 legacy 校验。
// 由 TestLegacyDefaultsAreMinimalDecodeCompatSet 逐项钉住,不得当作云残留清理。
func legacyConfigDefaults() Config {
	config := DefaultConfig()
	config.Analysis = LegacyAnalysisDefaults()
	// 新字段不属于旧视觉协议；零值配合 omitempty 保持其 JSON 与 Ref 哈希不变。
	config.Analysis.MinHighlightsPerEpisode = 0
	config.Export = nil
	config.AnalysisChain = ""
	config.AudioFeatureSchema = ""
	config.PromptVersion = ""
	config.ModelExecution = string(domain.ModelExecutionCloud)
	config.ScoreRoute = string(domain.ScoreRouteDirect)
	config.Scoring = ScoringConfig{
		Provider: ProviderVolcano, BaseURL: VolcanoBaseURL, Model: "doubao-vision-pro-32k",
		TimeoutSec: DefaultTimeout, VisionEnabled: true,
	}
	return config
}

// convergeHighlightIdentity 把音频文本档的执行身份收敛为渠道代码常量：本地回环
// 执行 + 内置流式链与 prompt。界面与 API 不再提供换路由/换链入口，保存时统一
// 改写；legacy 视觉档保持原样只读保留，仍被新任务校验拒绝，迫使旧配置走显式
// 修订。读取历史档时不调用本函数，云端身份不得被静默切换。
func convergeHighlightIdentity(c *Config) {
	chain := domain.AnalysisChain(c.AnalysisChain)
	if !domain.IsAudioTextAnalysis(chain) {
		return
	}
	if chain != domain.AnalysisChainAudioTextStreamV1 {
		// 批处理档翻流式时保留已调共享项,只补齐流式/本地音频指标。
		c.Analysis = streamAnalysisDefaults(c.Analysis)
	}
	c.AnalysisChain = string(domain.AnalysisChainAudioTextStreamV1)
	c.AudioFeatureSchema = domain.AudioFeatureSchemaV1
	c.PromptVersion = domain.AudioTextPromptV1
	c.ModelExecution = string(domain.ModelExecutionLocal)
	c.ScoreRoute = string(domain.ScoreRouteLoopback)
}

// highlightIdentity 是渠道内置执行身份：原生流式音频文本链 + 本地回环执行。
// 它由代码写死,既不接受请求改写,也不随服务器下发变化。
type highlightIdentity struct {
	AnalysisChain, AudioFeatureSchema, PromptVersion, ModelExecution, ScoreRoute string
}

func identityOf(c Config) highlightIdentity {
	return highlightIdentity{c.AnalysisChain, c.AudioFeatureSchema, c.PromptVersion, c.ModelExecution, c.ScoreRoute}
}

func builtinHighlightIdentity() highlightIdentity {
	return highlightIdentity{
		AnalysisChain:      string(domain.AnalysisChainAudioTextStreamV1),
		AudioFeatureSchema: domain.AudioFeatureSchemaV1,
		PromptVersion:      domain.AudioTextPromptV1,
		ModelExecution:     string(domain.ModelExecutionLocal),
		ScoreRoute:         string(domain.ScoreRouteLoopback),
	}
}

// HighlightIdentityRevisionAllowed 判定一次保存是否允许改写执行身份：身份不变
// 恒允许；否则只接受请求显式携带完整内置常量——这是历史云端/legacy/批处理档的
// 唯一出路,读取时永不静默迁移。
func HighlightIdentityRevisionAllowed(old, next Config) bool {
	return identityOf(old) == identityOf(next) || identityOf(next) == builtinHighlightIdentity()
}

// HighlightIdentityRevised 报告一次被允许的身份改写是否真的翻档。
func HighlightIdentityRevised(old, next Config) bool {
	return identityOf(old) != identityOf(next)
}

// resetHighlightExecutionForRevision 在历史档显式翻到内置常量时,把 scoring 端点
// 身份与视觉开关重置为渠道代码默认；本机凭据指针保留,不被翻档 orphan。本地批处理
// 翻流式同属本地音频文本档,保留既有本地评分端点。
func resetHighlightExecutionForRevision(old Config, target *Config) {
	if domain.IsAudioTextAnalysis(domain.AnalysisChain(old.AnalysisChain)) && old.ModelExecution == string(domain.ModelExecutionLocal) {
		return
	}
	revision := target.LocalVision.SecretRevision
	// 模型名是调参项而非云端端点/凭据：渠道默认不带模型,清空会让翻档后的本地档
	// 过不了 scoring.model 校验,故保留请求显式携带的模型名。
	model := target.Scoring.Model
	target.Scoring = DefaultConfig().Scoring
	target.Scoring.Model = model
	target.LocalVision = DefaultLocalVisionConfig()
	target.LocalVision.SecretRevision = revision
}

// Ref 返回 canonical 公开版本身份。本机路径（含流式专用的
// whisper_stream_cli_path）与秘密修订被有意排除在哈希之外；其余公开执行设
// 定仍被覆盖，opaque revision 是独立的身份字段。
func (c Config) Ref() ConfigRef {
	copy := c
	revision := copy.SecretRevision
	copy.SecretRevision = ""
	copy.LocalVision.SecretRevision = ""
	copy.Local.TranscriptCacheDir = ""
	copy.Local.WhisperCLIPath = ""
	copy.Local.WhisperStreamCLIPath = ""
	copy.Local.WhisperModelPath = ""
	copy.Local.VADModelPath = ""
	encoded, _ := json.Marshal(copy)
	digest := sha256.Sum256(encoded)
	return ConfigRef{Track: ConfigTrack, Version: c.Version, SHA256: hex.EncodeToString(digest[:]), SecretRevision: revision}
}

var (
	configSHA256Pattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	configRevisionPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	configModelPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,255}$`)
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
		return ErrCenterExecutionNotIntegrated
	}
	if c.ModelExecution == string(domain.ModelExecutionCenter) || c.ScoreRoute == string(domain.ScoreRouteCenter) {
		return ErrCenterExecutionNotIntegrated
	}
	if c.Version < 0 {
		return fieldError("version", "不能为负数")
	}
	cliPath := strings.TrimSpace(c.Local.WhisperCLIPath)
	streamCLIPath := strings.TrimSpace(c.Local.WhisperStreamCLIPath)
	modelPath := strings.TrimSpace(c.Local.WhisperModelPath)
	if cliPath != "" && modelPath == "" {
		return fieldError("local.whisper_cli_path", "Whisper CLI 与模型路径须同时填写")
	}
	if streamCLIPath != "" && modelPath == "" {
		return fieldError("local.whisper_stream_cli_path", "流式 Whisper CLI 需要同时填写 whisper_model_path")
	}
	if modelPath != "" && cliPath == "" && streamCLIPath == "" {
		return fieldError("local.whisper_model_path", "Whisper 模型路径须搭配批处理或流式 Whisper CLI")
	}
	if strings.TrimSpace(c.Local.VADModelPath) != "" && cliPath == "" && streamCLIPath == "" {
		return fieldError("local.vad_model_path", "配置 VAD 前须同时填写 Whisper CLI 与模型路径")
	}
	if c.Local.WhisperThreads < 0 || c.Local.WhisperThreads > 64 {
		return fieldError("local.whisper_threads", "须为 0..64 的整数(0=自动)")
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
	if err := c.Scoring.Validate(); err != nil {
		return err
	}
	if err := c.LocalVision.Validate(); err != nil {
		return err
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
		if err := domain.ValidateExecutionRoute(domain.ExecutionClientDevelopment, domain.ModelExecution(c.ModelExecution), domain.ScoreRoute(c.ScoreRoute)); err != nil {
			return fieldError("model_execution", "开发版仅允许 local/loopback 或 cloud/direct")
		}
		if c.Scoring.VisionEnabled {
			return fieldError("scoring.vision_enabled", "音频文本任务禁止沿用视觉输入")
		}
		if c.ModelExecution == string(domain.ModelExecutionLocal) && c.Scoring.Provider != ProviderLocal {
			return fieldError("scoring.provider", "本地执行必须使用 local Provider")
		}
		if c.ModelExecution == string(domain.ModelExecutionCloud) && c.Scoring.Provider == ProviderLocal {
			return fieldError("scoring.provider", "云端执行不能使用 local Provider")
		}
		if c.ModelExecution == string(domain.ModelExecutionCloud) && (c.LocalVision.Enabled || c.LocalVision.SecretRevision != "") {
			return fieldError("local_vision", "云端执行快照不能携带本地视觉配置或秘密修订")
		}
	case "", domain.AnalysisChainLegacyContactSheetV1:
		if c.LocalVision.Enabled || c.LocalVision.SecretRevision != "" {
			return fieldError("local_vision", "legacy 配置不能携带本地视觉身份")
		}
		if c.AudioFeatureSchema != "" || c.PromptVersion != "" || c.Scoring.Provider == ProviderLocal {
			return fieldError("analysis_chain", "legacy 配置不能携带音频文本或本地模型字段")
		}
		if c.ModelExecution != "" && c.ModelExecution != string(domain.ModelExecutionCloud) || c.ScoreRoute != "" && c.ScoreRoute != string(domain.ScoreRouteDirect) {
			return fieldError("model_execution", "legacy 配置只能保留云端直连身份")
		}
	default:
		return fieldError("analysis_chain", "未知分析链")
	}
	return nil
}

func (c ScoringConfig) Validate() error {
	provider := strings.ToLower(strings.TrimSpace(c.Provider))
	if provider != ProviderLocal && provider != ProviderVolcano && provider != ProviderDeepSeek {
		return fieldError("scoring.provider", "须为 local、volcano 或 deepseek")
	}
	if !configModelPattern.MatchString(c.Model) {
		return fieldError("scoring.model", "模型或火山 endpoint ID 须为 1..256 位合法标识")
	}
	if c.TimeoutSec < 1 || c.TimeoutSec > 600 {
		return fieldError("scoring.timeout_sec", "须为 1..600 秒")
	}
	parsed, err := url.Parse(strings.TrimSpace(c.BaseURL))
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return fieldError("scoring.base_url", "须为不含凭据、query 或 fragment 的绝对 HTTP(S) URL")
	}
	host := parsed.Hostname()
	loopback := strings.EqualFold(host, "localhost")
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		loopback = true
	}
	if provider == ProviderLocal && !loopback {
		return fieldError("scoring.base_url", "本地模型仅允许回环地址")
	}
	if provider != ProviderLocal && parsed.Scheme == "http" && !loopback {
		return fieldError("scoring.base_url", "开发版仅允许 loopback HTTP，其他地址须使用 HTTPS")
	}
	if provider == ProviderLocal && c.VisionEnabled {
		return fieldError("scoring.vision_enabled", "本地视觉补充必须使用独立配置")
	}
	if provider == ProviderDeepSeek && c.VisionEnabled {
		return fieldError("scoring.vision_enabled", "DeepSeek 纯文本模型不支持视觉输入，请关闭视觉开关")
	}
	return nil
}

func (c LocalVisionConfig) Validate() error {
	if !c.Enabled && c == (LocalVisionConfig{}) {
		return nil
	}
	if c.SecretRevision != "" && !configRevisionPattern.MatchString(c.SecretRevision) {
		return fieldError("local_vision.secret_revision", "本机视觉秘密修订非法")
	}
	parsed, err := url.Parse(strings.TrimSpace(c.BaseURL))
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return fieldError("local_vision.base_url", "须为不含凭据、query 或 fragment 的绝对 HTTP(S) URL")
	}
	host := parsed.Hostname()
	loopback := strings.EqualFold(host, "localhost")
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		loopback = true
	}
	if !loopback {
		return fieldError("local_vision.base_url", "本地视觉模型仅允许回环地址")
	}
	if (c.Enabled || c.Model != "") && !configModelPattern.MatchString(c.Model) {
		return fieldError("local_vision.model", "视觉模型名须为 1..256 位合法标识")
	}
	if c.TimeoutSec < 1 || c.TimeoutSec > 600 {
		return fieldError("local_vision.timeout_sec", "须为 1..600 秒")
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
	return fmt.Sprintf("{Version:%d Provider:%s Model:%s SecretRevision:%s}", c.Version, c.Scoring.Provider, c.Scoring.Model, c.SecretRevision)
}
