package cardkey

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func sampleLocalGenerationConfig() LocalGenerationConfig {
	config := DefaultLocalGenerationConfig()
	config.Version = 7
	config.Provider = LocalProviderConfig{
		Endpoint: "http://127.0.0.1:18093",
		Model:    "minimax-h3",
		APIKey:   "sk-local-developer-key",
	}
	return config
}

func TestLocalGenerationConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()
	want := sampleLocalGenerationConfig()
	if err := SaveLocalGenerationConfig(dir, want); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := LoadLocalGenerationConfig(dir)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round-trip mismatch:\n got %+v\nwant %+v", got, want)
	}
	// 密钥须原样落盘(开发者就地手编可读),不经掩码。
	if got.Provider.APIKey != "sk-local-developer-key" {
		t.Fatalf("api_key not persisted verbatim: %q", got.Provider.APIKey)
	}
}

func TestLocalGenerationConfigMissingWritesDefault(t *testing.T) {
	dir := t.TempDir()
	got, err := LoadLocalGenerationConfig(dir)
	if err != nil {
		t.Fatalf("load on empty dir: %v", err)
	}
	want := DefaultLocalGenerationConfig()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("missing-file load should return defaults:\n got %+v\nwant %+v", got, want)
	}
	if _, err := os.Stat(LocalGenerationConfigPath(dir)); err != nil {
		t.Fatalf("default config should be written on first load: %v", err)
	}
	if got.Provider.Endpoint != "" || got.Provider.APIKey != "" {
		t.Fatalf("default provider must be empty (awaiting developer input): %+v", got.Provider)
	}
}

func TestLocalGenerationConfigValidateRejects(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*LocalGenerationConfig)
	}{
		{"版本非正", func(c *LocalGenerationConfig) { c.Version = 0 }},
		{"占位符缺失", func(c *LocalGenerationConfig) { c.UI.PromptPlaceholder = "" }},
		{"分辨率不支持", func(c *LocalGenerationConfig) { c.Resolutions = []string{"8K"} }},
		{"时长越界", func(c *LocalGenerationConfig) { c.DurationSeconds = V3DurationConfig{Min: 1, Max: 99, Default: 50} }},
		{"默认输出不在允许列表", func(c *LocalGenerationConfig) { c.DefaultOutputResolution = "8K" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config := DefaultLocalGenerationConfig()
			tc.mutate(&config)
			if err := config.Validate(); !errors.Is(err, ErrLocalGenerationConfig) {
				t.Fatalf("Validate want ErrLocalGenerationConfig got %v", err)
			}
			if err := SaveLocalGenerationConfig(t.TempDir(), config); !errors.Is(err, ErrLocalGenerationConfig) {
				t.Fatalf("Save should refuse invalid config, got %v", err)
			}
		})
	}
}

func TestLocalGenerationConfigToV3ConfigProjection(t *testing.T) {
	config := sampleLocalGenerationConfig()
	v3, err := config.ToV3Config()
	if err != nil {
		t.Fatalf("ToV3Config: %v", err)
	}
	if v3.ContractVersion != V3ContractVersion {
		t.Fatalf("contract_version=%d want %d", v3.ContractVersion, V3ContractVersion)
	}
	if len(v3.Templates) != 0 {
		t.Fatalf("dev templates come from local repository, want empty got %v", v3.Templates)
	}
	if !reflect.DeepEqual(v3.Resolutions, config.Resolutions) {
		t.Fatalf("resolutions not projected: %v", v3.Resolutions)
	}
	if v3.ResolutionCredits["1080p"] != config.ResolutionCredits["1080p"] {
		t.Fatalf("credits not projected: %v", v3.ResolutionCredits)
	}
	if v3.Client.UI.PromptPlaceholder != config.UI.PromptPlaceholder || v3.Client.UI.AutoDownload != config.UI.AutoDownload {
		t.Fatalf("ui not projected: %+v", v3.Client.UI)
	}
	if v3.DefaultOutputResolution != config.DefaultOutputResolution {
		t.Fatalf("default_output_resolution not projected: %q", v3.DefaultOutputResolution)
	}
}

func TestLocalGenerationConfigRejectsUnknownField(t *testing.T) {
	dir := t.TempDir()
	raw, err := json.Marshal(DefaultLocalGenerationConfig())
	if err != nil {
		t.Fatalf("marshal default: %v", err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	obj["unexpected_field"] = json.RawMessage(`true`)
	polluted, err := json.Marshal(obj)
	if err != nil {
		t.Fatalf("remarshal: %v", err)
	}
	if err := os.WriteFile(LocalGenerationConfigPath(dir), polluted, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := LoadLocalGenerationConfig(dir); !errors.Is(err, ErrLocalGenerationConfig) {
		t.Fatalf("unknown field want ErrLocalGenerationConfig got %v", err)
	}
}

func TestLocalGenerationConfigPathInDataRoot(t *testing.T) {
	dir := t.TempDir()
	if got := LocalGenerationConfigPath(dir); got != filepath.Join(dir, "generation-config.json") {
		t.Fatalf("config path=%q", got)
	}
}
