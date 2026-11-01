package cardkey

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

type v3ConfigGuard interface {
	fetchV3(context.Context, string, int64) (*V3Config, *V3ConfigRef, error)
	GenerationEnvelope(context.Context, string, *V3ConfigRef) (json.RawMessage, error)
}

type V3ConfigCache struct {
	guard  v3ConfigGuard
	path   string
	mu     sync.Mutex
	config *V3Config
	ref    *V3ConfigRef
}

type v3ConfigCacheFile struct {
	Config json.RawMessage `json:"config"`
	Ref    *V3ConfigRef    `json:"config_ref"`
}

func OpenV3ConfigCache(guard v3ConfigGuard, path string) *V3ConfigCache {
	cache := &V3ConfigCache{guard: guard, path: path}
	raw, err := os.ReadFile(path)
	if err != nil {
		return cache
	}
	var stored v3ConfigCacheFile
	if json.Unmarshal(raw, &stored) != nil || len(stored.Config) == 0 || stored.Ref == nil ||
		stored.Ref.Track != V3ConfigTrack || stored.Ref.ParamVersion < 1 || stored.Ref.ContractVersion != V3ContractVersion {
		return cache
	}
	config, err := decodeV3CachedConfig(stored.Config)
	if err != nil {
		return cache
	}
	cache.config = config
	ref := *stored.Ref
	cache.ref = &ref
	return cache
}

func decodeV3CachedConfig(plaintext []byte) (*V3Config, error) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(plaintext, &root); err != nil {
		return nil, err
	}
	defaults := map[string]any{
		"resolution_credits":         map[string]int{"480p": 1, "768P": 1, "1080p": 2, "2K": 2},
		"duration_seconds":           map[string]int{"min": 4, "max": 30, "default": 8},
		"allowed_ratios":             []string{"adaptive", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16"},
		"allowed_output_resolutions": []string{"original", "720P", "1080P", "2K", "4K"},
		"default_output_resolution":  "original",
	}
	for key, value := range defaults {
		if _, present := root[key]; present {
			continue
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		root[key] = raw
	}
	migrated, err := json.Marshal(root)
	if err != nil {
		return nil, err
	}
	return decodeV3Config(migrated)
}

func (c *V3ConfigCache) FetchV3(ctx context.Context, clientVersion string) (*V3Config, *V3ConfigRef, error) {
	return c.Get(ctx, clientVersion, true)
}

func (c *V3ConfigCache) Get(ctx context.Context, clientVersion string, refresh bool) (*V3Config, *V3ConfigRef, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !refresh && c.config != nil {
		return c.config, c.ref, nil
	}
	if c.guard == nil {
		return nil, nil, fmt.Errorf("V3 授权未配置")
	}
	var base int64
	if c.ref != nil {
		base = c.ref.ParamVersion
	}
	config, ref, err := c.guard.fetchV3(ctx, clientVersion, base)
	if err != nil {
		if c.config != nil {
			return c.config, c.ref, nil
		}
		return nil, nil, err
	}
	if config == nil {
		if c.config != nil && ref != nil && c.ref.ParamVersion == ref.ParamVersion {
			return c.config, c.ref, nil
		}
		return nil, nil, fmt.Errorf("%w: 未修改响应没有可用的本地配置", ErrV3Config)
	}
	if ref == nil || ref.Track != V3ConfigTrack || ref.ParamVersion < 1 || ref.ContractVersion != V3ContractVersion {
		return nil, nil, fmt.Errorf("%w: ConfigRef 非法", ErrV3Config)
	}
	configJSON, err := json.Marshal(config)
	if err != nil {
		return nil, nil, err
	}
	stored, err := json.Marshal(v3ConfigCacheFile{Config: configJSON, Ref: ref})
	if err != nil {
		return nil, nil, err
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o755); err != nil {
		return nil, nil, err
	}
	if err := writeFileAtomic(c.path, stored, 0o600); err != nil {
		if c.config != nil {
			return c.config, c.ref, nil
		}
		return nil, nil, err
	}
	c.config = config
	c.ref = ref
	return c.config, c.ref, nil
}

func (c *V3ConfigCache) GenerationEnvelope(ctx context.Context, clientVersion string, ref *V3ConfigRef) (json.RawMessage, error) {
	if c.guard == nil {
		return nil, fmt.Errorf("V3 授权未配置")
	}
	return c.guard.GenerationEnvelope(ctx, clientVersion, ref)
}
