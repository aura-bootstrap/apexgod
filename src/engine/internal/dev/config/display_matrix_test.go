package config_test

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/config/configfixture"
)

func TestDisplayMatrixDefaultsCompatibilityAndRoundTrip(t *testing.T) {
	// 旧完整配方(夹具)默认开;生产默认秘方已清空,显示矩阵随之默认关。
	if !configfixture.FullConfig().Dedup.DisplayMatrix.ZeroKeyValues {
		t.Fatal("fixture recipe must default on")
	}
	if config.Default().Dedup.DisplayMatrix.ZeroKeyValues {
		t.Fatal("production default must clear secret recipe")
	}
	for _, original := range []any{configfixture.FullConfig(), configfixture.FullCoreProfile()} {
		raw, _ := json.Marshal(original)
		var obj map[string]any
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatal(err)
		}
		delete(obj["dedup"].(map[string]any), "display_matrix")
		raw, _ = json.Marshal(obj)
		if err := config.RequireFullSchema(raw); err != nil {
			t.Fatal(err)
		}
		var cfg config.Config
		if err := config.DecodeStrict(raw, &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.Dedup.DisplayMatrix.ZeroKeyValues {
			t.Fatal("legacy config enabled matrix")
		}
		var core config.CoreProfile
		if _, ok := original.(*config.CoreProfile); ok {
			if err := config.DecodeStrict(raw, &core); err != nil {
				t.Fatal(err)
			}
			if core.Dedup.DisplayMatrix.ZeroKeyValues {
				t.Fatal("legacy core enabled matrix")
			}
		}
	}
	path := filepath.Join(t.TempDir(), "config.json")
	for _, enabled := range []bool{true, false} {
		cfg := configfixture.FullConfig()
		cfg.Dedup.DisplayMatrix.ZeroKeyValues = enabled
		if err := cfg.Save(path); err != nil {
			t.Fatal(err)
		}
		got, err := config.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if got.Dedup.DisplayMatrix.ZeroKeyValues != enabled {
			t.Fatal("toggle lost")
		}
	}
}

func TestDisplayMatrixStrictSchema(t *testing.T) {
	for _, value := range []any{nil, map[string]any{},
		map[string]any{"zero_key_values": true, "typo": false}, map[string]any{"zero_key_values": "true"}} {
		raw, _ := json.Marshal(config.Default())
		var obj map[string]any
		json.Unmarshal(raw, &obj)
		obj["dedup"].(map[string]any)["display_matrix"] = value
		raw, _ = json.Marshal(obj)
		var got config.Config
		if config.RequireFullSchema(raw) == nil && config.DecodeStrict(raw, &got) == nil {
			t.Fatalf("bad value accepted: %#v", value)
		}
	}
}