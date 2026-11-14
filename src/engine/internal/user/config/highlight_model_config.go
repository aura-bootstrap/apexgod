package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"fengshen-slicer/engine/highlight/domain"
)

const (
	HighlightProviderLocal    = "local"
	HighlightProviderVolcano  = "volcano"
	HighlightProviderDeepSeek = "deepseek"
	HighlightLocalBaseURL     = "http://127.0.0.1:11434/v1"
)

var ErrHighlightAmbiguousExecution = errors.New("HIGHLIGHT_AMBIGUOUS_EXECUTION")

var ErrHighlightCenterExecutionNotIntegrated = errors.New("highlight_center_execution_not_integrated")

// HighlightLocalVisionCfg 是历史独立本地视觉档：代码默认关闭,字段只为解码旧
// 快照保留,界面与 API 均不接受改写。SecretRevision 只是本机 DPAPI 凭据指针,
// 不是配置值,也绝不指向服务器秘密。
type HighlightLocalVisionCfg struct {
	Enabled        bool   `json:"enabled"`
	BaseURL        string `json:"base_url"`
	Model          string `json:"model"`
	TimeoutSec     int    `json:"timeout_sec"`
	SecretRevision string `json:"secret_revision"`
}

func DefaultHighlightLocalVision() HighlightLocalVisionCfg {
	return HighlightLocalVisionCfg{BaseURL: HighlightLocalBaseURL, TimeoutSec: 120}
}

// HighlightExportCfg 镜像开发版/管理版 highlight.export 子域：本机成片时长
// 上下限（整数秒）。它覆盖服务器下发策略的对应上下限，但绝不改写哈希锁定的
// 服务器 Export.Policy；冻结为快照 ExportOverride 后仅供运行时变长导出使用。
type HighlightExportCfg struct {
	ExportDurationSeconds domain.ExportDurationSeconds `json:"export_duration_seconds"`
}

func DefaultHighlightExport() HighlightExportCfg {
	return HighlightExportCfg{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 60, Default: 60}}
}

func (e HighlightExportCfg) Validate() error {
	d := e.ExportDurationSeconds
	if d.Min < 3 || d.Min > d.Default || d.Default > d.Max || d.Max > 60 {
		return FieldError{Field: "export.export_duration_seconds", Msg: "整数秒须满足 3 <= min <= default <= max <= 60"}
	}
	return nil
}

func (c HighlightLocalVisionCfg) PublicSHA256() string {
	canonical := c
	canonical.SecretRevision = ""
	encoded, _ := json.Marshal(canonical)
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:])
}

// HighlightConfig is the versioned public model configuration stored on this
// device. SecretRevision contains only an opaque local DPAPI revision, never a
// server secret identifier or plaintext credential.
type HighlightConfig struct {
	Version            int64                   `json:"version"`
	Local              HighlightLocalCfg       `json:"local"`
	Analysis           HighlightAnalysisCfg    `json:"analysis"`
	Scoring            HighlightScoringCfg     `json:"scoring"`
	SecretRevision     string                  `json:"secret_revision,omitempty"`
	AnalysisChain      string                  `json:"analysis_chain,omitempty"`
	AudioFeatureSchema string                  `json:"audio_feature_schema,omitempty"`
	PromptVersion      string                  `json:"prompt_version,omitempty"`
	ModelExecution     string                  `json:"model_execution,omitempty"`
	ScoreRoute         string                  `json:"score_route,omitempty"`
	LocalVision        HighlightLocalVisionCfg `json:"local_vision"`
	Export             *HighlightExportCfg     `json:"export,omitempty"`
}

func DefaultHighlightConfig() HighlightConfig {
	core := DefaultHighlightCore()
	return HighlightConfig{
		Local:    DefaultHighlightLocal(),
		Analysis: DefaultHighlightStreamAnalysis(core.Analysis),
		Scoring: HighlightScoringCfg{
			Provider: HighlightProviderLocal, BaseURL: HighlightLocalBaseURL,
			TimeoutSec: 120, VisionEnabled: false,
		},
		AnalysisChain:      string(domain.AnalysisChainAudioTextStreamV1),
		AudioFeatureSchema: domain.AudioFeatureSchemaV1,
		PromptVersion:      domain.AudioTextPromptV1,
		ModelExecution:     string(domain.ModelExecutionLocal),
		ScoreRoute:         string(domain.ScoreRouteLoopback),
		LocalVision:        DefaultHighlightLocalVision(),
	}
}

