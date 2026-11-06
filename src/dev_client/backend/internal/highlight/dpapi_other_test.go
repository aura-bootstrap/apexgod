//go:build !windows

package highlight

import (
	"context"
	"errors"
	"testing"
)

func TestSecretStoreNonWindowsUnavailable(t *testing.T) {
	store := NewSecretStore(t.TempDir())
	err := store.Put(context.Background(), "rev_one", []byte("secret"))
	if !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("error=%v, want ErrSecretUnavailable", err)
	}
	if _, err := store.Status(context.Background(), "rev_one"); !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("status error=%v", err)
	}
}
