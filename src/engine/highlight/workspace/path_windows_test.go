//go:build windows

package workspace

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestValidatePathRejectsJunctionAndPreservesTarget(t *testing.T) {
	root := t.TempDir()
	target := t.TempDir()
	keep := filepath.Join(target, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	episode := filepath.Join(root, "E001")
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", episode, target).CombinedOutput(); err != nil {
		t.Skipf("cannot create junction: %v (%s)", err, output)
	}
	info, err := os.Lstat(episode)
	if err != nil {
		t.Fatal(err)
	}
	if !isReparsePoint(info) {
		t.Fatal("test junction was not detected as a reparse point")
	}
	outputPath := filepath.Join(episode, "audio.wav")
	if err := ValidatePath(root, outputPath); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("junction output accepted: %v", err)
	}
	if err := RemoveRegularFile(root, outputPath); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("junction cleanup accepted: %v", err)
	}
	if contents, err := os.ReadFile(keep); err != nil || string(contents) != "keep" {
		t.Fatalf("junction target changed: %q, %v", contents, err)
	}
}
