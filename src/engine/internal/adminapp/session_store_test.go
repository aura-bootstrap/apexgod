package adminapp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFileRememberStoreRoundTripAndSandboxIsolation(t *testing.T) {
	dir := t.TempDir()
	prod := fileRememberStoreAt(dir, false)
	sandbox := fileRememberStoreAt(dir, true)
	if err := prod.Save("prod-token"); err != nil {
		t.Fatal(err)
	}
	if err := sandbox.Save("sandbox-token"); err != nil {
		t.Fatal(err)
	}
	got, err := prod.Load()
	if err != nil || got != "prod-token" {
		t.Fatalf("prod token = %q, %v", got, err)
	}
	got, err = sandbox.Load()
	if err != nil || got != "sandbox-token" {
		t.Fatalf("sandbox token = %q, %v", got, err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "remember.json"))
	if err != nil || string(body) != `{"token":"prod-token"}` {
		t.Fatalf("stored record = %q, %v", body, err)
	}
	if err := prod.Clear(); err != nil {
		t.Fatal(err)
	}
	got, _ = prod.Load()
	if got != "" {
		t.Fatalf("cleared token = %q", got)
	}
	got, _ = sandbox.Load()
	if got != "sandbox-token" {
		t.Fatalf("prod clear touched sandbox token: %q", got)
	}
}

func TestFileRememberStoreRejectsInvalidRecords(t *testing.T) {
	dir := t.TempDir()
	store := fileRememberStoreAt(dir, false)
	if err := os.WriteFile(store.path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load()
	if err != nil || got != "" {
		t.Fatalf("broken record = %q, %v", got, err)
	}
	if err := os.WriteFile(store.path, []byte(`{"token":""}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = store.Load()
	if err != nil || got != "" {
		t.Fatalf("empty record = %q, %v", got, err)
	}
}

func TestNewFileRememberStoreMigratesLegacyAppData(t *testing.T) {
	home := t.TempDir()
	exeDir := t.TempDir()
	appdata := filepath.Join(home, "AppData", "Roaming")
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", appdata)
	legacyDir := filepath.Join(appdata, "FengshenCardAdmin")
	if err := os.MkdirAll(legacyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "remember.json"), []byte(`{"token":"legacy-prod"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "remember-sandbox.json"), []byte(`{"token":"legacy-sandbox"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	store := newFileRememberStore(exeDir, func(string) string { return "" })
	got, err := store.Load()
	if err != nil || got != "legacy-prod" {
		t.Fatalf("migrated prod token = %q, %v", got, err)
	}
	got, err = fileRememberStoreAt(exeDir, true).Load()
	if err != nil || got != "legacy-sandbox" {
		t.Fatalf("migrated sandbox token = %q, %v", got, err)
	}
	if _, err := os.Stat(legacyDir); !os.IsNotExist(err) {
		t.Fatalf("legacy dir should be removed once empty: %v", err)
	}
}
