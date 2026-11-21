package highlight

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/internal/dev/config"
)

// ConfigManager 管理版本化高光执行档:唯一落点是同目录 config.json 的 highlight
// 域(完整执行档,含本机环境 local 与成片时长 export)。明文密钥只存在于 SecretStore。
// 旧 highlight-config.json 档案只在首次读取时一次性并入并删除,此后不再读写。
type ConfigManager struct {
	path        string
	archivePath string
	secrets     SecretStore
	mu          sync.Mutex
}

func NewConfigManager(dataRoot string, secrets SecretStore) *ConfigManager {
	return &ConfigManager{
		path:        filepath.Join(dataRoot, "config.json"),
		archivePath: filepath.Join(dataRoot, "highlight-config.json"),
		secrets:     secrets,
	}
}

func (m *ConfigManager) Path() string { return m.path }

// decodeStored 严格解码一份执行档 JSON:DisallowUnknownFields + 单值校验。存储
// 形态即嵌套 Config,无历史线型投影;omitempty 字段零值省略、解码回零值,旧链
// 配置不被补写流式默认值。
func decodeStored(data []byte) (Config, error) {
	// 分析分组零值基线:不给批处理档补流式默认值;media/local 缺省分别回落出厂默认。
	c := Config{Local: DefaultConfig().Local, Media: DefaultConfig().Media}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return Config{}, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return Config{}, err
	}
	if _, present := fields["media"]; !present {
		c.Media = CenterMediaConfig{SubtitleEnabled: c.Local.SubtitleEnabled, SceneThreshold: c.Local.SceneThreshold}
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return Config{}, fmt.Errorf("高光配置包含多个 JSON 值")
	}
	return c, nil
}

type legacyStoredLocal struct {
	LocalConfig
	TranscriptCacheDir   string `json:"transcript_cache_dir,omitempty"`
	WhisperCLIPath       string `json:"whisper_cli_path,omitempty"`
	WhisperStreamCLIPath string `json:"whisper_stream_cli_path,omitempty"`
	WhisperModelPath     string `json:"whisper_model_path,omitempty"`
	VADModelPath         string `json:"vad_model_path,omitempty"`
	WhisperThreads       int    `json:"whisper_threads,omitempty"`
}

type legacyStoredAnalysis struct {
	QualityConfig
	WindowConfig
	StreamConfig
	LocalAudioConfig
}

type legacyStoredConfig struct {
	Version            int64                `json:"version"`
	Local              legacyStoredLocal    `json:"local"`
	Analysis           legacyStoredAnalysis `json:"analysis"`
	Export             *ExportConfig        `json:"export,omitempty"`
	Scoring            json.RawMessage      `json:"scoring,omitempty"`
	SecretRevision     string               `json:"secret_revision"`
	AnalysisChain      string               `json:"analysis_chain,omitempty"`
	AudioFeatureSchema string               `json:"audio_feature_schema,omitempty"`
	PromptVersion      string               `json:"prompt_version,omitempty"`
	ModelExecution     string               `json:"model_execution,omitempty"`
	ScoreRoute         string               `json:"score_route,omitempty"`
	LocalVision        json.RawMessage      `json:"local_vision,omitempty"`
	CenterExecution    json.RawMessage      `json:"center_execution,omitempty"`
}

func decodeLegacyStored(data []byte) (Config, error) {
	var identity struct {
		AnalysisChain string `json:"analysis_chain"`
	}
	if err := json.Unmarshal(data, &identity); err != nil {
		return Config{}, err
	}
	if !domain.IsAudioTextAnalysis(domain.AnalysisChain(identity.AnalysisChain)) {
		return Config{}, fmt.Errorf("旧高光配置不是音频文本链")
	}
	analysis := LegacyAnalysisDefaults()
	if domain.AnalysisChain(identity.AnalysisChain) == domain.AnalysisChainAudioTextStreamV1 {
		analysis = StreamAnalysisDefaults()
	}
	legacy := legacyStoredConfig{
		Local: legacyStoredLocal{LocalConfig: DefaultConfig().Local},
		Analysis: legacyStoredAnalysis{
			QualityConfig: analysis.Quality, WindowConfig: analysis.Window,
			StreamConfig: analysis.Stream, LocalAudioConfig: analysis.LocalAudio,
		},
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&legacy); err != nil {
		return Config{}, err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return Config{}, fmt.Errorf("高光配置包含多个 JSON 值")
	}
	return Config{
		Version: legacy.Version,
		Local:   legacy.Local.LocalConfig,
		Media: CenterMediaConfig{
			SubtitleEnabled: legacy.Local.SubtitleEnabled,
			SceneThreshold:  legacy.Local.SceneThreshold,
		},
		HighlightAnalysisCfg: HighlightAnalysisCfg{
			Quality: legacy.Analysis.QualityConfig, Window: legacy.Analysis.WindowConfig,
			Stream: legacy.Analysis.StreamConfig, LocalAudio: legacy.Analysis.LocalAudioConfig,
		},
		Export: legacy.Export, SecretRevision: legacy.SecretRevision,
		AnalysisChain: legacy.AnalysisChain, AudioFeatureSchema: legacy.AudioFeatureSchema,
		PromptVersion: legacy.PromptVersion, ModelExecution: legacy.ModelExecution, ScoreRoute: legacy.ScoreRoute,
	}, nil
}

