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
)

type ConfigManager struct {
	path    string
	secrets SecretStore
	mu      sync.Mutex
}

func NewConfigManager(dataRoot string, secrets SecretStore) *ConfigManager {
	return &ConfigManager{path: filepath.Join(dataRoot, "highlight-config.json"), secrets: secrets}
}

func (m *ConfigManager) Path() string { return m.path }

// Load returns the public configuration and current secret status. A missing
// file yields defaults with version zero; no plaintext key is ever read here.
func (m *ConfigManager) Load(ctx context.Context) (Config, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadLocked(ctx)
}

func (m *ConfigManager) loadLocked(ctx context.Context) (Config, bool, error) {
	config := DefaultConfig()
	data, err := os.ReadFile(m.path)
	if err != nil && !os.IsNotExist(err) {
		return Config{}, false, err
	}
	if err == nil {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&config); err != nil {
			return Config{}, false, fmt.Errorf("高光配置解析失败: %w", err)
		}
		var extra any
		if err := decoder.Decode(&extra); !errorsIsEOF(err) {
			return Config{}, false, fmt.Errorf("高光配置包含多个 JSON 值")
		}
	}
	if config.SecretRevision == "" {
		return config, false, nil
	}
	if m.secrets == nil {
		return Config{}, false, ErrSecretUnavailable
	}
	set, err := m.secrets.Status(ctx, config.SecretRevision)
	if err != nil {
		return Config{}, false, err
	}
	return config, set, nil
}

func errorsIsEOF(err error) bool { return err == io.EOF }

// Save validates the complete public configuration before touching the secret
// store. A blank key retains the old immutable revision; a new key creates a
// new revision. Existing public configuration is never partially updated.
func (m *ConfigManager) Save(ctx context.Context, incoming Config, apiKey string) (Config, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, _, err := m.loadLocked(ctx)
	if err != nil {
		return Config{}, false, err
	}
	incoming.Version = existing.Version + 1
	incoming.SecretRevision = existing.SecretRevision
	incoming.Scoring.Provider = strings.ToLower(strings.TrimSpace(incoming.Scoring.Provider))
	incoming.Scoring.BaseURL = strings.TrimRight(strings.TrimSpace(incoming.Scoring.BaseURL), "/")
	incoming.Scoring.Model = strings.TrimSpace(incoming.Scoring.Model)
	if err := incoming.Validate(); err != nil {
		return Config{}, false, err
	}
	if m.secrets == nil {
		return Config{}, false, ErrSecretUnavailable
	}
	plain := []byte(strings.TrimSpace(apiKey))
	if len(plain) > 0 {
		defer clear(plain)
		revision, err := NewSecretRevision()
		if err != nil {
			return Config{}, false, err
		}
		if err := m.secrets.Put(ctx, revision, plain); err != nil {
			return Config{}, false, err
		}
		incoming.SecretRevision = revision
	} else {
		if incoming.SecretRevision == "" {
			return Config{}, false, fmt.Errorf("高光 API Key 未设置")
		}
		set, err := m.secrets.Status(ctx, incoming.SecretRevision)
		if err != nil {
			return Config{}, false, err
		}
		if !set {
			return Config{}, false, fmt.Errorf("高光 API Key 修订不可用")
		}
	}
	if err := writeConfigAtomic(m.path, incoming); err != nil {
		return Config{}, false, err
	}
	return incoming, true, nil
}

// Snapshot freezes the current public version for a new task and verifies its
// fixed secret revision before any media or model work starts.
func (m *ConfigManager) Snapshot(ctx context.Context) (Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	config, set, err := m.loadLocked(ctx)
	if err != nil {
		return Config{}, err
	}
	if config.Version < 1 {
		return Config{}, fmt.Errorf("高光模型配置尚未保存")
	}
	if err := config.Validate(); err != nil {
		return Config{}, err
	}
	if !set || config.SecretRevision == "" {
		return Config{}, fmt.Errorf("高光 API Key 未设置或不可用")
	}
	return config, nil
}

// ResolveSecret uses only the revision embedded in the task snapshot. Later
// global edits cannot redirect an existing task to another key.
func (m *ConfigManager) ResolveSecret(ctx context.Context, snapshot Config) ([]byte, error) {
	if err := snapshot.Validate(); err != nil {
		return nil, err
	}
	if snapshot.Version < 1 || snapshot.SecretRevision == "" {
		return nil, fmt.Errorf("任务高光配置版本或秘密修订无效")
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

func writeConfigAtomic(path string, config Config) error {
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
	return atomicReplace(tmp, path)
}
