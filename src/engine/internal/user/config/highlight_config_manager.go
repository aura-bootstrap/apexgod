package config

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
	"fengshen-slicer/engine/highlight/secret"
)

// HighlightConfigManager 管理版本化高光执行档:唯一落点是同目录 config.json 的
// highlight.model 子域(执行身份/调参/本机凭据指针)。本机环境(local)与成片时长
// 覆盖(export)的唯一真值源是 config.json 的 highlight.local / highlight.export,
// 模型子域落盘时恒剥离这两组,读取时统一读穿叠加。明文密钥只存在于 Store。
// 旧 highlight-config.json 档案只在首次读取时一次性并入并删除,此后不再读写。
type HighlightConfigManager struct {
	path        string
	archivePath string
	secrets     secret.Store
	mu          sync.Mutex
}

func NewHighlightConfigManager(dataRoot string, secrets secret.Store) *HighlightConfigManager {
	return &HighlightConfigManager{
		path:        filepath.Join(dataRoot, "config.json"),
		archivePath: filepath.Join(dataRoot, "highlight-config.json"),
		secrets:     secrets,
	}
}

func highlightConfigDefaultsForStoredJSON(data []byte) legacyHighlightConfigWire {
	config := legacyHighlightConfigDefaults()
	var identity struct {
		AnalysisChain string `json:"analysis_chain"`
	}
	if json.Unmarshal(data, &identity) == nil && domain.IsAudioTextAnalysis(domain.AnalysisChain(identity.AnalysisChain)) {
		config.Analysis.MinHighlightsPerEpisode = 1
	}
	return config
}

func (m *HighlightConfigManager) Path() string { return m.path }

// localEnv 读取 config.json 的本机高光环境与成片时长覆盖。读取失败回落代码默认，
// 绝不回落模型里的历史副本——否则同一字段又会有两个真值源。
func (m *HighlightConfigManager) localEnv() (HighlightLocalCfg, *HighlightExportCfg) {
	cfg, err := Load(m.path)
	if err != nil {
		return DefaultHighlightLocal(), nil
	}
	return cfg.Highlight.Local, cfg.HighlightExportOverride
}

// foldArchiveLocalEnv 把历史档案的本机环境与成片时长覆盖搬进 config.json。
// 只在 config.json 该组仍为出厂默认(用户从未编辑)时搬运，避免覆盖显式设置。
func foldArchiveLocalEnv(cfg *Config, archived HighlightConfig) {
	if cfg.Highlight.Local == DefaultHighlightLocal() && archived.Local != (HighlightLocalCfg{}) && archived.Local != DefaultHighlightLocal() {
		cfg.Highlight.Local = archived.Local
	}
	if cfg.HighlightExportOverride == nil && archived.Export != nil {
		override := *archived.Export
		cfg.HighlightExportOverride = &override
	}
}

// loadModelLocked 从 config.json highlight.model 读取执行档(存储形态:Local 零值、
// Export 为 nil,调用方统一叠加 localEnv)。模型缺失时尝试一次性迁移旧档案:
// 严格解码 → 搬运本机环境 → 并入 config.json → 删除档案;迁移失败保留档案如实报错。
func (m *HighlightConfigManager) loadModelLocked() (HighlightConfig, error) {
	cfg, err := Load(m.path)
	if err != nil {
		return HighlightConfig{}, err
	}
	if cfg.HighlightModel != nil {
		// 迁移已完成;残留档案(如备份还原)不再被读取,直接清除。
		_ = os.Remove(m.archivePath)
		return *cfg.HighlightModel, nil
	}
	data, err := os.ReadFile(m.archivePath)
	if os.IsNotExist(err) {
		return DefaultHighlightConfig(), nil
	}
	if err != nil {
		return HighlightConfig{}, err
	}
	archived := highlightConfigDefaultsForStoredJSON(data)
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&archived); err != nil {
		return HighlightConfig{}, err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return HighlightConfig{}, fmt.Errorf("高光配置包含多个 JSON 值")
	}
	// 历史档逐字解码后投影到当前 schema:已删的 scoring/local_vision/whisper
	// 子域整体丢弃,存储键与档案字节都不被改写。
	migrated := archived.live()
	foldArchiveLocalEnv(cfg, migrated)
	stored := migrated
	stored.Local = HighlightLocalCfg{}
	stored.Export = nil
	cfg.HighlightModel = &stored
	if err := cfg.Save(m.path); err != nil {
		return HighlightConfig{}, err
	}
	if err := os.Remove(m.archivePath); err != nil {
		return HighlightConfig{}, err
	}
	return stored, nil
}

// saveModelLocked 把执行档写回 config.json highlight.model:剥离本机环境与
// 成片时长覆盖(它们的唯一真值源是 highlight.local / highlight.export)。
func (m *HighlightConfigManager) saveModelLocked(model HighlightConfig) error {
	cfg, err := Load(m.path)
	if err != nil {
		return err
	}
	stored := model
	stored.Local = HighlightLocalCfg{}
	stored.Export = nil
	cfg.HighlightModel = &stored
	return cfg.Save(m.path)
}

// LoadPublic reads route metadata only, without consulting the secret store.
func (m *HighlightConfigManager) LoadPublic() (HighlightConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadPublicLocked()
}

func (m *HighlightConfigManager) loadPublicLocked() (HighlightConfig, error) {
	c, err := m.loadModelLocked()
	if err != nil {
		return HighlightConfig{}, err
	}
	c.Local, c.Export = m.localEnv()
	return c, nil
}

