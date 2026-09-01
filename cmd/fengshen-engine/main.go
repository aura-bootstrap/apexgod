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
	"strings"
	"sync"
	"time"

	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/engine"
	"fengshen-slicer/internal/ffmpeg"
	"fengshen-slicer/internal/license"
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
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		fmt.Fprintln(os.Stderr, "监听失败:", err)
		os.Exit(1)
	}
	fmt.Printf("PORT=%d\n", ln.Addr().(*net.TCPAddr).Port)

	// 孤儿守护:父进程(Flutter)退出会关闭本进程 stdin
	go func() {
		io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}()

	http.Serve(ln, srv.routes())
}

func runHeadless(exeDir, cfgPath string, target int) {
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
	go func() {
		for ev := range events {
			if ev.Type == engine.EvTaskProgress || ev.Type == engine.EvStageProgress {
				continue
			}
			fmt.Printf("[%s] %s\n", ev.Ts.Format("15:04:05"), ev.Msg)
		}
	}()
	if err := engine.Run(context.Background(), cfg, r, filepath.Join(exeDir, "workspace"), events); err != nil {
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

	mu      sync.Mutex
	running bool
	cancel  context.CancelFunc
	stage   string
	done    int
	total   int
	stopped bool

	// 批次体系
	batchDB        *store.BatchDB
	batchMode      bool // false=降级无批次模式
	currentBatchID int64
}

func newServer(exeDir, cfgPath string) *server {
	binDir := filepath.Join(exeDir, "bin")
	s := &server{
		exeDir: exeDir, cfgPath: cfgPath, binDir: binDir,
		runner: ffmpeg.NewRunner(binDir),
		hub:    newEventHub(),
	}
	s.initBatchDB()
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
	mux.HandleFunc("POST /api/scan", s.handleScan)
	mux.HandleFunc("POST /api/scan/preview", s.handleScanPreview)
	mux.HandleFunc("POST /api/scan/files", s.handleScanFiles)
	mux.HandleFunc("POST /api/scan/smart", s.handleSmartScan)
	mux.HandleFunc("POST /api/run", s.handleRun)
	mux.HandleFunc("POST /api/stop", s.handleStop)
	mux.HandleFunc("GET /api/run/state", s.handleRunState)
	mux.HandleFunc("POST /api/batches", s.handleBatchStart)
	mux.HandleFunc("GET /api/batches", s.handleBatchesList)
	mux.HandleFunc("GET /api/batches/latest", s.handleBatchLatest)
	mux.HandleFunc("GET /api/batches/{id}", s.handleBatchDetail)
	mux.HandleFunc("POST /api/batches/{id}/stop", s.handleBatchStop)
	mux.HandleFunc("DELETE /api/batches/{id}", s.handleBatchDelete)
	mux.HandleFunc("GET /api/ffmpeg/status", s.handleFFStatus)
	mux.HandleFunc("POST /api/ffmpeg/download", s.handleFFDownload)
	mux.HandleFunc("GET /api/license", s.handleLicense)
	mux.HandleFunc("GET /events", s.hub.handleSSE)
	return mux
}

func (s *server) loadConfig() (*config.Config, error) {
	return config.Load(s.cfgPath)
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
	cfg := config.Default()
	if err := json.Unmarshal(body, cfg); err != nil {
		writeErr(w, http.StatusBadRequest, "JSON 解析失败: "+err.Error())
		return
	}
	if errs := cfg.Validate(); len(errs) > 0 {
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
	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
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
	// 批次模式:旧 /api/run 等价于 mode=new 建立批次
	if s.batchMode {
		bt, err := s.createBatch()
		if err != nil {
			writeErr(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		if err := s.startBatchRun(bt); err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"status": "started", "batch_id": bt.ID})
		return
	}
	// 降级模式:保持老行为(直接写 workspace)
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		writeErr(w, http.StatusConflict, "已有任务在运行")
		return
	}
	s.running = true
	s.done = 0
	s.mu.Unlock()

	if err := s.runner.Exist(); err != nil {
		s.mu.Lock()
		s.running = false
		s.mu.Unlock()
		writeErr(w, http.StatusPreconditionFailed, "ffmpeg 未就绪: "+err.Error())
		return
	}
	cfg, err := s.loadConfig()
	if err != nil {
		s.mu.Lock()
		s.running = false
		s.mu.Unlock()
		writeErr(w, http.StatusInternalServerError, "配置读取失败: "+err.Error())
		return
	}
	if errs := cfg.Validate(); len(errs) > 0 {
		s.mu.Lock()
		s.running = false
		s.mu.Unlock()
		var msgs []string
		for _, e := range errs {
			msgs = append(msgs, e.Error())
		}
		writeErr(w, http.StatusUnprocessableEntity, "配置校验失败: "+strings.Join(msgs, ";"))
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.cancel = cancel
	s.total = cfg.VersionsPerProcess
	s.mu.Unlock()

	events := make(chan engine.Event, 256)
	go s.consume(events, cfg.VersionsPerProcess)
	go func() {
		workDir := s.workDir(cfg)
		if err := engine.Run(ctx, cfg, s.runner, workDir, events); err != nil {
			events <- engine.Event{Type: engine.EvError, Msg: err.Error()}
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "started"})
}

func (s *server) workDir(cfg *config.Config) string {
	root := cfg.Env.TempRoot
	if root == "" {
		root = "workspace"
	}
	if len(root) > 1 && (root[1] == ':' || strings.HasPrefix(root, `\\`)) {
		return root
	}
	return filepath.Join(s.exeDir, root)
}

func (s *server) consume(events chan engine.Event, total int) {
	done := 0
	for ev := range events {
		s.hub.publish(ev)
		s.mu.Lock()
		switch ev.Type {
		case engine.EvStage:
			s.stage = ev.Msg
		case engine.EvTaskDone:
			done++
			s.done = done
			if s.batchMode && s.currentBatchID > 0 {
				if ev.Msg == "成功" {
					s.batchDB.AddCounts(s.currentBatchID, 1, 0)
				} else {
					s.batchDB.AddCounts(s.currentBatchID, 0, 1)
				}
			}
		case engine.EvError, engine.EvAllDone:
			s.running = false
			s.cancel = nil
			if s.batchMode && s.currentBatchID > 0 {
				status := store.BatchDone
				if ev.Type == engine.EvError {
					status = store.BatchFailed
				} else if s.stopped {
					status = store.BatchStopped
				}
				s.batchDB.SetStatus(s.currentBatchID, status)
			}
		}
		s.mu.Unlock()
		if ev.Type == engine.EvAllDone || ev.Type == engine.EvError {
			return
		}
	}
}

func (s *server) handleStop(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
		s.hub.publish(engine.Event{Type: engine.EvLog, Msg: "停止中(不再领取新任务,终止进行中的编码)"})
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "stopping"})
}

