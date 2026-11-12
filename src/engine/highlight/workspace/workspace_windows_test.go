//go:build windows

package workspace

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestJunctionWorkRootIsRejected(t *testing.T) {
	output := t.TempDir()
	workspace, err := Open(output)
	if err != nil {
		t.Fatal(err)
	}
	root := workspace.Root()
	if err := workspace.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", root, target).CombinedOutput(); err != nil {
		t.Skipf("cannot create junction: %v (%s)", err, output)
	}
	if reopened, err := Open(output); !errors.Is(err, ErrUnsafePath) {
		if reopened != nil {
			_ = reopened.Close()
		}
		t.Fatalf("junction work root accepted: %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("junction root target was modified: %v", err)
	}
}

func TestJunctionSourceDirectoryIsNotFollowed(t *testing.T) {
	workDir := t.TempDir()
	target := t.TempDir()
	keep := filepath.Join(target, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(workDir, "highlight_sources")
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("cannot create junction: %v (%s)", err, output)
	}
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if !isReparsePoint(info) {
		t.Fatal("test source junction was not detected as a reparse point")
	}
	if err := CleanupSourceDir(workDir, link); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("junction raw source accepted: %v", err)
	}
	if contents, err := os.ReadFile(keep); err != nil || string(contents) != "keep" {
		t.Fatalf("junction raw source target was modified: contents=%q err=%v", contents, err)
	}
}

func TestJunctionTaskIsNotFollowed(t *testing.T) {
	workspace, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	keep := filepath.Join(target, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(workspace.Root(), strings.Repeat("e", 32))
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		_ = workspace.Close()
		t.Skipf("cannot create junction: %v (%s)", err, output)
	}
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if !isReparsePoint(info) {
		t.Fatal("test junction was not detected as a reparse point")
	}
	if err := workspace.CleanupStale(); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("junction task accepted: %v", err)
	}
	if contents, err := os.ReadFile(keep); err != nil || string(contents) != "keep" {
		t.Fatalf("junction target was modified: contents=%q err=%v", contents, err)
	}
	if err := workspace.Close(); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("Close accepted junction task: %v", err)
	}
}
