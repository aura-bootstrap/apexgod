package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// 本文件是历史高光档案的只读解码线型。scoring / local_vision / whisper 路径子域
// 已从可运行配置整域删除,但旧档案仍须逐字解码出同一 Ref 哈希,故这些字段只存在
// 于此,绝不进入 HighlightConfig、形状表或任何新建/保存路径。字段顺序与 JSON 标签
// 逐字镜像删除前的 HighlightConfig,canonical 字节不得漂移。

type legacyHighlightLocalWire struct {
	SubtitleEnabled      bool    `json:"subtitle_enabled"`
	TranscriptCacheDir   string  `json:"transcript_cache_dir"`
	WhisperCLIPath       string  `json:"whisper_cli_path"`
	WhisperStreamCLIPath string  `json:"whisper_stream_cli_path,omitempty"`
	WhisperModelPath     string  `json:"whisper_model_path"`
	VADModelPath         string  `json:"vad_model_path"`
	WhisperThreads       int     `json:"whisper_threads"`
	SceneThreshold       float64 `json:"scene_threshold"`
}

type legacyHighlightScoringWire struct {
	Provider      string `json:"provider"`
	BaseURL       string `json:"base_url"`
	Model         string `json:"model"`
	TimeoutSec    int    `json:"timeout_sec"`
	VisionEnabled bool   `json:"vision_enabled"`
}

type legacyHighlightLocalVisionWire struct {
	Enabled        bool   `json:"enabled"`
	BaseURL        string `json:"base_url"`
	Model          string `json:"model"`
	TimeoutSec     int    `json:"timeout_sec"`
	SecretRevision string `json:"secret_revision"`
}

type legacyHighlightConfigWire struct {
	Version            int64                          `json:"version"`
	Local              legacyHighlightLocalWire       `json:"local"`
	Analysis           HighlightAnalysisCfg           `json:"analysis"`
	Scoring            legacyHighlightScoringWire     `json:"scoring"`
	SecretRevision     string                         `json:"secret_revision,omitempty"`
	AnalysisChain      string                         `json:"analysis_chain,omitempty"`
	AudioFeatureSchema string                         `json:"audio_feature_schema,omitempty"`
	PromptVersion      string                         `json:"prompt_version,omitempty"`
	ModelExecution     string                         `json:"model_execution,omitempty"`
	ScoreRoute         string                         `json:"score_route,omitempty"`
	LocalVision        legacyHighlightLocalVisionWire `json:"local_vision"`
	Export             *HighlightExportCfg            `json:"export,omitempty"`
}

// legacyHighlightConfigDefaults 是历史档案的只读解码基线,不是可运行默认值。
// 覆写集是解码兼容必需的最小集:旧档不存在的键由基线补齐,退回 DefaultHighlightConfig
// 会让历史档解码出不同的 Ref 哈希。model_execution/score_route 的历史取值是只读
// wire 字面量——枚举已收敛为 center 单值,旧档身份不再可运行,只供任务启动前探测。
func legacyHighlightConfigDefaults() legacyHighlightConfigWire {
	core := DefaultHighlightCore()
	return legacyHighlightConfigWire{
		Local: legacyHighlightLocalWire{
			SubtitleEnabled: true, TranscriptCacheDir: "highlight-cache",
			WhisperThreads: 4, SceneThreshold: 0.3,
		},
		Analysis: func() HighlightAnalysisCfg {
			a := core.Analysis
			// 新字段不属于旧视觉协议；零值配合 omitempty 保持其 JSON 与 Ref 哈希不变。
			a.MinHighlightsPerEpisode = 0
			return a
		}(),
		Scoring: legacyHighlightScoringWire{
			Provider: "volcano", BaseURL: "https://ark.cn-beijing.volces.com/api/v3",
			Model: "doubao-vision-pro-32k", TimeoutSec: 120, VisionEnabled: true,
		},
		ModelExecution: "cloud",
		ScoreRoute:     "highlight_api",
		LocalVision:    legacyHighlightLocalVisionWire{BaseURL: "http://127.0.0.1:11434/v1", TimeoutSec: 120},
	}
}

// Ref 与删除前 HighlightConfig.Ref() 逐字同构:本机路径与秘密修订不进哈希,
// Export 单独冻结进中心契约。历史档身份由此保持不变。
func (w legacyHighlightConfigWire) Ref() HighlightConfigRef {
	canonical := w
	canonical.SecretRevision = ""
	canonical.LocalVision.SecretRevision = ""
	canonical.Local.TranscriptCacheDir = ""
	canonical.Local.WhisperCLIPath = ""
	canonical.Local.WhisperStreamCLIPath = ""
	canonical.Local.WhisperModelPath = ""
	canonical.Local.VADModelPath = ""
	canonical.Export = nil
	encoded, _ := json.Marshal(canonical)
	digest := sha256.Sum256(encoded)
	return HighlightConfigRef{
		Track: "traditional", Version: w.Version,
		SHA256: hex.EncodeToString(digest[:]), SecretRevision: w.SecretRevision,
	}
}

// live 把历史档投影到当前可运行配置:已删子域整体丢弃,只保留媒体开关与场景阈值。
// 投影后的身份属于新 schema,旧档不再可运行,由任务启动前的身份探测 fail-closed。
func (w legacyHighlightConfigWire) live() HighlightConfig {
	return HighlightConfig{
		Version: w.Version,
		Local: HighlightLocalCfg{
			SubtitleEnabled: w.Local.SubtitleEnabled,
			SceneThreshold:  w.Local.SceneThreshold,
		},
		Analysis:           w.Analysis,
		SecretRevision:     w.SecretRevision,
		AnalysisChain:      w.AnalysisChain,
		AudioFeatureSchema: w.AudioFeatureSchema,
		PromptVersion:      w.PromptVersion,
		ModelExecution:     w.ModelExecution,
		ScoreRoute:         w.ScoreRoute,
		Export:             w.Export,
	}
}
