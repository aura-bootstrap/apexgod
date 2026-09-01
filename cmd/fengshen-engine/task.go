package main

// 任务体系:创建/运行(续跑)/查询/删除 + 状态机与计数落库。
// 任务 = 项目信息(目录/剧集/命名) + 参数快照 + 运行状态;
// 引擎单例,同一时刻只运行一个任务,运行即断点续跑。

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
	"fengshen-slicer/internal/engine"
	"fengshen-slicer/internal/store"
)

// taskRoot 任务工作区根目录(exeDir 相对)。
func (s *server) taskRoot() string { return filepath.Join(s.exeDir, "workspace", "tasks") }

// initTaskDB 启动时打开任务库并清除旧批次库(批次体系已废弃);
// 失败降级无任务模式(记日志,不崩)。
func (s *server) initTaskDB() {
	for _, pat := range []string{"batches.db", "batches.db-journal", "batches.db-wal", "batches.db-shm"} {
		os.Remove(filepath.Join(s.exeDir, pat))
	}
	db, err := store.OpenTaskDB(filepath.Join(s.exeDir, "tasks.db"))
	if err != nil {
		fmt.Println("任务库打开失败(降级为无任务模式):", err)
		return
	}
	s.taskDB = db
	s.taskMode = true
}

// handleTaskCreate POST /api/tasks {name,src_dir,episode_regex,episode_files[],out_dir,out_name,run_now}
// 用当前全局配置做参数快照,任务字段覆盖快照对应项。
func (s *server) handleTaskCreate(w http.ResponseWriter, r *http.Request) {
	if !s.taskMode {
		writeErr(w, http.StatusServiceUnavailable, "任务功能不可用(任务库打开失败)")
		return
	}
	var req struct {
		Name         string   `json:"name"`
		SrcDir       string   `json:"src_dir"`
		EpisodeRegex string   `json:"episode_regex"`
		EpisodeFiles []string `json:"episode_files"`
		OutDir       string   `json:"out_dir"`
		OutName      string   `json:"out_name"`
		RunNow       bool     `json:"run_now"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求解析失败")
		return
	}
	if strings.TrimSpace(req.SrcDir) == "" {
		writeErr(w, http.StatusUnprocessableEntity, "素材目录为空")
		return
	}
	if len(req.EpisodeFiles) == 0 && strings.TrimSpace(req.EpisodeRegex) == "" {
		writeErr(w, http.StatusUnprocessableEntity, "未选择剧集(正则与文件列表都为空)")
		return
	}

	cfg, err := s.loadConfig()
	if err != nil {
		cfg = config.Default()
	}
	// 任务字段覆盖快照;空值不覆盖(手动模式无正则、未填命名时沿用配置里的有效值)
	cfg.Project = req.Name
	cfg.SrcDir = req.SrcDir
	if strings.TrimSpace(req.EpisodeRegex) != "" {
		cfg.EpisodeRegex = req.EpisodeRegex
	}
	cfg.EpisodeFiles = req.EpisodeFiles
	if strings.TrimSpace(req.OutName) != "" {
		cfg.OutName = req.OutName
	}
	if strings.TrimSpace(req.OutDir) != "" {
		cfg.OutDir = req.OutDir
	} else {
		cfg.OutDir = filepath.Join(req.SrcDir, "切片")
	}
	if strings.TrimSpace(cfg.Project) == "" {
		cfg.Project = filepath.Base(req.SrcDir)
	}
	if errs := cfg.Validate(); len(errs) > 0 {
		writeErr(w, http.StatusUnprocessableEntity, fmt.Sprintf("配置校验失败: %v", errs))
		return
	}
	snap, _ := json.Marshal(cfg)
	filesJSON, _ := json.Marshal(req.EpisodeFiles)

	workRoot := s.taskRoot()
	os.MkdirAll(workRoot, 0o755)
	// 行字段与真实运行配置严格一致(以 cfg 为准回写)
	tk := &store.Task{
		Name: cfg.Project, SrcDir: cfg.SrcDir, EpisodeRegex: cfg.EpisodeRegex,
		EpisodeFiles: string(filesJSON), OutDir: cfg.OutDir, OutName: cfg.OutName,
		ParamsJSON: string(snap), Target: cfg.VersionsPerProcess,
	}
	id, err := s.taskDB.CreateTask(tk)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	tk.ID = id
	tk.WorkDir = filepath.Join(workRoot, fmt.Sprint(id))
	os.MkdirAll(tk.WorkDir, 0o755)
	if err := s.taskDB.UpdateWorkDir(id, tk.WorkDir); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	if req.RunNow {
		if err := s.startTaskRun(tk); err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{"task": tk})
}

// handleTaskRun POST /api/tasks/{id}/run — 运行=断点续跑(已完成版本不重做)。
func (s *server) handleTaskRun(w http.ResponseWriter, r *http.Request) {
	if !s.taskMode {
		writeErr(w, http.StatusServiceUnavailable, "任务功能不可用")
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	tk, err := s.taskDB.GetTask(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "任务不存在")
		return
	}
	if tk.Status == store.TaskRunning {
		writeErr(w, http.StatusConflict, fmt.Sprintf("任务 %d 正在运行", tk.ID))
		return
	}
	if _, err := os.Stat(tk.WorkDir); err != nil {
		s.taskDB.SetStatus(tk.ID, store.TaskFailed)
		writeErr(w, http.StatusUnprocessableEntity, fmt.Sprintf("任务 %d 的工作区已丢失,不可续跑", tk.ID))
		return
	}
	if err := s.startTaskRun(tk); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"task_id": tk.ID, "status": "started"})
}

// cfgFromTask 从任务快照还原运行配置。
func cfgFromTask(tk *store.Task) (*config.Config, error) {
	cfg := config.Default()
	if tk.ParamsJSON == "" {
		return cfg, nil
	}
	if err := json.Unmarshal([]byte(tk.ParamsJSON), cfg); err != nil {
		return nil, fmt.Errorf("任务 %d 快照损坏: %v", tk.ID, err)
	}
	// 任务字段权威(快照之外以列为辅)
	if tk.OutDir != "" {
		cfg.OutDir = tk.OutDir
	}
	if tk.OutName != "" {
		cfg.OutName = tk.OutName
	}
	return cfg, nil
}

// startTaskRun 启动任务运行(共享启动器;引擎单例,同时只跑一个)。
func (s *server) startTaskRun(tk *store.Task) error {
	cfg, err := cfgFromTask(tk)
	if err != nil {
		return err
	}
	if errs := cfg.Validate(); len(errs) > 0 {
		return fmt.Errorf("任务 %d 快照配置校验失败: %v", tk.ID, errs)
	}
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return fmt.Errorf("已有任务在运行")
	}
	s.running = true
	s.done = 0
	s.total = tk.Target
	s.stopped = false
	s.currentTaskID = tk.ID
	s.mu.Unlock()

	if err := s.runner.Exist(); err != nil {
		s.mu.Lock()
		s.running = false
		s.mu.Unlock()
		return fmt.Errorf("ffmpeg 未就绪: %v", err)
	}
	s.taskDB.SetStatus(tk.ID, store.TaskRunning)

	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.cancel = cancel
	s.mu.Unlock()
	events := make(chan engine.Event, 256)
	go s.consume(events, tk.Target)
	go func() {
		if err := engine.Run(ctx, cfg, s.runner, tk.WorkDir, events); err != nil {
			events <- engine.Event{Type: engine.EvError, Msg: err.Error()}
		}
	}()
	return nil
}

func (s *server) handleTasksList(w http.ResponseWriter, r *http.Request) {
	if !s.taskMode {
		writeJSON(w, http.StatusOK, map[string]any{"tasks": []any{}, "degraded": true})
		return
	}
	list, err := s.taskDB.ListTasks(200)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": list})
}

func (s *server) handleTaskDetail(w http.ResponseWriter, r *http.Request) {
	if !s.taskMode {
		writeErr(w, http.StatusServiceUnavailable, "任务功能不可用")
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	tk, err := s.taskDB.GetTask(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "任务不存在")
		return
	}
	writeJSON(w, http.StatusOK, tk)
}

// handleTaskLatest GET /api/tasks/latest — 最近运行的任务(无则 null)。
func (s *server) handleTaskLatest(w http.ResponseWriter, r *http.Request) {
	if !s.taskMode {
		writeJSON(w, http.StatusOK, map[string]any{"task": nil})
		return
	}
	tk, err := s.taskDB.LatestTask()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": tk})
}

func (s *server) handleTaskStop(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	s.mu.Lock()
	running := s.running && s.currentTaskID == id
	cancel := s.cancel
	if running {
		s.stopped = true
	}
	s.mu.Unlock()
	if !running {
		writeErr(w, http.StatusConflict, "该任务未在运行")
		return
	}
	if cancel != nil {
		cancel()
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "stopping"})
}

func (s *server) handleTaskDelete(w http.ResponseWriter, r *http.Request) {
	if !s.taskMode {
		writeErr(w, http.StatusServiceUnavailable, "任务功能不可用")
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	s.mu.Lock()
	busy := s.running && s.currentTaskID == id
	s.mu.Unlock()
	if busy {
		writeErr(w, http.StatusConflict, "任务正在运行,不能删除")
		return
	}
	tk, err := s.taskDB.GetTask(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "任务不存在")
		return
	}
	if tk.WorkDir != "" {
		if err := os.RemoveAll(tk.WorkDir); err != nil {
			writeErr(w, http.StatusInternalServerError, "工作区删除失败: "+err.Error())
			return
		}
	}
	if err := s.taskDB.DeleteTask(id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}
