// fengshen-engine 引擎服务模式：供 Flutter 桌面壳经 localhost HTTP + SSE 驱动。
// 用法: fengshen-engine.exe -serve [-port 0]
// stdout 首行输出 PORT=n 供父进程握手;父进程关闭 stdin 时本进程退出(防孤儿)。
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"fengshen-slicer/internal/build"
	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/diag"
	"fengshen-slicer/internal/engine"
	"fengshen-slicer/internal/ffmpeg"
	"fengshen-slicer/internal/logfile"
	"fengshen-slicer/internal/scan"
	"fengshen-slicer/internal/store"
)

func main() {
	serve := flag.Bool("serve", false, "本地服务模式(供 Flutter 壳调用)")
	port := flag.Int("port", 0, "监听端口(0=随机,stdout 输出 PORT=n)")
	headless := flag.Bool("headless", false, "无界面跑一轮(调试用)")
	target := flag.Int("target", 0, "覆盖生成目标数")
	flag.Parse()

	exe, _ := os.Executable()
	exeDir, _ := filepath.Abs(filepath.Dir(exe))
	os.Chdir(exeDir) // 相对路径锚定 exe 旁,便携语义同主程序
	cfgPath := filepath.Join(exeDir, "config.json")

	if *headless {
		runHeadless(exeDir, cfgPath, *target)
		return
	}
	if !*serve {
		fmt.Fprintln(os.Stderr, "请指定 -serve 或 -headless")
		os.Exit(2)
	}

	unlock, err := acquireLock(filepath.Join(exeDir, "app.lock"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "已有实例在运行")
		os.Exit(1)
	}
	defer unlock()

	srv := newServer(exeDir, cfgPath)
	// 构建变体诊断行(internal flavor 才可见;user flavor 在 publish 源头丢弃)
	srv.hub.publish(engine.Event{Type: engine.EvLog, Level: engine.LevelDebug,
		Msg: "构建变体: " + build.Flavor})
	// 命名模板迁移:{prefix} 是协程调试标记(xx/yy/zz),新产出不再携带;
	// 存量配置/出厂前版本如仍含 {prefix} 则剥除并落盘(渲染层保留兼容,旧任务快照不受影响)
	migrateOutNamePrefix(cfgPath)
	// 启动对账:磁盘配置领先历史(上次保存被杀在落盘与写历史之间)时补记新版本追平
	srv.reconcileConfigHistoryAtStartup()
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		fmt.Fprintln(os.Stderr, "监听失败:", err)
		os.Exit(1)
	}
	fmt.Printf("PORT=%d\n", ln.Addr().(*net.TCPAddr).Port)

	// ffmpeg 就绪流水线(内置 → 系统 PATH → 后台静默安装):放 PORT 握手之后异步推进,
	// 不阻塞 UI 启动;状态机进度由 /api/ffmpeg/status + SSE「ffmpeg」事件呈现,
	// 连接/安装结果记忆在 tasks.db 的 kv 表
	go srv.ffPipeline(0)

	// 孤儿守护:父进程(Flutter)退出会关闭本进程 stdin
	go func() {
		io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}()

	http.Serve(ln, srv.routes())
}

// migrateOutNamePrefix 命名模板迁移:剥除 out_name 里的 {prefix} 占位并落盘。
// {prefix} 是协程调试标记(xx/yy/zz),新产出文件名不再携带;
// 渲染层 RenderOutName 保留 {prefix} 支持,旧任务快照续跑不受影响。
func migrateOutNamePrefix(cfgPath string) {
	cfg, err := config.Load(cfgPath)
	if err != nil || cfg == nil || !strings.Contains(cfg.OutName, "{prefix}") {
		return
	}
	cfg.OutName = strings.ReplaceAll(cfg.OutName, "{prefix}", "")
	if err := cfg.Save(cfgPath); err == nil {
		fmt.Println("命名模板已迁移:剥除 {prefix} 占位,产出文件名不再带 xx/yy/zz 前缀:", cfg.OutName)
	}
}

