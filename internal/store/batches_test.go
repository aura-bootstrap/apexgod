package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func openTestDB(t *testing.T) *BatchDB {
	t.Helper()
	db, err := OpenBatchDB(filepath.Join(t.TempDir(), "batches.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestOpenBatchDBIdempotent(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "batches.db")
	db1, err := OpenBatchDB(p)
	if err != nil {
		t.Fatal(err)
	}
	db1.Close()
	// 二次打开不报错(幂等建表)
	db2, err := OpenBatchDB(p)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	db2.Close()
}

func TestBatchCRUD(t *testing.T) {
	db := openTestDB(t)
	pid1, err := db.UpsertProject("捕蟹王", `W:\src`, `^第(\d+)集`)
	if err != nil {
		t.Fatal(err)
	}
	// 同键复用
	pid2, err := db.UpsertProject("捕蟹王", `W:\src`, `^第(\d+)集`)
	if err != nil || pid2 != pid1 {
		t.Fatalf("upsert reuse: %d vs %d (%v)", pid2, pid1, err)
	}
	if got, _ := db.FindProject("捕蟹王", `W:\src`, `^第(\d+)集`); got != pid1 {
		t.Fatalf("FindProject = %d", got)
	}

	params := map[string]any{"clip": map[string]any{"mode": "full"}, "workers": 3}
	pj, _ := json.Marshal(params)
	id, err := db.CreateBatch(&Batch{
		ProjectID: pid1, ProjectName: "捕蟹王", OutDir: `W:\src\切片`,
		OutName: "捕蟹王-{prefix}{seq:03d}.mp4", ParamsJSON: string(pj),
		Target: 30, WorkDir: `W:\ws\batches\0`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if id != 1 {
		t.Fatalf("batch id = %d", id)
	}

	bt, err := db.GetBatch(id)
	if err != nil {
		t.Fatal(err)
	}
	if bt.Status != BatchCreated || bt.Target != 30 || bt.ProjectName != "捕蟹王" {
		t.Fatalf("got %+v", bt)
	}
	// 快照 JSON 往返
	var back map[string]any
	if err := json.Unmarshal([]byte(bt.ParamsJSON), &back); err != nil {
		t.Fatal(err)
	}
	if back["workers"].(float64) != 3 {
		t.Fatalf("snapshot roundtrip: %v", back)
	}

	if err := db.SetStatus(id, BatchRunning); err != nil {
		t.Fatal(err)
	}
	bt, _ = db.GetBatch(id)
	if bt.Status != BatchRunning || bt.StartedAt == 0 {
		t.Fatalf("running: %+v", bt)
	}
	if err := db.AddCounts(id, 5, 1); err != nil {
		t.Fatal(err)
	}
	if err := db.AddCounts(id, 3, 0); err != nil {
		t.Fatal(err)
	}
	bt, _ = db.GetBatch(id)
	if bt.Done != 8 || bt.Failed != 1 {
		t.Fatalf("counts: %+v", bt)
	}
	if err := db.SetStatus(id, BatchDone); err != nil {
		t.Fatal(err)
	}
	bt, _ = db.GetBatch(id)
	if bt.Status != BatchDone || bt.FinishedAt == 0 {
		t.Fatalf("done: %+v", bt)
	}

	latest, err := db.LatestBatch(pid1)
	if err != nil || latest == nil || latest.ID != id {
		t.Fatalf("latest: %+v %v", latest, err)
	}
	if none, err := db.LatestBatch(999); err != nil || none != nil {
		t.Fatalf("latest missing should be nil: %v %v", none, err)
	}

	// 再建一批,id 自增
	id2, _ := db.CreateBatch(&Batch{ProjectID: pid1, ProjectName: "捕蟹王", Target: 10})
	if id2 != 2 {
		t.Fatalf("second batch id = %d", id2)
	}
	list, err := db.ListBatches(0)
	if err != nil || len(list) != 2 || list[0].ID != 2 {
		t.Fatalf("list: %+v %v", list, err)
	}
	limited, _ := db.ListBatches(1)
	if len(limited) != 1 || limited[0].ID != 2 {
		t.Fatalf("limit: %+v", limited)
	}

	if err := db.DeleteBatch(id2); err != nil {
		t.Fatal(err)
	}
	list, _ = db.ListBatches(0)
	if len(list) != 1 {
		t.Fatalf("after delete: %+v", list)
	}
}

func TestOpenBatchDBBadPath(t *testing.T) {
	// 父路径是普通文件时建目录必败(引擎据此降级,不崩)
	f := filepath.Join(t.TempDir(), "afile")
	os.WriteFile(f, []byte("x"), 0o644)
	_, err := OpenBatchDB(filepath.Join(f, "batches.db"))
	if err == nil {
		t.Fatal("file-as-dir should error")
	}
}
