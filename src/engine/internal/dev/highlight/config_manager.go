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

func configDefaultsForStoredJSON(data []byte) Config {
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

// decodeStored 严格解码一份执行档 JSON:历史默认值 + DisallowUnknownFields + 单值校验。
func decodeStored(data []byte) (Config, error) {
	c := configDefaultsForStoredJSON(data)
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return Config{}, err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return Config{}, fmt.Errorf("高光配置包含多个 JSON 值")
	}
	return c, nil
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
	probe.Scoring.Model = "validation-only"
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
	if HighlightIdentityRevisionAllowed(old, incoming) {
		if HighlightIdentityRevised(old, incoming) {
			resetHighlightExecutionForRevision(old, &old)
		}
		old.AnalysisChain, old.AudioFeatureSchema, old.PromptVersion = incoming.AnalysisChain, incoming.AudioFeatureSchema, incoming.PromptVersion
		old.ModelExecution, old.ScoreRoute = incoming.ModelExecution, incoming.ScoreRoute
	}
	convergeHighlightIdentity(&old)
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
	config, set, _, err := m.LoadStatus(ctx)
	return config, set, err
}

func (m *ConfigManager) LoadStatus(ctx context.Context) (Config, bool, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadStatusLocked(ctx)
}

func (m *ConfigManager) loadLocked(ctx context.Context) (Config, bool, error) {
	config, set, _, err := m.loadStatusLocked(ctx)
	return config, set, err
}

func (m *ConfigManager) loadStatusLocked(ctx context.Context) (Config, bool, bool, error) {
	config, err := m.loadModelLocked()
	if err != nil {
		return Config{}, false, false, err
	}
	set, visionSet := false, false
	if config.SecretRevision != "" {
		if m.secrets == nil {
			return Config{}, false, false, ErrSecretUnavailable
		}
		set, err = m.secrets.Status(ctx, config.SecretRevision)
		if err != nil {
			return Config{}, false, false, err
		}
	}
	if config.LocalVision.SecretRevision != "" {
		if m.secrets == nil {
			return Config{}, false, false, ErrSecretUnavailable
		}
		visionSet, err = m.secrets.Status(ctx, config.LocalVision.SecretRevision)
		if err != nil {
			return Config{}, false, false, err
		}
	}
	return config, set, visionSet, nil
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
	config, set, _, err := m.SaveWithKeys(ctx, incoming, apiKey, "")
	return config, set, err
}

func (m *ConfigManager) SaveWithKeys(ctx context.Context, incoming Config, apiKey, localVisionAPIKey string) (Config, bool, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, _, _, err := m.loadStatusLocked(ctx)
	if err != nil {
		return Config{}, false, false, err
	}
	incoming.Version = existing.Version + 1
	incoming.SecretRevision = existing.SecretRevision
	incoming.Scoring.Provider = strings.ToLower(strings.TrimSpace(incoming.Scoring.Provider))
	incoming.Scoring.BaseURL = strings.TrimRight(strings.TrimSpace(incoming.Scoring.BaseURL), "/")
	incoming.Scoring.Model = strings.TrimSpace(incoming.Scoring.Model)
	incoming.LocalVision.BaseURL = strings.TrimRight(strings.TrimSpace(incoming.LocalVision.BaseURL), "/")
	incoming.LocalVision.Model = strings.TrimSpace(incoming.LocalVision.Model)
	incoming.LocalVision.SecretRevision = ""
	if incoming.ModelExecution == string(domain.ModelExecutionLocal) &&
		(existing.ModelExecution == string(domain.ModelExecutionLocal) || !domain.IsAudioTextAnalysis(domain.AnalysisChain(existing.AnalysisChain))) {
		incoming.LocalVision.SecretRevision = existing.LocalVision.SecretRevision
	}
	if existing.Scoring.Provider != incoming.Scoring.Provider {
		incoming.SecretRevision = ""
	}
	if !domain.IsAudioTextAnalysis(domain.AnalysisChain(incoming.AnalysisChain)) {
		return Config{}, false, false, fmt.Errorf("新任务必须显式保存 audio_text_v1 或 audio_text_stream_v1 配置")
	}
	convergeHighlightIdentity(&incoming)
	if HighlightIdentityRevised(existing, incoming) {
		resetHighlightExecutionForRevision(existing, &incoming)
	}
	if err := incoming.Validate(); err != nil {
		return Config{}, false, false, err
	}
	visionPlain := []byte(strings.TrimSpace(localVisionAPIKey))
	defer clear(visionPlain)
	if incoming.ModelExecution != string(domain.ModelExecutionLocal) && len(visionPlain) > 0 {
		return Config{}, false, false, fmt.Errorf("云端执行不能保存本地视觉 API Key")
	}
	plain := []byte(strings.TrimSpace(apiKey))
	set := false
	if len(plain) > 0 {
		defer clear(plain)
		if m.secrets == nil {
			return Config{}, false, false, ErrSecretUnavailable
		}
		revision, err := NewSecretRevision()
		if err != nil {
			return Config{}, false, false, err
		}
		if err := m.secrets.Put(ctx, revision, plain); err != nil {
			return Config{}, false, false, err
		}
		incoming.SecretRevision = revision
		set = true
	} else if incoming.SecretRevision != "" {
		if m.secrets == nil {
			return Config{}, false, false, ErrSecretUnavailable
		}
		set, err = m.secrets.Status(ctx, incoming.SecretRevision)
		if err != nil {
			return Config{}, false, false, err
		}
		if !set {
			return Config{}, false, false, fmt.Errorf("高光 API Key 修订不可用")
		}
	} else if incoming.ModelExecution != string(domain.ModelExecutionLocal) {
		return Config{}, false, false, fmt.Errorf("高光 API Key 未设置")
	}
	visionSet := false
	if len(visionPlain) > 0 {
		if m.secrets == nil {
			return Config{}, false, false, ErrSecretUnavailable
		}
		revision, err := NewSecretRevision()
		if err != nil {
			return Config{}, false, false, err
		}
		if err := m.secrets.Put(ctx, revision, visionPlain); err != nil {
			return Config{}, false, false, err
		}
		incoming.LocalVision.SecretRevision = revision
		visionSet = true
	} else if incoming.LocalVision.SecretRevision != "" {
		if m.secrets == nil {
			return Config{}, false, false, ErrSecretUnavailable
		}
		visionSet, err = m.secrets.Status(ctx, incoming.LocalVision.SecretRevision)
		if err != nil {
			return Config{}, false, false, err
		}
		if !visionSet {
			return Config{}, false, false, fmt.Errorf("本地视觉 API Key 修订不可用")
		}
	}
	normalizeExport(&incoming)
	if err := m.saveModelLocked(incoming); err != nil {
		return Config{}, false, false, err
	}
	return incoming, set, visionSet, nil
}

