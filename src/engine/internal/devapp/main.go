// engine is the development dual-mode engine: traditional (V2 slicing) + AI (V3 generation).
// It serves localhost HTTP+SSE on a single port; the active work mode routes conflicting paths in-process
// (no restart on switch). V2 data roots at exeDir; V3 data roots at dataRoot (exeDir/v3).
package devapp

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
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

	"fengshen-slicer/engine/assetclient"
	"fengshen-slicer/engine/internal/channel"
	"fengshen-slicer/engine/internal/dev/cardkey"
	"fengshen-slicer/engine/internal/dev/compose"
	"fengshen-slicer/engine/internal/dev/deps"
	"fengshen-slicer/engine/internal/dev/engine"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
	"fengshen-slicer/engine/internal/dev/highlight"
	"fengshen-slicer/engine/internal/dev/store"
	"fengshen-slicer/engine/internal/dev/timbre"
	"fengshen-slicer/engine/internal/dev/v3"
	"fengshen-slicer/engine/internal/dev/v3engine"
	"fengshen-slicer/engine/internal/dev/v3store"
	"fengshen-slicer/engine/internal/shared/build"
	"fengshen-slicer/engine/internal/shared/centerproc"
	"fengshen-slicer/engine/internal/shared/dataroot"
	"fengshen-slicer/engine/internal/shared/fusion"
	"fengshen-slicer/engine/internal/shared/logfile"
	"fengshen-slicer/engine/internal/shared/pidfile"
)

const maxRequestBytes = 1 << 20

func Run() {
	build.Flavor = "internal"
	serve := flag.Bool("serve", false, "run the localhost dual-mode engine")
	port := flag.Int("port", 0, "loopback port (0 selects a free port)")
	headless := flag.Bool("headless", false, "unsupported; use the local task API")
	dataRootFlag := flag.String("data-root", "", "independent V3 data directory")
	appVersionFlag := flag.String("app-version", "3.2.0", "client version sent during generation authorization")
	modeFlag := flag.String("mode", modeTraditional, "initial work mode: traditional (V2 slicing) or ai (V3 generation)")
	standalone := flag.Bool("standalone", false, "do not exit when stdin closes (standalone scripts)")
	ffmpegFlag := flag.String("ffmpeg", "", "explicit local ffmpeg executable")
	ffprobeFlag := flag.String("ffprobe", "", "explicit local ffprobe executable")
	flag.Parse()
	appVersion = strings.TrimSpace(*appVersionFlag)
	if m := strings.TrimSpace(strings.ToLower(*modeFlag)); m == modeTraditional || m == modeAI {
		initialMode = m
	}

	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	exeDir, err := filepath.Abs(filepath.Dir(exe))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	dataRoot := *dataRootFlag
	if dataRoot == "" {
		dataRoot = filepath.Join(exeDir, "v3")
	}
	dataRoot, err = filepath.Abs(dataRoot)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// 配置/凭据/日志根=~/.fengshen/slicer/dev(FENGSHEN_DATA_DIR 可覆盖);
	// 解析失败回落安装目录是便携兜底(异常环境可用性优先),正常路径恒用户目录。
	configRoot, cfgRootErr := dataroot.ConfigRoot(channel.Dev)
	if cfgRootErr != nil {
		fmt.Fprintln(os.Stderr, "配置根解析失败,回落安装目录:", cfgRootErr)
		configRoot = exeDir
	}
	dataroot.Migrate(channel.Dev, exeDir, dataRoot)
	assets, assetsErr := assetclient.LoadDefault(configRoot)
	if assetsErr != nil {
		fmt.Fprintln(os.Stderr, "assets manifest unavailable; manifest-based resources are disabled:", assetsErr)
	}
	injected := discoverBundledToolchain(assets, v3.Toolchain{FFmpegPath: *ffmpegFlag, FFprobePath: *ffprobeFlag})
	if *headless {
		fmt.Fprintln(os.Stderr, "V3 headless is unsupported; use -serve and the local task API")
		os.Exit(2)
	}
	if !*serve {
		fmt.Fprintln(os.Stderr, "specify -serve")
		os.Exit(2)
	}
	srv, err := newServerWithAssets(exeDir, dataRoot, configRoot, injected, assets, assetsErr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "engine startup failed:", err)
		os.Exit(1)
	}
	defer srv.close()
	// PID 落渠道配置根:脚本启动与 UI 直接拉起都登记,供停止脚本与重启检查读取。
	pidPath := filepath.Join(configRoot, "engine-dev.pid")
	if err := pidfile.Write(pidPath); err != nil {
		fmt.Fprintln(os.Stderr, "PID 文件写入失败:", err)
	}
	defer pidfile.Remove(pidPath)
	// 按端独立中心:共用二进制不共用进程,退出经 Job 整树回收。
	// Manager 持有 Supervisor:连接失败时按 PID 检查机制等待/重拉(见 ensureCenter)。
	centerMgr := centerproc.NewManager(string(channel.Dev), configRoot, assets.RuntimeBinDir)
	centerErr := centerMgr.Start()
	if centerErr != nil {
		fmt.Fprintln(os.Stderr, "模型中心启动失败:", centerErr)
	}
	srv.centerMgr = centerMgr
	// 启动期拉起失败留痕:deps 投影据此把「不可达」归因为「未交付」等根因。
	srv.centerStartErr = centerErr
	// 构建变体诊断行(internal flavor 才可见;user flavor 在 publish 源头丢弃)
	srv.hub.publish(engine.Event{Type: engine.EvLog, Level: engine.LevelDebug, Msg: "构建变体: " + build.Flavor})
	// 传统模式(V2 切片链)启动迁移:旧全量 config.json 拆分 seeding 必须先于命名模板迁移
	// (后者会改写 config.json,先跑就把秘方域丢了)。数据根锚定 exeDir。
	srv.migrateLocalConfigAtStartup()
	migrateOutNamePrefix(srv.cfgPath)
	srv.token, err = localToken()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		fmt.Fprintln(os.Stderr, "loopback listen failed:", err)
		os.Exit(1)
	}
	fmt.Printf("PORT=%d\n", listener.Addr().(*net.TCPAddr).Port)
	fmt.Printf("TOKEN=%s\n", srv.token)
	// 按首启模式推进就绪(AI=V3 工具自检+恢复;传统=V2 ffmpeg 流水线);模式切换不重启进程
	srv.ensureModeReady(srv.activeMode())
	stdinClosed := make(chan struct{})
	if !*standalone {
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			close(stdinClosed)
		}()
	}
	httpServer := &http.Server{Handler: srv.routes(), ReadHeaderTimeout: 5 * time.Second}
	serveErrors := make(chan error, 1)
	go func() { serveErrors <- httpServer.Serve(listener) }()
	var serveErr error
	select {
	case <-stdinClosed:
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := httpServer.Shutdown(ctx); err != nil {
			_ = httpServer.Close()
		}
		cancel()
		serveErr = <-serveErrors
	case serveErr = <-serveErrors:
	}
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		srv.close()
		fmt.Fprintln(os.Stderr, "V3 HTTP server failed:", serveErr)
		os.Exit(1)
	}
}

