package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/dedup"
	"fengshen-slicer/internal/engine"
	"fengshen-slicer/internal/store"
)

func TestCfgFromBatch(t *testing.T) {
	snap := config.Default()
	snap.Clip.Mode = "window"
	snap.Workers = 5
	snap.OutDir = `W:\old\out`
	pj, _ := json.Marshal(snap)
	bt := &store.Batch{ID: 7, ParamsJSON: string(pj), OutDir: `W:\src\切片`, OutName: "x-{seq}.mp4"}
	cfg, err := cfgFromBatch(bt)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Clip.Mode != "window" || cfg.Workers != 5 {
		t.Fatalf("snapshot not restored: %+v", cfg)
	}
	if cfg.OutDir != `W:\src\切片` || cfg.OutName != "x-{seq}.mp4" {
		t.Fatalf("batch fields not authoritative: %s %s", cfg.OutDir, cfg.OutName)
	}
	if _, err := cfgFromBatch(&store.Batch{ID: 9, ParamsJSON: "{broken"}); err == nil {
		t.Fatal("corrupt snapshot should error")
	}
}

func TestConsumeBatchStateMachine(t *testing.T) {
	dir := t.TempDir()
	db, err := store.OpenBatchDB(filepath.Join(dir, "batches.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	pid, _ := db.UpsertProject("p", "W:\\src", "^x")
	id, _ := db.CreateBatch(&store.Batch{ProjectID: pid, ProjectName: "p", Target: 3})

	s := &server{batchDB: db, batchMode: true, currentBatchID: id, hub: newEventHub()}
	events := make(chan engine.Event, 16)
	done := make(chan struct{})
	go func() {
		s.consume(events, 3)
		close(done)
	}()
	events <- engine.Event{Type: engine.EvTaskDone, Msg: "成功"}
	events <- engine.Event{Type: engine.EvTaskDone, Msg: "失败: x"}
	events <- engine.Event{Type: engine.EvAllDone}
	<-done
	close(events)

	bt, _ := db.GetBatch(id)
	if bt.Done != 1 || bt.Failed != 1 {
		t.Fatalf("counts: %+v", bt)
	}
	if bt.Status != store.BatchDone {
		t.Fatalf("status = %s", bt.Status)
	}

	// stop 场景: stopped 标志 + EvAllDone → stopped
	id2, _ := db.CreateBatch(&store.Batch{ProjectID: pid, ProjectName: "p", Target: 2})
	s2 := &server{batchDB: db, batchMode: true, currentBatchID: id2, stopped: true, hub: newEventHub()}
	events2 := make(chan engine.Event, 4)
	done2 := make(chan struct{})
	go func() {
		s2.consume(events2, 2)
		close(done2)
	}()
	events2 <- engine.Event{Type: engine.EvAllDone}
	<-done2
	close(events2)
	bt2, _ := db.GetBatch(id2)
	if bt2.Status != store.BatchStopped {
		t.Fatalf("stop path status = %s", bt2.Status)
	}
}

func TestMigrationIdempotent(t *testing.T) {
	exeDir := t.TempDir()
	cfg := config.Default()
	cfg.Save(filepath.Join(exeDir, "config.json"))
	// 造旧 workspace:store/done.txt 完成 3 个,共 30 目标 → 有未完成 → stopped
	ws := filepath.Join(exeDir, "workspace")
	st, err := dedup.OpenStore(filepath.Join(ws, "store"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		st.MarkDone(i)
	}
	os.WriteFile(filepath.Join(ws, "master.mp4"), []byte("x"), 0o644)

	s := &server{exeDir: exeDir, cfgPath: filepath.Join(exeDir, "config.json")}
	s.initBatchDB()
	defer s.batchDB.Close()
	list, err := s.batchDB.ListBatches(0)
	if err != nil || len(list) != 1 {
		t.Fatalf("after migrate: %+v %v", list, err)
	}
	if list[0].Status != store.BatchStopped {
		t.Fatalf("legacy status = %s", list[0].Status)
	}
	// 批次 #1 工作区已就位
	if _, err := os.Stat(filepath.Join(s.batchRoot(), "1", "master.mp4")); err != nil {
		t.Fatal("legacy workspace should be moved to batches/1")
	}
	// 幂等:再跑 init 不产生批次 #2
	s2 := &server{exeDir: exeDir, cfgPath: filepath.Join(exeDir, "config.json")}
	s2.initBatchDB()
	defer s2.batchDB.Close()
	list, _ = s2.batchDB.ListBatches(10)
	if len(list) != 1 {
		t.Fatalf("should still be 1 batch: %+v", list)
	}
}
