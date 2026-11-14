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

// HighlightConfigManager stores public model configuration separately from the
// ordinary config.json projection. Plaintext credentials exist only in Store.
type HighlightConfigManager struct {
	path    string
	secrets secret.Store
	mu      sync.Mutex
}

func NewHighlightConfigManager(dataRoot string, secrets secret.Store) *HighlightConfigManager {
	return &HighlightConfigManager{path: filepath.Join(dataRoot, "highlight-config.json"), secrets: secrets}
}

func highlightConfigDefaultsForStoredJSON(data []byte) HighlightConfig {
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

func highlightExportEqual(a, b *HighlightExportCfg) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// LoadPublic reads route metadata only, without consulting the secret store.
func (m *HighlightConfigManager) LoadPublic() (HighlightConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadPublicLocked()
}

func (m *HighlightConfigManager) loadPublicLocked() (HighlightConfig, error) {
	c := DefaultHighlightConfig()
	data, err := os.ReadFile(m.path)
	if os.IsNotExist(err) {
		return c, nil
	}
	if err != nil {
		return HighlightConfig{}, err
	}
	c = highlightConfigDefaultsForStoredJSON(data)
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return HighlightConfig{}, err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return HighlightConfig{}, fmt.Errorf("高光配置包含多个 JSON 值")
	}
	return c, nil
}

// SaveIndependentSettings is an explicit allowlist for non-route settings.
// Validate only the changed groups; never normalize or resolve hidden fields.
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
	probe.Scoring.Model = "validation-only"
	if old.Local != incoming.Local {
		probe.Local = incoming.Local
	}
	if old.Analysis != incoming.Analysis {
		probe.Analysis = incoming.Analysis
		probe.AnalysisChain = incoming.AnalysisChain
		probe.AudioFeatureSchema = incoming.AudioFeatureSchema
		probe.PromptVersion = incoming.PromptVersion
	}
	if !highlightExportEqual(old.Export, incoming.Export) {
		probe.Export = incoming.Export
	}
	if err := probe.Validate(); err != nil {
		return HighlightConfig{}, err
	}
	old.Local, old.Analysis, old.Export = incoming.Local, incoming.Analysis, incoming.Export
	if old.Version == int64(^uint64(0)>>1) {
		return HighlightConfig{}, fmt.Errorf("高光配置版本已耗尽")
	}
	old.Version++
	if err := writeHighlightConfigAtomic(m.path, old); err != nil {
		return HighlightConfig{}, err
	}
	return old, nil
}

// SaveCloudSettings updates supported cloud settings without normalizing hidden history.
func (m *HighlightConfigManager) SaveCloudSettings(incoming HighlightConfig, apiKey string) (HighlightConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, err := m.loadPublicLocked()
	if err != nil {
		return HighlightConfig{}, err
	}
	if incoming.Version != old.Version {
		return HighlightConfig{}, fmt.Errorf("高光配置已变化，请重新读取后保存")
	}
	if strings.TrimSpace(apiKey) != "" {
		return HighlightConfig{}, fmt.Errorf("云端高光模型密钥仅由服务器管理")
	}
	// Historical local references may be retained by independent-setting saves,
	// but must not be carried into a changed cloud provider configuration.
	if old.SecretRevision != "" {
		return HighlightConfig{}, fmt.Errorf("云端高光配置不得引用本机秘密修订")
	}
	probe := DefaultHighlightConfig()
	probe.ModelExecution, probe.ScoreRoute = "cloud", "highlight_api"
	probe.Scoring = incoming.Scoring
	if old.Local != incoming.Local {
		probe.Local = incoming.Local
	}
	if old.Analysis != incoming.Analysis {
		probe.Analysis = incoming.Analysis
		probe.AnalysisChain = incoming.AnalysisChain
		probe.AudioFeatureSchema = incoming.AudioFeatureSchema
		probe.PromptVersion = incoming.PromptVersion
	}
	if !highlightExportEqual(old.Export, incoming.Export) {
		probe.Export = incoming.Export
	}
	if err := probe.Validate(); err != nil {
		return HighlightConfig{}, err
	}
	if old.Version == int64(^uint64(0)>>1) {
		return HighlightConfig{}, fmt.Errorf("高光配置版本已耗尽")
	}
	incoming.Version = old.Version + 1
	incoming.LocalVision, incoming.SecretRevision = old.LocalVision, old.SecretRevision
	if err := writeHighlightConfigAtomic(m.path, incoming); err != nil {
		return HighlightConfig{}, err
	}
	return incoming, nil
}

// Load returns public configuration plus local key status. Only a missing file
// selects the new-install local default; an existing file retains its cloud choice.
func (m *HighlightConfigManager) Load(ctx context.Context) (HighlightConfig, bool, error) {
	config, set, _, err := m.LoadStatus(ctx)
	return config, set, err
}