func runHeadless(exeDir, cfgPath string, target int) {
	migrateOutNamePrefix(cfgPath)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Println("配置读取失败(使用默认配置):", err)
	}
	if target > 0 {
		cfg.VersionsPerProcess = target
	}
	r := ffmpeg.NewRunner(filepath.Join(exeDir, "bin"))
	if err := r.Exist(); err != nil {
		fmt.Println("ffmpeg 未就绪:", err)
		os.Exit(1)
	}
	events := make(chan engine.Event, 256)
	lf, _ := logfile.Open(exeDir) // nil 则只打印不落盘
	go func() {
		for ev := range events {
			if ev.Type == engine.EvTaskProgress || ev.Type == engine.EvStageProgress {
				continue
			}
			if lf != nil && (ev.Type == engine.EvLog || ev.Type == engine.EvError) {
				lf.Write(ev.Level, ev.Msg)
			}
			fmt.Printf("[%s] %s\n", ev.Ts.Format("15:04:05"), ev.Msg)
		}
	}()
	// 内部版无授权闸门:全部参数来自本地 config.json(面板可调),不连服务器;
	// verifier 传 nil,engine.Run 跳过参数下发,batch="0" 行为不变
	if err := engine.Run(context.Background(), cfg, r, filepath.Join(exeDir, "workspace"), "0", nil, nil, events); err != nil {
		fmt.Println("运行失败:", err)
		os.Exit(1)
	}
}

// ---- HTTP 服务 ----

type server struct {
	exeDir  string
	cfgPath string
	binDir  string
	runner  *ffmpeg.Runner
	hub     *eventHub

	mu         sync.Mutex
	runs       map[int64]*taskRunState
	dispatchMu sync.Mutex

	// ffmpeg 就绪状态机(见 ffmpeg_state.go):启动后后台静默推进,不阻塞 UI
	ffMu     sync.Mutex
	ffPhase  string // checking | downloading | ready | failed
	ffErr    string
	ffPct    float64
	ffOpenCL bool // 就绪时一次性探测的 OpenCL(GPU 色彩流水线)可用性

	// 任务体系
	taskDB   *store.TaskDB
	taskMode bool // false=降级无任务模式
}

func newServer(exeDir, cfgPath string) *server {
	binDir := filepath.Join(exeDir, "bin")
	s := &server{
		exeDir: exeDir, cfgPath: cfgPath, binDir: binDir,
		runner:  ffmpeg.NewRunner(binDir),
		hub:     newEventHub(),
		runs:    make(map[int64]*taskRunState),
		ffPhase: ffChecking,
	}
	// 本地脱敏滚动日志(exeDir/logs/);打开失败静默降级,不影响服务
	if lf, err := logfile.Open(exeDir); err == nil {
		s.hub.logf = lf
	}
	// 硬编真跑失败致模式切换时同步记忆并刷新 UI 徽章
	s.runner.OnModeChange = s.encodeModeChanged
	s.initTaskDB()
	return s
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/config", s.handleGetConfig)
	mux.HandleFunc("PUT /api/config", s.handlePutConfig)
	mux.HandleFunc("GET /api/config/history", s.handleConfigHistory)
	mux.HandleFunc("GET /api/config/history/{version}", s.handleConfigHistoryGet)
	mux.HandleFunc("POST /api/diag", s.handleDiag)
	mux.HandleFunc("POST /api/scan", s.handleScan)
	mux.HandleFunc("POST /api/scan/preview", s.handleScanPreview)
	mux.HandleFunc("POST /api/scan/files", s.handleScanFiles)
	mux.HandleFunc("POST /api/scan/smart", s.handleSmartScan)
	mux.HandleFunc("POST /api/run", s.handleRun)
	mux.HandleFunc("POST /api/stop", s.handleStop)
	mux.HandleFunc("GET /api/run/state", s.handleRunState)
	mux.HandleFunc("POST /api/tasks", s.handleTaskCreate)
	mux.HandleFunc("GET /api/tasks", s.handleTasksList)
	mux.HandleFunc("GET /api/tasks/latest", s.handleTaskLatest)
	mux.HandleFunc("GET /api/tasks/{id}", s.handleTaskDetail)
	mux.HandleFunc("POST /api/tasks/{id}/run", s.handleTaskRun)
	mux.HandleFunc("POST /api/tasks/{id}/stop", s.handleTaskStop)
	mux.HandleFunc("DELETE /api/tasks/{id}", s.handleTaskDelete)
	mux.HandleFunc("GET /api/ffmpeg/status", s.handleFFStatus)
	mux.HandleFunc("GET /api/fonts", s.handleFonts)
	mux.HandleFunc("POST /api/ffmpeg/download", s.handleFFDownload)
	mux.HandleFunc("POST /api/ffmpeg/recheck", s.handleFFRecheck)
	mux.HandleFunc("GET /events", s.hub.handleSSE)
	return mux
}

func (s *server) loadConfig() (*config.Config, error) {
	return config.Load(s.cfgPath)
}

