package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"fengshen-slicer/engine/highlight/domain"
)

var ErrHighlightAmbiguousExecution = errors.New("HIGHLIGHT_AMBIGUOUS_EXECUTION")

// HighlightExportCfg 镜像开发版/管理版 highlight.export 子域：本机成片时长
// 上下限（整数秒）。它覆盖服务器下发策略的对应上下限，但绝不改写哈希锁定的
// 服务器 Export.Policy；冻结为快照 ExportOverride 后仅供运行时变长导出使用。
type HighlightExportCfg struct {
	Schema                int                          `json:"schema,omitempty"`
	ExportDurationSeconds domain.ExportDurationSeconds `json:"export_duration_seconds"`
}

func DefaultHighlightExport() HighlightExportCfg {
	return HighlightExportCfg{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 60, Default: 60}}
}

func (e HighlightExportCfg) Validate() error {
	if e.Schema != 0 && e.Schema != 1 {
		return FieldError{Field: "export.schema", Msg: "导出策略版本须为 1"}
	}
	d := e.ExportDurationSeconds
	if d.Min < 3 || d.Min > d.Default || d.Default > d.Max || d.Max > 900 {
		return FieldError{Field: "export.export_duration_seconds", Msg: "整数秒须满足 3 <= min <= default <= max <= 900"}
	}
	return nil
}

// HighlightConfig is the versioned public model configuration stored on this
// device. SecretRevision contains only an opaque local DPAPI revision, never a
// server secret identifier or plaintext credential.
type HighlightConfig struct {
	Version int64             `json:"version"`
	Local   HighlightLocalCfg `json:"local"`
	Media   HighlightMediaCfg `json:"media,omitzero"`
	HighlightAnalysisCfg
	SecretRevision     string              `json:"secret_revision,omitempty"`
	AnalysisChain      string              `json:"analysis_chain,omitempty"`
	AudioFeatureSchema string              `json:"audio_feature_schema,omitempty"`
	PromptVersion      string              `json:"prompt_version,omitempty"`
	ModelExecution     string              `json:"model_execution,omitempty"`
	ScoreRoute         string              `json:"score_route,omitempty"`
	Export             *HighlightExportCfg `json:"export,omitempty"`
}

func DefaultHighlightConfig() HighlightConfig {
	core := DefaultHighlightCore()
	return HighlightConfig{
		Local:                DefaultHighlightLocal(),
		Media:                DefaultHighlightMedia(),
		HighlightAnalysisCfg: DefaultHighlightStreamAnalysis(core.HighlightAnalysisCfg),
		AnalysisChain:        string(domain.AnalysisChainAudioTextStreamV1),
		AudioFeatureSchema:   domain.AudioFeatureSchemaV1,
		PromptVersion:        domain.AudioTextPromptV1,
		ModelExecution:       string(domain.ModelExecutionCenter),
		ScoreRoute:           string(domain.ScoreRouteCenter),
	}
}

// DefaultHighlightStreamAnalysis 在 legacy 候选分析默认值之上叠加流式与本地
// 音频分析默认值，逐项对齐 highlightapi.DefaultStreamPublicConfig。仅用于
// 构建新的 audio_text_stream_v1 配置；已保存的 audio_text_v1 / legacy 配置
// 不会被补写或迁移。
func DefaultHighlightStreamAnalysis(base HighlightAnalysisCfg) HighlightAnalysisCfg {
	base.Window.CandidateMinSec = 10
	base.Window.CandidateTargetSec = 12
	base.Window.CandidateMaxSec = 15
	base.Window.LongShotStepSec = 10
	base.Window.MinCandidateStartGapSec = 5
	base.Quality.MaxCandidatesPerEpisode = 0
	base.Stream.StreamWindowSec = 30
	base.Stream.StreamStepSec = 2
	base.Stream.StreamStableRounds = 2
	base.Stream.StreamTimestampToleranceSec = 0.20
	base.Stream.StreamFinalizeDelaySec = 2
	base.LocalAudio.VADNoiseFloorPercentile = 20
	base.LocalAudio.VADEnterOffsetDB = 10
	base.LocalAudio.VADExitOffsetDB = 6
	base.LocalAudio.VADAbsoluteEnterDBFS = -50
	base.LocalAudio.VADAbsoluteExitDBFS = -55
	base.LocalAudio.VADEnterFrames = 2
	base.LocalAudio.VADExitFrames = 3
	base.LocalAudio.VADMinSpeechDurationSec = 0.06
	base.LocalAudio.VADMergeSpeechGapSec = 0.20
	base.LocalAudio.VADPauseThresholdSec = 0.35
	base.LocalAudio.PitchMinHz = 70
	base.LocalAudio.PitchMaxHz = 350
	base.LocalAudio.PitchMinRMS = 0.003
	base.LocalAudio.PitchMinConfidence = 0.55
	base.LocalAudio.PitchMaxZeroCrossingRate = 0.30
	base.LocalAudio.OverlapMinConsecutiveFrames = 3
	base.LocalAudio.OverlapMinConfidence = 0.60
	return base
}

