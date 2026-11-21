package devapp

import (
	"os"
	"path/filepath"
	"testing"

	"fengshen-slicer/engine/internal/dev/store"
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

func TestHighlightOutputStateIgnoresForeignTaskManifest(t *testing.T) {
	root := t.TempDir()
	outDir := filepath.Join(root, "out")
	writeTaskManifest(t, outDir, "13")
	task := &store.Task{ID: 5, WorkDir: filepath.Join(root, "work")}
	has, err := highlightOutputState(task, outDir)
	if err != nil || has {
		t.Fatalf("foreign manifest blocked new task: has=%v err=%v", has, err)
	}
	writeTaskManifest(t, outDir, "5")
	has, err = highlightOutputState(task, outDir)
	if err != nil || !has {
		t.Fatalf("same-task manifest must block: has=%v err=%v", has, err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "highlights.json"), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	has, err = highlightOutputState(task, outDir)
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