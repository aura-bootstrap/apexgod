package assetclient

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func categoryDir(root, id string) string {
	switch id {
	case "template_fusion_assets", "template_fusion_metadata":
		return filepath.Join(root, "templates", id)
	default:
		return filepath.Join(root, id)
	}
}

func writeManifest(t *testing.T, root string, mutate func(*Manifest)) string {
	t.Helper()
	for _, id := range required {
		if err := os.MkdirAll(categoryDir(root, id), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	manifest := Manifest{Schema: 1, GeneratedAt: "2026-11-11T00:00:00Z", Root: root}
	for _, id := range required {
		path := filepath.Join(categoryDir(root, id), "sample.bin")
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		manifest.Entries = append(manifest.Entries, Entry{AssetID: id, Role: "asset", Path: path, Bytes: 1})
	}
	if mutate != nil {
		mutate(&manifest)
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "assets_manifest.json")
	if err = os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadResolvesCategories(t *testing.T) {
	root := filepath.Join(t.TempDir(), "assets_root")
	assets, err := Load(writeManifest(t, root, func(m *Manifest) {
		weight := filepath.Join(m.Root, "models", "whisper-asr", "model.bin")
		if err := os.MkdirAll(filepath.Dir(weight), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(weight, []byte("weight"), 0o600); err != nil {
			t.Fatal(err)
		}
		m.Entries = append(m.Entries, Entry{ModelID: "whisper-asr", Role: "weight", Path: weight, Bytes: 6})
	}))
	if err != nil {
		t.Fatal(err)
	}
	if assets.Root != root || assets.ModelsDir != filepath.Join(root, "models") ||
		assets.FontsDir != filepath.Join(root, "fonts") ||
		assets.VoicesDir != filepath.Join(root, "voices") ||
		assets.FusionDir != filepath.Join(root, "templates", "template_fusion_assets") ||
		assets.FusionMetadataDir != filepath.Join(root, "templates", "template_fusion_metadata") ||
		assets.RuntimeBinDir != filepath.Join(root, "runtime_bins") ||
		assets.FFmpegBinDir != filepath.Join(root, "runtime_bins", "ffmpeg") {
		t.Fatalf("unexpected assets: %+v", assets)
	}
}

func TestLoadDefaultHonorsEnv(t *testing.T) {
	root := filepath.Join(t.TempDir(), "assets_root")
	path := writeManifest(t, root, nil)
	t.Setenv(ManifestEnv, path)
	if _, err := LoadDefault(t.TempDir()); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultManifestPathBesideExe(t *testing.T) {
	t.Setenv(ManifestEnv, "")
	got, err := DefaultManifestPath(`W:\client`)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(`W:\client`, "assets_manifest.json"); got != want {
		t.Fatalf("DefaultManifestPath=%q want=%q", got, want)
	}
}

func TestLoadRejectsInvalidManifests(t *testing.T) {
	for name, mutate := range map[string]func(*Manifest){
		"schema":        func(m *Manifest) { m.Schema = 2 },
		"relative root": func(m *Manifest) { m.Root = "assets" },
		"unclean root":  func(m *Manifest) { m.Root += string(filepath.Separator) + "." },
		"escaping entry": func(m *Manifest) {
			m.Entries[0].Path = filepath.Join(filepath.Dir(m.Root), "outside.bin")
		},
		"relative entry": func(m *Manifest) { m.Entries[0].Path = "voices/sample.bin" },
		"unclean entry": func(m *Manifest) {
			m.Entries[0].Path += string(filepath.Separator) + "."
		},
		"negative bytes": func(m *Manifest) { m.Entries[0].Bytes = -1 },
		"invalid sha256": func(m *Manifest) { m.Entries[0].SHA256 = "not-a-digest" },
		"missing category": func(m *Manifest) {
			m.Entries = m.Entries[1:]
		},
		"weight does not satisfy asset category": func(m *Manifest) {
			m.Entries[0] = Entry{ModelID: "whisper-asr", Role: "weight", Path: filepath.Join(m.Root, "models", "whisper-asr", "model.bin"), Bytes: 1}
		},
		"empty id":          func(m *Manifest) { m.Entries[0].AssetID = "" },
		"unknown asset id":  func(m *Manifest) { m.Entries[0].AssetID = "unknown" },
		"missing role":      func(m *Manifest) { m.Entries[0].Role = "" },
		"weight missing id": func(m *Manifest) {
			m.Entries = append(m.Entries, Entry{Role: "weight", Path: filepath.Join(m.Root, "models", "whisper-asr", "model.bin"), Bytes: 1})
		},
		"weight invalid id": func(m *Manifest) {
			m.Entries = append(m.Entries, Entry{ModelID: "Whisper-ASR", Role: "weight", Path: filepath.Join(m.Root, "models", "whisper-asr", "model.bin"), Bytes: 1})
		},
		"weight outside models": func(m *Manifest) {
			m.Entries = append(m.Entries, Entry{ModelID: "whisper-asr", Role: "weight", Path: filepath.Join(m.Root, "weights", "model.bin"), Bytes: 1})
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "assets_root")
			if _, err := Load(writeManifest(t, root, mutate)); err == nil {
				t.Fatal("invalid manifest accepted")
			}
		})
	}
}

func TestLoadRejectsMissingDirectory(t *testing.T) {
	root := filepath.Join(t.TempDir(), "assets_root")
	path := writeManifest(t, root, nil)
	if err := os.RemoveAll(filepath.Join(root, "runtime_bins")); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "runtime_bins") {
		t.Fatalf("missing directory accepted: %v", err)
	}
}

func TestLoadDoesNotFallbackToLegacyTemplateDirectories(t *testing.T) {
	root := filepath.Join(t.TempDir(), "assets_root")
	path := writeManifest(t, root, nil)
	if err := os.RemoveAll(filepath.Join(root, "templates")); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"template_fusion_assets", "template_fusion_metadata"} {
		if err := os.MkdirAll(filepath.Join(root, id), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "template_fusion") {
		t.Fatalf("legacy flat template directories were used as a fallback: %v", err)
	}
}

func TestLoadInstalledManifest(t *testing.T) {
	if os.Getenv("FENGSHEN_ASSETS_LIVE") != "1" {
		t.Skip("set FENGSHEN_ASSETS_LIVE=1 after installer/setup_assets_root.ps1")
	}
	if os.Getenv(ManifestEnv) == "" {
		t.Skip("set FENGSHEN_ASSETS_MANIFEST to the installed manifest path")
	}
	assets, err := LoadDefault("")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ name, path string }{
		{"ffmpeg", filepath.Join(assets.FFmpegBinDir, "ffmpeg.exe")},
		{"ffprobe", filepath.Join(assets.FFmpegBinDir, "ffprobe.exe")},
		{"voice manifest", filepath.Join(assets.VoicesDir, "manifest.json")},
		{"font manifest", filepath.Join(assets.FontsDir, "manifest.json")},
		{"fusion mode1", filepath.Join(assets.FusionDir, "mode1")},
		{"fusion mode2", filepath.Join(assets.FusionDir, "mode2")},
	} {
		if _, statErr := os.Stat(item.path); statErr != nil {
			t.Fatalf("%s: %v", item.name, statErr)
		}
	}
}

func TestFallbackKeepsExeDirLayout(t *testing.T) {
	exe := `W:\client`
	assets := Fallback(exe)
	if assets.RuntimeBinDir != filepath.Join(exe, "bin") ||
		assets.FFmpegBinDir != filepath.Join(exe, "bin") ||
		assets.FontsDir != filepath.Join(exe, "fonts") ||
		assets.VoicesDir != filepath.Join(exe, "voices") ||
		assets.FusionDir != filepath.Join(exe, "data", "template_fusion") ||
		assets.FusionMetadataDir != filepath.Join(exe, "data", "template_fusion") ||
		assets.ModelsDir != "" {
		t.Fatalf("unexpected fallback: %+v", assets)
	}
}