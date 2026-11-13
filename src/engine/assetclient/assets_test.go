package assetclient

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeManifest(t *testing.T, root string, mutate func(*Manifest)) string {
	t.Helper()
	for _, id := range required {
		if err := os.MkdirAll(filepath.Join(root, id), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	manifest := Manifest{Schema: 1, GeneratedAt: "2026-11-11T00:00:00Z", Root: root}
	for _, id := range required {
		path := filepath.Join(root, id, "sample.bin")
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
	assets, err := Load(writeManifest(t, root, nil))
	if err != nil {
		t.Fatal(err)
	}
	if assets.Root != root || assets.FontsDir != filepath.Join(root, "fonts") ||
		assets.VoicesDir != filepath.Join(root, "voices") ||
		assets.FusionDir != filepath.Join(root, "template_fusion_assets") ||
		assets.RuntimeBinDir != filepath.Join(root, "runtime_bins") {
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

func TestMigrateLegacyMovesManifest(t *testing.T) {
	home := t.TempDir()
	exeDir := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv(ManifestEnv, "")
	legacyDir := filepath.Join(home, ".fengshen")
	if err := os.MkdirAll(legacyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "assets_manifest.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	MigrateLegacy(exeDir)
	if _, err := os.Stat(filepath.Join(exeDir, "assets_manifest.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(legacyDir); !os.IsNotExist(err) {
		t.Fatalf("legacy dir should be removed once empty: %v", err)
	}
}

func TestLoadRejectsInvalidManifests(t *testing.T) {
	for name, mutate := range map[string]func(*Manifest){
		"schema":         func(m *Manifest) { m.Schema = 2 },
		"relative root":  func(m *Manifest) { m.Root = "assets" },
		"escaping entry": func(m *Manifest) { m.Entries[0].Path = filepath.Join(m.Root, "..", "outside.bin") },
		"missing category": func(m *Manifest) {
			m.Entries = m.Entries[1:]
		},
		"empty id": func(m *Manifest) { m.Entries[0].AssetID = "" },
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
		{"ffmpeg", filepath.Join(assets.RuntimeBinDir, "ffmpeg.exe")},
		{"ffprobe", filepath.Join(assets.RuntimeBinDir, "ffprobe.exe")},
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
		assets.FontsDir != filepath.Join(exe, "fonts") ||
		assets.VoicesDir != filepath.Join(exe, "voices") ||
		assets.FusionDir != filepath.Join(exe, "data", "template_fusion") {
		t.Fatalf("unexpected fallback: %+v", assets)
	}
}