// DefaultHighlightStreamAnalysis 在 legacy 候选分析默认值之上叠加流式与本地
// 音频分析默认值，逐项对齐 highlightapi.DefaultStreamPublicConfig。仅用于
// 构建新的 audio_text_stream_v1 配置；已保存的 audio_text_v1 / legacy 配置
// 不会被补写或迁移。
func DefaultHighlightStreamAnalysis(base HighlightAnalysisCfg) HighlightAnalysisCfg {
	base.CandidateMinSec = 10
	base.CandidateTargetSec = 12
	base.CandidateMaxSec = 15
	base.LongShotStepSec = 10
	base.MinCandidateStartGapSec = 5
	base.MaxCandidatesPerEpisode = 0
	base.StreamWindowSec = 30
	base.StreamStepSec = 2
	base.StreamStableRounds = 2
	base.StreamTimestampToleranceSec = 0.20
	base.StreamFinalizeDelaySec = 2
	base.VADNoiseFloorPercentile = 20
	base.VADEnterOffsetDB = 10
	base.VADExitOffsetDB = 6
	base.VADAbsoluteEnterDBFS = -50
	base.VADAbsoluteExitDBFS = -55
	base.VADEnterFrames = 2
	base.VADExitFrames = 3
	base.VADMinSpeechDurationSec = 0.06
	base.VADMergeSpeechGapSec = 0.20
	base.VADPauseThresholdSec = 0.35
	base.PitchMinHz = 70
	base.PitchMaxHz = 350
	base.PitchMinRMS = 0.003
	base.PitchMinConfidence = 0.55
	base.PitchMaxZeroCrossingRate = 0.30
	base.OverlapMinConsecutiveFrames = 3
	base.OverlapMinConfidence = 0.60
	return base
}

// Existing files are decoded over legacy cloud defaults. This preserves an
// explicit cloud choice without treating an old visual config as valid for a
// new audio-text task. The analysis defaults stay legacy-only (stream fields
// zero) so an existing audio_text_v1 file never inherits stream defaults and
// its stored public Ref() hash remains verifiable after an upgrade.
func legacyHighlightConfigDefaults() HighlightConfig {
	config := DefaultHighlightConfig()
	core := DefaultHighlightCore()
	config.Analysis = core.Analysis
	// 新字段不属于旧视觉协议；零值配合 omitempty 保持其 JSON 与 Ref 哈希不变。
	config.Analysis.MinHighlightsPerEpisode = 0
	config.Export = nil
	config.AnalysisChain = ""
	config.AudioFeatureSchema = ""
	config.PromptVersion = ""
	config.ModelExecution = string(domain.ModelExecutionCloud)
	config.ScoreRoute = string(domain.ScoreRouteHighlightAPI)
	config.Scoring = core.Scoring
	return config
}

