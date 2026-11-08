package finalize

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"fengshen-slicer/generation_server/highlight/catalog"
)

func TestStreamManifestConcurrentRegisterRecordAndPlannedTotal(t *testing.T) {
	root := t.TempDir()
	outDir := filepath.Join(root, "out")
	manifest, err := NewStreamManifest("stream-task", root, outDir)
	if err != nil {
		t.Fatal(err)
	}
	const total = 12
	var registrations sync.WaitGroup
	registrationErrors := make(chan error, total)
	for index := total; index >= 1; index-- {
		index := index
		registrations.Add(1)
		go func() {
			defer registrations.Done()
			registrationErrors <- manifest.Register(catalog.Selected{
				Seq: index, HighlightID: fmt.Sprintf("h-%02d", index), EpisodeNumber: 1,
				StartSec: float64(index), EndSec: float64(index + 1),
				RawRelativePath: fmt.Sprintf("highlight_sources/E001_%04d.mp4", index),
			})
		}()
	}
	registrations.Wait()
	close(registrationErrors)
	for err := range registrationErrors {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := manifest.PlannedTotal(); got != total {
		t.Fatalf("planned total=%d want %d", got, total)
	}

	var records sync.WaitGroup
	recordErrors := make(chan error, total)
	for index := 1; index <= total; index++ {
		index := index
		output := filepath.Join(outDir, fmt.Sprintf("final-%02d.mp4", index))
		if err := os.MkdirAll(outDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(output, []byte("verified media"), 0o600); err != nil {
			t.Fatal(err)
		}
		records.Add(1)
		go func() {
			defer records.Done()
			recordErrors <- manifest.Record(context.Background(), index, output)
		}()
	}
	records.Wait()
	close(recordErrors)
	for err := range recordErrors {
		if err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join(outDir, "highlights.json"))
	if err != nil {
		t.Fatal(err)
	}
	var decoded Manifest
	if err := decodeStrict(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.SchemaVersion != catalog.SchemaVersion || decoded.TaskID != "stream-task" || len(decoded.Highlights) != total {
		t.Fatalf("unexpected stream manifest: %+v", decoded)
	}
	for index, highlight := range decoded.Highlights {
		if highlight.Seq != index+1 || highlight.Path != fmt.Sprintf("final-%02d.mp4", index+1) {
			t.Fatalf("manifest is not deterministic at %d: %+v", index, highlight)
		}
	}
}

func TestStreamManifestRejectsDuplicateAndUnsafeRegistration(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*catalog.Selected)
	}{
		{name: "sequence", mutate: func(item *catalog.Selected) {
			item.HighlightID = "other"
			item.RawRelativePath = "highlight_sources/other.mp4"
		}},
		{name: "highlight ID", mutate: func(item *catalog.Selected) { item.Seq = 2; item.RawRelativePath = "highlight_sources/other.mp4" }},
		{name: "source path", mutate: func(item *catalog.Selected) { item.Seq = 2; item.HighlightID = "other" }},
		{name: "empty highlight ID", mutate: func(item *catalog.Selected) {
			item.Seq = 2
			item.HighlightID = " "
			item.RawRelativePath = "highlight_sources/other.mp4"
		}},
		{name: "parent source path", mutate: func(item *catalog.Selected) {
			item.Seq = 2
			item.HighlightID = "other"
			item.RawRelativePath = "../other.mp4"
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			manifest, err := NewStreamManifest("duplicates", t.TempDir(), filepath.Join(t.TempDir(), "out"))
			if err != nil {
				t.Fatal(err)
			}
			base := catalog.Selected{Seq: 1, HighlightID: "h-1", RawRelativePath: "highlight_sources/h-1.mp4"}
			if err := manifest.Register(base); err != nil {
				t.Fatal(err)
			}
			test.mutate(&base)
			if err := manifest.Register(base); err == nil {
				t.Fatal("invalid dynamic registration was accepted")
			}
			if got := manifest.PlannedTotal(); got != 1 {
				t.Fatalf("failed registration changed planned total to %d", got)
			}
		})
	}
}

func TestStreamManifestRecordsOnlyRegisteredCompleteOutputs(t *testing.T) {
	root := t.TempDir()
	outDir := filepath.Join(root, "out")
	manifest, err := NewStreamManifest("verified", root, outDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := manifest.Register(catalog.Selected{Seq: 1, HighlightID: "h-1", RawRelativePath: "highlight_sources/h-1.mp4"}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(outDir, "empty.mp4")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := manifest.Record(context.Background(), 1, empty); err == nil {
		t.Fatal("empty output was recorded")
	}
	if err := manifest.Record(context.Background(), 2, empty); err == nil {
		t.Fatal("unregistered output was recorded")
	}
	if _, err := os.Stat(filepath.Join(outDir, "highlights.json")); !os.IsNotExist(err) {
		t.Fatalf("failed records created a manifest: %v", err)
	}
	valid := filepath.Join(outDir, "valid.mp4")
	if err := os.WriteFile(valid, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := manifest.Record(context.Background(), 1, valid); err != nil {
		t.Fatal(err)
	}
}
