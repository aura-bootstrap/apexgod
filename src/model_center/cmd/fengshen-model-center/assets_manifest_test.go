package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aura-bootstrap/fengshen_model_center/internal/assetmanifest"
)

func makeAssetsRoot(t *testing.T, withWeight bool) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "资源 清单 😀")
	for _, asset := range ordinaryAssets {
		rel := "resource.txt"
		if asset.id == "runtime_bins" {
			rel = "ffmpeg.exe"
		}
		path := filepath.Join(root, asset.rel, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(asset.id), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// runtime_bins must index only the two media tools below ffmpeg/, never a
	// legacy flat tool or the co-located model-center runtime tree.
	for _, rel := range []string{"ffmpeg.exe", filepath.Join("model-center", "fengshen-model-center.exe")} {
		path := filepath.Join(root, "runtime_bins", rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("not-a-media-index-entry"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if withWeight {
		path := filepath.Join(root, "models", "whisper-asr", "ggml-small.bin")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("abc"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestWriteAssetsManifestUserAndDev(t *testing.T) {
	for _, channel := range []string{"user", "dev"} {
		t.Run(channel, func(t *testing.T) {
			root := makeAssetsRoot(t, true)
			target := filepath.Join(t.TempDir(), "assets_manifest.json")
			if err := writeAssetsManifest(root, target, channel); err != nil {
				t.Fatal(err)
			}
			manifest, _, err := assetmanifest.Load(target)
			if err != nil {
				t.Fatal(err)
			}
			assets := map[string]int{}
			weights := 0
			for _, entry := range manifest.Entries {
				if entry.Role == "asset" {
					assets[entry.AssetID]++
					if entry.ModelID != "" {
						t.Fatalf("asset has model_id: %+v", entry)
					}
				} else {
					weights++
					if entry.AssetID != "" || entry.ModelID != "whisper-asr" || entry.Bytes != 3 {
						t.Fatalf("weight entry=%+v", entry)
					}
				}
			}
			for _, asset := range ordinaryAssets {
				if assets[asset.id] != 1 {
					t.Fatalf("asset %s count=%d", asset.id, assets[asset.id])
				}
			}
			if weights != 1 {
				t.Fatalf("weights=%d", weights)
			}
			if _, err := os.Stat(filepath.Join(root, "runtime_bins", "ffmpeg", "ffmpeg.exe")); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWriteAssetsManifestAdminAllowsAssetsOnly(t *testing.T) {
	root := makeAssetsRoot(t, false)
	target := filepath.Join(t.TempDir(), "assets_manifest.json")
	if err := writeAssetsManifest(root, target, "admin"); err != nil {
		t.Fatal(err)
	}
	manifest, _, err := assetmanifest.Load(target)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.Entries) != len(ordinaryAssets) {
		t.Fatalf("entries=%d want %d", len(manifest.Entries), len(ordinaryAssets))
	}
	for _, entry := range manifest.Entries {
		if entry.Role != "asset" || entry.ModelID != "" {
			t.Fatalf("admin assets-only entry=%+v", entry)
		}
	}
}

func TestWriteAssetsManifestRequiresWeightForUserAndDev(t *testing.T) {
	for _, channel := range []string{"user", "dev"} {
		t.Run(channel, func(t *testing.T) {
			root := makeAssetsRoot(t, false)
			target := filepath.Join(t.TempDir(), "assets_manifest.json")
			if err := writeAssetsManifest(root, target, channel); err == nil {
				t.Fatal("assets-only manifest accepted")
			}
			if _, err := os.Stat(target); !os.IsNotExist(err) {
				t.Fatalf("failed generation wrote target: %v", err)
			}
		})
	}
}

func TestWriteAssetsManifestRejectsInvalidChannelAndMissingAsset(t *testing.T) {
	root := makeAssetsRoot(t, true)
	target := filepath.Join(t.TempDir(), "assets_manifest.json")
	if err := writeAssetsManifest(root, target, ""); err == nil {
		t.Fatal("missing channel accepted")
	}
	if err := os.RemoveAll(filepath.Join(root, "fonts")); err != nil {
		t.Fatal(err)
	}
	if err := writeAssetsManifest(root, target, "admin"); err == nil {
		t.Fatal("missing ordinary asset accepted")
	}
}

func TestWriteAssetsManifestHonorsResolvedEnvironmentTarget(t *testing.T) {
	root := makeAssetsRoot(t, false)
	stateDir := t.TempDir()
	target := filepath.Join(t.TempDir(), "override.json")
	t.Setenv("FENGSHEN_ASSETS_MANIFEST", target)
	resolved := resolveManifestPath(stateDir, true, "admin")
	if err := writeAssetsManifest(root, resolved, "admin"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := assetmanifest.Load(target); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(assetmanifest.DefaultPath(stateDir)); !os.IsNotExist(err) {
		t.Fatalf("environment override also wrote state-dir copy: %v", err)
	}
}
