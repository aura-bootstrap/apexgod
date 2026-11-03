package config

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestDisplayMatrixDefaultsCompatibilityAndRoundTrip(t *testing.T) {
	if !Default().Dedup.DisplayMatrix.ZeroKeyValues {
		t.Fatal("must default on")
	}
	for _, original := range []any{Default(), DefaultCoreProfile()} {
		raw, _ := json.Marshal(original)
		var obj map[string]any
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatal(err)
		}
		delete(obj["dedup"].(map[string]any), "display_matrix")
		raw, _ = json.Marshal(obj)
		if err := RequireFullSchema(raw); err != nil {
			t.Fatal(err)
		}
		var cfg Config
		if err := DecodeStrict(raw, &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.Dedup.DisplayMatrix.ZeroKeyValues {
			t.Fatal("legacy config enabled matrix")
		}
		var core CoreProfile
		if _, ok := original.(*CoreProfile); ok {
			if err := DecodeStrict(raw, &core); err != nil {
				t.Fatal(err)
			}
			if core.Dedup.DisplayMatrix.ZeroKeyValues {
				t.Fatal("legacy core enabled matrix")
			}
		}
	}
	path := filepath.Join(t.TempDir(), "config.json")
	for _, enabled := range []bool{true, false} {
		cfg := Default()
		cfg.Dedup.DisplayMatrix.ZeroKeyValues = enabled
		if err := cfg.Save(path); err != nil {
			t.Fatal(err)
		}
		got, err := Load(path)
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
		raw, _ := json.Marshal(Default())
		var obj map[string]any
		json.Unmarshal(raw, &obj)
		obj["dedup"].(map[string]any)["display_matrix"] = value
		raw, _ = json.Marshal(obj)
		var got Config
		if RequireFullSchema(raw) == nil && DecodeStrict(raw, &got) == nil {
			t.Fatalf("bad value accepted: %#v", value)
		}
	}
}
