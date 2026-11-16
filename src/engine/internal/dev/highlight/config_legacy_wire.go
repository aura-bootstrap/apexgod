package highlight

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"fengshen-slicer/engine/highlight/domain"
)

// 本文件是历史高光档案的只读解码线型。scoring / local_vision / whisper 路径子域
// 已从可运行配置整域删除,但旧档案仍须逐字解码出同一 Ref 哈希,故这些字段只存在
// 于此,绝不进入 Config、形状表或任何新建/保存路径。字段顺序与 JSON 标签逐字镜像
// 删除前的 Config,canonical 字节不得漂移。
// 由 TestLegacyDefaultsAreMinimalDecodeCompatSet 逐项钉住,不得当作云残留清理。

type legacyLocalWire struct {
	SubtitleEnabled      bool    `json:"subtitle_enabled"`
	TranscriptCacheDir   string  `json:"transcript_cache_dir"`
	WhisperCLIPath       string  `json:"whisper_cli_path"`
	WhisperStreamCLIPath string  `json:"whisper_stream_cli_path,omitempty"`
	WhisperModelPath     string  `json:"whisper_model_path"`
	VADModelPath         string  `json:"vad_model_path"`
	WhisperThreads       int     `json:"whisper_threads"`
	SceneThreshold       float64 `json:"scene_threshold"`
}

type legacyScoringWire struct {
	Provider      string `json:"provider"`
	BaseURL       string `json:"base_url"`
	Model         string `json:"model"`
	TimeoutSec    int    `json:"timeout_sec"`
	VisionEnabled bool   `json:"vision_enabled"`
}

type legacyLocalVisionWire struct {
	Enabled        bool   `json:"enabled"`
	BaseURL        string `json:"base_url"`
	Model          string `json:"model"`
	TimeoutSec     int    `json:"timeout_sec"`
	SecretRevision string `json:"secret_revision"`
}

type legacyArchiveWire struct {
	Version            int64                  `json:"version"`
	Local              legacyLocalWire        `json:"local"`
	Analysis           AnalysisConfig         `json:"analysis"`
	Export             *ExportConfig          `json:"export,omitempty"`
	Scoring            legacyScoringWire      `json:"scoring"`
	SecretRevision     string                 `json:"secret_revision"`
	AnalysisChain      string                 `json:"analysis_chain,omitempty"`
	AudioFeatureSchema string                 `json:"audio_feature_schema,omitempty"`
	PromptVersion      string                 `json:"prompt_version,omitempty"`
	ModelExecution     string                 `json:"model_execution,omitempty"`
	ScoreRoute         string                 `json:"score_route,omitempty"`
	LocalVision        legacyLocalVisionWire  `json:"local_vision"`
	CenterExecution    *FrozenCenterExecution `json:"center_execution,omitempty"`
}

// legacyArchiveOmitWire 与删除前 legacyConfigWire 同款:只把 analysis 换成省略
// 每集保底的线型,其余字段顺序逐字不变。
type legacyArchiveOmitWire struct {
	Version            int64                  `json:"version"`
	Local              legacyLocalWire        `json:"local"`
	Analysis           legacyAnalysisWire     `json:"analysis"`
	Export             *ExportConfig          `json:"export,omitempty"`
	Scoring            legacyScoringWire      `json:"scoring"`
	SecretRevision     string                 `json:"secret_revision"`
	AnalysisChain      string                 `json:"analysis_chain,omitempty"`
	AudioFeatureSchema string                 `json:"audio_feature_schema,omitempty"`
	PromptVersion      string                 `json:"prompt_version,omitempty"`
	ModelExecution     string                 `json:"model_execution,omitempty"`
	ScoreRoute         string                 `json:"score_route,omitempty"`
	LocalVision        legacyLocalVisionWire  `json:"local_vision"`
	CenterExecution    *FrozenCenterExecution `json:"center_execution,omitempty"`
}

