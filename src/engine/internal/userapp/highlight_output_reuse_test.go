package userapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/user/store"
)

func writeTaskManifest(t *testing.T, outDir, taskID string) {
	t.Helper()
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "highlights.json"), []byte(`{"schema_version":2,"task_id":"`+taskID+`","highlights":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUserHighlightOutputStateIgnoresForeignTaskManifest(t *testing.T) {
	root := t.TempDir()
	outDir := filepath.Join(root, "out")
	writeTaskManifest(t, outDir, "13")
	task := &store.Task{ID: 5, WorkDir: filepath.Join(root, "work")}
	has, err := userHighlightOutputState(task, outDir)
	if err != nil || has {
		t.Fatalf("foreign manifest blocked new task: has=%v err=%v", has, err)
	}
	writeTaskManifest(t, outDir, "5")
	has, err = userHighlightOutputState(task, outDir)
	if err != nil || !has {
		t.Fatalf("same-task manifest must block: has=%v err=%v", has, err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "highlights.json"), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	has, err = userHighlightOutputState(task, outDir)
	if err != nil || !has {
		t.Fatalf("unknown manifest must stay blocking: has=%v err=%v", has, err)
	}
}

func TestCenterHighlightCompletedIgnoresForeignManifest(t *testing.T) {
	root := t.TempDir()
	outDir := filepath.Join(root, "out")
	writeTaskManifest(t, outDir, "13")
	count, err := centerHighlightCompleted(&store.Task{ID: 5, WorkDir: filepath.Join(root, "work")}, outDir)
	if err != nil || count != 0 {
		t.Fatalf("foreign manifest count=%d err=%v", count, err)
	}
}

func TestCenterJournalFailureClearsActive(t *testing.T) {
	workDir := t.TempDir()
	journal, err := openCenterJobJournal(workDir, "5", strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.begin(); err != nil {
		t.Fatal(err)
	}
	reloaded, err := openCenterJobJournal(workDir, "5", strings.Repeat("a", 64))
	if err != nil || !reloaded.data.Active {
		t.Fatalf("journal must stay active after begin: active=%v err=%v", reloaded.data.Active, err)
	}
	if err := journal.finish(); err != nil {
		t.Fatal(err)
	}
	reloaded, err = openCenterJobJournal(workDir, "5", strings.Repeat("a", 64))
	if err != nil || reloaded.data.Active {
		t.Fatalf("journal must clear active after a clean failure: active=%v err=%v", reloaded.data.Active, err)
	}
}
