package compose

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

func TestUniqueOutputTargetExhaustion(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "movie.mp4")
	for i := 1; i <= 1000; i++ {
		name := target
		if i > 1 {
			name = filepath.Join(dir, fmt.Sprintf("movie-%d.mp4", i))
		}
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := uniqueOutputTarget(target); err == nil || !strings.Contains(err.Error(), "输出文件名已用尽") {
		t.Fatalf("err=%v", err)
	}
}
