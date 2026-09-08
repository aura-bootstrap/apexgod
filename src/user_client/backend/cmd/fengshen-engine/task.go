package main

// 任务体系:创建/运行(续跑)/查询/删除 + 状态机与计数落库。
// 任务 = 项目信息(目录/剧集/命名) + 参数快照 + 运行状态;
// 引擎单例,同一时刻只运行一个任务,运行即断点续跑。
// 队列:运行请求在引擎忙时入队(status=queued),一轮结束后自动调度下一个;
// 手动停止(暂停)的任务出队为 stopped,不随队列自动运行。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"fengshen-slicer/internal/cardkey"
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
	// 引擎重启即流水线清空:遗留的运行中/排队任务一律重置为已停止(不自动恢复)
	if n, err := db.ResetStale(); err == nil && n > 0 {
		fmt.Printf("已重置 %d 个中断/排队任务为已停止\n", n)
	}
	s.taskDB = db
	s.taskMode = true
}

// handleTaskCreate POST /api/tasks {name,src_dir,episode_regex,episode_files[],out_dir,out_name,target,run_now}
// 用当前全局配置做参数快照,任务字段覆盖快照对应项(target>0 时覆盖生成目标数)。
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
		MasterFile   string   `json:"master_file"` // 自定义母版(空=引擎拼接模式)
		OutDir       string   `json:"out_dir"`
		OutName      string   `json:"out_name"`
		Target       int      `json:"target"`
		RunNow       bool     `json:"run_now"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求解析失败")
		return
	}
	mf := strings.TrimSpace(req.MasterFile)
	if mf != "" {
		if _, err := os.Stat(mf); err != nil {
			writeErr(w, http.StatusUnprocessableEntity, "母版文件不存在: "+mf)
			return
		}
		if strings.TrimSpace(req.SrcDir) == "" {
			req.SrcDir = filepath.Dir(mf) // 自定义母版无素材目录:相对路径以母版所在目录为根
		}
		req.EpisodeFiles = nil // 不扫剧集:行与快照都不留剧集列表
	} else {
		if strings.TrimSpace(req.SrcDir) == "" {
			writeErr(w, http.StatusUnprocessableEntity, "素材目录为空")
			return
		}
		if len(req.EpisodeFiles) == 0 && strings.TrimSpace(req.EpisodeRegex) == "" {
			writeErr(w, http.StatusUnprocessableEntity, "未选择剧集(正则与文件列表都为空)")
			return
		}
	}

	cfg, err := s.loadConfig()
	if err != nil {
		cfg = config.Default()
	}
	// 任务字段覆盖快照;空值不覆盖(手动模式无正则时沿用配置里的有效值)
	cfg.Project = req.Name
	cfg.SrcDir = req.SrcDir
	if strings.TrimSpace(req.EpisodeRegex) != "" {
		cfg.EpisodeRegex = req.EpisodeRegex
	}
	cfg.EpisodeFiles = req.EpisodeFiles
	cfg.MasterFile = mf // 自定义母版随任务固化(空=引擎拼接模式)
	if strings.TrimSpace(req.OutName) != "" {
		cfg.OutName = req.OutName
	}
	if strings.TrimSpace(req.OutDir) != "" {
		cfg.OutDir = req.OutDir
	} else {
		cfg.OutDir = filepath.Join(req.SrcDir, "切片")
	}
	if req.Target > 0 {
		cfg.VersionsPerProcess = req.Target
	}
	if strings.TrimSpace(cfg.Project) == "" {
		cfg.Project = filepath.Base(req.SrcDir)
	}
	// 输出命名:显式传模板则尊重(API 兼容);未传则从项目名派生「项目名-{task}-{seq:03d}.mp4」
	// ({task}=批次号=任务 ID,运行时由引擎注入,见 engine.Run)
	if strings.TrimSpace(req.OutName) == "" {
		cfg.OutName = config.OutNameFromProject(cfg.Project)
	}
	if errs := cfg.Validate(); len(errs) > 0 {
		writeErr(w, http.StatusUnprocessableEntity, fmt.Sprintf("配置校验失败: %v", errs))
		return
	}
	snap, _ := json.Marshal(cfg)
	// 快照剥除三组秘方(秘方不落盘、不进快照;续跑须重新 verify-task 下发合并)
	if stripped, err := config.StripCoreJSON(snap); err == nil {
		snap = stripped
	}
	filesJSON, _ := json.Marshal(req.EpisodeFiles)

	workRoot := s.taskRoot()
	os.MkdirAll(workRoot, 0o755)
	// 行字段与真实运行配置严格一致(以 cfg 为准回写)
	tk := &store.Task{
		Name: cfg.Project, SrcDir: cfg.SrcDir, EpisodeRegex: cfg.EpisodeRegex,
		EpisodeFiles: string(filesJSON), MasterFile: cfg.MasterFile, OutDir: cfg.OutDir, OutName: cfg.OutName,
		ParamsJSON: string(snap), Target: cfg.VersionsPerProcess, Band: cfg.Params.BandEnable,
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
			if errors.Is(err, errEngineBusy) {
				// 引擎忙 → 入队,队列会按序自动调度
				s.taskDB.SetStatus(tk.ID, store.TaskQueued)
				tk.Status = store.TaskQueued
				s.hub.publish(engine.Event{Type: engine.EvQueue})
			} else {
				writeErr(w, http.StatusConflict, err.Error())
				return
			}
		} else {
			tk.Status = store.TaskRunning
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{"task": tk})
}

// handleTaskRun POST /api/tasks/{id}/run — 运行=断点续跑(已完成版本不重做)。
// 引擎忙时不报错,改为入队(status=queued),一轮结束后自动逐个运行。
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
	s.mu.Lock()
	runningThis := s.running && s.currentTaskID == id
	s.mu.Unlock()
	if tk.Status == store.TaskRunning || runningThis {
		writeErr(w, http.StatusConflict, fmt.Sprintf("任务 %d 正在运行", tk.ID))
		return
	}
	if tk.Status == store.TaskQueued {
		// 幂等:已在队列中,重复点运行不报错
		writeJSON(w, http.StatusAccepted, map[string]any{"task_id": tk.ID, "status": "queued"})
		return
	}
	if _, err := os.Stat(tk.WorkDir); err != nil {
		s.taskDB.SetStatus(tk.ID, store.TaskFailed)
		writeErr(w, http.StatusUnprocessableEntity, fmt.Sprintf("任务 %d 的工作区已丢失,不可续跑", tk.ID))
		return
	}
	if err := s.startTaskRun(tk); err != nil {
		if errors.Is(err, errEngineBusy) {
			s.taskDB.SetStatus(tk.ID, store.TaskQueued)
			s.hub.publish(engine.Event{Type: engine.EvLog,
				Msg: fmt.Sprintf("任务 #%d「%s」已加入队列", tk.ID, tk.Name)})
			s.hub.publish(engine.Event{Type: engine.EvQueue})
			writeJSON(w, http.StatusAccepted, map[string]any{"task_id": tk.ID, "status": "queued"})
			return
		}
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
	// 三组秘方不来自快照(快照已剥除;此处归零兜底):续跑前须重新 verify-task 下发合并;
	// 截取区间是本地优先字段,随快照保留。
	cfg.Concat = config.ConcatCfg{}
	lo, hi := cfg.Clip.TargetMin, cfg.Clip.TargetMax
	cfg.Clip = config.ClipCfg{TargetMin: lo, TargetMax: hi}
	bandEnable := cfg.Params.BandEnable
	cfg.Params = config.ParamsCfg{BandEnable: bandEnable}
	cfg.Workers = 1
	// 任务字段权威(快照之外以列为辅)
	if tk.OutDir != "" {
		cfg.OutDir = tk.OutDir
	}
	if tk.OutName != "" {
		cfg.OutName = tk.OutName
	}
	if tk.MasterFile != "" {
		cfg.MasterFile = tk.MasterFile
	}
	return cfg, nil
}

// errEngineBusy 引擎已被其它任务占用(调用方据此入队而非报错)。
var errEngineBusy = errors.New("已有任务在运行")

// errFFmpegNotReady ffmpeg 未就绪(状态机未 ready;自动调度据此保持排队等待就绪事件)。
var errFFmpegNotReady = errors.New("ffmpeg 未就绪")

// startTaskRun 启动任务运行(共享启动器;引擎单例,同时只跑一个)。
// 忙时返回 errEngineBusy;ffmpeg 状态机未就绪返回包装 errFFmpegNotReady 的错误。
// 授权闸门:未激活/verify 失败在此拒绝(409 由调用方转写),排队调度同此路径。
func (s *server) startTaskRun(tk *store.Task) error {
	cfg, err := cfgFromTask(tk)
	if err != nil {
		return err
	}
	if errs := cfg.Validate(); len(errs) > 0 {
		return fmt.Errorf("任务 %d 快照配置校验失败: %v", tk.ID, errs)
	}
	// 授权闸门:先 verify(轻量),通过才占引擎;参数下发(verify-task)在 engine.Run 开头
	if s.guard != nil {
		if err := s.guard.Check(context.Background()); err != nil {
			return fmt.Errorf("授权校验未通过: %s", cardkey.Hint(err))
		}
	}
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return errEngineBusy
	}
	s.running = true
	s.done = 0
	s.total = tk.Target
	s.stopped = false
	s.currentTaskID = tk.ID
	s.mu.Unlock()

	// ffmpeg 闸门读状态机(不再现场自检):ready 时 runner 路径对已在流水线就绪点验过;
	// 检查/安装中直接拒绝,避免与正在进行的下载解压竞争 bin 目录
	s.ffMu.Lock()
	phase, ffErr, pct := s.ffPhase, s.ffErr, s.ffPct
	s.ffMu.Unlock()
	if phase != ffReady {
		s.mu.Lock()
		s.running = false
		s.mu.Unlock()
		switch phase {
		case ffChecking:
			return fmt.Errorf("%w: 正在检查运行环境", errFFmpegNotReady)
		case ffDownloading:
			return fmt.Errorf("%w: 后台静默安装中(%d%%)", errFFmpegNotReady, int(pct*100))
		default:
			if ffErr != "" {
				return fmt.Errorf("%w: %s", errFFmpegNotReady, ffErr)
			}
			return errFFmpegNotReady
		}
	}
	s.taskDB.SetStatus(tk.ID, store.TaskRunning)

	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.cancel = cancel
	s.mu.Unlock()
	events := make(chan engine.Event, 256)
	go s.consume(events, tk.Target)
	// task_info 的 band 由任务配置快照派生,供旧服务端按形态下发参数包
	var vf engine.Verifier
	var taskInfo json.RawMessage
	if s.guard != nil {
		vf = s.guard
		taskInfo, _ = json.Marshal(map[string]any{"band": cfg.Params.BandEnable, "target": tk.Target})
	}
	go func() {
		if err := engine.Run(ctx, cfg, s.runner, tk.WorkDir, fmt.Sprint(tk.ID), vf, taskInfo, events); err != nil {
			events <- engine.Event{Type: engine.EvError, Msg: err.Error()}
		}
	}()
	return nil
}

// startNextQueued 一轮结束后自动调度:取最先入队的任务开跑;
// 启动失败的任务标记失败并继续取下一个,直到队列清空。
// 手动暂停(stopped)的任务不在队列中,不会被自动运行。
func (s *server) startNextQueued() {
	if !s.taskMode {
		return
	}
	for {
		tk, err := s.taskDB.NextQueued()
		if err != nil || tk == nil {
			return
		}
		s.hub.publish(engine.Event{Type: engine.EvLog,
			Msg: fmt.Sprintf("队列调度:任务 #%d「%s」开始运行", tk.ID, tk.Name)})
		if err := s.startTaskRun(tk); err != nil {
			if errors.Is(err, errEngineBusy) {
				return // 手动运行抢先占用引擎:保持排队,等下一轮结束再调度
			}
			if errors.Is(err, errFFmpegNotReady) {
				// ffmpeg 未就绪:保持排队(不标失败),就绪事件到来时 ffReadyNow 会重新调度
				s.hub.publish(engine.Event{Type: engine.EvLog,
					Msg: fmt.Sprintf("任务 #%d「%s」等待 ffmpeg 就绪后自动运行", tk.ID, tk.Name)})
				return
			}
			s.hub.publish(engine.Event{Type: engine.EvLog,
				Msg: fmt.Sprintf("任务 #%d「%s」启动失败(跳过): %v", tk.ID, tk.Name, err)})
			s.taskDB.SetStatus(tk.ID, store.TaskFailed)
			s.hub.publish(engine.Event{Type: engine.EvQueue}) // 出队(转失败)
			continue
		}
		s.hub.publish(engine.Event{Type: engine.EvQueue}) // 出队(转运行)
		return
	}
}

// handleTasksList GET /api/tasks — 窗口化分页(任务页滚动加载,内存窗口 ≤100):
//
//	无参        → 最新 limit 条(默认 100,上限 200)
//	before_id=N → id<N 的更旧任务(往下滚),id 倒序
//	after_id=N  → id>N 的更新任务(往上滚),id 倒序
//
// 响应恒带 total/has_newer/has_older(边缘指示器与窗口滑动判定用)。
func (s *server) handleTasksList(w http.ResponseWriter, r *http.Request) {
	if !s.taskMode {
		writeJSON(w, http.StatusOK, map[string]any{"tasks": []any{}, "degraded": true})
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 {
		limit = 100
	}
	if limit > 200 {
		limit = 200
	}
	beforeID, _ := strconv.ParseInt(q.Get("before_id"), 10, 64)
	afterID, _ := strconv.ParseInt(q.Get("after_id"), 10, 64)

	var list []store.Task
	var err error
	switch {
	case afterID > 0:
		list, err = s.taskDB.ListTasksAfter(afterID, limit)
	default:
		list, err = s.taskDB.ListTasksBefore(beforeID, limit)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	total, err := s.taskDB.CountTasks()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	var hasNewer, hasOlder bool
	if len(list) > 0 {
		hasNewer, _ = s.taskDB.HasTasksAfter(list[0].ID)
		hasOlder, _ = s.taskDB.HasTasksBefore(list[len(list)-1].ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tasks": list, "total": total,
		"has_newer": hasNewer, "has_older": hasOlder,
	})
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

// handleTaskStop POST /api/tasks/{id}/stop — 手动暂停:
// 排队中 → 移出队列(不自动运行);运行中 → 取消(队列继续调度下一个)。
func (s *server) handleTaskStop(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	s.mu.Lock()
	running := s.running && s.currentTaskID == id
	cancel := s.cancel
	if running {
		s.stopped = true
	}
	s.mu.Unlock()
	if !running && s.taskMode {
		// 非运行中:若在队列则出队(手动暂停)
		if tk, err := s.taskDB.GetTask(id); err == nil && tk.Status == store.TaskQueued {
			s.taskDB.SetStatus(id, store.TaskStopped)
			s.hub.publish(engine.Event{Type: engine.EvLog,
				Msg: fmt.Sprintf("任务 #%d「%s」已暂停(移出队列)", tk.ID, tk.Name)})
			s.hub.publish(engine.Event{Type: engine.EvQueue})
			writeJSON(w, http.StatusOK, map[string]string{"status": "dequeued"})
			return
		}
		writeErr(w, http.StatusConflict, "该任务未在运行也未排队")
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
