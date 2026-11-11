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
	if key := loadDevelopmentKey(dir); key != "" {
		t.Fatalf("missing key = %q", key)
	}
	if err := os.WriteFile(filepath.Join(dir, "development.key"), []byte("  file-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if key := loadDevelopmentKey(dir); key != "file-key" {
		t.Fatalf("file key = %q", key)
	}
	t.Setenv(developmentKeyEnv, "env-key")
	if key := loadDevelopmentKey(dir); key != "env-key" {
		t.Fatalf("env key = %q", key)
	}
}

func TestLocalAuthReadyWithoutEntitlement(t *testing.T) {
	s := &server{}
	err := s.localAuthReady(context.Background())
	if err == nil || !strings.Contains(err.Error(), "development.key") {
		t.Fatalf("missing entitlement error = %v", err)
	}
}