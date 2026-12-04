package pipeline

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAtomicReplaceAndFailureRollback(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "video.mp4")
	if err := os.WriteFile(dst, []byte("old-complete-video"), 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.tmp")
	if err := replaceFile(missing, dst); err == nil {
		t.Fatal("publishing missing staging file succeeded")
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "old-complete-video" {
		t.Fatalf("failed publish damaged destination: %q %v", got, err)
	}
	backups, err := filepath.Glob(dst + ".subtitle-backup-*")
	if err != nil || len(backups) != 0 {
		t.Fatalf("backup left after rollback: %v %v", backups, err)
	}
	src := filepath.Join(dir, "staged.mp4")
	if err := os.WriteFile(src, []byte("new-complete-video"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := replaceFile(src, dst); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(dst)
	if err != nil || string(got) != "new-complete-video" {
		t.Fatalf("published=%q %v", got, err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("staged source remains: %v", err)
	}
}

func TestStagingCleanup(t *testing.T) {
	output := filepath.Join(t.TempDir(), "out.mp4")
	s, err := newStaging(output)
	if err != nil {
		t.Fatal(err)
	}
	path := s.path("partial.mp4")
	if err := os.WriteFile(path, []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.cleanup()
	if _, err := os.Stat(s.dir); !os.IsNotExist(err) {
		t.Fatalf("staging directory remains: %v", err)
	}
}