// loadModelLocked 从 config.json highlight 域读取完整执行档。域缺失时尝试一次性
// 迁移旧档案:严格解码 → 并入 config.json → 删除档案;迁移失败保留档案如实报错。
func (m *ConfigManager) loadModelLocked() (Config, error) {
	cfg, _, err := config.LoadLocalWithReport(m.path)
	if err != nil {
		return Config{}, err
	}
	if len(cfg.Highlight) > 0 {
		// 迁移已完成;残留档案(如备份还原)不再被读取,直接清除。
		_ = os.Remove(m.archivePath)
		stored, err := decodeStored(cfg.Highlight)
		if err == nil {
			return stored, nil
		}
		legacy, legacyErr := decodeLegacyStored(cfg.Highlight)
		if legacyErr != nil {
			var fields map[string]json.RawMessage
			if json.Unmarshal(cfg.Highlight, &fields) == nil {
				_, flat := fields["analysis"]
				_, scoring := fields["scoring"]
				_, vision := fields["local_vision"]
				if flat || scoring || vision {
					if data, readErr := os.ReadFile(m.path); readErr == nil {
						config.BackupConfigFile(m.path, data)
					}
				}
			}
			return Config{}, err
		}
		if err := m.saveModelLocked(legacy); err != nil {
			return Config{}, err
		}
		return legacy, nil
	}
	data, err := os.ReadFile(m.archivePath)
	if os.IsNotExist(err) {
		return DefaultConfig(), nil
	}
	if err != nil {
		return Config{}, err
	}
	archived, err := decodeStored(data)
	if err != nil {
		return Config{}, err
	}
	raw, err := json.Marshal(archived)
	if err != nil {
		return Config{}, err
	}
	cfg.Highlight = raw
	if err := config.SaveLocal(m.path, cfg); err != nil {
		return Config{}, err
	}
	if err := os.Remove(m.archivePath); err != nil {
		return Config{}, err
	}
	return archived, nil
}

// saveModelLocked 把完整执行档写回 config.json highlight 域(唯一本地文件)。
func (m *ConfigManager) saveModelLocked(model Config) error {
	cfg, _, err := config.LoadLocalWithReport(m.path)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(model)
	if err != nil {
		return err
	}
	cfg.Highlight = raw
	return config.SaveLocal(m.path, cfg)
}

// LoadPublic reads route metadata only, without consulting the secret store.
func (m *ConfigManager) LoadPublic() (Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadPublicLocked()
}

func (m *ConfigManager) loadPublicLocked() (Config, error) {
	return m.loadModelLocked()
}

// SaveIndependentSettings is an explicit allowlist for non-route settings.
// Validate only the changed groups; never normalize or resolve hidden fields.
func (m *ConfigManager) SaveIndependentSettings(incoming Config) (Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, err := m.loadPublicLocked()
	if err != nil {
		return Config{}, err
	}
	if incoming.Version != old.Version {
		return Config{}, fmt.Errorf("高光配置已变化，请重新读取后保存")
	}
	probe := DefaultConfig()
	if old.Local != incoming.Local {
		probe.Local = incoming.Local
	}
	if old.Media != incoming.Media {
		probe.Media = incoming.Media
	}
	if old.HighlightAnalysisCfg != incoming.HighlightAnalysisCfg || old.AnalysisChain != incoming.AnalysisChain || old.AudioFeatureSchema != incoming.AudioFeatureSchema || old.PromptVersion != incoming.PromptVersion {
		probe.HighlightAnalysisCfg = incoming.HighlightAnalysisCfg
		probe.AnalysisChain = incoming.AnalysisChain
		probe.AudioFeatureSchema = incoming.AudioFeatureSchema
		probe.PromptVersion = incoming.PromptVersion
	}
	if !exportConfigEqual(old.Export, incoming.Export) {
		probe.Export = incoming.Export
	}
	if err := probe.Validate(); err != nil {
		return Config{}, err
	}
	old.Local, old.Media = incoming.Local, incoming.Media
	old.HighlightAnalysisCfg = incoming.HighlightAnalysisCfg
	old.AnalysisChain, old.AudioFeatureSchema, old.PromptVersion = incoming.AnalysisChain, incoming.AudioFeatureSchema, incoming.PromptVersion
	// 执行身份是代码常量,不接受请求改写,也不再存在翻档重置。
	old.ModelExecution, old.ScoreRoute = string(domain.ModelExecutionCenter), string(domain.ScoreRouteCenter)
	old.Export = incoming.Export
	normalizeExport(&old)
	if old.Version == int64(^uint64(0)>>1) {
		return Config{}, fmt.Errorf("高光配置版本已耗尽")
	}
	old.Version++
	if err := m.saveModelLocked(old); err != nil {
		return Config{}, err
	}
	return old, nil
}

