package compose

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/user/config"
)

func fontDirWithFonts(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "SourceHanSansCN-Regular.otf")
	if err := os.WriteFile(path, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := assetsFontsDir
	SetFontsDir(dir)
	t.Cleanup(func() { SetFontsDir(prev) })
	return dir, path
}

func TestResolveFontEmptyNameUsesBundledDir(t *testing.T) {
	_, bundled := fontDirWithFonts(t)
	global := filepath.Join(t.TempDir(), "global.ttc")
	if err := os.WriteFile(global, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Env: config.EnvCfg{Font: global}}
	if got := resolveFont(cfg, "", nil); got != bundled {
		t.Fatalf("留空须取内置字体: got %q want %q", got, bundled)
	}
}

// 中心高光快照不含 env,Env.Font 为空时仍须解析到内置字体。
func TestResolveFontEmptyNameWithoutEnvFont(t *testing.T) {
	_, bundled := fontDirWithFonts(t)
	cfg := &config.Config{}
	if got := resolveFont(cfg, "", nil); got != bundled {
		t.Fatalf("env.font 缺失须取内置字体: got %q want %q", got, bundled)
	}
}

func TestResolveFontEmptyNameFallsBackToEnvFont(t *testing.T) {
	prev := assetsFontsDir
	SetFontsDir(t.TempDir())
	t.Cleanup(func() { SetFontsDir(prev) })
	global := filepath.Join(t.TempDir(), "global.ttc")
	if err := os.WriteFile(global, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Env: config.EnvCfg{Font: global}}
	if got := resolveFont(cfg, "", nil); got != global {
		t.Fatalf("内置目录无字体须回落 env.font: got %q want %q", got, global)
	}
}

func TestResolveFontExplicitName(t *testing.T) {
	dir, _ := fontDirWithFonts(t)
	picked := filepath.Join(dir, "站酷高端黑.ttf")
	if err := os.WriteFile(picked, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	var logs []string
	got := resolveFont(&config.Config{}, "站酷高端黑.ttf", func(msg string) { logs = append(logs, msg) })
	if got != picked {
		t.Fatalf("got %q want %q", got, picked)
	}
	if len(logs) != 0 {
		t.Fatalf("显式命中不应告警: %v", logs)
	}
}

func TestResolveFontMissingNameWarnsAndFallsBack(t *testing.T) {
	_, bundled := fontDirWithFonts(t)
	var logs []string
	got := resolveFont(&config.Config{}, "已删除.ttf", func(msg string) { logs = append(logs, msg) })
	if got != bundled {
		t.Fatalf("got %q want %q", got, bundled)
	}
	if len(logs) != 1 || !strings.Contains(logs[0], "已删除.ttf") {
		t.Fatalf("须告警一次并带字体名: %v", logs)
	}
}