// MarshalJSON 逐字镜像删除前 Config.MarshalJSON 的分支:音频文本链或保底非 0
// 走原始字段序;旧视觉档 + 保底 0 时整字段缺席。canonical 字节由此不漂移。
func (w legacyArchiveWire) MarshalJSON() ([]byte, error) {
	if domain.IsAudioTextAnalysis(domain.AnalysisChain(w.AnalysisChain)) || w.Analysis.MinHighlightsPerEpisode != 0 {
		type plainArchive legacyArchiveWire
		return json.Marshal(plainArchive(w))
	}
	return json.Marshal(legacyArchiveOmitWire{
		Version: w.Version, Local: w.Local,
		Analysis:           legacyAnalysisWire{AnalysisConfig: w.Analysis},
		Export:             w.Export,
		Scoring:            w.Scoring,
		SecretRevision:     w.SecretRevision,
		AnalysisChain:      w.AnalysisChain,
		AudioFeatureSchema: w.AudioFeatureSchema,
		PromptVersion:      w.PromptVersion,
		ModelExecution:     w.ModelExecution,
		ScoreRoute:         w.ScoreRoute,
		LocalVision:        w.LocalVision,
		CenterExecution:    w.CenterExecution,
	})
}

// legacyConfigDefaults 是历史视觉档的解码基线,不是可运行默认值(运行默认见
// DefaultConfig)。覆写集是解码兼容必需的最小集,分两类:旧档不存在的键(export/
// analysis_chain/audio_feature_schema/prompt_version/model_execution/score_route
// 与 analysis 内的流式/VAD/每集保底新字段)由基线补齐,退回 DefaultConfig 会让
// 历史档解码出不同的 Ref 哈希;scoring 旧档恒带,覆写只为基线自身身份稳定。
func legacyConfigDefaults() legacyArchiveWire {
	return legacyArchiveWire{
		Local: legacyLocalWire{
			SubtitleEnabled: true, TranscriptCacheDir: "highlight-cache",
			WhisperThreads: 4, SceneThreshold: 0.3,
		},
		Analysis: func() AnalysisConfig {
			a := LegacyAnalysisDefaults()
			// 新字段不属于旧视觉协议；零值配合 omitempty 保持其 JSON 与 Ref 哈希不变。
			a.MinHighlightsPerEpisode = 0
			return a
		}(),
		Scoring: legacyScoringWire{
			Provider: "volcano", BaseURL: "https://ark.cn-beijing.volces.com/api/v3",
			Model: "doubao-vision-pro-32k", TimeoutSec: 120, VisionEnabled: true,
		},
		ModelExecution: "cloud",
		ScoreRoute:     "direct",
		LocalVision:    legacyLocalVisionWire{BaseURL: "http://127.0.0.1:11434/v1", TimeoutSec: 120},
	}
}

// Ref 与删除前 Config.Ref() 逐字同构:本机路径与秘密修订不进哈希。
// 历史档身份由此保持不变。
func (w legacyArchiveWire) Ref() ConfigRef {
	canonical := w
	revision := canonical.SecretRevision
	canonical.SecretRevision = ""
	canonical.LocalVision.SecretRevision = ""
	canonical.Local.TranscriptCacheDir = ""
	canonical.Local.WhisperCLIPath = ""
	canonical.Local.WhisperStreamCLIPath = ""
	canonical.Local.WhisperModelPath = ""
	canonical.Local.VADModelPath = ""
	encoded, _ := json.Marshal(canonical)
	digest := sha256.Sum256(encoded)
	return ConfigRef{Track: ConfigTrack, Version: w.Version, SHA256: hex.EncodeToString(digest[:]), SecretRevision: revision}
}

// live 把历史档投影到当前可运行配置:已删子域整体丢弃,只保留媒体开关与场景阈值。
// 投影后的身份属于新 schema,旧档不再可运行,由任务启动前的身份探测 fail-closed。
func (w legacyArchiveWire) live() Config {
	return Config{
		Version: w.Version,
		Local: LocalConfig{
			SubtitleEnabled: w.Local.SubtitleEnabled,
			SceneThreshold:  w.Local.SceneThreshold,
		},
		Analysis:           w.Analysis,
		Export:             w.Export,
		SecretRevision:     w.SecretRevision,
		AnalysisChain:      w.AnalysisChain,
		AudioFeatureSchema: w.AudioFeatureSchema,
		PromptVersion:      w.PromptVersion,
		ModelExecution:     w.ModelExecution,
		ScoreRoute:         w.ScoreRoute,
		CenterExecution:    w.CenterExecution,
	}
}
