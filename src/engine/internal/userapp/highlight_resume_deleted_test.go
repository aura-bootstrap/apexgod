package userapp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/engine"
	"fengshen-slicer/engine/internal/user/store"
)

func TestUserHighlightEpisodesForRunAllowsDeletedFilesOnlyOnExistingStreamResume(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "work")
	srcDir := filepath.Join(root, "src")
	os.MkdirAll(workDir, 0o700)
	os.MkdirAll(srcDir, 0o700)
	ep1 := filepath.Join(srcDir, "剧_第001集.mp4")
	ep3 := filepath.Join(srcDir, "剧_第003集.mp4")
	os.WriteFile(ep1, []byte("one"), 0o600)
	os.WriteFile(ep3, []byte("three"), 0o600)
	filesJSON, _ := json.Marshal([]string{ep1, filepath.Join(srcDir, "剧_第002集.mp4"), ep3})
	tk := &store.Task{WorkDir: workDir, SrcDir: srcDir, EpisodeFiles: string(filesJSON)}

	if _, err := userHighlightEpisodesForRun(tk, true); err == nil {
		t.Fatal("fresh streaming task without catalog must still reject missing EpisodeFiles")
	}
	if err := os.WriteFile(catalog.NewStreamStore(workDir).Path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Remove(ep1)
	got, err := userHighlightEpisodesForRun(tk, true)
	if err != nil || len(got) != 1 || got[0].EpisodeNumber != 3 {
		t.Fatalf("resume with deleted EpisodeFiles failed: %+v %v", got, err)
	}
}

func TestFinishCenterHighlightTargetReachedEmitsAllDone(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "work")
	outDir := filepath.Join(root, "out")
	os.MkdirAll(workDir, 0o700)
	os.MkdirAll(outDir, 0o700)
	dedupStore, err := dedup.OpenStore(filepath.Join(workDir, "store"))
	if err != nil {
		t.Fatal(err)
	}
	for _, seq := range []int{1, 2} {
		if err := dedupStore.MarkDone(seq); err != nil {
			t.Fatal(err)
		}
	}
	raw := []byte(`{"schema_version":2,"task_id":"77","highlights":[{"seq":1,"highlight_id":"E001-0001","episode":1,"source_start_sec":1,"source_end_sec":5,"title":"t1","score":0.8,"reason":"r1","tags":[],"path":"a.mp4"},{"seq":2,"highlight_id":"E001-0002","episode":1,"source_start_sec":6,"source_end_sec":10,"title":"t2","score":0.8,"reason":"r2","tags":[],"path":"b.mp4"}]}`)
	if err := os.WriteFile(filepath.Join(outDir, "highlights.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	inner := make(chan engine.Event, 16)
	tk := &store.Task{ID: 77, WorkDir: workDir, Target: 2}
	if err := finishCenterHighlight(tk, outDir, engine.NewHighlightProgressEmitter(inner), inner, domain.AnalysisSummary{}, 7, nil); err != nil {
		t.Fatalf("expected all done, got %v", err)
	}
	close(inner)
	foundAllDone := false
	for ev := range inner {
		if ev.Type == engine.EvAllDone {
			foundAllDone = true
		}
	}
	if !foundAllDone {
		t.Fatal("expected EvAllDone event")
	}
}
