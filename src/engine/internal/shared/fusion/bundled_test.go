package fusion

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSetAssetsRootReceivesFusionAssetsDirectory(t *testing.T) {
	old := assetsRoot
	t.Cleanup(func() { assetsRoot = old })
	exeDir := t.TempDir()
	fusionDir := filepath.Join(t.TempDir(), "assets_root", "templates", "template_fusion_assets")
	SetAssetsRoot(fusionDir)
	for _, mode := range []string{"mode1", "mode2"} {
		got, err := BundledDirectory(exeDir, mode)
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(fusionDir, mode); got != want {
			t.Fatalf("BundledDirectory=%q want=%q", got, want)
		}
	}
}

func TestBundledModesStayWithinRelocatedPackage(t *testing.T) {
	old := assetsRoot
	t.Cleanup(func() { assetsRoot = old })
	for _, root := range []string{filepath.Join(t.TempDir(), "original"), filepath.Join(t.TempDir(), "移动后的程序")} {
		SetAssetsRoot(filepath.Join(root, "data", "template_fusion"))
		for _, mode := range []string{"mode1", "mode2"} {
			dir, err := BundledDirectory(root, mode)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			selected := filepath.Join(dir, mode+".png")
			if err := os.WriteFile(selected, []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			pool, err := NewPool(dir)
			if err != nil {
				t.Fatal(err)
			}
			if got := pool.Next(); got != selected {
				t.Fatalf("mode escaped its package: %q", got)
			}
		}
	}
	for _, mode := range []string{"", "../mode1", "C:/external", "mode3"} {
		if _, err := BundledDirectory(t.TempDir(), mode); err == nil {
			t.Fatalf("accepted %q", mode)
		}
	}
}

func TestBundledDirectoryRequiresManifestRoot(t *testing.T) {
	old := assetsRoot
	t.Cleanup(func() { assetsRoot = old })
	SetAssetsRoot("")
	exeDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(exeDir, "data", "template_fusion", "mode1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := BundledDirectory(exeDir, "mode1"); err == nil {
		t.Fatal("missing manifest directory must not fall back to exeDir templates")
	}
}
