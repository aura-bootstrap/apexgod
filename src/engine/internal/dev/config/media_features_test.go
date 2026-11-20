package config

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func oldFeatureSnapshot(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	if err = json.Unmarshal(raw, &object); err != nil {
		t.Fatal(err)
	}
	delete(object["master"].(map[string]any), "bookends")
	delete(object["overlay"].(map[string]any), "template_fusion")
	raw, err = json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestOldConfigAndTaskSnapshotsDefaultMediaFeaturesOff(t *testing.T) {
	raw := oldFeatureSnapshot(t, Default())
	if err := RequireFullSchema(raw); err != nil {
		t.Fatalf("old complete schema rejected: %v", err)
	}
	var snapshot Config
	if err := DecodeStrict(raw, &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.Master.Bookends != (BookendsCfg{}) {
		t.Fatalf("old snapshot enables bookends: %+v", snapshot.Master.Bookends)
	}
	wantFusion := TemplateFusionCfg{Mode: "mode1", SkipSeconds: 5, Opacity: .5}
	if snapshot.Overlay.TemplateFusion != wantFusion {
		t.Fatalf("fusion defaults: %+v", snapshot.Overlay.TemplateFusion)
	}
	p := filepath.Join(t.TempDir(), "old-config.json")
	if err := os.WriteFile(p, raw, 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Overlay.TemplateFusion != wantFusion {
		t.Fatalf("Load lost compatibility defaults: %+v", loaded.Overlay.TemplateFusion)
	}
	var core CoreProfile
	if err := DecodeStrict(oldFeatureSnapshot(t, DefaultCoreProfile()), &core); err != nil {
		t.Fatal(err)
	}
	if core.Overlay.TemplateFusion != wantFusion {
		t.Fatalf("CoreProfile defaults: %+v", core.Overlay.TemplateFusion)
	}
}

func TestMediaFeaturesRoundTripPreservesExplicitZeroDelay(t *testing.T) {
	cfg := Default()
	cfg.Master.Bookends = BookendsCfg{true, `E:\素材\片头.mov`, true, `E:\素材\片尾.mp4`}
	cfg.Overlay.TemplateFusion = TemplateFusionCfg{true, "mode2", 0, 1}
	p := filepath.Join(t.TempDir(), "config.json")
	if err := cfg.Save(p); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Master.Bookends != cfg.Master.Bookends || got.Overlay.TemplateFusion != cfg.Overlay.TemplateFusion {
		t.Fatalf("media settings changed during round trip: %+v / %+v", got.Master.Bookends, got.Overlay.TemplateFusion)
	}
	if errs := got.Validate(); len(errs) != 0 {
		t.Fatalf("valid settings rejected: %+v", errs)
	}
}

func TestFeatureCompatibilityDoesNotAcceptPartialOrUnknownSettings(t *testing.T) {
	for _, tc := range []struct {
		name, group string
		value       any
	}{
		{"partial bookends", "bookends", map[string]any{"intro_enabled": false}},
		{"null bookends", "bookends", nil},
		{"unknown bookend key", "bookends", map[string]any{"intro_enabled": false, "intro_path": "", "outro_enabled": false, "outro_path": "", "bad": true}},
		{"partial fusion", "template_fusion", map[string]any{"enabled": false}},
		{"null fusion", "template_fusion", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var object map[string]any
			if err := json.Unmarshal(oldFeatureSnapshot(t, Default()), &object); err != nil {
				t.Fatal(err)
			}
			domain := "master"
			if tc.group == "template_fusion" {
				domain = "overlay"
			}
			object[domain].(map[string]any)[tc.group] = tc.value
			raw, err := json.Marshal(object)
			if err != nil {
				t.Fatal(err)
			}
			if err := RequireFullSchema(raw); err == nil {
				t.Fatal("incomplete/unknown feature schema accepted")
			}
		})
	}
	var object map[string]any
	if err := json.Unmarshal(oldFeatureSnapshot(t, Default()), &object); err != nil {
		t.Fatal(err)
	}
	object["unknown"] = true
	raw, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	var cfg Config
	if err := DecodeStrict(raw, &cfg); err == nil {
		t.Fatal("unknown top-level field accepted after normalization")
	}
}

func TestMediaFeaturesValidation(t *testing.T) {
	tests := []struct {
		name, field string
		edit        func(*Config)
	}{
		{"missing intro", "master.bookends.intro_path", func(c *Config) { c.Master.Bookends.IntroEnabled = true }},
		{"blank outro", "master.bookends.outro_path", func(c *Config) { c.Master.Bookends.OutroEnabled = true; c.Master.Bookends.OutroPath = "  " }},
		{"invalid template mode", "overlay.template_fusion.mode", func(c *Config) { c.Overlay.TemplateFusion.Mode = "invalid" }},
		{"negative delay", "overlay.template_fusion.skip_seconds", func(c *Config) { c.Overlay.TemplateFusion.SkipSeconds = -1 }},
		{"nan delay", "overlay.template_fusion.skip_seconds", func(c *Config) { c.Overlay.TemplateFusion.SkipSeconds = math.NaN() }},
		{"infinite delay", "overlay.template_fusion.skip_seconds", func(c *Config) { c.Overlay.TemplateFusion.SkipSeconds = math.Inf(1) }},
		{"zero opacity enabled", "overlay.template_fusion.opacity", func(c *Config) { c.Overlay.TemplateFusion.Enabled = true; c.Overlay.TemplateFusion.Opacity = 0 }},
		{"excess opacity", "overlay.template_fusion.opacity", func(c *Config) { c.Overlay.TemplateFusion.Opacity = 1.01 }},
		{"negative opacity", "overlay.template_fusion.opacity", func(c *Config) { c.Overlay.TemplateFusion.Opacity = -.01 }},
		{"nan opacity", "overlay.template_fusion.opacity", func(c *Config) { c.Overlay.TemplateFusion.Opacity = math.NaN() }},
		{"infinite opacity", "overlay.template_fusion.opacity", func(c *Config) { c.Overlay.TemplateFusion.Opacity = math.Inf(-1) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			tc.edit(c)
			if errs := c.Validate(); !hasField(errs, tc.field) {
				t.Fatalf("expected %s, got %+v", tc.field, errs)
			}
		})
	}
	if errs := Default().Validate(); len(errs) != 0 {
		t.Fatalf("disabled features require resources: %+v", errs)
	}
}
