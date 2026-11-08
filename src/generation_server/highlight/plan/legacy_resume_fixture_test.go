package plan

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"

	"fengshen-slicer/generation_server/highlight/catalog"
	"fengshen-slicer/generation_server/highlight/episode"
)

func TestHistoricalCloudVisionCatalogFixtureResumesWithoutRewriteOrAnalysis(t *testing.T) {
	request, _ := newTestRequest(t)
	fingerprint, err := episode.Fingerprint(request.Episodes)
	if err != nil {
		t.Fatal(err)
	}
	fixture := fmt.Sprintf(`{
  "schema_version": 1,
  "task_id": "task-1",
  "task_mode": "highlight",
  "input_fingerprint": %q,
  "execution": {
    "server_config_ref": {
      "track": "traditional",
      "version": 7,
      "sha256": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
      "secret_revision": "revision-7"
    }
  },
  "selected": [{
    "seq": 1,
    "highlight_id": "E001-0001",
    "episode": 1,
    "source_path": %s,
    "source_size": 12,
    "source_mtime_ns": 1700000000123456789,
    "start_sec": 5,
    "end_sec": 15,
    "title": "旧视觉高光",
    "score": 0.9,
    "reason": "旧视觉审核通过",
    "tags": ["冲突"],
    "raw_relative_path": "highlight_sources/E001_0001.mp4"
  }],
  "analysis_summary": {}
}`, fingerprint, strconv.Quote(request.Episodes[0].VideoPath))
	store := catalog.NewStore(request.WorkDir)
	if err := os.WriteFile(store.Path, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	execution := catalog.Execution{ServerConfigRef: &catalog.ConfigRef{
		Track: "traditional", Version: 7,
		SHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", SecretRevision: "revision-7",
	}}
	request.Execution = execution
	zero := newSpies()
	request.Dependencies = zero.dependencies()
	request.HasOutputState = func(context.Context) (bool, error) {
		t.Fatal("historical catalog must resume before output probing")
		return false, nil
	}
	result, err := Run(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Resumed || result.Catalog.SchemaVersion != catalog.LegacySchemaVersion || len(result.Selected) != 1 {
		t.Fatalf("historical catalog did not resume: %+v", result)
	}
	zero.assertZero(t)
	after, err := os.ReadFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != fixture {
		t.Fatal("historical catalog bytes were rewritten")
	}
}