type diagRequest struct {
	MasterPath string `json:"master_path"`
	OutputPath string `json:"output_path"`
}

func (s *server) handleDiag(w http.ResponseWriter, r *http.Request) {
	var req diagRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求解析失败")
		return
	}
	if req.MasterPath == "" || req.OutputPath == "" {
		writeErr(w, http.StatusUnprocessableEntity, "母带路径和输出路径不能为空")
		return
	}
	report, err := diag.Compare(r.Context(), s.runner, req.MasterPath, req.OutputPath)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "诊断失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func (s *server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadConfig()
	if err != nil {
		// Load 失败回退默认配置,与主程序语义一致
		cfg = config.Default()
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (s *server) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "请求体读取失败")
		return
	}
	// 合并语义:以当前磁盘配置为底,请求体只覆盖显式提交的字段;
	// 读不到当前配置时回退默认(与 GET 一致)
	cfg, err := s.loadConfig()
	if err != nil {
		cfg = config.Default()
	}
	var submitted map[string]json.RawMessage
	if err := json.Unmarshal(body, &submitted); err != nil || submitted == nil {
		writeErr(w, http.StatusBadRequest, "配置须为 JSON 对象")
		return
	}
	complete := true
	for _, domain := range []string{"master", "clip", "dedup", "overlay", "encoding", "spec", "concurrency"} {
		if _, ok := submitted[domain]; !ok {
			complete = false
			break
		}
	}
	if complete {
		// 完整快照恢复时，旧版本不存在的新功能必须回到关闭默认值。
		if err := config.RequireFullSchema(body); err != nil {
			writeErr(w, http.StatusBadRequest, "配置快照不完整: "+err.Error())
			return
		}
		err = config.DecodeStrict(body, cfg)
	} else {
		// 局部更新保持原有合并语义，不补入未提交的新功能默认值。
		d := json.NewDecoder(strings.NewReader(string(body)))
		d.DisallowUnknownFields()
		err = d.Decode(cfg)
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "JSON 解析失败: "+err.Error())
		return
	}
	if errs := cfg.ValidateForSave(); len(errs) > 0 {
		msgs := make([]map[string]string, len(errs))
		for i, e := range errs {
			msgs[i] = map[string]string{"field": e.Field, "msg": e.Msg}
		}
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"errors": msgs})
		return
	}
	if err := cfg.Save(s.cfgPath); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存失败: "+err.Error())
		return
	}
	// 配置历史(best-effort):回滚素材,写失败不改变保存结果;
	// 若进程在此被杀,下次启动由启动对账补记追平(见 config_reconcile.go)
	if s.taskDB != nil {
		if pb, merr := configHistoryPayload(cfg); merr == nil {
			if _, herr := s.taskDB.AddConfigHistory(pb); herr != nil && s.hub.logf != nil {
				s.hub.logf.Write("error", "配置历史写入失败: "+herr.Error())
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
}

// handleConfigHistory 配置历史列表(新→旧;降级无任务库回空列表)。
func (s *server) handleConfigHistory(w http.ResponseWriter, r *http.Request) {
	if s.taskDB == nil {
		writeJSON(w, http.StatusOK, []store.ConfigHistEntry{})
		return
	}
	list, err := s.taskDB.ListConfigHistory()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "配置历史读取失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// handleConfigHistoryGet 返回完整历史快照，并为旧版本缺少的新功能补入关闭默认值。
func (s *server) handleConfigHistoryGet(w http.ResponseWriter, r *http.Request) {
	v, err := strconv.ParseInt(r.PathValue("version"), 10, 64)
	if err != nil || v < 1 {
		writeErr(w, http.StatusBadRequest, "版本号非法")
		return
	}
	if s.taskDB == nil {
		writeErr(w, http.StatusNotFound, "历史版本不存在")
		return
	}
	payload, ok, err := s.taskDB.GetConfigHistory(v)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "配置历史读取失败: "+err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "历史版本不存在")
		return
	}
	var historical config.Config
	if err := config.RequireFullSchema([]byte(payload)); err != nil {
		writeErr(w, http.StatusInternalServerError, "历史配置不符合当前 Schema: "+err.Error())
		return
	}
	if err := config.DecodeStrict([]byte(payload), &historical); err != nil {
		writeErr(w, http.StatusInternalServerError, "历史配置解析失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, &historical)
}

func (s *server) handleScan(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadConfig()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "配置读取失败: "+err.Error())
		return
	}
	eps, err := scan.Episodes(cfg.SrcDir, cfg.EpisodeRegex)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "扫描失败: "+err.Error())
		return
	}
	resp := map[string]any{"count": len(eps)}
	if len(eps) > 0 {
		resp["first"] = eps[0].Num
		resp["last"] = eps[len(eps)-1].Num
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleScanPreview 按传入的 dir+regex 预览匹配数(不读磁盘配置,供即时反馈)。
func (s *server) handleScanPreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Dir   string `json:"dir"`
		Regex string `json:"regex"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求解析失败")
		return
	}
	if req.Dir == "" {
		writeErr(w, http.StatusUnprocessableEntity, "素材目录为空")
		return
	}
	if _, err := os.Stat(req.Dir); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "素材目录不存在: "+req.Dir)
		return
	}
	eps, err := scan.Episodes(req.Dir, req.Regex)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	resp := map[string]any{"count": len(eps)}
	if len(eps) > 0 {
		resp["first"] = eps[0].Num
		resp["last"] = eps[len(eps)-1].Num
		var names []string
		for _, ep := range eps {
			names = append(names, filepath.Base(ep.Path))
		}
		resp["names"] = names
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleScanFiles 列出目录下全部视频文件(手动指定模式的文件选择器用)。
func (s *server) handleScanFiles(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Dir string `json:"dir"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求解析失败")
		return
	}
	if req.Dir == "" {
		writeErr(w, http.StatusUnprocessableEntity, "素材目录为空")
		return
	}
	files, err := scan.ListVideoFiles(req.Dir)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": files})
}