// Snapshot freezes the current public version for a new task and verifies its
// fixed secret revision before any media or model work starts.
func (m *ConfigManager) Snapshot(ctx context.Context) (Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	config, set, visionSet, err := m.loadStatusLocked(ctx)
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
	if config.ModelExecution != string(domain.ModelExecutionLocal) && (!set || config.SecretRevision == "") {
		return Config{}, fmt.Errorf("高光 API Key 未设置或不可用")
	}
	if config.ModelExecution == string(domain.ModelExecutionLocal) && config.SecretRevision != "" && !set {
		return Config{}, fmt.Errorf("高光 API Key 未设置或不可用")
	}
	if config.LocalVision.Enabled && config.LocalVision.SecretRevision != "" && !visionSet {
		return Config{}, fmt.Errorf("本地视觉 API Key 未设置或不可用")
	}
	return config, nil
}

// ResolveSecret uses only the revision embedded in the task snapshot. Later
// global edits cannot redirect an existing task to another key.
func (m *ConfigManager) ResolveSecret(ctx context.Context, snapshot Config) ([]byte, error) {
	if err := snapshot.Validate(); err != nil {
		return nil, err
	}
	if snapshot.Version < 1 {
		return nil, fmt.Errorf("任务高光配置版本无效")
	}
	if snapshot.ModelExecution == string(domain.ModelExecutionLocal) && snapshot.SecretRevision == "" {
		return nil, nil
	}
	if snapshot.SecretRevision == "" {
		return nil, fmt.Errorf("任务高光秘密修订无效")
	}
	if m.secrets == nil {
		return nil, ErrSecretUnavailable
	}
	plaintext, err := m.secrets.Get(ctx, snapshot.SecretRevision)
	if err != nil {
		return nil, fmt.Errorf("任务固定高光秘密修订 %s 不可用: %w", snapshot.SecretRevision, err)
	}
	return plaintext, nil
}

func (m *ConfigManager) ResolveLocalVisionSecret(ctx context.Context, snapshot Config) ([]byte, error) {
	if err := snapshot.Validate(); err != nil {
		return nil, err
	}
	if !snapshot.LocalVision.Enabled {
		return nil, nil
	}
	if snapshot.ModelExecution != string(domain.ModelExecutionLocal) || snapshot.ScoreRoute != string(domain.ScoreRouteLoopback) {
		return nil, fmt.Errorf("本地视觉补充只能使用本地回环执行快照")
	}
	if snapshot.LocalVision.SecretRevision == "" {
		return nil, nil
	}
	if m.secrets == nil {
		return nil, ErrSecretUnavailable
	}
	plaintext, err := m.secrets.Get(ctx, snapshot.LocalVision.SecretRevision)
	if err != nil {
		return nil, fmt.Errorf("任务固定本地视觉秘密修订 %s 不可用: %w", snapshot.LocalVision.SecretRevision, err)
	}
	return plaintext, nil
}
