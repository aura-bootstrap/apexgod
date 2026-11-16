package plan

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"testing"

	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/episode"
)

// 历史云端视觉档(schema 1 + server_config_ref)已不可表达:续跑必须 fail-closed,
// 且不得改写、迁移或补写任何历史字节。
func TestHistoricalCloudVisionCatalogFixtureIsRejectedWithoutRewriteOrAnalysis(t *testing.T) {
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
	zero := newSpies()
	request.Dependencies = zero.dependencies()
	request.HasOutputState = func(context.Context) (bool, error) {
		t.Fatal("historical catalog must be rejected before output probing")
		return false, nil
	}
	before, err := os.Stat(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Run(context.Background(), request); !errors.Is(err, catalog.ErrInvalid) {
		t.Fatalf("historical catalog was not rejected: %v", err)
	}
	zero.assertZero(t)
	after, err := os.ReadFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != fixture {
		t.Fatal("historical catalog bytes were rewritten")
	}
	afterInfo, err := os.Stat(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !before.ModTime().Equal(afterInfo.ModTime()) || before.Size() != afterInfo.Size() {
		t.Fatal("historical catalog was touched on rejection")
	}
}