// Ref returns a canonical public version identity. The secret revision is
// deliberately excluded from the hash; the opaque revision is a separate
// identity field. Export 单独冻结进中心契约,不属于公开执行身份。
func (c HighlightConfig) Ref() HighlightConfigRef {
	canonical := c
	canonical.SecretRevision = ""
	canonical.Export = nil
	encoded, _ := json.Marshal(canonical)
	digest := sha256.Sum256(encoded)
	return HighlightConfigRef{
		Track: "traditional", Version: c.Version,
		SHA256: hex.EncodeToString(digest[:]), SecretRevision: c.SecretRevision,
	}
}

func (c HighlightConfig) Public() HighlightCfg {
	return HighlightCfg{Local: c.Local, Media: c.Media, HighlightAnalysisCfg: c.HighlightAnalysisCfg}
}

func (c HighlightConfig) Validate() error {
	// 执行身份是代码常量:模型推理一律经客户端模型中心,历史直连档不再可表达。
	if c.ModelExecution != string(domain.ModelExecutionCenter) || c.ScoreRoute != string(domain.ScoreRouteCenter) {
		return FieldError{Field: "model_execution", Msg: "模型推理只允许经客户端模型中心执行"}
	}
	if c.Version < 0 {
		return FieldError{Field: "version", Msg: "不能为负数"}
	}
	base := Config{Highlight: HighlightCfg{Local: c.Local, Media: c.Media, HighlightAnalysisCfg: c.HighlightAnalysisCfg}}
	if errs := base.validateHighlight(); len(errs) > 0 {
		return errs[0]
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
			if err := validateHighlightStreamAnalysis(c.HighlightAnalysisCfg); err != nil {
				return err
			}
		}
		if err := domain.ValidateExecutionRoute(domain.ModelExecution(c.ModelExecution), domain.ScoreRoute(c.ScoreRoute)); err != nil {
			return FieldError{Field: "model_execution", Msg: "模型推理只允许经客户端模型中心执行"}
		}
	default:
		return FieldError{Field: "analysis_chain", Msg: "未知分析链"}
	}
	return nil
}

func (s HighlightExecutionSnapshot) modelConfig() HighlightConfig {
	config := HighlightConfig{
		Local: s.Local, Media: s.Media, HighlightAnalysisCfg: s.Analysis,
		AnalysisChain: s.AnalysisChain, AudioFeatureSchema: s.AudioFeatureSchema,
		PromptVersion: s.PromptVersion, ModelExecution: s.ModelExecution, ScoreRoute: s.ScoreRoute,
	}
	config.Version = s.ConfigRef.Version
	config.SecretRevision = s.ConfigRef.SecretRevision
	return config
}

// ModelConfig exposes only the immutable public execution configuration used
// for fixed-revision secret resolution and scorer construction.
func (s HighlightExecutionSnapshot) ModelConfig() HighlightConfig { return s.modelConfig() }

func (s HighlightExecutionSnapshot) Validate() error {
	if s.ModelExecution != string(domain.ModelExecutionCenter) || s.ScoreRoute != string(domain.ScoreRouteCenter) {
		return fmt.Errorf("%w: 高光执行快照只允许中心身份", ErrHighlightAmbiguousExecution)
	}
	if err := s.ConfigRef.Validate(); err != nil {
		return err
	}
	if !domain.IsAudioTextAnalysis(domain.AnalysisChain(s.AnalysisChain)) || s.AudioFeatureSchema == "" || s.PromptVersion == "" {
		return fmt.Errorf("%w: 新执行快照缺少链或版本", ErrHighlightAmbiguousExecution)
	}
	config := s.modelConfig()
	if err := config.Validate(); err != nil {
		return err
	}
	if expected := config.Ref(); expected != s.ConfigRef {
		return fmt.Errorf("高光执行快照与固定公开配置哈希不匹配")
	}
	return nil
}