// handleFonts GET /api/fonts — 列出引擎 fonts/ 目录的字体文件(色带文字字体下拉用);
// 目录不存在时返回空列表(跟随 env.font 全局字体)。
func (s *server) handleFonts(w http.ResponseWriter, r *http.Request) {
	fonts := []string{}
	if entries, err := os.ReadDir(filepath.Join(s.exeDir, "fonts")); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			switch strings.ToLower(filepath.Ext(e.Name())) {
			case ".ttf", ".ttc", ".otf":
				fonts = append(fonts, e.Name())
			}
		}
	}
	sort.Strings(fonts)
	writeJSON(w, http.StatusOK, map[string]any{"fonts": fonts})
}

func (s *server) handleSmartScan(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Dir string `json:"dir"`
	}
	json.NewDecoder(r.Body).Decode(&body)
	dir := body.Dir
	if dir == "" {
		cfg, err := s.loadConfig()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "配置读取失败: "+err.Error())
			return
		}
		dir = cfg.SrcDir
	}
	if dir == "" {
		writeErr(w, http.StatusUnprocessableEntity, "素材目录为空")
		return
	}
	cands, err := scan.SmartScan(dir)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "智能扫描失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"candidates": cands})
}

func (s *server) handleRun(w http.ResponseWriter, r *http.Request) {
	// 旧版直跑端点已废弃:运行以任务为单位(POST /api/tasks + /api/tasks/{id}/run)
	writeErr(w, http.StatusGone, "已废弃:请创建任务后运行(POST /api/tasks, run_now=true)")
	return
}

func (s *server) consume(events chan engine.Event, taskID int64) {
	for ev := range events {
		s.mu.Lock()
		run := s.runs[taskID]
		stopped := run != nil && run.stopped
		s.mu.Unlock()
		if ev.Type == engine.EvError && stopped {
			ev = engine.Event{Type: engine.EvAllDone, Msg: "已暂停(断点保留,可随时续跑)", Ts: ev.Ts}
		}
		s.hub.publish(ev)

		terminal := ev.Type == engine.EvAllDone || ev.Type == engine.EvError
		s.mu.Lock()
		run = s.runs[taskID]
		if run != nil {
			switch ev.Type {
			case engine.EvStage:
				run.stage = ev.Msg
				if ev.Workers > 0 {
					run.versionWorkers = ev.Workers
				}
			case engine.EvTaskDone:
				if ev.Msg != "中断" {
					run.done++
					if s.taskMode {
						if ev.Msg == "成功" {
							s.taskDB.AddCounts(taskID, 1, 0)
						} else {
							s.taskDB.AddCounts(taskID, 0, 1)
						}
					}
				}
			case engine.EvError, engine.EvAllDone:
				if s.taskMode {
					status := store.TaskDone
					if run.stopped {
						status = store.TaskStopped
					} else if ev.Type == engine.EvError {
						status = store.TaskFailed
					}
					s.taskDB.SetStatus(taskID, status)
				}
				delete(s.runs, taskID)
			}
		}
		s.mu.Unlock()
		if terminal {
			s.startNextQueued()
			return
		}
	}
}

