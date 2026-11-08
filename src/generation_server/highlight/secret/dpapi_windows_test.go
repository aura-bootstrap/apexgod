//go:build windows

package secret

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestDPAPISecretStoreCiphertextRoundTrip(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store := NewSecretStore(root)
	plaintext := []byte("sk-dpapi-integration-secret")
	if err := store.Put(ctx, "rev_dpapi", plaintext); err != nil {
		t.Fatal(err)
	}
	disk, err := os.ReadFile(filepath.Join(root, "rev_dpapi.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(disk, plaintext) || bytes.HasPrefix(disk, plaintext) {
		t.Fatal("plaintext key found on disk")
	}
	status, err := store.Status(ctx, "rev_dpapi")
	if err != nil || !status {
		t.Fatalf("status=%v err=%v", status, err)
	}
	got, err := store.Get(ctx, "rev_dpapi")
	if err != nil || !bytes.Equal(got, plaintext) {
		t.Fatalf("round trip failed: %v", err)
	}
	clear(got)
	if err := store.Put(ctx, "rev_dpapi", []byte("new-value")); err != ErrSecretExists {
		t.Fatalf("immutable overwrite error=%v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) == ".tmp" {
			t.Fatalf("atomic temporary file remains: %s", entry.Name())
		}
	}
}
