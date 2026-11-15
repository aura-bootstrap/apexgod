package textimg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFontStub(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFallbackFontPrefersBundledDir(t *testing.T) {
	dir := t.TempDir()
	writeFontStub(t, dir, "b.ttf")
	want := writeFontStub(t, dir, "a.otf")
	writeFontStub(t, dir, "manifest.json")
	writeFontStub(t, dir, "notes.txt")
	if err := os.Mkdir(filepath.Join(dir, "z.ttf"), 0o755); err != nil {
		t.Fatal(err)
	}
	fallback := writeFontStub(t, t.TempDir(), "global.ttc")
	if got := FallbackFont(dir, fallback); got != want {
		t.Fatalf("bundled dir must win over env.font: got %q want %q", got, want)
	}
}

func TestFallbackFontUsesEnvFontWhenDirHasNoFont(t *testing.T) {
	dir := t.TempDir()
	writeFontStub(t, dir, "manifest.json")
	fallback := writeFontStub(t, t.TempDir(), "global.ttc")
	if got := FallbackFont(dir, fallback); got != fallback {
		t.Fatalf("got %q want %q", got, fallback)
	}
}

func TestFallbackFontSkipsMissingEnvFont(t *testing.T) {
	skipIfNoFont(t)
	missing := filepath.Join(t.TempDir(), "absent.ttc")
	if got := FallbackFont(t.TempDir(), missing); got != msyh {
		t.Fatalf("got %q want system fallback %q", got, msyh)
	}
}

func TestFallbackFontEmptyWhenNothingAvailable(t *testing.T) {
	if _, err := os.Stat(msyh); err == nil {
		t.Skip("系统雅黑在场,无法构造全缺失")
	}
	if got := FallbackFont(t.TempDir(), ""); got != "" {
		t.Fatalf("got %q want empty", got)
	}
}

func TestParseFontRejectsEmptyPath(t *testing.T) {
	_, err := parseFont("")
	if err == nil || !strings.Contains(err.Error(), "未解析到可用字体") {
		t.Fatalf("empty font path must report actionable error, got %v", err)
	}
}