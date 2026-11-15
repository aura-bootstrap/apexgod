package centerproc

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveBinEnvOverride(t *testing.T) {
	t.Setenv("FENGSHEN_MODEL_CENTER_BIN", `X:\fake\center.exe`)
	got, err := ResolveBin("", "")
	if err != nil || got != `X:\fake\center.exe` {
		t.Fatalf("got %q %v", got, err)
	}
}

func TestResolveBinSharedLayout(t *testing.T) {
	t.Setenv("FENGSHEN_MODEL_CENTER_BIN", "")
	root := t.TempDir()
	dir := filepath.Join(root, "model-center")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "fengshen-model-center.exe")
	if err := os.WriteFile(exe, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveBin(root, t.TempDir())
	if err != nil || got != exe {
		t.Fatalf("got %q %v", got, err)
	}
}

func TestResolveBinMissing(t *testing.T) {
	t.Setenv("FENGSHEN_MODEL_CENTER_BIN", "")
	if _, err := ResolveBin(t.TempDir(), t.TempDir()); err == nil {
		t.Fatal("want missing error")
	}
}