func (m *HighlightConfigManager) LoadStatus(ctx context.Context) (HighlightConfig, bool, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadStatusLocked(ctx)
}

func (m *HighlightConfigManager) loadLocked(ctx context.Context) (HighlightConfig, bool, error) {
	config, set, _, err := m.loadStatusLocked(ctx)
	return config, set, err
}

func (m *HighlightConfigManager) loadStatusLocked(ctx context.Context) (HighlightConfig, bool, bool, error) {
	config := DefaultHighlightConfig()
	data, err := os.ReadFile(m.path)
	if err != nil && !os.IsNotExist(err) {
		return HighlightConfig{}, false, false, err
	}
	if err == nil {
		config = highlightConfigDefaultsForStoredJSON(data)
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&config); err != nil {
			return HighlightConfig{}, false, false, fmt.Errorf("高光配置解析失败: %w", err)
		}
		var extra any
		if err := decoder.Decode(&extra); err != io.EOF {
			return HighlightConfig{}, false, false, fmt.Errorf("高光配置包含多个 JSON 值")
		}
	}
	if config.ModelExecution == string(domain.ModelExecutionCloud) && (config.SecretRevision != "" || config.LocalVision.SecretRevision != "") {
		return HighlightConfig{}, false, false, fmt.Errorf("云端高光配置不得引用本机秘密修订")
	}
	set, visionSet := false, false
	if config.SecretRevision != "" {
		if m.secrets == nil {
			return HighlightConfig{}, false, false, secret.ErrSecretUnavailable
		}
		set, err = m.secrets.Status(ctx, config.SecretRevision)
		if err != nil {
			return HighlightConfig{}, false, false, err
		}
	}
	if config.LocalVision.SecretRevision != "" {
		if m.secrets == nil {
			return HighlightConfig{}, false, false, secret.ErrSecretUnavailable
		}
		visionSet, err = m.secrets.Status(ctx, config.LocalVision.SecretRevision)
		if err != nil {
			return HighlightConfig{}, false, false, err
		}
	}
	return config, set, visionSet, nil
}

// Save creates a monotonically increasing public version. Empty local API keys
// are valid; blank input retains an existing immutable revision, while non-empty
// input creates a new revision. Cloud saves never persist a device-local key.
func (m *HighlightConfigManager) Save(ctx context.Context, incoming HighlightConfig, apiKey string) (HighlightConfig, bool, error) {
	config, set, _, err := m.SaveWithKeys(ctx, incoming, apiKey, "")
	return config, set, err
}

