package main

// 批次体系：建立/续跑/查询/清理 + 存量迁移 + 状态机与计数落库。
// 批次 = 参数快照 + 项目 + 输出目录的绑定(见 spec: batch-system)。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/dedup"
	"fengshen-slicer/internal/engine"
	"fengshen-slicer/internal/store"
)

// batchRoot 批次工作区根目录(exeDir 相对)。
func (s *server) batchRoot() string { return filepath.Join(s.exeDir, "workspace", "batches") }

// initBatchDB 启动时打开批次库;失败降级无批次模式(记日志,不崩)。
func (s *server) initBatchDB() {
	db, err := store.OpenBatchDB(filepath.Join(s.exeDir, "batches.db"))
	if err != nil {
		fmt.Println("批次库打开失败(降级为无批次模式):", err)
		return
	}
	s.batchDB = db
	s.batchMode = true
	s.migrateLegacyWorkspace()
}

// handleBatchStart POST /api/batches {mode:"new"|"resume", batch_id?}
func (s *server) handleBatchStart(w http.ResponseWriter, r *http.Request) {
	if !s.batchMode {
		writeErr(w, http.StatusServiceUnavailable, "批次功能不可用(批次库打开失败)")
		return
	}
	var req struct {
		Mode    string `json:"mode"`
		BatchID int64  `json:"batch_id"`
	}
	json.NewDecoder(r.Body).Decode(&req)
	if req.Mode == "" {
		req.Mode = "new"
	}

	var bt *store.Batch
	var err error
	if req.Mode == "resume" {
		bt, err = s.resumeBatch(req.BatchID)
	} else {
		bt, err = s.createBatch()
	}
	if err != nil {
		code := http.StatusUnprocessableEntity
		if strings.Contains(err.Error(), "已有任务") {
			code = http.StatusConflict
		}
		writeErr(w, code, err.Error())
		return
	}

	if err := s.startBatchRun(bt); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"batch_id": bt.ID, "status": "started"})
}

// createBatch 用当前全局配置快照建立新批次。
func (s *server) createBatch() (*store.Batch, error) {
	cfg, err := s.loadConfig()
	if err != nil {
		return nil, fmt.Errorf("配置读取失败: %v", err)
	}
	if errs := cfg.Validate(); len(errs) > 0 {
		return nil, fmt.Errorf("配置校验失败: %v", errs)
	}
	pid, err := s.batchDB.UpsertProject(cfg.Project, cfg.SrcDir, cfg.EpisodeRegex)
	if err != nil {
		return nil, err
	}
	snap, _ := json.Marshal(cfg)
	workRoot := s.batchRoot()
	os.MkdirAll(workRoot, 0o755)
	bt := &store.Batch{
		ProjectID: pid, ProjectName: cfg.Project,
		OutDir: cfg.OutDir, OutName: cfg.OutName,
		ParamsJSON: string(snap), Target: cfg.VersionsPerProcess,
	}
	id, err := s.batchDB.CreateBatch(bt)
	if err != nil {
		return nil, err
	}
	bt.ID = id
	bt.WorkDir = filepath.Join(workRoot, fmt.Sprint(id))
	os.MkdirAll(bt.WorkDir, 0o755)
	if err := s.batchDB.UpdateWorkDir(id, bt.WorkDir); err != nil {
		return nil, err
	}
	return bt, nil
}

// resumeBatch 取既有批次(指定 id 或该项目最近批次),校验工作区存在。
func (s *server) resumeBatch(batchID int64) (*store.Batch, error) {
	var bt *store.Batch
	var err error
	if batchID := batchID; batchID > 0 {
		bt, err = s.batchDB.GetBatch(batchID)
		if err != nil {
			return nil, fmt.Errorf("批次 %d 不存在", batchID)
		}
	} else {
		cfg, err2 := s.loadConfig()
		if err2 != nil {
			return nil, err2
		}
		pid, err2 := s.batchDB.FindProject(cfg.Project, cfg.SrcDir, cfg.EpisodeRegex)
		if err2 != nil {
			return nil, err2
		}
		if pid == 0 {
			return nil, fmt.Errorf("当前项目没有历史批次,请新建批次")
		}
		bt, err = s.batchDB.LatestBatch(pid)
		if err != nil || bt == nil {
			return nil, fmt.Errorf("当前项目没有历史批次,请新建批次")
		}
	}
	if bt.Status == store.BatchRunning {
		return nil, fmt.Errorf("批次 %d 正在运行", bt.ID)
	}
	if _, err := os.Stat(bt.WorkDir); err != nil {
		s.batchDB.SetStatus(bt.ID, store.BatchFailed)
		return nil, fmt.Errorf("批次 %d 的工作区已丢失,不可续跑", bt.ID)
	}
	return bt, nil
}

// cfgFromBatch 从批次快照还原运行配置。
func cfgFromBatch(bt *store.Batch) (*config.Config, error) {
	cfg := config.Default()
	if bt.ParamsJSON == "" {
		return cfg, nil
	}
	if err := json.Unmarshal([]byte(bt.ParamsJSON), cfg); err != nil {
		return nil, fmt.Errorf("批次 %d 快照损坏: %v", bt.ID, err)
	}
	// 批次字段权威(快照之外以列为辅)
	if bt.OutDir != "" {
		cfg.OutDir = bt.OutDir
	}
	if bt.OutName != "" {
		cfg.OutName = bt.OutName
	}
	return cfg, nil
}

