package compose

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUniqueOutputTargetAppendsSuffixWithoutOverwriting(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "episode-5-001.mp4")
	got, err := uniqueOutputTarget(target)
	if err != nil || got != target {
		t.Fatalf("free target=%q err=%v", got, err)
	}
	for _, name := range []string{"episode-5-001.mp4", "episode-5-001-2.mp4"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("existing"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err = uniqueOutputTarget(target)
	if err != nil || got != filepath.Join(dir, "episode-5-001-3.mp4") {
		t.Fatalf("occupied target=%q err=%v", got, err)
	}
}