func localToken() (string, error) {
	var value [32]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}

var appVersion string

type server struct {
	modelCenterOnce   sync.Once
	modelCenterClient modelCenterClient
	modelCenterErr    error
	centerStartErr    error
	centerMgr         *centerproc.Manager
	exeDir            string
	dataRoot          string
	configRoot        string
	injected          v3.Toolchain
	assets            assetclient.Assets
	assetsErr         error
	repository        *v3.Repository
	hub               *eventHub
	toolMu            sync.RWMutex
	toolStatus        v3.ToolStatus
	runner            *ffmpeg.Runner
	token             string
	unlock            func()
	closeOnce         sync.Once

	mu      sync.Mutex
	closing bool
	v3Runs  map[string]context.CancelFunc
	v3WG    sync.WaitGroup
	v3Guard *cardkey.LocalV3Guard
	v3Store *v3store.Store
	v3      *v3engine.Engine
	v3Err   error

	// —— 传统模式(原 V2 切片链)状态:数据根锚定 exeDir(tasks.db/workspace);config.json 落配置根 ——
	cfgPath    string
	binDir     string
	fontsDir   string
	runs       map[int64]*taskRunState
	dispatchMu sync.Mutex

	// ffmpeg 就绪状态机(见 ffmpeg_v2.go):启动后后台静默推进,不阻塞 UI
	ffMu            sync.Mutex
	ffPhase         string // checking | downloading | ready | failed
	ffErr           string
	ffPct           float64
	ffOpenCL        bool // 就绪时一次性探测的 OpenCL(GPU 色彩流水线)可用性
	ffOpenCLChecked bool // OpenCL 探测是否已完成(未就绪/重检中为 false)

	// 任务体系(V2)
	taskDB   *store.TaskDB
	taskMode bool // false=降级无任务模式

	// 高光配置与既有 generation-config 完全分离；SecretStore 只保存版本化密文。
	highlightConfig  *highlight.ConfigManager
	highlightSecrets highlight.SecretStore
	// highlightHooks 仅替换进程内装配边界；nil 时使用生产 FFmpeg、转写和传统执行器。
	highlightHooks *highlightTaskHooks
	// 中心高光读取缝:仅测试替换进程内边界;nil 时走本地参数库与模型中心客户端。
	centerCapabilitiesReader centerCapabilitiesReader
	centerTimbreReader       centerTimbreReader

	// —— 单程序双模式:当前工作模式(进程内翻转,不重启不重建窗口) ——
	modeMu        sync.RWMutex
	mode          string
	v3RecoverOnce sync.Once

	// 测试缝:非 nil 时 POST /api/deps/check 用注入的注册表替代生产接线(见 deps_api_test.go)
	depsOverride *deps.Registry

	// 开发版本地授权凭据(build.DevelopmentKey,或 FENGSHEN_DEVELOPMENT_KEY 沙盒覆盖);
	// 空=非 internal 构建。传统模式本地授权就绪判据据此就地校验,不连任何远端(见 local_auth.go)。
	developmentKey string
}

