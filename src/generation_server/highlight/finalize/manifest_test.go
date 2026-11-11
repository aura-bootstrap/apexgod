package finalize

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"fengshen-slicer/generation_server/highlight/catalog"
	"fengshen-slicer/generation_server/highlight/domain"
)

func selectedFixture() []catalog.Selected {
	return []catalog.Selected{{
		Seq: 1, HighlightID: "E001-0001", EpisodeNumber: 1, StartSec: 10, EndSec: 30,
		Title: "标题", Score: 0.9, Reason: "理由", Tags: []string{"冲突"},
		RawRelativePath: "highlight_sources/E001_0001.mp4",
	}}
}

func TestRecordWritesOnlyVerifiedOutputAndIsIdempotent(t *testing.T) {
	root := t.TempDir()
	outDir := filepath.Join(root, "out")
	store, err := NewStore("7", root, outDir, selectedFixture())
	if err != nil {
		t.Fatal(err)
	}
	raw := filepath.Join(root, "highlight_sources", "E001_0001.mp4")
	if err := os.MkdirAll(filepath.Dir(raw), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(raw, []byte("raw"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.Record(context.Background(), 1, raw); err == nil {
		t.Fatal("raw outside output directory must not enter final manifest")
	}
	output := filepath.Join(outDir, "nested", "final.mp4")
	if err := os.MkdirAll(filepath.Dir(output), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("final"), 0o600); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := store.Record(context.Background(), 1, output); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join(outDir, "highlights.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.TaskID != "7" || len(manifest.Highlights) != 1 || manifest.Highlights[0].Path != "nested/final.mp4" {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}
	if !reflect.DeepEqual(manifest.Highlights[0].Tags, []string{"冲突"}) {
		t.Fatalf("tags lost: %+v", manifest.Highlights[0])
	}
}

func TestForeignTaskManifestIsArchivedAndNewTaskStarts(t *testing.T) {
	root := t.TempDir()
	outDir := filepath.Join(root, "out")
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		t.Fatal(err)
	}
	oldManifest := Manifest{SchemaVersion: catalog.SchemaVersion, TaskID: "13", Highlights: []Highlight{{
		Seq: 1, HighlightID: "E001-0001", EpisodeNumber: 1, Path: "old.mp4",
	}}}
	data, err := json.Marshal(oldManifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "highlights.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "old.mp4"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(outDir, "new.mp4")
	if err := os.WriteFile(output, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore("5", root, outDir, selectedFixture())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Record(context.Background(), 1, output); err != nil {
		t.Fatal(err)
	}
	current, err := os.ReadFile(filepath.Join(outDir, "highlights.json"))
	if err != nil {
		t.Fatal(err)
	}
	var decoded Manifest
	if err := decodeStrict(current, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.TaskID != "5" || len(decoded.Highlights) != 1 || decoded.Highlights[0].Path != "new.mp4" {
		t.Fatalf("unexpected current manifest: %+v", decoded)
	}
	archived, err := os.ReadFile(filepath.Join(outDir, "highlights-13.json"))
	if err != nil {
		t.Fatal(err)
	}
	var old Manifest
	if err := decodeStrict(archived, &old); err != nil {
		t.Fatal(err)
	}
	if old.TaskID != "13" || len(old.Highlights) != 1 || old.Highlights[0].Path != "old.mp4" {
		t.Fatalf("unexpected archived manifest: %+v", old)
	}
	if _, err := os.Stat(filepath.Join(outDir, "old.mp4")); err != nil {
		t.Fatalf("old output must remain: %v", err)
	}
}

func TestLegacyManifestContinuesWithoutSchemaMigration(t *testing.T) {
	root := t.TempDir()
	outDir := filepath.Join(root, "out")
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(outDir, "highlights.json")
	legacy, err := json.Marshal(Manifest{SchemaVersion: catalog.LegacySchemaVersion, TaskID: "legacy", Highlights: []Highlight{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(outDir, "final.mp4")
	if err := os.WriteFile(output, []byte("final"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore("legacy", root, outDir, selectedFixture())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Record(context.Background(), 1, output); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.SchemaVersion != catalog.LegacySchemaVersion || len(manifest.Highlights) != 1 {
		t.Fatalf("legacy manifest was not preserved: %+v", manifest)
	}
}

func TestZeroSelectionDoesNotCreateOutputDirectory(t *testing.T) {
	root := t.TempDir()
	outDir := filepath.Join(root, "empty-output")
	store, err := NewStore("8", root, outDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.WriteSummary(domain.AnalysisSummary{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(outDir); !os.IsNotExist(err) {
		t.Fatalf("zero selection created output directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "analysis_summary.json")); err != nil {
		t.Fatal(err)
	}
}
