package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/internal/store"
)

func TestBatchAPIHandlers(t *testing.T) {
	dir := t.TempDir()
	db, err := store.OpenBatchDB(filepath.Join(dir, "batches.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	workdir := filepath.Join(dir, "ws", "1")
	os.MkdirAll(workdir, 0o755)
	os.WriteFile(filepath.Join(workdir, "master.mp4"), []byte("x"), 0o644)
	pid, _ := db.UpsertProject("捕蟹王", `W:\src`, `^第(\d+)集`)
	id, _ := db.CreateBatch(&store.Batch{ProjectID: pid, ProjectName: "捕蟹王",
		OutDir: `W:\out`, ParamsJSON: "{}", Target: 30, Done: 5, WorkDir: workdir})

	s := &server{batchDB: db, batchMode: true, hub: newEventHub()}

	// GET list
	rec := httptest.NewRecorder()
	s.handleBatchesList(rec, httptest.NewRequest("GET", "/api/batches", nil))
	if rec.Code != 200 {
		t.Fatalf("list code = %d", rec.Code)
	}
	var listResp struct {
		Batches []store.Batch `json:"batches"`
	}
	json.Unmarshal(rec.Body.Bytes(), &listResp)
	if len(listResp.Batches) != 1 || listResp.Batches[0].Done != 5 {
		t.Fatalf("list: %+v", listResp)
	}

	// GET detail
	rec = httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/batches/1", nil)
	req.SetPathValue("id", "1")
	s.handleBatchDetail(rec, req)
	if rec.Code != 200 {
		t.Fatalf("detail code = %d", rec.Code)
	}

	// DELETE:工作区消失 + 行删除
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("DELETE", "/api/batches/1", nil)
	req.SetPathValue("id", "1")
	s.handleBatchDelete(rec, req)
	if rec.Code != 200 {
		t.Fatalf("delete code = %d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(workdir); !os.IsNotExist(err) {
		t.Fatal("workdir should be removed")
	}
	if _, err := db.GetBatch(id); err == nil {
		t.Fatal("batch row should be deleted")
	}

	// latest:无配置返回 null
	s2 := &server{batchDB: db, batchMode: true, hub: newEventHub(),
		cfgPath: filepath.Join(dir, "nonexist.json")}
	rec = httptest.NewRecorder()
	s2.handleBatchLatest(rec, httptest.NewRequest("GET", "/api/batches/latest", nil))
	if !strings.Contains(rec.Body.String(), `"batch":null`) {
		t.Fatalf("latest: %s", rec.Body.String())
	}
}

func TestBatchStopRequiresRunning(t *testing.T) {
	s := &server{hub: newEventHub()}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/batches/1/stop", nil)
	req.SetPathValue("id", "1")
	s.handleBatchStop(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("stop non-running should 409, got %d", rec.Code)
	}
}

func TestBatchStartDegraded(t *testing.T) {
	s := &server{hub: newEventHub()} // batchMode=false
	rec := httptest.NewRecorder()
	s.handleBatchStart(rec, httptest.NewRequest("POST", "/api/batches",
		strings.NewReader(`{"mode":"new"}`)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("degraded should 503, got %d", rec.Code)
	}
}
