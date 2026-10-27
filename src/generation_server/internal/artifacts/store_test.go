package artifacts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestMemoryStoreIntegrityAndPrivateURLs(t *testing.T) {
	store := NewMemoryStore()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return now }
	content := []byte("private-v3-artifact")
	metadata, err := store.Put(context.Background(), "jobs/job-1/artifact-1", bytes.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(content)
	if metadata.Size != int64(len(content)) || metadata.SHA256 != hex.EncodeToString(digest[:]) {
		t.Fatalf("incorrect metadata: %#v", metadata)
	}
	authorized, err := store.PresignGet(context.Background(), "jobs/job-1/artifact-1", 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := store.OpenURL(authorized)
	if err != nil || !bytes.Equal(opened, content) {
		t.Fatalf("open authorized URL: data=%q err=%v", opened, err)
	}
	parsed, _ := url.Parse(authorized)
	query := parsed.Query()
	query.Set("signature", strings.Repeat("0", 43))
	parsed.RawQuery = query.Encode()
	if _, err := store.OpenURL(parsed.String()); err == nil {
		t.Fatal("forged URL signature was accepted")
	}
	now = now.Add(6 * time.Minute)
	if _, err := store.OpenURL(authorized); err == nil {
		t.Fatal("expired URL was accepted")
	}
	if _, err := store.PresignGet(context.Background(), "jobs/job-1/artifact-1", 16*time.Minute); err == nil {
		t.Fatal("long-lived download URL was accepted")
	}
	if err := store.Delete(context.Background(), "jobs/job-1/artifact-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PresignGet(context.Background(), "jobs/job-1/artifact-1", time.Minute); err == nil {
		t.Fatal("deleted object received a download URL")
	}
}