// startBatchRun 启动批次运行(共享启动器)。
func (s *server) startBatchRun(bt *store.Batch) error {
	cfg, err := cfgFromBatch(bt)
	if err != nil {
		return err
	}
	if errs := cfg.Validate(); len(errs) > 0 {
		return fmt.Errorf("批次 %d 快照配置校验失败: %v", bt.ID, errs)
	}
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return fmt.Errorf("已有任务在运行")
	}
	s.running = true
	s.done = 0
	s.total = bt.Target
	s.stopped = false
	s.currentBatchID = bt.ID
	s.mu.Unlock()

	if err := s.runner.Exist(); err != nil {
		s.mu.Lock()
		s.running = false
		s.mu.Unlock()
		return fmt.Errorf("ffmpeg 未就绪: %v", err)
	}
	s.batchDB.SetStatus(bt.ID, store.BatchRunning)

	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.cancel = cancel
	s.mu.Unlock()
	events := make(chan engine.Event, 256)
	go s.consume(events, bt.Target)
	go func() {
		if err := engine.Run(ctx, cfg, s.runner, bt.WorkDir, events); err != nil {
			events <- engine.Event{Type: engine.EvError, Msg: err.Error()}
		}
	}()
	return nil
}

func (s *server) handleBatchesList(w http.ResponseWriter, r *http.Request) {
	if !s.batchMode {
		writeJSON(w, http.StatusOK, map[string]any{"batches": []any{}, "degraded": true})
		return
	}
	list, err := s.batchDB.ListBatches(200)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"batches": list})
}

func (s *server) handleBatchDetail(w http.ResponseWriter, r *http.Request) {
	if !s.batchMode {
		writeErr(w, http.StatusServiceUnavailable, "批次功能不可用")
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	bt, err := s.batchDB.GetBatch(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "批次不存在")
		return
	}
	writeJSON(w, http.StatusOK, bt)
}

func (s *server) handleBatchStop(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	s.mu.Lock()
	running := s.running && s.currentBatchID == id
	s.mu.Unlock()
	if !running {
		writeErr(w, http.StatusConflict, "该批次未在运行")
		return
	}
	s.mu.Lock()
	cancel := s.cancel
	s.stopped = true
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "stopping"})
}

func (s *server) handleBatchDelete(w http.ResponseWriter, r *http.Request) {
	if !s.batchMode {
		writeErr(w, http.StatusServiceUnavailable, "批次功能不可用")
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	s.mu.Lock()
	busy := s.running && s.currentBatchID == id
	s.mu.Unlock()
	if busy {
		writeErr(w, http.StatusConflict, "批次正在运行,不能删除")
		return
	}
	bt, err := s.batchDB.GetBatch(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "批次不存在")
		return
	}
	if bt.WorkDir != "" {
		if err := os.RemoveAll(bt.WorkDir); err != nil {
			writeErr(w, http.StatusInternalServerError, "工作区删除失败: "+err.Error())
			return
		}
	}
	if err := s.batchDB.DeleteBatch(id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *server) handleBatchLatest(w http.ResponseWriter, r *http.Request) {
	if !s.batchMode {
		writeJSON(w, http.StatusOK, map[string]any{"batch": nil})
		return
	}
	cfg, err := s.loadConfig()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	pid, err := s.batchDB.FindProject(cfg.Project, cfg.SrcDir, cfg.EpisodeRegex)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if pid == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"batch": nil})
		return
	}
	bt, err := s.batchDB.LatestBatch(pid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"batch": bt})
}

// migrateLegacyWorkspace 把旧版单一 workspace 迁移为批次 #1(幂等)。
// 注意批次根在 workspace 内部,不能把 workspace 整个 rename(会搬进自己子目录),
// 因此逐项把旧内容搬入 workspace/batches/1/。
func (s *server) migrateLegacyWorkspace() {
	oldRoot := filepath.Join(s.exeDir, "workspace")
	if _, err := os.Stat(filepath.Join(oldRoot, "store")); err != nil {
		return // 没有旧数据
	}
	if list, err := s.batchDB.ListBatches(1); err == nil && len(list) > 0 {
		return // 已有批次记录,幂等
	}
	cfg, err := s.loadConfig()
	if err != nil {
		return
	}
	newRoot := filepath.Join(s.batchRoot(), "1")
	if err := os.MkdirAll(newRoot, 0o755); err != nil {
		return
	}
	entries, err := os.ReadDir(oldRoot)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.Name() == "batches" {
			continue // 批次根本身不搬
		}
		if err := os.Rename(filepath.Join(oldRoot, e.Name()), filepath.Join(newRoot, e.Name())); err != nil {
			fmt.Println("旧工作区搬移失败:", e.Name(), err)
			return // 下次启动再试
		}
	}
	// 判定状态:有未完成 Pending → stopped,否则 done
	status := store.BatchDone
	target := cfg.VersionsPerProcess
	if st, err := dedup.OpenStore(filepath.Join(newRoot, "store")); err == nil {
		if p := st.Pending(cfg.VersionsPerProcess); len(p) > 0 {
			status = store.BatchStopped
		}
	}
	pid, err := s.batchDB.UpsertProject(cfg.Project, cfg.SrcDir, cfg.EpisodeRegex)
	if err != nil {
		return
	}
	snap, _ := json.Marshal(cfg)
	if _, err := s.batchDB.CreateBatch(&store.Batch{
		ProjectID: pid, ProjectName: cfg.Project + "(迁移)",
		OutDir: cfg.OutDir, OutName: cfg.OutName, ParamsJSON: string(snap),
		Status: status, Target: target, WorkDir: newRoot,
	}); err != nil {
		fmt.Println("迁移登记失败:", err)
		return
	}
	fmt.Println("旧工作区已迁移为批次 #1")
}
