package config

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalMediaProjectionAndRemoteMatrix(t *testing.T) {
	local, remote := Default(), DefaultCoreProfile()
	local.Master.Bookends = BookendsCfg{IntroEnabled: true, IntroPath: "intro.mp4"}
	local.Overlay.TemplateFusion = TemplateFusionCfg{Enabled: true, Mode: "mode2", SkipSeconds: 0, Opacity: .75}
	remote.Master.Bookends = BookendsCfg{OutroEnabled: true, OutroPath: "remote.mp4"}
	remote.Overlay.TemplateFusion = TemplateFusionCfg{Mode: "mode1", SkipSeconds: 10, Opacity: .2}
	remote.Dedup.DisplayMatrix.ZeroKeyValues = true
	merged := MergeCore(local, remote)
	if merged.Master.Bookends != local.Master.Bookends || merged.Overlay.TemplateFusion != local.Overlay.TemplateFusion ||
		!merged.Dedup.DisplayMatrix.ZeroKeyValues {
		t.Fatal("incorrect local/remote ownership")
	}
	raw, err := MarshalLocal(merged)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "display_matrix") || strings.Contains(string(raw), "remote.mp4") {
		t.Fatal("remote core leaked into local snapshot")
	}
	loaded, err := DecodeLocal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.CoreEmpty() || loaded.Master.Bookends != local.Master.Bookends || loaded.Overlay.TemplateFusion != local.Overlay.TemplateFusion {
		t.Fatal("local snapshot lost media")
	}
	merged.ZeroizeCore()
	if !merged.CoreEmpty() || merged.Master.Bookends != local.Master.Bookends {
		t.Fatal("zeroize lost local selection")
	}
	// Explicit local OFF must not be overridden by a remote ON.
	remote.Master.Bookends.IntroEnabled = true
	remote.Overlay.TemplateFusion.Enabled = true
	local.Master.Bookends = BookendsCfg{}
	local.Overlay.TemplateFusion.Enabled = false
	merged = MergeCore(local, remote)
	if merged.Master.Bookends.IntroEnabled || merged.Overlay.TemplateFusion.Enabled {
		t.Fatal("local OFF was ignored")
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := loaded.Save(path); err != nil {
		t.Fatal(err)
	}
	back, err := Load(path)
	if err != nil || back.Master.Bookends != loaded.Master.Bookends {
		t.Fatalf("save/load: %v", err)
	}
}

func TestOldLocalConfigAndTaskSnapshotMediaDefaults(t *testing.T) {
	raw, _ := MarshalLocal(Default())
	var old map[string]any
	json.Unmarshal(raw, &old)
	delete(old["master"].(map[string]any), "bookends")
	delete(old["overlay"].(map[string]any), "template_fusion")
	raw, _ = json.Marshal(old)
	local, err := DecodeLocal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if local.Master.Bookends != (BookendsCfg{}) || local.Overlay.TemplateFusion != (TemplateFusionCfg{Mode: "mode1", SkipSeconds: 5, Opacity: .5}) || !local.CoreEmpty() {
		t.Fatal("bad old snapshot defaults")
	}
	for _, invalid := range []any{nil, map[string]any{"intro_enabled": true}} {
		old["master"].(map[string]any)["bookends"] = invalid
		raw, _ = json.Marshal(old)
		if _, err := DecodeLocal(raw); err == nil {
			t.Fatal("partial/null group accepted")
		}
	}
}

func TestLocalMediaDraftSaveAndRunValidation(t *testing.T) {
	raw, _ := MarshalLocal(Default())
	local, err := DecodeLocal(raw)
	if err != nil {
		t.Fatal(err)
	}
	local.Master.Bookends.IntroEnabled = true
	if errs := local.ValidateForSave(); len(errs) != 0 {
		t.Fatalf("draft rejected: %v", errs)
	}
	if !hasField(local.Validate(), "master.bookends.intro_path") {
		t.Fatal("missing media must block run even after core zeroize")
	}
	local.Overlay.TemplateFusion.Mode = "other"
	if !hasField(local.ValidateForSave(), "overlay.template_fusion.mode") {
		t.Fatal("invalid mode accepted")
	}
}
