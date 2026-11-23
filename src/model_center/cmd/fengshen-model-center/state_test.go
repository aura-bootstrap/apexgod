package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aura-bootstrap/fengshen_model_center/internal/assetmanifest"
)

func TestMigrateLegacyStateMovesOnlyRuntimeData(t *testing.T) {
	appdata := t.TempDir()
	t.Setenv("APPDATA", appdata)
	put := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	legacyParent := filepath.Join(appdata, "FengshenSlicer")
	put(filepath.Join(legacyParent, "model-center", "bindings.json"), "data")
	put(filepath.Join(legacyParent, "model-center-integration", "instance.json"), "integration")
	stateDir := t.TempDir()
	dataDir := filepath.Join(stateDir, "model-center")
	migrateLegacyState(stateDir, dataDir)
	for path, want := range map[string]string{
		filepath.Join(dataDir, "bindings.json"):                              "data",
		filepath.Join(stateDir, "model-center-integration", "instance.json"): "integration",
	} {
		raw, err := os.ReadFile(path)
		if err != nil || string(raw) != want {
			t.Fatalf("migrated %s: got %q, %v; want %q", path, raw, err, want)
		}
	}
	if _, err := os.Stat(legacyParent); !os.IsNotExist(err) {
		t.Fatalf("legacy dir still present: %s (%v)", legacyParent, err)
	}
}

func TestCopyDirRecursive(t *testing.T) {
	src := t.TempDir()
	dst := filepath.Join(t.TempDir(), "copied")
	if err := os.MkdirAll(filepath.Join(src, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "nested", "a.bin"), []byte{0, 1, 2}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := copyDir(src, dst); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dst, "nested", "a.bin"))
	if err != nil || len(raw) != 3 || raw[2] != 2 {
		t.Fatalf("copied file: %v %v", raw, err)
	}
}

func TestResolveManifestPathPrecedence(t *testing.T) {
	home := t.TempDir()
	stateDir := t.TempDir()
	explicitEnv := filepath.Join(t.TempDir(), "isolated.json")
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("FENGSHEN_ASSETS_MANIFEST", explicitEnv)
	if got := resolveManifestPath(stateDir, true, "dev"); got != explicitEnv {
		t.Fatalf("env override=%q want %q", got, explicitEnv)
	}
	t.Setenv("FENGSHEN_ASSETS_MANIFEST", "")
	if got, want := resolveManifestPath(stateDir, true, "dev"), assetmanifest.DefaultPath(stateDir); got != want {
		t.Fatalf("explicit path=%q want %q", got, want)
	}
	for _, channel := range []string{"user", "dev", "admin"} {
		want := assetmanifest.DefaultPath(filepath.Join(home, ".fengshen", "slicer", channel))
		if got := resolveManifestPath(stateDir, false, channel); got != want {
			t.Fatalf("%s path=%q want %q", channel, got, want)
		}
	}
	if got, want := resolveManifestPath(stateDir, false, ""), assetmanifest.DefaultPath(filepath.Join(home, ".fengshen", "slicer", "user")); got != want {
		t.Fatalf("shared path=%q want %q", got, want)
	}
	t.Setenv("FENGSHEN_STATE_DIR", stateDir)
	if !stateDirExplicit("") {
		t.Fatal("FENGSHEN_STATE_DIR should pin the state dir")
	}
}

func TestOldModelManifestIsNotReadOrRemoved(t *testing.T) {
	stateDir := t.TempDir()
	oldPath := filepath.Join(stateDir, "model_manifest.json")
	if err := os.WriteFile(oldPath, []byte(`{"schema":1,"entries":[{"model_id":"whisper-asr","path":"old.bin"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FENGSHEN_ASSETS_MANIFEST", "")
	path := resolveManifestPath(stateDir, true, "user")
	if path != assetmanifest.DefaultPath(stateDir) {
		t.Fatalf("selected legacy path %q", path)
	}
	if _, _, err := assetmanifest.Load(path); !os.IsNotExist(err) {
		t.Fatalf("unified manifest missing error=%v", err)
	}
	if raw, err := os.ReadFile(oldPath); err != nil || len(raw) == 0 {
		t.Fatalf("legacy fixture should be untouched: %v", err)
	}
}
