package secret

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func TestMemorySecretStoreImmutableAndCopiesValues(t *testing.T) {
	ctx := context.Background()
	store := NewMemorySecretStore()
	plaintext := []byte("secret")
	if err := store.Put(ctx, "rev_one", plaintext); err != nil {
		t.Fatal(err)
	}
	plaintext[0] = 'X'
	got, err := store.Get(ctx, "rev_one")
	if err != nil || !bytes.Equal(got, []byte("secret")) {
		t.Fatalf("stored value was aliased: %q, %v", got, err)
	}
	got[0] = 'Y'
	again, err := store.Get(ctx, "rev_one")
	if err != nil || !bytes.Equal(again, []byte("secret")) {
		t.Fatalf("returned value was aliased: %q, %v", again, err)
	}
	if err := store.Put(ctx, "rev_one", []byte("replacement")); !errors.Is(err, ErrSecretExists) {
		t.Fatalf("immutable overwrite error=%v", err)
	}
}

func TestNewSecretRevisionIsOpaqueAndUnique(t *testing.T) {
	first, err := NewSecretRevision()
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewSecretRevision()
	if err != nil {
		t.Fatal(err)
	}
	if first == second || !validRevision(first) || !validRevision(second) {
		t.Fatalf("invalid revisions %q and %q", first, second)
	}
}
