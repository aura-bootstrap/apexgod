package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestValidatePathAndRemoveRegularFile(t *testing.T) {
	root := t.TempDir()
	episode := filepath.Join(root, "E001")
	if err := ValidatePath(root, episode); err != nil {
		t.Fatalf("prospective episode rejected: %v", err)
	}
	if err := os.Mkdir(episode, 0o700); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(episode, "audio.wav")
	if err := ValidatePath(root, output); err != nil {
		t.Fatalf("prospective output rejected: %v", err)
	}
	if err := os.WriteFile(output, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateRegularFile(root, output); err != nil {
		t.Fatal(err)
	}
	if err := RemoveRegularFile(root, output); err != nil {
		t.Fatal(err)
	}
	if err := RemoveRegularFile(root, output); err != nil {
		t.Fatalf("missing cleanup should be idempotent: %v", err)
	}
	if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary output remains: %v", err)
	}
}

func TestValidatePathRejectsOutsideAndNonFileCleanup(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "audio.wav")
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{outside, filepath.Join(root, "..", "escape.wav"), root} {
		if err := ValidatePath(root, path); !errors.Is(err, ErrUnsafePath) {
			t.Fatalf("ValidatePath(%q) error = %v", path, err)
		}
		if err := RemoveRegularFile(root, path); !errors.Is(err, ErrUnsafePath) {
			t.Fatalf("RemoveRegularFile(%q) error = %v", path, err)
		}
	}
	if contents, err := os.ReadFile(outside); err != nil || string(contents) != "keep" {
		t.Fatalf("outside file changed: %q, %v", contents, err)
	}
	directory := filepath.Join(root, "E001")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := RemoveRegularFile(root, directory); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("directory cleanup error = %v", err)
	}
	if _, err := os.Stat(directory); err != nil {
		t.Fatalf("directory was removed: %v", err)
	}
}

func TestValidatePathRejectsSymlinkComponents(t *testing.T) {
	for _, linkedComponent := range []string{"episode", "output"} {
		t.Run(linkedComponent, func(t *testing.T) {
			root := t.TempDir()
			target := t.TempDir()
			keep := filepath.Join(target, "keep.txt")
			if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			episode := filepath.Join(root, "E001")
			output := filepath.Join(episode, "audio.wav")
			if linkedComponent == "episode" {
				if err := os.Symlink(target, episode); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			} else {
				if err := os.Mkdir(episode, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(target, "keep.txt"), output); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			}
			if err := ValidatePath(root, output); !errors.Is(err, ErrUnsafePath) {
				t.Fatalf("linked path accepted: %v", err)
			}
			if err := RemoveRegularFile(root, output); !errors.Is(err, ErrUnsafePath) {
				t.Fatalf("linked cleanup accepted: %v", err)
			}
			if contents, err := os.ReadFile(keep); err != nil || string(contents) != "keep" {
				t.Fatalf("link target changed: %q, %v", contents, err)
			}
		})
	}
}
