package centerproc

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveBinSharedLayout(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "model-center")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "fengshen-model-center.exe")
	if err := os.WriteFile(exe, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveBin(root)
	if err != nil || got != exe {
		t.Fatalf("got %q %v", got, err)
	}
}

func TestResolveBinMissing(t *testing.T) {
	if _, err := ResolveBin(t.TempDir()); err == nil {
		t.Fatal("want missing error")
	}
}

func TestResolveBinNeverFallsBackToExeDir(t *testing.T) {
	exeDir := t.TempDir()
	dir := filepath.Join(exeDir, "model-center")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fengshen-model-center.exe"), []byte("legacy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveBin(""); err == nil {
		t.Fatal("empty manifest runtime directory must not discover the executable directory")
	}
}