func (m *HighlightConfigManager) SaveWithKeys(ctx context.Context, incoming HighlightConfig, apiKey, localVisionAPIKey string) (HighlightConfig, bool, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, _, _, err := m.loadStatusLocked(ctx)
	if err != nil {
		return HighlightConfig{}, false, false, err
	}
	if existing.Version == int64(^uint64(0)>>1) {
		return HighlightConfig{}, false, false, fmt.Errorf("高光配置版本已耗尽")
	}
	incoming.Version = existing.Version + 1
	incoming.Scoring.Provider = strings.ToLower(strings.TrimSpace(incoming.Scoring.Provider))
	incoming.Scoring.BaseURL = strings.TrimRight(strings.TrimSpace(incoming.Scoring.BaseURL), "/")
	incoming.Scoring.Model = strings.TrimSpace(incoming.Scoring.Model)
	incoming.LocalVision.BaseURL = strings.TrimRight(strings.TrimSpace(incoming.LocalVision.BaseURL), "/")
	incoming.LocalVision.Model = strings.TrimSpace(incoming.LocalVision.Model)
	incoming.SecretRevision = ""
	incoming.LocalVision.SecretRevision = ""
	if incoming.ModelExecution == string(domain.ModelExecutionLocal) && existing.ModelExecution == string(domain.ModelExecutionLocal) {
		incoming.SecretRevision = existing.SecretRevision
		incoming.LocalVision.SecretRevision = existing.LocalVision.SecretRevision
	}
	if !domain.IsAudioTextAnalysis(domain.AnalysisChain(incoming.AnalysisChain)) {
		return HighlightConfig{}, false, false, fmt.Errorf("新任务必须显式保存 audio_text_v1 或 audio_text_stream_v1 配置")
	}
	if err := incoming.Validate(); err != nil {
		return HighlightConfig{}, false, false, err
	}
	plain := []byte(strings.TrimSpace(apiKey))
	defer clear(plain)
	visionPlain := []byte(strings.TrimSpace(localVisionAPIKey))
	defer clear(visionPlain)
	if incoming.ModelExecution == string(domain.ModelExecutionCloud) && (len(plain) > 0 || len(visionPlain) > 0) {
		return HighlightConfig{}, false, false, fmt.Errorf("云端高光模型密钥仅由服务器管理")
	}
	set := false
	if len(plain) > 0 {
		if m.secrets == nil {
			return HighlightConfig{}, false, false, secret.ErrSecretUnavailable
		}
		revision, err := secret.NewSecretRevision()
		if err != nil {
			return HighlightConfig{}, false, false, err
		}
		if err := m.secrets.Put(ctx, revision, plain); err != nil {
			return HighlightConfig{}, false, false, err
		}
		incoming.SecretRevision = revision
		set = true
	} else if incoming.SecretRevision != "" {
		if m.secrets == nil {
			return HighlightConfig{}, false, false, secret.ErrSecretUnavailable
		}
		set, err = m.secrets.Status(ctx, incoming.SecretRevision)
		if err != nil {
			return HighlightConfig{}, false, false, err
		}
		if !set {
			return HighlightConfig{}, false, false, fmt.Errorf("高光 API Key 修订不可用")
		}
	}
	visionSet := false
	if len(visionPlain) > 0 {
		if m.secrets == nil {
			return HighlightConfig{}, false, false, secret.ErrSecretUnavailable
		}
		revision, err := secret.NewSecretRevision()
		if err != nil {
			return HighlightConfig{}, false, false, err
		}
		if err := m.secrets.Put(ctx, revision, visionPlain); err != nil {
			return HighlightConfig{}, false, false, err
		}
		incoming.LocalVision.SecretRevision = revision
		visionSet = true
	} else if incoming.LocalVision.SecretRevision != "" {
		if m.secrets == nil {
			return HighlightConfig{}, false, false, secret.ErrSecretUnavailable
		}
		visionSet, err = m.secrets.Status(ctx, incoming.LocalVision.SecretRevision)
		if err != nil {
			return HighlightConfig{}, false, false, err
		}
		if !visionSet {
			return HighlightConfig{}, false, false, fmt.Errorf("本地视觉 API Key 修订不可用")
		}
	}
	if err := writeHighlightConfigAtomic(m.path, incoming); err != nil {
		return HighlightConfig{}, false, false, err
	}
	return incoming, set, visionSet, nil
}

// Snapshot freezes a saved audio-text configuration for a new task. Legacy
// cloud configuration remains readable but cannot silently start a new visual task.
func (m *HighlightConfigManager) Snapshot(ctx context.Context) (HighlightConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	config, set, visionSet, err := m.loadStatusLocked(ctx)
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
	if config.ModelExecution == string(domain.ModelExecutionLocal) && config.SecretRevision != "" && !set {
		return HighlightConfig{}, fmt.Errorf("高光 API Key 未设置或不可用")
	}
	if config.LocalVision.Enabled && config.LocalVision.SecretRevision != "" && !visionSet {
		return HighlightConfig{}, fmt.Errorf("本地视觉 API Key 未设置或不可用")
	}
	return config, nil
}

// ResolveSecret reads only the local task snapshot's fixed revision. Cloud
// execution never resolves a device-local or server provider secret here.
func (m *HighlightConfigManager) ResolveSecret(ctx context.Context, snapshot HighlightConfig) ([]byte, error) {
	if err := snapshot.Validate(); err != nil {
		return nil, err
	}
	if snapshot.Version < 1 {
		return nil, fmt.Errorf("任务高光配置版本无效")
	}
	if snapshot.ModelExecution != string(domain.ModelExecutionLocal) {
		return nil, fmt.Errorf("云端高光任务不读取本机模型密钥")
	}
	if snapshot.SecretRevision == "" {
		return nil, nil
	}
	if m.secrets == nil {
		return nil, secret.ErrSecretUnavailable
	}
	plaintext, err := m.secrets.Get(ctx, snapshot.SecretRevision)
	if err != nil {
		return nil, fmt.Errorf("任务固定高光秘密修订 %s 不可用: %w", snapshot.SecretRevision, err)
	}
	return plaintext, nil
}

func (m *HighlightConfigManager) ResolveLocalVisionSecret(ctx context.Context, snapshot HighlightConfig) ([]byte, error) {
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
		return nil, secret.ErrSecretUnavailable
	}
	plaintext, err := m.secrets.Get(ctx, snapshot.LocalVision.SecretRevision)
	if err != nil {
		return nil, fmt.Errorf("任务固定本地视觉秘密修订 %s 不可用: %w", snapshot.LocalVision.SecretRevision, err)
	}
	return plaintext, nil
}

func writeHighlightConfigAtomic(path string, config HighlightConfig) error {
	data, err := json.Marshal(config)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".highlight-config-*.tmp")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return replaceHighlightConfigFile(tmp, path)
}