// SaveIndependentSettings is an explicit allowlist for non-route settings.
// 本机环境与成片时长覆盖只由 config.json 承载，这里恒取读穿值、不接受请求改写。
func (m *HighlightConfigManager) SaveIndependentSettings(incoming HighlightConfig) (HighlightConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, err := m.loadPublicLocked()
	if err != nil {
		return HighlightConfig{}, err
	}
	if incoming.Version != old.Version {
		return HighlightConfig{}, fmt.Errorf("高光配置已变化，请重新读取后保存")
	}
	probe := DefaultHighlightConfig()
	probe.Local, probe.Export = old.Local, old.Export
	if old.Analysis != incoming.Analysis {
		probe.Analysis = incoming.Analysis
		probe.AnalysisChain = incoming.AnalysisChain
		probe.AudioFeatureSchema = incoming.AudioFeatureSchema
		probe.PromptVersion = incoming.PromptVersion
	}
	if err := probe.Validate(); err != nil {
		return HighlightConfig{}, err
	}
	old.Analysis = incoming.Analysis
	old.AnalysisChain, old.AudioFeatureSchema, old.PromptVersion = incoming.AnalysisChain, incoming.AudioFeatureSchema, incoming.PromptVersion
	// 执行身份是代码常量,不接受请求改写,也不再存在翻档重置。
	old.ModelExecution, old.ScoreRoute = string(domain.ModelExecutionCenter), string(domain.ScoreRouteCenter)
	if old.Version == int64(^uint64(0)>>1) {
		return HighlightConfig{}, fmt.Errorf("高光配置版本已耗尽")
	}
	old.Version++
	if err := m.saveModelLocked(old); err != nil {
		return HighlightConfig{}, err
	}
	return old, nil
}

// Load returns public configuration plus local key status.
func (m *HighlightConfigManager) Load(ctx context.Context) (HighlightConfig, bool, error) {
	return m.LoadStatus(ctx)
}

func (m *HighlightConfigManager) LoadStatus(ctx context.Context) (HighlightConfig, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadStatusLocked(ctx)
}

func (m *HighlightConfigManager) loadStatusLocked(ctx context.Context) (HighlightConfig, bool, error) {
	config, err := m.loadModelLocked()
	if err != nil {
		return HighlightConfig{}, false, err
	}
	config.Local, config.Export = m.localEnv()
	set := false
	if config.SecretRevision != "" {
		if m.secrets == nil {
			return HighlightConfig{}, false, secret.ErrSecretUnavailable
		}
		set, err = m.secrets.Status(ctx, config.SecretRevision)
		if err != nil {
			return HighlightConfig{}, false, err
		}
	}
	return config, set, nil
}

// Save creates a monotonically increasing public version. Empty API keys are
// valid; blank input retains an existing immutable revision, while non-empty
// input creates a new revision.
func (m *HighlightConfigManager) Save(ctx context.Context, incoming HighlightConfig, apiKey string) (HighlightConfig, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, _, err := m.loadStatusLocked(ctx)
	if err != nil {
		return HighlightConfig{}, false, err
	}
	if existing.Version == int64(^uint64(0)>>1) {
		return HighlightConfig{}, false, fmt.Errorf("高光配置版本已耗尽")
	}
	incoming.Version = existing.Version + 1
	incoming.Local, incoming.Export = existing.Local, existing.Export
	incoming.SecretRevision = existing.SecretRevision
	if !domain.IsAudioTextAnalysis(domain.AnalysisChain(incoming.AnalysisChain)) {
		return HighlightConfig{}, false, fmt.Errorf("新任务必须显式保存 audio_text_v1 或 audio_text_stream_v1 配置")
	}
	// 执行身份是代码常量,不接受请求改写,也不再存在翻档重置。
	incoming.ModelExecution, incoming.ScoreRoute = string(domain.ModelExecutionCenter), string(domain.ScoreRouteCenter)
	if err := incoming.Validate(); err != nil {
		return HighlightConfig{}, false, err
	}
	plain := []byte(strings.TrimSpace(apiKey))
	defer clear(plain)
	set := false
	if len(plain) > 0 {
		if m.secrets == nil {
			return HighlightConfig{}, false, secret.ErrSecretUnavailable
		}
		revision, err := secret.NewSecretRevision()
		if err != nil {
			return HighlightConfig{}, false, err
		}
		if err := m.secrets.Put(ctx, revision, plain); err != nil {
			return HighlightConfig{}, false, err
		}
		incoming.SecretRevision = revision
		set = true
	} else if incoming.SecretRevision != "" {
		if m.secrets == nil {
			return HighlightConfig{}, false, secret.ErrSecretUnavailable
		}
		set, err = m.secrets.Status(ctx, incoming.SecretRevision)
		if err != nil {
			return HighlightConfig{}, false, err
		}
		if !set {
			return HighlightConfig{}, false, fmt.Errorf("高光 API Key 修订不可用")
		}
	}
	if err := m.saveModelLocked(incoming); err != nil {
		return HighlightConfig{}, false, err
	}
	return incoming, set, nil
}

// Snapshot freezes a saved audio-text configuration for a new task. Legacy
// archives remain readable but cannot start a new task.
func (m *HighlightConfigManager) Snapshot(ctx context.Context) (HighlightConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	config, set, err := m.loadStatusLocked(ctx)
	if err != nil {
		return HighlightConfig{}, err
	}
	if config.Version < 1 {
		return HighlightConfig{}, fmt.Errorf("高光模型配置尚未保存")
	}
	if !domain.IsAudioTextAnalysis(domain.AnalysisChain(config.AnalysisChain)) {
		return HighlightConfig{}, fmt.Errorf("旧视觉配置不能直接用于新任务，请显式保存音频文本配置")
	}
	if err := config.Validate(); err != nil {
		return HighlightConfig{}, err
	}
	if config.SecretRevision != "" && !set {
		return HighlightConfig{}, fmt.Errorf("高光 API Key 未设置或不可用")
	}
	return config, nil
}
