package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTaskCleanupAndClose(t *testing.T) {
	output := t.TempDir()
	workspace, err := Open(output)
	if err != nil {
		t.Fatal(err)
	}
	task, err := workspace.NewTask()
	if err != nil {
		t.Fatal(err)
	}
	if got := filepath.Base(task.Dir()); !validTaskName(got) {
		t.Fatalf("invalid generated task name %q", got)
	}
	if filepath.Dir(task.Dir()) != workspace.Root() {
		t.Fatalf("task escaped root: %q", task.Dir())
	}
	if err := os.WriteFile(filepath.Join(task.Dir(), "report.json"), []byte("report"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.CleanupStale(); err != nil {
		t.Fatalf("active task must be protected: %v", err)
	}
	if _, err := os.Stat(task.Dir()); err != nil {
		t.Fatalf("active task was removed: %v", err)
	}
	if err := workspace.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(task.Dir()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("owned task remains after Close: %v", err)
	}
	if _, err := os.Stat(workspace.Root()); err != nil {
		t.Fatalf("work root must remain: %v", err)
	}
	if err := task.Cleanup(); err != nil {
		t.Fatalf("cleanup should be idempotent: %v", err)
	}
}

func TestCleanupStalePreservesUnknownAndRejectsBadMarker(t *testing.T) {
	workspace, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(workspace.Root(), strings.Repeat("a", 32))
	if err := os.Mkdir(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeMarker(stale); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(workspace.Root(), strings.Repeat("b", 32))
	if err := os.Mkdir(foreign, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(foreign, markerName), []byte("not mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	unknown := filepath.Join(workspace.Root(), "keep.txt")
	if err := os.WriteFile(unknown, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	err = workspace.CleanupStale()
	if !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("bad marker should be rejected, got %v", err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale owned task remains: %v", err)
	}
	for _, path := range []string{foreign, unknown} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("unsafe/unknown path was removed %q: %v", path, err)
		}
	}
	if err := workspace.Close(); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("Close should preserve and report foreign task: %v", err)
	}
}

func TestCleanupRejectsOutsideAndWrongMarker(t *testing.T) {
	workspace, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	task, err := workspace.NewTask()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(task.Dir(), markerName), []byte("wrong"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := task.Cleanup(); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("wrong marker accepted: %v", err)
	}
	if _, err := os.Stat(task.Dir()); err != nil {
		t.Fatalf("task with wrong marker was removed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(task.Dir(), markerName), []byte(markerContents), 0o600); err != nil {
		t.Fatal(err)
	}

	outside := filepath.Join(t.TempDir(), strings.Repeat("c", 32))
	if err := os.Mkdir(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeMarker(outside); err != nil {
		t.Fatal(err)
	}
	if err := cleanupOwnedTask(workspace.Root(), outside); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("outside task accepted: %v", err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("outside directory was removed: %v", err)
	}
	if err := workspace.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSourceDirectoryOwnershipCleanup(t *testing.T) {
	workDir := t.TempDir()
	catalogPath := filepath.Join(workDir, "highlight_catalog.json")
	if err := os.WriteFile(catalogPath, []byte("fixed catalog"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"highlight_sources", "source_1"} {
		path, err := CreateSourceDir(workDir, name)
		if err != nil {
			t.Fatal(err)
		}
		if reopened, err := CreateSourceDir(workDir, name); err != nil || reopened != path {
			t.Fatalf("reopen owned source %q: path=%q err=%v", name, reopened, err)
		}
		if err := os.WriteFile(filepath.Join(path, "temporary.bin"), []byte("temporary"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	foreign := filepath.Join(workDir, "source_2")
	if err := os.Mkdir(foreign, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(foreign, markerName), []byte("foreign"), 0o600); err != nil {
		t.Fatal(err)
	}
	unknown := filepath.Join(workDir, "source_01")
	if err := os.Mkdir(unknown, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := CleanupTraditionalSourceDirs(workDir); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("foreign source marker accepted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workDir, "source_1")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("owned traditional source remains: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workDir, "highlight_sources")); err != nil {
		t.Fatalf("traditional cleanup removed raw sources: %v", err)
	}
	if err := CleanupSourceDir(workDir, filepath.Join(workDir, "highlight_sources")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{catalogPath, foreign, unknown} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("permanent/foreign path was removed %q: %v", path, err)
		}
	}

	outside := filepath.Join(t.TempDir(), "source_3")
	if err := os.Mkdir(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeMarker(outside); err != nil {
		t.Fatal(err)
	}
	if err := CleanupSourceDir(workDir, outside); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("outside source accepted: %v", err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("outside source was removed: %v", err)
	}
}

func TestSymlinkSourceDirectoryIsNotFollowed(t *testing.T) {
	workDir := t.TempDir()
	target := t.TempDir()
	keep := filepath.Join(target, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(workDir, "highlight_sources")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := CleanupSourceDir(workDir, link); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("linked raw source accepted: %v", err)
	}
	if contents, err := os.ReadFile(keep); err != nil || string(contents) != "keep" {
		t.Fatalf("raw source link target was modified: contents=%q err=%v", contents, err)
	}
}

func TestOpenSerializesSameOutput(t *testing.T) {
	output := t.TempDir()
	first, err := Open(output)
	if err != nil {
		t.Fatal(err)
	}
	type opened struct {
		workspace *Workspace
		err       error
	}
	secondResult := make(chan opened, 1)
	go func() {
		second, err := Open(output)
		secondResult <- opened{workspace: second, err: err}
	}()
	select {
	case result := <-secondResult:
		if result.workspace != nil {
			_ = result.workspace.Close()
		}
		t.Fatalf("second Open did not wait for output lock: %v", result.err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-secondResult:
		if result.err != nil {
			t.Fatal(result.err)
		}
		if err := result.workspace.Close(); err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second Open remained blocked after Close")
	}
}

func TestSymlinkWorkRootIsRejected(t *testing.T) {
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
	if err := os.Symlink(target, root); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if reopened, err := Open(output); !errors.Is(err, ErrUnsafePath) {
		if reopened != nil {
			_ = reopened.Close()
		}
		t.Fatalf("linked work root accepted: %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("linked root target was modified: %v", err)
	}
}

func TestSymlinkTaskIsNotFollowed(t *testing.T) {
	workspace, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	keep := filepath.Join(target, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(workspace.Root(), strings.Repeat("d", 32))
	if err := os.Symlink(target, link); err != nil {
		_ = workspace.Close()
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := workspace.CleanupStale(); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("linked task accepted: %v", err)
	}
	if contents, err := os.ReadFile(keep); err != nil || string(contents) != "keep" {
		t.Fatalf("link target was modified: contents=%q err=%v", contents, err)
	}
	if err := workspace.Close(); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("Close accepted linked task: %v", err)
	}
}