// convergeHighlightIdentity 把音频文本档的执行身份收敛为渠道代码常量：本地回环
// 执行 + 内置流式链与 prompt。界面与 API 不再提供换路由/换链入口，保存时统一
// 改写；legacy 视觉档保持原样只读保留，仍被新任务校验拒绝，迫使旧配置走显式
// 修订。读取历史档时不调用本函数，云端身份不得被静默切换。
func convergeHighlightIdentity(c *HighlightConfig) {
	chain := domain.AnalysisChain(c.AnalysisChain)
	if !domain.IsAudioTextAnalysis(chain) {
		return
	}
	if chain != domain.AnalysisChainAudioTextStreamV1 {
		// 批处理档翻流式时保留已调共享项,只补齐流式/本地音频指标。
		c.Analysis = DefaultHighlightStreamAnalysis(c.Analysis)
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

func identityOf(c HighlightConfig) highlightIdentity {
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
func HighlightIdentityRevisionAllowed(old, next HighlightConfig) bool {
	return identityOf(old) == identityOf(next) || identityOf(next) == builtinHighlightIdentity()
}

// HighlightIdentityRevised 报告一次被允许的身份改写是否真的翻档。
func HighlightIdentityRevised(old, next HighlightConfig) bool {
	return identityOf(old) != identityOf(next)
}

// resetHighlightExecutionForRevision 在历史档显式翻到内置常量时,把 scoring 端点
// 身份与视觉开关重置为渠道代码默认；本机凭据指针保留,不被翻档 orphan。本地批处理
// 翻流式同属本地音频文本档,保留既有本地评分端点。
func resetHighlightExecutionForRevision(old HighlightConfig, target *HighlightConfig) {
	if domain.IsAudioTextAnalysis(domain.AnalysisChain(old.AnalysisChain)) && old.ModelExecution == string(domain.ModelExecutionLocal) {
		return
	}
	revision := target.LocalVision.SecretRevision
	// 模型名是调参项而非云端端点/凭据：渠道默认不带模型,清空会让翻档后的本地档
	// 过不了 scoring.model 校验,故保留请求显式携带的模型名。
	model := target.Scoring.Model
	target.Scoring = DefaultHighlightConfig().Scoring
	target.Scoring.Model = model
	target.LocalVision = DefaultHighlightLocalVision()
	target.LocalVision.SecretRevision = revision
}

// Ref returns a canonical public version identity. Machine-local paths
// (including the stream-only whisper_stream_cli_path) and the secret revision
// are deliberately excluded from the hash; non-path execution settings remain
// covered and the opaque revision is a separate identity field.
func (c HighlightConfig) Ref() HighlightConfigRef {
	canonical := c
	canonical.SecretRevision = ""
	canonical.LocalVision.SecretRevision = ""
	canonical.Local.TranscriptCacheDir = ""
	canonical.Local.WhisperCLIPath = ""
	canonical.Local.WhisperStreamCLIPath = ""
	canonical.Local.WhisperModelPath = ""
	canonical.Local.VADModelPath = ""
	// Export 是中心任务本地覆盖，单独冻结进 FrozenCenterExecution.ExportOverride，
	// 不属于旧 audio_text 公开执行身份；排除后旧快照 Ref 哈希与线协议保持不变。
	canonical.Export = nil
	encoded, _ := json.Marshal(canonical)
	digest := sha256.Sum256(encoded)
	return HighlightConfigRef{
		Track: "traditional", Version: c.Version,
		SHA256: hex.EncodeToString(digest[:]), SecretRevision: c.SecretRevision,
	}
}

func (c HighlightConfig) Public() HighlightCfg {
	return HighlightCfg{Local: c.Local, Analysis: c.Analysis, Scoring: c.Scoring}
}

func (c HighlightConfig) Validate() error {
	// Center is a separate schema2 contract, never an old URL/provider config.
	if c.ModelExecution == string(domain.ModelExecutionCenter) || c.ScoreRoute == string(domain.ScoreRouteCenter) {
		return ErrHighlightCenterExecutionNotIntegrated
	}
	if c.Version < 0 {
		return FieldError{Field: "version", Msg: "不能为负数"}
	}
	if pathErrs := validateHighlightLocalPaths(c.Local, "local."); len(pathErrs) > 0 {
		return pathErrs[0]
	}
	base := Config{Highlight: HighlightCfg{Local: c.Local, Analysis: c.Analysis}}
	if !domain.IsAudioTextAnalysis(domain.AnalysisChain(c.AnalysisChain)) {
		// 旧视觉配置没有该字段；仅用音频文本默认值复用其余公共校验。
		base.Highlight.Analysis.MinHighlightsPerEpisode = 1
	}
	if errs := base.validateHighlight(); len(errs) > 0 {
		return errs[0]
	}
	if err := validateHighlightModelScoring(c.Scoring); err != nil {
		return err
	}
	if err := c.LocalVision.Validate(); err != nil {
		return err
	}
	if c.Export != nil {
		if err := c.Export.Validate(); err != nil {
			return err
		}
	}
	if c.SecretRevision != "" && !highlightRevisionPattern.MatchString(c.SecretRevision) {
		return FieldError{Field: "secret_revision", Msg: "本机秘密修订非法"}
	}

	switch domain.AnalysisChain(c.AnalysisChain) {
	case domain.AnalysisChainAudioTextV1, domain.AnalysisChainAudioTextStreamV1:
		if err := domain.ValidateAnalysisVersions(domain.AnalysisChain(c.AnalysisChain), c.AudioFeatureSchema, c.PromptVersion); err != nil {
			return FieldError{Field: "analysis_chain", Msg: "音频文本链、特征 schema 或提示词版本无效"}
		}
		if domain.AnalysisChain(c.AnalysisChain) == domain.AnalysisChainAudioTextStreamV1 {
			if err := validateHighlightStreamAnalysis(c.Analysis); err != nil {
				return err
			}
		}
		if err := domain.ValidateExecutionRoute(domain.ExecutionClientUser, domain.ModelExecution(c.ModelExecution), domain.ScoreRoute(c.ScoreRoute)); err != nil {
			return FieldError{Field: "model_execution", Msg: "用户版仅允许 local/loopback 或 cloud/highlight_api"}
		}
		if c.Scoring.VisionEnabled {
			return FieldError{Field: "scoring.vision_enabled", Msg: "音频文本任务禁止沿用视觉输入"}
		}
		if c.ModelExecution == string(domain.ModelExecutionLocal) && c.Scoring.Provider != HighlightProviderLocal {
			return FieldError{Field: "scoring.provider", Msg: "本地执行必须使用 local Provider"}
		}
		if c.ModelExecution == string(domain.ModelExecutionCloud) {
			if c.Scoring.Provider == HighlightProviderLocal {
				return FieldError{Field: "scoring.provider", Msg: "云端执行不能使用 local Provider"}
			}
			if c.LocalVision.Enabled || c.LocalVision.SecretRevision != "" {
				return FieldError{Field: "local_vision", Msg: "云端执行快照不能携带本地视觉配置或秘密修订"}
			}
			if c.SecretRevision != "" {
				return FieldError{Field: "secret_revision", Msg: "云端配置不得保存本机秘密修订"}
			}
		}
	case "", domain.AnalysisChainLegacyContactSheetV1:
		if c.LocalVision.Enabled || c.LocalVision.SecretRevision != "" {
			return FieldError{Field: "local_vision", Msg: "legacy 配置不能携带本地视觉身份"}
		}
		if c.AudioFeatureSchema != "" || c.PromptVersion != "" || c.Scoring.Provider == HighlightProviderLocal {
			return FieldError{Field: "analysis_chain", Msg: "legacy 配置不能携带音频文本或本地模型字段"}
		}
		if c.ModelExecution != "" && c.ModelExecution != string(domain.ModelExecutionCloud) || c.ScoreRoute != "" && c.ScoreRoute != string(domain.ScoreRouteHighlightAPI) {
			return FieldError{Field: "model_execution", Msg: "legacy 配置只能保留云端 Highlight API 身份"}
		}
		if c.SecretRevision != "" {
			return FieldError{Field: "secret_revision", Msg: "云端配置不得保存本机秘密修订"}
		}
	default:
		return FieldError{Field: "analysis_chain", Msg: "未知分析链"}
	}
	return nil
}

func validateHighlightModelScoring(s HighlightScoringCfg) error {
	provider := strings.ToLower(strings.TrimSpace(s.Provider))
	if provider != HighlightProviderLocal && provider != HighlightProviderVolcano && provider != HighlightProviderDeepSeek {
		return FieldError{Field: "highlight.scoring.provider", Msg: "须为 local、volcano 或 deepseek"}
	}
	if !highlightModelPattern.MatchString(s.Model) {
		return FieldError{Field: "highlight.scoring.model", Msg: "模型名须为 1..256 位合法标识"}
	}
	if s.TimeoutSec < 1 || s.TimeoutSec > 600 {
		return FieldError{Field: "highlight.scoring.timeout_sec", Msg: "须为 1..600 的整数"}
	}
	parsed, err := url.Parse(strings.TrimSpace(s.BaseURL))
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return FieldError{Field: "highlight.scoring.base_url", Msg: "须为不含凭据、query 或 fragment 的绝对 HTTP(S) URL"}
	}
	host := parsed.Hostname()
	loopback := strings.EqualFold(host, "localhost")
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		loopback = true
	}
	if provider == HighlightProviderLocal {
		if !loopback {
			return FieldError{Field: "highlight.scoring.base_url", Msg: "本地模型仅允许回环地址"}
		}
		if s.VisionEnabled {
			return FieldError{Field: "highlight.scoring.vision_enabled", Msg: "本地视觉补充必须使用独立配置"}
		}
		return nil
	}
	if parsed.Scheme == "http" && !loopback {
		return FieldError{Field: "highlight.scoring.base_url", Msg: "非回环云端地址须使用 HTTPS"}
	}
	if provider == HighlightProviderDeepSeek && s.VisionEnabled {
		return FieldError{Field: "highlight.scoring.vision_enabled", Msg: "DeepSeek 文本模型不能启用视觉输入"}
	}
	return nil
}

func (c HighlightLocalVisionCfg) Validate() error {
	if !c.Enabled && c == (HighlightLocalVisionCfg{}) {
		return nil
	}
	if c.SecretRevision != "" && !highlightRevisionPattern.MatchString(c.SecretRevision) {
		return FieldError{Field: "local_vision.secret_revision", Msg: "本机视觉秘密修订非法"}
	}
	parsed, err := url.Parse(strings.TrimSpace(c.BaseURL))
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return FieldError{Field: "local_vision.base_url", Msg: "须为不含凭据、query 或 fragment 的绝对 HTTP(S) URL"}
	}
	host := parsed.Hostname()
	loopback := strings.EqualFold(host, "localhost")
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		loopback = true
	}
	if !loopback {
		return FieldError{Field: "local_vision.base_url", Msg: "本地视觉模型仅允许回环地址"}
	}
	if (c.Enabled || c.Model != "") && !highlightModelPattern.MatchString(c.Model) {
		return FieldError{Field: "local_vision.model", Msg: "视觉模型名须为 1..256 位合法标识"}
	}
	if c.TimeoutSec < 1 || c.TimeoutSec > 600 {
		return FieldError{Field: "local_vision.timeout_sec", Msg: "须为 1..600 秒"}
	}
	return nil
}

