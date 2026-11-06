package catalog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
)

func validCatalog(taskID string) Catalog {
	return Catalog{
		SchemaVersion: SchemaVersion, TaskID: taskID, TaskMode: "highlight", InputFingerprint: strings.Repeat("a", 64),
		Execution: Execution{ServerConfigRef: &ConfigRef{Track: "traditional", Version: 7, SHA256: strings.Repeat("b", 64), SecretRevision: "revision-7"}},
		Selected: []Selected{{
			Seq: 1, HighlightID: "E001-00000-000", EpisodeNumber: 1, SourcePath: `C:\episodes\E01.mp4`,
			SourceSize: 100, SourceMTimeNS: 123, StartSec: 1, EndSec: 10, Title: "完整事件", Score: 0.9,
			Reason: "完整铺垫", Tags: []string{"冲突"}, RawRelativePath: "highlight_sources/E001_0001.mp4",
		}},
		AnalysisSummary: domain.NewAnalysisSummary(1, 0.7, 0.8),
	}
}

func TestImmutableCatalogRoundTripResumeAndLeakCheck(t *testing.T) {
	store := NewStore(t.TempDir())
	value := validCatalog("task-1")
	if err := store.Create(value); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Resume("task-1", value.InputFingerprint, value.Execution)
	if err != nil || len(loaded.Selected) != 1 || loaded.Selected[0].Seq != 1 {
		t.Fatalf("resume failed: %+v %v", loaded, err)
	}
	value.TaskID = "changed"
	if err := store.Create(value); err == nil {
		t.Fatal("existing catalog was replaced")
	}
	loaded.TaskID = "changed"
	if _, err := store.Resume("task-1", loaded.InputFingerprint, loaded.Execution); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Resume("task-1", strings.Repeat("c", 64), loaded.Execution); err == nil {
		t.Fatal("input fingerprint mismatch accepted")
	}
	data, err := os.ReadFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"api_key", "SecretARN", "SecretVersionID", "data:image", "prompt"} {
		if strings.Contains(string(data), forbidden) {
			t.Fatalf("catalog contains forbidden material %q: %s", forbidden, data)
		}
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
}

func TestCatalogRejectsCorruptionUnsafePathsAndIdentityMismatch(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*Catalog)
	}{
		{name: "sequence", mutate: func(c *Catalog) { c.Selected[0].Seq = 2 }},
		{name: "absolute raw", mutate: func(c *Catalog) { c.Selected[0].RawRelativePath = `C:\temp\raw.mp4` }},
		{name: "parent raw", mutate: func(c *Catalog) { c.Selected[0].RawRelativePath = "../raw.mp4" }},
		{name: "wrong track", mutate: func(c *Catalog) { c.Execution.ServerConfigRef.Track = "v3" }},
		{name: "bad range", mutate: func(c *Catalog) { c.Selected[0].EndSec = c.Selected[0].StartSec }},
	} {
		t.Run(test.name, func(t *testing.T) {
			value := validCatalog("task")
			test.mutate(&value)
			if err := value.Validate(); err == nil {
				t.Fatal("invalid catalog accepted")
			}
		})
	}
	store := NewStore(t.TempDir())
	if err := os.MkdirAll(filepath.Dir(store.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"schema_version":1} trailing`, `{"schema_version":1,"unknown":true}`} {
		if err := os.WriteFile(store.Path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Load(); err == nil {
			t.Fatalf("corrupt catalog accepted: %s", body)
		}
	}
}
