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

func configDefaultsForStoredJSON(data []byte) legacyArchiveWire {
	config := legacyConfigDefaults()
	var identity struct {
		AnalysisChain string `json:"analysis_chain"`
	}
	if json.Unmarshal(data, &identity) == nil && domain.IsAudioTextAnalysis(domain.AnalysisChain(identity.AnalysisChain)) {
		config.Analysis.MinHighlightsPerEpisode = 1
	}
	return config
}

func (m *ConfigManager) Path() string { return m.path }

// decodeStoredWire 严格解码一份执行档 JSON 到历史线型:历史默认值 +
// DisallowUnknownFields + 单值校验。线型是当前 Config 的严格超集,新 schema 与
// 历史档案都能逐字解码,已删子域只存在于线型里。
func decodeStoredWire(data []byte) (legacyArchiveWire, error) {
	c := configDefaultsForStoredJSON(data)
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return legacyArchiveWire{}, err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return legacyArchiveWire{}, fmt.Errorf("高光配置包含多个 JSON 值")
	}
	return c, nil
}

// decodeStored 解码后投影到当前可运行配置:已删的 scoring/local_vision/whisper
// 子域整体丢弃,存储键与档案字节都不被改写。
func decodeStored(data []byte) (Config, error) {
	wire, err := decodeStoredWire(data)
	if err != nil {
		return Config{}, err
	}
	return wire.live(), nil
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
		return decodeStored(cfg.Highlight)
	}
	data, err := os.ReadFile(m.archivePath)
	if os.IsNotExist(err) {
		return DefaultConfig(), nil
	}
	if err != nil {
		return Config{}, err
	}
	archived, err := decodeStoredWire(data)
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
	return archived.live(), nil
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
	if old.Analysis != incoming.Analysis || old.AnalysisChain != incoming.AnalysisChain || old.AudioFeatureSchema != incoming.AudioFeatureSchema || old.PromptVersion != incoming.PromptVersion {
		probe.Analysis = incoming.Analysis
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
	old.Local, old.Analysis = incoming.Local, incoming.Analysis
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