func (s HighlightExecutionSnapshot) modelConfig() HighlightConfig {
	config := HighlightConfig{
		Local: s.Local, Analysis: s.Analysis, Scoring: s.Scoring,
		AnalysisChain: s.AnalysisChain, AudioFeatureSchema: s.AudioFeatureSchema,
		PromptVersion: s.PromptVersion, ModelExecution: s.ModelExecution, ScoreRoute: s.ScoreRoute,
		LocalVision: s.LocalVision,
	}
	if s.ModelExecution == string(domain.ModelExecutionLocal) {
		config.Version = s.LocalConfigVersion
		config.SecretRevision = s.ConfigRef.SecretRevision
	} else {
		config.Version = s.ConfigRef.Version
	}
	return config
}

// ModelConfig exposes only the immutable public execution configuration used
// for fixed-revision secret resolution and scorer construction.
func (s HighlightExecutionSnapshot) ModelConfig() HighlightConfig { return s.modelConfig() }

func (s HighlightExecutionSnapshot) hasAudioTextIdentity() bool {
	return s.AnalysisChain != "" || s.AudioFeatureSchema != "" || s.PromptVersion != "" || s.ModelExecution != "" || s.ScoreRoute != "" || s.LocalConfigVersion != 0 || s.LocalConfigSHA256 != "" || s.LocalVision != (HighlightLocalVisionCfg{})
}

