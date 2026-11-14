package devapp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadDevelopmentKey(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(developmentKeyEnv, "")
	if key := loadDevelopmentKey(dir, dir); key != "" {
		t.Fatalf("missing key = %q", key)
	}
	if err := os.WriteFile(filepath.Join(dir, "development.key"), []byte("  file-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if key := loadDevelopmentKey(dir, dir); key != "file-key" {
		t.Fatalf("file key = %q", key)
	}
	t.Setenv(developmentKeyEnv, "env-key")
	if key := loadDevelopmentKey(dir, dir); key != "env-key" {
		t.Fatalf("env key = %q", key)
	}
}

func TestLoadDevelopmentKeyConfigRootPriorityAndExeDirFallback(t *testing.T) {
	configRoot := t.TempDir()
	exeDir := t.TempDir()
	t.Setenv(developmentKeyEnv, "")
	// exeDir 兜底:配置根无密钥时读安装目录投放点。
	if err := os.WriteFile(filepath.Join(exeDir, "development.key"), []byte("exe-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if key := loadDevelopmentKey(configRoot, exeDir); key != "exe-key" {
		t.Fatalf("exeDir fallback key = %q", key)
	}
	// configRoot 优先:配置根有密钥时压过安装目录。
	if err := os.WriteFile(filepath.Join(configRoot, "development.key"), []byte("cfg-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if key := loadDevelopmentKey(configRoot, exeDir); key != "cfg-key" {
		t.Fatalf("configRoot priority key = %q", key)
	}
}

func TestLocalAuthReadyWithoutEntitlement(t *testing.T) {
	s := &server{}
	err := s.localAuthReady(context.Background())
	if err == nil || !strings.Contains(err.Error(), "development.key") {
		t.Fatalf("missing entitlement error = %v", err)
	}
}