// handleStop POST /api/stop — 全局停止:取消全部运行任务 + 清空队列。
func (s *server) handleStop(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(s.runs))
	for _, run := range s.runs {
		run.stopped = true
		if run.cancel != nil {
			cancels = append(cancels, run.cancel)
		}
	}
	s.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	if len(cancels) > 0 {
		s.hub.publish(engine.Event{Type: engine.EvLog, Msg: "暂停中(不再领取新版本,终止进行中的编码;断点保留,可随时续跑)"})
	}
	if s.taskMode {
		if queued, err := s.taskDB.ListQueued(); err == nil && len(queued) > 0 {
			for _, tk := range queued {
				s.taskDB.SetStatus(tk.ID, store.TaskStopped)
			}
			s.hub.publish(engine.Event{Type: engine.EvLog,
				Msg: fmt.Sprintf("队列已清空:%d 个排队任务暂停", len(queued))})
			s.hub.publish(engine.Event{Type: engine.EvQueue})
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "stopping"})
}

func (s *server) handleRunState(w http.ResponseWriter, r *http.Request) {
	queued := 0
	if s.taskMode {
		if l, err := s.taskDB.ListQueued(); err == nil {
			queued = len(l)
		}
	}
	s.mu.Lock()
	active := make([]int64, 0, len(s.runs))
	done, total := 0, 0
	stage := ""
	versionWorkers := 0
	var taskID int64
	for id, run := range s.runs {
		active = append(active, id)
		done += run.done
		total += run.total
		if taskID == 0 || id < taskID {
			taskID, stage = id, run.stage
			versionWorkers = run.versionWorkers
		}
	}
	running := len(s.runs) > 0
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"running": running, "done": done, "total": total, "stage": stage,
		"task_id": taskID, "active_task_ids": active, "queued": queued,
		"version_workers": versionWorkers,
	})
}

// ---- SSE 事件中心 ----

type eventHub struct {
	mu      sync.Mutex
	clients map[chan engine.Event]struct{}
	logf    *logfile.Logger // 本地脱敏滚动日志(nil=不可用,静默降级)
}

func newEventHub() *eventHub {
	return &eventHub{clients: map[chan engine.Event]struct{}{}}
}

func (h *eventHub) publish(ev engine.Event) {
	// 兜底归一化:EvError 恒 error 级;user flavor 丢 debug(引擎 emit 已拦,直发 hub 的同样拦)
	if ev.Type == engine.EvError && ev.Level == "" {
		ev.Level = engine.LevelError
	}
	if ev.Level == engine.LevelDebug && !build.IsInternal() {
		return
	}
	if h.logf != nil && (ev.Type == engine.EvLog || ev.Type == engine.EvError) && ev.Msg != "" {
		h.logf.Write(ev.Level, ev.Msg)
	}
	ev.Ts = time.Now()
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.clients {
		select {
		case ch <- ev:
		default: // 慢客户端丢事件,不阻塞引擎
		}
	}
}

type sseEvent struct {
	Type   string  `json:"type"`
	Level  string  `json:"level,omitempty"` // debug/info/warn/error(仅 log/error 事件)
	TaskID int     `json:"taskId,omitempty"`
	Pct    float64 `json:"pct,omitempty"`
	Msg    string  `json:"msg,omitempty"`
	Ts     string  `json:"ts"`
}

var eventTypeNames = map[engine.EventType]string{
	engine.EvLog: "log", engine.EvStage: "stage", engine.EvStageProgress: "stage_progress",
	engine.EvTaskStart: "task_start", engine.EvTaskProgress: "task_progress",
	engine.EvTaskDone: "task_done", engine.EvAllDone: "all_done", engine.EvError: "error",
	engine.EvQueue: "queue", engine.EvFfmpeg: "ffmpeg",
}

func (h *eventHub) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "不支持流式响应")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	ch := make(chan engine.Event, 512)
	h.mu.Lock()
	h.clients[ch] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.clients, ch)
		h.mu.Unlock()
	}()

	keepAlive := time.NewTicker(15 * time.Second)
	defer keepAlive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepAlive.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case ev := <-ch:
			out := sseEvent{
				Type: eventTypeNames[ev.Type], Level: ev.Level, TaskID: ev.TaskID,
				Pct: ev.Pct, Msg: ev.Msg, Ts: ev.Ts.Format("15:04:05"),
			}
			data, _ := json.Marshal(out)
			fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		}
	}
}
