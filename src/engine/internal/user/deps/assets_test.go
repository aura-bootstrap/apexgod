package deps_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"fengshen-slicer/engine/assetclient"
	"fengshen-slicer/engine/internal/user/deps"
)

// TestAssetsProbe 资源清单探针:清单缺失/目录缺失均 degraded,五类齐备 pass,永不 fail。
func TestAssetsProbe(t *testing.T) {
	probe := func(a assetclient.Assets, err error) deps.Result {
		reg := deps.NewProductionRegistry(deps.Env{Assets: a, AssetsErr: err})
		p, ok := reg.Lookup(deps.IDAssets)
		if !ok {
			t.Fatal("assets 探针未注册")
		}
		return p(context.Background())
	}
	if res := probe(assetclient.Assets{}, errors.New("manifest missing")); res.Status != deps.StatusDegraded {
		t.Fatalf("清单缺失应 degraded: %+v", res)
	}
	if res := probe(assetclient.Assets{Root: t.TempDir()}, nil); res.Status != deps.StatusDegraded {
		t.Fatalf("回退目录缺失应 degraded: %+v", res)
	}
	root := t.TempDir()
	subs := []string{"voices", "fonts", filepath.Join("templates", "template_fusion_metadata"), filepath.Join("templates", "template_fusion_assets"), "runtime_bins"}
	for _, sub := range subs {
		if err := os.MkdirAll(filepath.Join(root, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	a := assetclient.Assets{
		Root:              root,
		ModelsDir:         filepath.Join(root, "models"),
		VoicesDir:         filepath.Join(root, "voices"),
		FontsDir:          filepath.Join(root, "fonts"),
		FusionMetadataDir: filepath.Join(root, "templates", "template_fusion_metadata"),
		FusionDir:         filepath.Join(root, "templates", "template_fusion_assets"),
		RuntimeBinDir:     filepath.Join(root, "runtime_bins"),
		FFmpegBinDir:      filepath.Join(root, "runtime_bins", "ffmpeg"),
	}
	if res := probe(a, nil); res.Status != deps.StatusPass {
		t.Fatalf("五类齐备应 pass: %+v", res)
	}
}
