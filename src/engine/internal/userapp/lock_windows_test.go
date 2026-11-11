//go:build windows

package userapp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestV2AndV3SingleInstanceLocksAreIndependent(t *testing.T) {
	root := t.TempDir()
	v2Path := filepath.Join(root, "app.lock")
	v3Path := filepath.Join(root, "v3-data", "app.lock")
	if err := os.MkdirAll(filepath.Dir(v3Path), 0o755); err != nil {
		t.Fatal(err)
	}
	unlockV2, err := acquireLock(v2Path)
	if err != nil {
		t.Fatal(err)
	}
	defer unlockV2()
	unlockV3, err := acquireLock(v3Path)
	if err != nil {
		t.Fatalf("V3 lock conflicts with V2: %v", err)
	}
	if duplicate, err := acquireLock(v3Path); err == nil {
		duplicate()
		unlockV3()
		t.Fatal("second V3 instance acquired the same lock")
	}
	unlockV3()
	if _, err := os.Stat(v2Path); err != nil {
		t.Fatalf("releasing V3 lock affected V2: %v", err)
	}
	unlockAgain, err := acquireLock(v3Path)
	if err != nil {
		t.Fatalf("V3 lock was not released: %v", err)
	}
	unlockAgain()
	if _, err := os.Stat(v2Path); err != nil {
		t.Fatalf("V3 lock lifecycle removed V2 state: %v", err)
	}
}