func IsLegacyHighlightExecution(s HighlightExecutionSnapshot) bool { return !s.hasAudioTextIdentity() }

func (s HighlightExecutionSnapshot) Validate() error {
	if s.ModelExecution == string(domain.ModelExecutionCenter) || s.ScoreRoute == string(domain.ScoreRouteCenter) {
		return ErrHighlightCenterExecutionNotIntegrated
	}
	if err := s.ConfigRef.Validate(); err != nil {
		return err
	}
	if IsLegacyHighlightExecution(s) {
		if s.ConfigRef.SecretRevision == "" {
			return fmt.Errorf("legacy 高光执行引用缺少服务器秘密修订")
		}
		cfg := Config{Highlight: HighlightCfg{Local: s.Local, Analysis: s.Analysis, Scoring: s.Scoring}}
		// 历史旧视觉快照没有每集保底字段，缺省值不参与其线协议。
		cfg.Highlight.Analysis.MinHighlightsPerEpisode = 1
		if errs := cfg.validateHighlight(); len(errs) > 0 {
			return fmt.Errorf("legacy 高光执行快照校验失败: %v", errs)
		}
		return nil
	}
	if !domain.IsAudioTextAnalysis(domain.AnalysisChain(s.AnalysisChain)) || s.AudioFeatureSchema == "" || s.PromptVersion == "" || s.ModelExecution == "" || s.ScoreRoute == "" {
		return fmt.Errorf("%w: 新执行快照缺少链、版本、执行位置或路由", ErrHighlightAmbiguousExecution)
	}
	config := s.modelConfig()
	if err := config.Validate(); err != nil {
		return err
	}
	switch domain.ModelExecution(s.ModelExecution) {
	case domain.ModelExecutionLocal:
		if s.LocalConfigVersion < 1 || s.ConfigRef.Version != s.LocalConfigVersion || s.ConfigRef.SHA256 != s.LocalConfigSHA256 {
			return fmt.Errorf("%w: 本地公开配置版本或哈希不完整", ErrHighlightAmbiguousExecution)
		}
		if expected := config.Ref(); expected != s.ConfigRef {
			return fmt.Errorf("本地高光执行快照与固定公开配置哈希不匹配")
		}
	case domain.ModelExecutionCloud:
		if s.LocalConfigVersion != 0 || s.LocalConfigSHA256 != "" || s.ConfigRef.SecretRevision == "" {
			return fmt.Errorf("云端 Highlight API 执行引用无效")
		}
	default:
		return ErrHighlightAmbiguousExecution
	}
	return nil
}
