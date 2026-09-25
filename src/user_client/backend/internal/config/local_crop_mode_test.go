package config

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLocalCropModesRoundTripAndMerge(t *testing.T) {
	for _, mode := range []string{"full", "window", "shuffle"} {
		t.Run("mode_"+mode, func(t *testing.T) {
			cfg := Default()
			cfg.Clip.Cropping.Mode = mode
			cfg.Clip.Cropping.WindowDurationSec = RangeF{3, 5}
			path := filepath.Join(t.TempDir(), "config.json")
			if err := cfg.Save(path); err != nil {
				t.Fatal(err)
			}
			local, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if local.Clip.Cropping.Mode != mode || !local.CoreEmpty() {
				t.Fatalf("saved local mode lost or server settings leaked: %+v", local.Clip)
			}
			if errs := local.ValidateForSave(); len(errs) != 0 {
				t.Fatal(errs)
			}
			for _, remoteMode := range []string{"full", "window", "shuffle"} {
				core := DefaultCoreProfile()
				core.Clip.Cropping.Mode = remoteMode
				core.Clip.Cropping.ShuffleSegmentCount = RangeF{2, 3}
				core.Clip.Transition.Probability = .73
				before := *core
				merged := MergeCore(local, core)
				want := mode
				if merged.Clip.Cropping.Mode != want || merged.Clip.Cropping.WindowDurationSec != (RangeF{3, 5}) {
					t.Fatalf("local=%q remote=%q merged=%+v", mode, remoteMode, merged.Clip.Cropping)
				}
				if merged.Clip.Transition != core.Clip.Transition || merged.Clip.Cropping.ShuffleSegmentCount != core.Clip.Cropping.ShuffleSegmentCount {
					t.Fatal("local mode changed server-owned settings")
				}
				if !reflect.DeepEqual(*core, before) {
					t.Fatal("merge mutated remote profile")
				}
				merged.ZeroizeCore()
				if !merged.CoreEmpty() || merged.Clip.Cropping.Mode != want {
					t.Fatal("zeroization lost local mode")
				}
			}
		})
	}
}

func TestLegacyLocalCropModeMigratesToFull(t *testing.T) {
	raw, _ := MarshalLocal(Default())
	var object map[string]any
	json.Unmarshal(raw, &object)
	delete(object["clip"].(map[string]any)["cropping"].(map[string]any), "mode")
	raw, _ = json.Marshal(object)
	cfg, err := DecodeLocal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Clip.Cropping.Mode != "full" {
		t.Fatal("missing mode must default to full")
	}
	// 「跟随服务端」移除前的空串遗留值同样迁移为 full
	raw, _ = MarshalLocal(Default())
	json.Unmarshal(raw, &object)
	object["clip"].(map[string]any)["cropping"].(map[string]any)["mode"] = ""
	raw, _ = json.Marshal(object)
	cfg, err = DecodeLocal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Clip.Cropping.Mode != "full" {
		t.Fatal("legacy empty mode must migrate to full")
	}
	core := DefaultCoreProfile()
	core.Clip.Cropping.Mode = "shuffle"
	if MergeCore(cfg, core).Clip.Cropping.Mode != "full" {
		t.Fatal("local mode must win over server profile")
	}
	// Remote profiles must not receive the local compatibility migration.
	raw, _ = json.Marshal(core)
	json.Unmarshal(raw, &object)
	delete(object["clip"].(map[string]any)["cropping"].(map[string]any), "mode")
	raw, _ = json.Marshal(object)
	if RequireFullSchema(raw) == nil {
		t.Fatal("remote profile unexpectedly accepts missing mode")
	}
}

func TestInvalidLocalCropModeRejected(t *testing.T) {
	for _, value := range []any{"invalid", "FULL", " full ", nil, 2, true} {
		raw, _ := MarshalLocal(Default())
		var object map[string]any
		json.Unmarshal(raw, &object)
		object["clip"].(map[string]any)["cropping"].(map[string]any)["mode"] = value
		raw, _ = json.Marshal(object)
		if _, err := DecodeLocal(raw); err == nil {
			t.Fatalf("invalid mode accepted: %#v", value)
		}
	}
	cfg := Default()
	cfg.ZeroizeCore()
	cfg.Clip.Cropping.Mode = "invalid"
	if !hasField(cfg.ValidateForSave(), "clip.cropping.mode") {
		t.Fatal("save accepted invalid local mode")
	}
}