func newServer(exeDir, dataRoot string, injected v3.Toolchain) (*server, error) {
	// 测试入口:配置根回落 exeDir(t.TempDir),与生产 home 根隔离。
	return newServerWithAssets(exeDir, dataRoot, exeDir, injected, assetclient.Assets{}, fmt.Errorf("assets manifest unavailable; manifest-based resources are disabled"))
}

// cfgRoot 配置/凭据/日志根。生产由 newServerWithAssets 显式传入(恒非空);
// 结构体字面量测试未设 configRoot 时回落 exeDir→dataRoot(t.TempDir),保持测试隔离。
func (s *server) cfgRoot() string {
	if s.configRoot != "" {
		return s.configRoot
	}
	if s.exeDir != "" {
		return s.exeDir
	}
	return s.dataRoot
}

func assetDirOr(dir, _, _ string) string {
	return strings.TrimSpace(dir)
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// discoverBundledToolchain keeps explicit flags authoritative and otherwise
// checks only the FFmpeg directory resolved from assets_manifest.json.
func discoverBundledToolchain(assets assetclient.Assets, injected v3.Toolchain) v3.Toolchain {
	if injected.FFmpegPath == "" {
		if path := filepath.Join(assets.FFmpegBinDir, "ffmpeg.exe"); fileExists(path) {
			injected.FFmpegPath = path
		}
	}
	if injected.FFprobePath == "" {
		if path := filepath.Join(assets.FFmpegBinDir, "ffprobe.exe"); fileExists(path) {
			injected.FFprobePath = path
		}
	}
	return injected
}

func newServerWithAssets(exeDir, dataRoot, configRoot string, injected v3.Toolchain, assets assetclient.Assets, assetsErr error) (*server, error) {
	compose.SetFontsDir(assets.FontsDir)
	fusion.SetAssetsRoot(assets.FusionDir)
	timbre.SetVoicesRoot(assets.VoicesDir)
	if err := os.MkdirAll(dataRoot, 0o700); err != nil {
		return nil, err
	}
	unlock, err := acquireLock(filepath.Join(dataRoot, "app.lock"))
	if err != nil {
		return nil, fmt.Errorf("another V3 development sidecar is already running: %w", err)
	}
	repository, err := v3.OpenRepository(v3.RepositoryDataPath(configRoot))
	if err != nil {
		unlock()
		return nil, err
	}
	store, err := v3store.Open(v3store.Options{Root: dataRoot})
	if err != nil {
		unlock()
		return nil, err
	}
	s := &server{
		exeDir: exeDir, dataRoot: dataRoot, configRoot: configRoot, injected: injected, repository: repository,
		assets: assets, assetsErr: assetsErr,
		hub: newEventHub(), toolStatus: v3.ToolStatus{Checking: true, Message: "checking local ffmpeg/ffprobe"},
		runner: ffmpeg.NewRunner(assets.FFmpegBinDir), unlock: unlock,
		v3Runs: make(map[string]context.CancelFunc), v3Store: store,
		// 传统模式(V2 切片链)底座:配置根=~/.fengshen/slicer/dev,首启模式由 -mode 旗标决定
		cfgPath: filepath.Join(configRoot, "config.json"), binDir: assets.FFmpegBinDir,
		fontsDir: strings.TrimSpace(assets.FontsDir),
		runs:     make(map[int64]*taskRunState), ffPhase: ffChecking, mode: initialMode,
	}
	s.highlightSecrets = highlight.NewSecretStore(filepath.Join(configRoot, "highlight-secrets"))
	s.highlightConfig = highlight.NewConfigManager(configRoot, s.highlightSecrets)
	developmentKey := loadDevelopmentKey(configRoot, exeDir)
	// 开发版本地授权:凭据落在 server 上供就绪校验,并就地自绑本机设备身份(T4.04,零远端)。
	s.developmentKey = developmentKey
	s.ensureLocalAuth()
	// 开发版全本地授权面:FetchV3 直读本地 generation-config.json,GenerationEnvelope 走本地
	// HMAC 开发凭证签名,均无远端往返。
	localGuard, err := cardkey.NewLocalV3Guard(configRoot, developmentKey)
	if err != nil {
		_ = store.Close()
		unlock()
		return nil, err
	}
	s.v3Guard = localGuard
	s.v3 = &v3engine.Engine{
		Store: store, Guard: localGuard, Development: repository,
		Converter:     &localVideoConverter{exeDir: exeDir, injected: injected},
		ClientVersion: appVersion, PollInterval: time.Second,
	}
	s.v3.OnEvent = s.hub.publishV3
	// 开发版全本地生成:端点启动时一次性解析(本地 generation-config.json provider.endpoint >
	// FENGSHEN_GENERATION_URL 沙盒注入 > 空),连本地 devlocal 生成服务(见 resolveGenerationEndpoint)。
	s.v3.API, s.v3Err = newGenerationClient(s.resolveGenerationEndpoint())
	if logger, err := logfile.Open(configRoot); err == nil {
		s.hub.logf = logger
	}
	// 传统模式(V2 切片链)底座:硬编模式变化回调同步记忆 + 打开任务库(失败降级无任务模式)
	s.runner.OnModeChange = s.encodeModeChanged
	s.initTaskDB()
	return s, nil
}

func (s *server) close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closing = true
		for _, cancel := range s.v3Runs {
			cancel()
		}
		for _, run := range s.runs {
			if run.cancel != nil {
				run.cancel()
			}
		}
		s.mu.Unlock()
		done := make(chan struct{})
		go func() {
			s.v3WG.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			fmt.Fprintln(os.Stderr, "V3 shutdown timed out waiting for active jobs")
		}
		if s.v3Store != nil {
			_ = s.v3Store.Close()
		}
		if s.taskDB != nil {
			_ = s.taskDB.Close()
		}
		if s.hub != nil && s.hub.logf != nil {
			s.hub.logf.Close()
		}
		if s.centerMgr != nil {
			s.centerMgr.Close()
		}
		if s.unlock != nil {
			s.unlock()
		}
	})
}

