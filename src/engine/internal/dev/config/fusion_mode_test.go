package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFusionModeMigrationAndRoundTrip(t *testing.T) {
	for _, tc := range []struct{ directory, mode string }{
		{`E:\missing\【特制模版】纯净无噪点`, "mode1"},
		{`E:\missing\【特制模版】带中间噪点\`, "mode2"},
		{"/missing/【特制模版】带中间噪点", "mode2"},
		{"https://example.invalid/templates", "mode1"},
		{"", "mode1"},
	} {
		t.Run(tc.directory, func(t *testing.T) {
			raw, _ := json.Marshal(Default())
			var obj map[string]any
			json.Unmarshal(raw, &obj)
			obj["overlay"].(map[string]any)["template_fusion"] = map[string]any{"enabled": true, "directory": tc.directory, "skip_seconds": 2.5, "opacity": .7}
			raw, _ = json.Marshal(obj)
			if err := RequireFullSchema(raw); err != nil {
				t.Fatal(err)
			}
			var cfg Config
			if err := DecodeStrict(raw, &cfg); err != nil {
				t.Fatal(err)
			}
			want := TemplateFusionCfg{Enabled: true, Mode: tc.mode, SkipSeconds: 2.5, Opacity: .7}
			if cfg.Overlay.TemplateFusion != want {
				t.Fatalf("migration: %+v", cfg.Overlay.TemplateFusion)
			}
			if errs := cfg.Validate(); len(errs) != 0 {
				t.Fatal(errs)
			}
			saved, _ := json.Marshal(cfg)
			if strings.Contains(string(saved), `"directory"`) {
				t.Fatal("external directory survived migration")
			}
			if err := RequireFullSchema(saved); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFusionModePartialUpdatesAndStrictValues(t *testing.T) {
	c := TemplateFusionCfg{Enabled: true, Mode: "mode2", SkipSeconds: 3, Opacity: .6}
	if err := json.Unmarshal([]byte(`{"opacity":0.8}`), &c); err != nil {
		t.Fatal(err)
	}
	if c.Mode != "mode2" || c.SkipSeconds != 3 || c.Opacity != .8 {
		t.Fatalf("partial update reset settings: %+v", c)
	}
	if err := json.Unmarshal([]byte(`{"mode":"mode2","directory":"ignored"}`), &c); err != nil {
		t.Fatal(err)
	}
	if c.Mode != "mode2" {
		t.Fatal("legacy directory overrode explicit mode")
	}
	if err := json.Unmarshal([]byte(`{"mod":"mode1"}`), &c); err == nil {
		t.Fatal("unknown field accepted")
	}
	for _, mode := range []string{"", "../mode1", "other", `E:\external`} {
		cfg := Default()
		cfg.Overlay.TemplateFusion.Mode = mode
		if !hasField(cfg.ValidateForSave(), "overlay.template_fusion.mode") {
			t.Fatalf("invalid mode accepted: %q", mode)
		}
	}
}