// Load returns the public configuration and current secret status. A missing
// file yields defaults with version zero; no plaintext key is ever read here.
func (m *ConfigManager) Load(ctx context.Context) (Config, bool, error) {
	return m.LoadStatus(ctx)
}

func (m *ConfigManager) LoadStatus(ctx context.Context) (Config, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadStatusLocked(ctx)
}

func (m *ConfigManager) loadStatusLocked(ctx context.Context) (Config, bool, error) {
	config, err := m.loadModelLocked()
	if err != nil {
		return Config{}, false, err
	}
	set := false
	if config.SecretRevision != "" {
		if m.secrets == nil {
			return Config{}, false, ErrSecretUnavailable
		}
		set, err = m.secrets.Status(ctx, config.SecretRevision)
		if err != nil {
			return Config{}, false, err
		}
	}
	return config, set, nil
}

func exportConfigEqual(a, b *ExportConfig) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// normalizeExport 镜像管理版保存语义：界面不提供默认时长选项，default 恒取
// 上限（admin highlight_export_section.dart 保存时 default=max）。
func normalizeExport(c *Config) {
	if c.Export != nil {
		c.Export.ExportDurationSeconds.Default = c.Export.ExportDurationSeconds.Max
	}
}

// Save validates the complete public configuration before touching the secret
// store. A blank key retains the old immutable revision; a new key creates a
// new revision. Existing public configuration is never partially updated.
func (m *ConfigManager) Save(ctx context.Context, incoming Config, apiKey string) (Config, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, _, err := m.loadStatusLocked(ctx)
	if err != nil {
		return Config{}, false, err
	}
	incoming.Version = existing.Version + 1
	incoming.SecretRevision = existing.SecretRevision
	if !domain.IsAudioTextAnalysis(domain.AnalysisChain(incoming.AnalysisChain)) {
		return Config{}, false, fmt.Errorf("新任务必须显式保存 audio_text_v1 或 audio_text_stream_v1 配置")
	}
	// 执行身份是代码常量,不接受请求改写,也不再存在翻档重置。
	incoming.ModelExecution, incoming.ScoreRoute = string(domain.ModelExecutionCenter), string(domain.ScoreRouteCenter)
	if err := incoming.Validate(); err != nil {
		return Config{}, false, err
	}
	plain := []byte(strings.TrimSpace(apiKey))
	defer clear(plain)
	set := false
	if len(plain) > 0 {
		if m.secrets == nil {
			return Config{}, false, ErrSecretUnavailable
		}
		revision, err := NewSecretRevision()
		if err != nil {
			return Config{}, false, err
		}
		if err := m.secrets.Put(ctx, revision, plain); err != nil {
			return Config{}, false, err
		}
		incoming.SecretRevision = revision
		set = true
	} else if incoming.SecretRevision != "" {
		if m.secrets == nil {
			return Config{}, false, ErrSecretUnavailable
		}
		set, err = m.secrets.Status(ctx, incoming.SecretRevision)
		if err != nil {
			return Config{}, false, err
		}
		if !set {
			return Config{}, false, fmt.Errorf("高光 API Key 修订不可用")
		}
	}
	normalizeExport(&incoming)
	if err := m.saveModelLocked(incoming); err != nil {
		return Config{}, false, err
	}
	return incoming, set, nil
}

// Snapshot freezes the current public version for a new task and verifies its
// fixed secret revision before any media or model work starts.
func (m *ConfigManager) Snapshot(ctx context.Context) (Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	config, set, err := m.loadStatusLocked(ctx)
	if err != nil {
		return Config{}, err
	}
	if config.Version < 1 {
		return Config{}, fmt.Errorf("高光模型配置尚未保存")
	}
	if !domain.IsAudioTextAnalysis(domain.AnalysisChain(config.AnalysisChain)) {
		return Config{}, fmt.Errorf("旧视觉配置不能直接用于新任务，请显式保存音频文本配置")
	}
	if err := config.Validate(); err != nil {
		return Config{}, err
	}
	if config.SecretRevision != "" && !set {
		return Config{}, fmt.Errorf("高光 API Key 未设置或不可用")
	}
	return config, nil
}