func writeJSON(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}

func writeErr(w http.ResponseWriter, code int, message string) {
	writeJSON(w, code, map[string]string{"error": message})
}

func decodeBody(r *http.Request, target any) error {
	data, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxRequestBytes {
		return errors.New("request body exceeds 1 MiB")
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("request must contain one JSON value")
	}
	return nil
}

func (s *server) routes() http.Handler {
	mux := s.unifiedRoutes()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "" || !strings.HasPrefix(r.URL.Path, "/") {
			writeErr(w, http.StatusBadRequest, "invalid local request")
			return
		}
		if s.token != "" {
			provided := strings.TrimSpace(r.Header.Get("X-Fengshen-Token"))
			if provided == "" {
				authorization := strings.TrimSpace(r.Header.Get("Authorization"))
				if strings.HasPrefix(authorization, "Bearer ") {
					provided = strings.TrimSpace(strings.TrimPrefix(authorization, "Bearer "))
				}
			}
			if subtle.ConstantTimeCompare([]byte(provided), []byte(s.token)) != 1 {
				writeErr(w, http.StatusUnauthorized, "local handshake required")
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

// eventHub 单进程双通道事件中心:clients 承载传统模式(V2 engine.Event),
// v3Clients 承载 AI模式(V3 v3engine.Event)。两模式共用一条 /events SSE 流,
// 各自扇出到对应通道,互不阻塞(慢客户端丢事件)。
type eventHub struct {
	mu        sync.Mutex
	clients   map[chan engine.Event]struct{}
	v3Clients map[chan v3engine.Event]struct{}
	logf      *logfile.Logger
}

func newEventHub() *eventHub {
	return &eventHub{clients: make(map[chan engine.Event]struct{}), v3Clients: make(map[chan v3engine.Event]struct{})}
}

// publish 传统模式(V2)事件:EvError 归一 error 级;user flavor 丢 debug;落本地日志;扇出。
func (h *eventHub) publish(ev engine.Event) {
	if ev.Type == engine.EvError && ev.Level == "" {
		ev.Level = engine.LevelError
	}
	if ev.Type == engine.EvPartialDone && ev.Level == "" {
		ev.Level = engine.LevelWarn
	}
	if ev.Level == engine.LevelDebug && !build.IsInternal() {
		return
	}
	if h.logf != nil && (ev.Type == engine.EvLog || ev.Type == engine.EvError || ev.Type == engine.EvPartialDone) && ev.Msg != "" {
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
	Type         string   `json:"type"`
	Level        string   `json:"level,omitempty"` // debug/info/warn/error(仅 log/error 事件)
	TaskID       int      `json:"taskId,omitempty"`
	Pct          float64  `json:"pct"`
	Msg          string   `json:"msg,omitempty"`
	Ts           string   `json:"ts"`
	StageID      string   `json:"stageId,omitempty"`
	OverallPct   *float64 `json:"overallPct,omitempty"`
	StagePct     float64  `json:"stagePct"`
	FramesDone   int      `json:"framesDone"`
	FramesTotal  int      `json:"framesTotal"`
	EventsDone   int      `json:"eventsDone"`
	EventsTotal  int      `json:"eventsTotal"`
	CuesDone     int      `json:"cuesDone"`
	CuesTotal    int      `json:"cuesTotal"`
	SegmentIndex int      `json:"segmentIndex"`
	SegmentCount int      `json:"segmentCount"`
	CacheHit     bool     `json:"cacheHit"`
}

var eventTypeNames = map[engine.EventType]string{
	engine.EvLog: "log", engine.EvStage: "stage", engine.EvStageProgress: "stage_progress",
	engine.EvTaskStart: "task_start", engine.EvTaskProgress: "task_progress",
	engine.EvTaskDone: "task_done", engine.EvAllDone: "all_done", engine.EvPartialDone: "partial_done", engine.EvError: "error",
	engine.EvQueue: "queue", engine.EvFfmpeg: "ffmpeg",
}

// publishV3 AI模式(V3)事件:错误落本地日志;扇出到 V3 通道。
func (h *eventHub) publishV3(event v3engine.Event) {
	if h.logf != nil && event.Error != nil {
		h.logf.Write("error", event.Error.Message)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.v3Clients {
		select {
		case ch <- event:
		default:
		}
	}
}

// handleSSE 单流承载两模式事件:V2 帧用 sseEvent 格式;V3 帧保持开发版既有原样 JSON
// (不包裹 type 外层,兼容开发版 V3 前端解析与既有 SSE 契约)。
func (h *eventHub) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming is unavailable")
		return
	}
	ch := make(chan engine.Event, 512)
	v3ch := make(chan v3engine.Event, 128)
	h.mu.Lock()
	h.clients[ch] = struct{}{}
	h.v3Clients[v3ch] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.clients, ch)
		delete(h.v3Clients, v3ch)
		h.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()
	keepAlive := time.NewTicker(15 * time.Second)
	defer keepAlive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepAlive.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case ev := <-ch:
			out := sseEvent{
				Type: eventTypeNames[ev.Type], Level: ev.Level, TaskID: ev.TaskID,
				Pct: ev.Pct, Msg: ev.Msg, Ts: ev.Ts.Format("15:04:05"),
				StageID: ev.StageID, OverallPct: ev.OverallPct, StagePct: ev.StagePct,
				FramesDone: ev.FramesDone, FramesTotal: ev.FramesTotal, EventsDone: ev.EventsDone,
				EventsTotal: ev.EventsTotal, CuesDone: ev.CuesDone, CuesTotal: ev.CuesTotal,
				SegmentIndex: ev.SegmentIndex, SegmentCount: ev.SegmentCount, CacheHit: ev.CacheHit,
			}
			data, _ := json.Marshal(out)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		case event := <-v3ch:
			data, _ := json.Marshal(event)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		}
	}
}