func (s *server) handleRunState(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"running": s.running, "done": s.done, "total": s.total, "stage": s.stage,
		"batch_id": s.currentBatchID,
	})
}

func (s *server) handleFFStatus(w http.ResponseWriter, r *http.Request) {
	if err := s.runner.Exist(); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ready": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ready": true, "bin": s.binDir})
}

func (s *server) handleFFDownload(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Build int `json:"build"`
	}
	json.NewDecoder(r.Body).Decode(&req)
	if req.Build < 0 || req.Build >= len(config.FFmpegBuilds) {
		req.Build = 0
	}
	cfg, _ := s.loadConfig()
	proxy := ""
	if cfg != nil {
		proxy = cfg.Env.Proxy
	}
	b := config.FFmpegBuilds[req.Build]
	// 界面配置的自定义下载地址优先于内置构建
	if cfg != nil && cfg.Env.FFmpegURL != "" {
		b.URL = cfg.Env.FFmpegURL
	}

	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		writeErr(w, http.StatusConflict, "任务运行中,暂不能下载")
		return
	}
	s.mu.Unlock()

	go func() {
		s.hub.publish(engine.Event{Type: engine.EvStage, Msg: "下载 ffmpeg " + b.Name})
		tmpZip := filepath.Join(s.binDir, "ffmpeg-download.zip")
		dl := &ffmpeg.Downloader{Proxy: proxy}
		err := dl.Download(context.Background(), b.URL, tmpZip, func(pct float64) {
			s.hub.publish(engine.Event{Type: engine.EvStageProgress, Pct: pct})
		})
		if err == nil {
			defer os.Remove(tmpZip)
			if err = ffmpeg.ExtractFFmpeg(tmpZip, s.binDir); err == nil {
				err = s.runner.Exist()
			}
		}
		if err != nil {
			s.hub.publish(engine.Event{Type: engine.EvError, Msg: "ffmpeg 下载失败: " + err.Error()})
			return
		}
		s.hub.publish(engine.Event{Type: engine.EvAllDone, Msg: "ffmpeg 下载完成,自检通过"})
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "downloading", "name": b.Name})
}

func (s *server) handleLicense(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, license.Load(s.exeDir))
}

// ---- SSE 事件中心 ----

type eventHub struct {
	mu      sync.Mutex
	clients map[chan engine.Event]struct{}
}

func newEventHub() *eventHub {
	return &eventHub{clients: map[chan engine.Event]struct{}{}}
}

func (h *eventHub) publish(ev engine.Event) {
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
	TaskID int     `json:"taskId,omitempty"`
	Pct    float64 `json:"pct,omitempty"`
	Msg    string  `json:"msg,omitempty"`
	Ts     string  `json:"ts"`
}

var eventTypeNames = map[engine.EventType]string{
	engine.EvLog: "log", engine.EvStage: "stage", engine.EvStageProgress: "stage_progress",
	engine.EvTaskStart: "task_start", engine.EvTaskProgress: "task_progress",
	engine.EvTaskDone: "task_done", engine.EvAllDone: "all_done", engine.EvError: "error",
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
				Type: eventTypeNames[ev.Type], TaskID: ev.TaskID,
				Pct: ev.Pct, Msg: ev.Msg, Ts: ev.Ts.Format("15:04:05"),
			}
			data, _ := json.Marshal(out)
			fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		}
	}
}
