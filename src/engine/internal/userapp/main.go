// engine 引擎服务模式：供 Flutter 桌面壳经 localhost HTTP + SSE 驱动。
// 用法: engine.exe -serve [-port 0]
// stdout 依次输出 PORT=n 与 TOKEN=<hex> 供父进程握手;此后全部 /api/* 与 /events
// 请求须带 X-Fengshen-Token 头(localhost 上任意本机进程都能连端口,令牌挡
// 浏览器/其他进程越权驱动引擎——审计发现)。父进程关闭 stdin 时本进程退出(防孤儿)。
package userapp

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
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

	"fengshen-slicer/engine/assetclient"
	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/secret"
	"fengshen-slicer/engine/internal/channel"
	"fengshen-slicer/engine/internal/shared/build"
	"fengshen-slicer/engine/internal/shared/centerproc"
	"fengshen-slicer/engine/internal/shared/dataroot"
	"fengshen-slicer/engine/internal/shared/fusion"
	"fengshen-slicer/engine/internal/shared/logfile"
	"fengshen-slicer/engine/internal/shared/pidfile"
	"fengshen-slicer/engine/internal/user/cardkey"
	"fengshen-slicer/engine/internal/user/compose"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/deps"
	"fengshen-slicer/engine/internal/user/engine"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/user/license"
	"fengshen-slicer/engine/internal/user/scan"
	"fengshen-slicer/engine/internal/user/store"
	"fengshen-slicer/engine/internal/user/timbre"
	"fengshen-slicer/engine/internal/user/v3engine"
	"fengshen-slicer/engine/internal/user/v3store"
)

// appVersion 客户端版本号,由 Flutter 壳经 -app-version 传入。真源是前端 kAppVersion
// (app_shell.dart),Go 侧不另立常量——版本号发版常改,多一处同步点就会漏改。
var appVersion string

// withClientVer 序列化 verify-task 的 task_info,并补上客户端版本字段。
// 版本为空(独立跑引擎、非壳拉起)时省略该字段:服务端按 0.0.0 处理,路由到最早的
// 锁定配置线,与存量老客户端同档。task_info 的 SHA256 已进设备签名 transcript,版本防篡改。
func withClientVer(ti map[string]any) json.RawMessage {
	if appVersion != "" {
		ti["ver"] = appVersion
	}
	raw, _ := json.Marshal(ti)
	return raw
}

func Run() {
	serve := flag.Bool("serve", false, "本地服务模式(供 Flutter 壳调用)")
	port := flag.Int("port", 0, "监听端口(0=随机,stdout 输出 PORT=n)")
	headless := flag.Bool("headless", false, "无界面跑一轮(调试用)")
	flag.Int("target", 0, "已废弃的 V2 headless 参数")
	flag.StringVar(&appVersion, "app-version", "", "客户端版本号(壳传入,随 verify-task 上报)")
	mode := flag.String("mode", modeTraditional, "初始工作模式(traditional|ai);壳按上次记忆传入")
	standalone := flag.Bool("standalone", false, "stdin 关闭时不退出(独立脚本运行)")
	flag.Parse()
	if m := strings.TrimSpace(strings.ToLower(*mode)); m == modeTraditional || m == modeAI {
		initialMode = m
	}

	exe, _ := os.Executable()
	exeDir, _ := filepath.Abs(filepath.Dir(exe))
	os.Chdir(exeDir) // 相对路径锚定 exe 旁(任务/工作区),便携语义同主程序;清单资源不取 exeDir
	// 配置/凭据/日志根=~/.fengshen/slicer/user(FENGSHEN_DATA_DIR 可覆盖);
	// 解析失败回落安装目录是便携兜底(异常环境可用性优先),正常路径恒用户目录。
	configRoot, cfgRootErr := dataroot.ConfigRoot(channel.User)
	if cfgRootErr != nil {
		fmt.Fprintln(os.Stderr, "配置根解析失败,回落安装目录:", cfgRootErr)
		configRoot = exeDir
	}
	cfgPath := filepath.Join(configRoot, "config.json")

	if *headless {
		fmt.Fprintln(os.Stderr, "V3 引擎不运行 V2 headless 流水线；请使用 -serve 与通用 V3 任务 API")
		os.Exit(2)
	}
	if !*serve {
		fmt.Fprintln(os.Stderr, "请指定 -serve 或 -headless")
		os.Exit(2)
	}

	dataRoot := resolveV3DataRoot(exeDir)
	if err := os.MkdirAll(dataRoot, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "V3 数据目录创建失败:", err)
		os.Exit(1)
	}
	// 单实例锁落 exeDir(两模式共用一个引擎进程):无论当前模式,同目录只允许一个引擎。
	unlock, err := acquireLock(filepath.Join(exeDir, "app.lock"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "已有实例在运行")
		os.Exit(1)
	}
	defer unlock()

	// user PID 集中落配置根 pids 子目录;pidfile.Write 自动创建父目录。
	pidPath := filepath.Join(configRoot, "pids", "engine.pid")
	if err := pidfile.Write(pidPath); err != nil {
		fmt.Fprintln(os.Stderr, "PID 文件写入失败:", err)
	}
	defer pidfile.Remove(pidPath)

	dataroot.Migrate(channel.User, exeDir, dataRoot)
	assets, assetsErr := assetclient.LoadDefault(configRoot)
	if assetsErr != nil {
		fmt.Fprintln(os.Stderr, "assets manifest unavailable; manifest-based resources are disabled:", assetsErr)
	}
	// 按端独立中心:共用二进制不共用进程,退出经 Job 整树回收。
	// Manager 持有 Supervisor:连接失败时按 PID 检查机制等待/重拉(见 ensureCenter)。
	centerMgr := centerproc.NewManager(string(channel.User), configRoot, assets.RuntimeBinDir)
	centerErr := centerMgr.Start()
	if centerErr != nil {
		fmt.Fprintln(os.Stderr, "模型中心启动失败:", centerErr)
	}
	defer centerMgr.Close()
	srv := newServerWithAssets(exeDir, cfgPath, assets, assetsErr)
	srv.centerMgr = centerMgr
	// 启动期拉起失败留痕:deps 投影据此把「不可达」归因为「未交付」等根因。
	srv.centerStartErr = centerErr
	// 构建变体诊断行(internal flavor 才可见;user flavor 在 publish 源头丢弃)
	srv.hub.publish(engine.Event{Type: engine.EvLog, Level: engine.LevelDebug,
		Msg: "构建变体: " + build.Flavor})
	// 启动期配置处理(传统模式 config.json/tasks.db):引擎不因模式切换重启,故无论
	// 首启模式为何,传统模式数据须常备就绪。AI模式仍走独立 V3 store,不读 V2 配置。
	srv.startupConfig()
	srv.reconcileConfigHistoryAtStartup()
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		fmt.Fprintln(os.Stderr, "监听失败:", err)
		os.Exit(1)
	}
	// 本地 API 令牌:PORT 握手后紧随一行 TOKEN=<hex>;Flutter 壳读取后全部请求携带。
	token := newLocalToken()
	fmt.Printf("PORT=%d\n", ln.Addr().(*net.TCPAddr).Port)
	fmt.Printf("TOKEN=%s\n", token)

	// 按当前工作模式推进就绪:AI模式→V3 ffmpeg 流水线 + 首次 V3 任务恢复;
	// 传统模式→V2 ffmpeg 流水线(就绪后唤醒排队任务)。ffmpeg 就绪两模式共享,只推进一次。
	srv.ensureModeReady(srv.activeMode())

	// 孤儿守护:父进程(Flutter)退出会关闭本进程 stdin；standalone 下由管理脚本负责停止。
	if !*standalone {
		go func() {
			io.Copy(io.Discard, os.Stdin)
			pidfile.Remove(pidPath) // os.Exit 跳过 defer,孤儿退出前自行清账
			os.Exit(0)
		}()
	}

	http.Serve(ln, withLocalToken(token, srv.routes()))
}

// newLocalToken 生成 128bit 随机令牌(本进程生命周期内有效)。
func newLocalToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		fmt.Fprintln(os.Stderr, "令牌生成失败:", err)
		os.Exit(1)
	}
	return hex.EncodeToString(b)
}

// withLocalToken 本地 API 令牌闸:token 非空时全部请求须带 X-Fengshen-Token;
// token 为空(测试直接调 routes())放行。常量时间比较防时序旁路。
func withLocalToken(token string, h http.Handler) http.Handler {
	if token == "" {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Fengshen-Token")), []byte(token)) != 1 {
			writeErr(w, http.StatusUnauthorized, "缺少或错误的本地令牌")
			return
		}
		h.ServeHTTP(w, r)
	})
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

// startupConfig 启动期处理配置落盘副作用(仅 serve 模式):
//   - 全新安装无 config.json → 落盘配置 UI 对齐的精简出厂态,作为后续自动保存
//     与版本历史的基线;
//   - 旧 schema → 迁移并落盘(保真),记一条迁移日志;
//   - 不可恢复 → 备份原文件 + 回退出厂默认,记一条非致命告警;
//   - 最后做 {prefix} 命名模板迁移。
func (s *server) startupConfig() {
	if _, err := os.Stat(s.cfgPath); os.IsNotExist(err) {
		if serr := config.DefaultLocal().Save(s.cfgPath); serr != nil {
			s.logWarn("出厂配置写入失败: " + serr.Error())
		}
	}
	s.ensureConfigBootstrap(context.Background())
	if _, rep, err := config.LoadWithReport(s.cfgPath); err != nil {
		if rep.BackupPath != "" {
			s.logWarn(fmt.Sprintf("配置无法恢复,已备份原文件并回退出厂默认: %s(%v)", rep.BackupPath, err))
		} else {
			s.logWarn(fmt.Sprintf("配置读取失败,使用出厂默认: %v", err))
		}
	} else if rep.Migrated {
		s.logInfo("配置已从旧版本迁移并保存(色带/文案/裁剪窗口保留原值)")
	}
	migrateOutNamePrefix(s.cfgPath)
}

// ---- HTTP 服务 ----

type server struct {
	// Private typed boundary seams; production nil uses the real authorization chain.
	highlightExportPolicyResolver highlightExportPolicyResolver
	highlightServerReader         highlightServerReader
	centerCapabilitiesReader      centerCapabilitiesReader
	centerTimbreReader            centerTimbreReader
	modelCenterOnce               sync.Once
	modelCenterClient             modelCenterClient
	modelCenterErr                error
	centerStartErr                error
	centerMgr                     *centerproc.Manager
	exeDir                        string
	cfgPath                       string
	configRoot                    string
	binDir                        string
	fontsDir                      string
	assets                        assetclient.Assets
	assetsErr                     error
	runner                        *ffmpeg.Runner
	hub                           *eventHub

	mu         sync.Mutex
	runs       map[int64]*taskRunState
	dispatchMu sync.Mutex

	// 单程序双模式：当前工作模式(traditional|ai)与其读写锁。冲突路由与 ffmpeg
	// 状态机按 activeMode() 分发；切换是进程内状态翻转，不重启引擎(需求 1.2)。
	modeMu sync.RWMutex
	mode   string
	// v3RecoverOnce 保证 AI 恢复只在首次进入 AI 模式时跑一次(切换不重复恢复)。
	v3RecoverOnce sync.Once

	// ffmpeg 就绪状态机(见 ffmpeg_state.go):启动后后台静默推进,不阻塞 UI
	ffMu            sync.Mutex
	ffPhase         string // checking | downloading | ready | failed
	ffErr           string
	ffPct           float64
	ffOpenCL        bool // 就绪时一次性探测的 OpenCL(GPU 色彩流水线)可用性
	ffOpenCLChecked bool

	// OpenCL 可用性:机器能力固定,只探测一次(见 openclAvailable);
	// 随 hw 上报,服务端据此决定是否下发 GPU 色彩流水线
	oclOnce sync.Once
	oclOK   bool

	// 任务体系
	taskDB   *store.TaskDB
	taskMode bool // false=降级无任务模式

	// 授权码闸门(nil=未启用,仅测试;生产恒非 nil)
	guard *cardkey.Guard

	// 首次在线初始化仅在 untouched 配置上执行；成功后本进程不再重复拉取。
	bootstrapMu   sync.Mutex
	bootstrapDone bool

	// V3 生产路径使用独立 store/orchestrator；v3Runs 与 V2 runs 不共享状态。
	v3          *v3engine.Engine
	v3Store     *v3store.Store
	v3Config    *cardkey.V3ConfigCache
	v3Templates *cardkey.V3TemplateCache
	v3Runs      map[string]context.CancelFunc
	v3Err       error
	v3DataRoot  string

	// depsOverride 依赖检查探针注册表测试缝:nil=用生产注册表(depsEnv 接线)。
	// 单程序双模式:同一引擎进程内按目标模式并发探测,切换不换进程(需求 3.5)。
	depsOverride *deps.Registry

	// 高光模型配置独立于普通 config.json；生产使用 DPAPI，测试注入内存实现。
	highlightSecrets secret.Store
	highlightConfig  *config.HighlightConfigManager

	// 高光完整模拟的私有边界测试缝；nil 始终保持生产 FFmpeg、音频与传统引擎实现。
	highlightMediaFactory func(string, string, float64) highlightTaskMedia
	highlightAudioFactory func(string, string) (audio.AudioPreparer, audio.Analyzer)
	highlightRunSources   highlightRunSourcesFunc
}

func newServer(exeDir, cfgPath string) *server {
	return newServerWithAssets(exeDir, cfgPath, assetclient.Assets{}, fmt.Errorf("assets manifest unavailable; manifest-based resources are disabled"))
}

// cfgRoot 配置/凭据/日志根。生产由 newServerWithAssets 从 cfgPath 派生(恒非空);
// 结构体字面量测试未设 configRoot 时回落 exeDir(t.TempDir),保持测试隔离。
func (s *server) cfgRoot() string {
	if s.configRoot != "" {
		return s.configRoot
	}
	return s.exeDir
}

func newServerWithAssets(exeDir, cfgPath string, assets assetclient.Assets, assetsErr error) *server {
	compose.SetFontsDir(assets.FontsDir)
	fusion.SetAssetsRoot(assets.FusionDir)
	timbre.SetVoicesRoot(assets.VoicesDir)
	binDir := assets.FFmpegBinDir
	dataRoot := resolveV3DataRoot(exeDir)
	configRoot := filepath.Dir(cfgPath)
	s := &server{
		exeDir: exeDir, cfgPath: cfgPath, configRoot: configRoot, binDir: binDir,
		fontsDir: strings.TrimSpace(assets.FontsDir),
		assets:   assets, assetsErr: assetsErr,
		runner:  ffmpeg.NewRunner(binDir),
		hub:     newEventHub(),
		runs:    make(map[int64]*taskRunState),
		v3Runs:  make(map[string]context.CancelFunc),
		guard:   cardkey.NewGuard(configRoot), // 共享激活:一机一密、双轨共列(cardkey 落配置根)
		ffPhase: ffChecking, v3DataRoot: dataRoot,
		mode: initialMode,
	}
	// 本地脱敏滚动日志(配置根/logs);打开失败静默降级,不影响服务
	if lf, err := logfile.Open(configRoot); err == nil {
		s.hub.logf = lf
	}
	// 硬编真跑失败致模式切换时同步记忆并刷新 UI 徽章
	s.runner.OnModeChange = s.encodeModeChanged
	// 单程序双模式:两套子系统同时在线但数据根分轨——传统模式 tasks.db 落 exeDir、
	// config.json 落配置根，AI模式 v3_jobs.db 落 v3-data；冲突路由按 activeMode() 分发(见 mode.go)。
	s.initTaskDB()
	s.initProductionV3()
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

// logWarn 记一条非致命告警(SSE 事件 + 本地日志文件双通道,见 eventHub.publish)。
func (s *server) logWarn(msg string) {
	s.hub.publish(engine.Event{Type: engine.EvLog, Level: engine.LevelWarn, Msg: msg})
}

// logInfo 记一条普通运行日志(SSE 事件 + 本地日志文件双通道)。
func (s *server) logInfo(msg string) {
	s.hub.publish(engine.Event{Type: engine.EvLog, Level: engine.LevelInfo, Msg: msg})
}

// routes 返回统一路由：单端口同时挂载传统模式(V2 切片链)与 AI模式(V3 生成链)，
// 冲突端点按 activeMode() 分发(见 mode.go)。模式切换不重启进程、不重建路由。
func (s *server) routes() http.Handler {
	return s.unifiedRoutes()
}

func (s *server) loadConfig() (*config.Config, error) {
	return config.Load(s.cfgPath)
}

func (s *server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	s.ensureConfigBootstrap(r.Context())
	cfg, err := s.loadConfig()
	if err != nil {
		// Load 失败(不可恢复)已回退本地出厂态并备份;与 GET 语义一致返回默认
		cfg = config.DefaultLocal()
	}
	writeJSON(w, http.StatusOK, configResponseWithHighlightOverride(cfg))
}

// configResponseWithHighlightOverride 完整配置响应即本地投影:用户版本地高光
// 覆盖子集与服务端同路径嵌套(highlight.quality / highlight.window /
// highlight.export),供 UI 读取与编辑;服务器完整高光域不下发到本地投影。
func configResponseWithHighlightOverride(cfg *config.Config) map[string]any {
	raw, _ := config.MarshalLocal(cfg)
	var object map[string]any
	_ = json.Unmarshal(raw, &object)
	return object
}

// applyHighlightOverrideFromRequest 从 PUT 请求体提取本地高光覆盖子集
// (highlight.quality / highlight.window / highlight.export)写入 Config 的本地
// 覆盖域;请求未携带的分组保留磁盘既有覆盖(合并语义)。
func applyHighlightOverrideFromRequest(body []byte, cfg *config.Config) {
	var probe struct {
		Highlight struct {
			Quality json.RawMessage `json:"quality"`
			Window  json.RawMessage `json:"window"`
			Export  json.RawMessage `json:"export"`
		} `json:"highlight"`
	}
	if json.Unmarshal(body, &probe) == nil {
		if len(probe.Highlight.Quality) > 0 && string(probe.Highlight.Quality) != "null" {
			var quality config.HighlightQualityOverrideCfg
			if json.Unmarshal(probe.Highlight.Quality, &quality) == nil {
				cfg.HighlightOverride.Quality = quality
			}
		}
		if len(probe.Highlight.Window) > 0 && string(probe.Highlight.Window) != "null" {
			var window config.HighlightWindowOverrideCfg
			if json.Unmarshal(probe.Highlight.Window, &window) == nil {
				cfg.HighlightOverride.Window = window
			}
		}
		if len(probe.Highlight.Export) > 0 && string(probe.Highlight.Export) != "null" {
			var ex config.HighlightExportCfg
			if json.Unmarshal(probe.Highlight.Export, &ex) == nil {
				// 界面区间控件只回写 min/max;default 缺省取上限(与管理版/开发版一致)。
				if ex.ExportDurationSeconds.Default == 0 {
					ex.ExportDurationSeconds.Default = ex.ExportDurationSeconds.Max
				}
				cfg.HighlightExportOverride = &ex
			}
		} else if len(probe.Highlight.Export) > 0 {
			cfg.HighlightExportOverride = nil
		}
	}
}

func (s *server) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "请求体读取失败")
		return
	}
	// 合并语义:以当前磁盘配置为底,请求体只覆盖显式提交的字段;
	// 读不到当前配置时回退本地出厂态(与 GET 一致)
	cfg, err := s.loadConfig()
	if err != nil {
		cfg = config.DefaultLocal()
	}
	if err := json.Unmarshal(body, cfg); err != nil {
		writeErr(w, http.StatusBadRequest, "JSON 解析失败: "+err.Error())
		return
	}
	applyHighlightOverrideFromRequest(body, cfg)
	cfg.ApplySubtitleOverlayFromRequest(body)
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
	// 配置历史(best-effort):payload=本地投影(只含可见配置,绝不含秘方域);
	// 写历史失败仅记日志,不阻断保存结果。若进程在此被杀,下次启动由启动对账
	// 补记追平(见 config_reconcile.go)。
	if s.taskMode {
		if pb, merr := config.MarshalLocal(cfg); merr == nil {
			if _, herr := s.taskDB.AddConfigHistory(string(pb)); herr != nil {
				s.logWarn("配置历史写入失败: " + herr.Error())
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
}

// handleConfigHistory 配置历史列表(新→旧;无任务库降级回空列表)。
func (s *server) handleConfigHistory(w http.ResponseWriter, r *http.Request) {
	if !s.taskMode {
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

// handleConfigHistoryGet 返回单条历史 payload(本地投影),并为旧版本缺失的新显示字段
// 补入出厂默认:以 DefaultLocal 为底,用历史 payload 覆盖其显式提交的字段,
// 保证旧版本也能被当前前端完整渲染(缺失的可见字段回到出厂默认,即管理版当前值)。
func (s *server) handleConfigHistoryGet(w http.ResponseWriter, r *http.Request) {
	v, err := strconv.ParseInt(r.PathValue("version"), 10, 64)
	if err != nil || v < 1 {
		writeErr(w, http.StatusBadRequest, "版本号非法")
		return
	}
	if !s.taskMode {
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
	// 以本地出厂态为底合并历史 payload:历史缺失的字段自动回到出厂默认
	cfg := config.DefaultLocal()
	if err := json.Unmarshal([]byte(payload), cfg); err != nil {
		writeErr(w, http.StatusInternalServerError, "历史配置解析失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, cfg)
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
// 目录不存在时返回空列表(渲染回落 env.font,再回落系统雅黑)。
func (s *server) handleFonts(w http.ResponseWriter, r *http.Request) {
	fonts := []string{}
	if entries, err := os.ReadDir(s.fontsDir); err == nil {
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

		terminal := ev.Type == engine.EvAllDone || ev.Type == engine.EvPartialDone || ev.Type == engine.EvError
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
						// 出片耗时样本落库(供并发策略选最快形态);
						// 失败只是丢一条性能样本,不影响出片
						if st := ev.Stat; st != nil {
							s.taskDB.AddVersionStat(store.VersionStat{
								TaskID: taskID, Seq: st.Seq, Codec: st.Codec,
								VersionWorkers:       st.VersionWorkers,
								DecoderThreads:       st.DecoderThreads,
								FilterThreads:        st.FilterThreads,
								FilterComplexThreads: st.FilterComplexThreads,
								EncoderThreads:       st.EncoderThreads,
								TargetSec:            st.TargetSec,
								ElapsedMS:            st.ElapsedMS,
								OK:                   st.OK,
							})
						}
					}
				}
			case engine.EvError, engine.EvAllDone, engine.EvPartialDone:
				if s.taskMode {
					status := store.TaskDone
					if run.stopped {
						status = store.TaskStopped
					} else if ev.Type == engine.EvError {
						status = store.TaskFailed
					} else if ev.Type == engine.EvPartialDone {
						status = store.TaskPartial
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

func (s *server) handleLicense(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, license.Load(s.cfgRoot()))
}

// ---- SSE 事件中心 ----

type eventHub struct {
	mu        sync.Mutex
	clients   map[chan engine.Event]struct{}
	v3Clients map[chan v3engine.Event]struct{}
	logf      *logfile.Logger // 本地脱敏滚动日志(nil=不可用,静默降级)
}

func newEventHub() *eventHub {
	return &eventHub{clients: map[chan engine.Event]struct{}{}, v3Clients: map[chan v3engine.Event]struct{}{}}
}

func (h *eventHub) publish(ev engine.Event) {
	// 兜底归一化:EvError 恒 error 级;user flavor 丢 debug(引擎 emit 已拦,直发 hub 的同样拦)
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

func (h *eventHub) publishV3(event v3engine.Event) {
	if h.logf != nil && event.Job != nil {
		level := "info"
		if event.Job.Status == "failed" {
			level = "error"
		} else if event.Job.Status == "needs_review" {
			level = "warn"
		}
		message := "V3 任务 " + event.JobID + " 状态 " + string(event.Job.Status)
		if event.Job.LastError != nil {
			message += " 错误码 " + event.Job.LastError.Code
		}
		h.logf.Write(level, message)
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

func (h *eventHub) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "不支持流式响应")
		return
	}
	ch := make(chan engine.Event, 512)
	v3ch := make(chan v3engine.Event, 512)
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

	// Register before flushing headers: once the client connects, no job event
	// can fall into the gap between the handshake and subscription setup.
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	// 不再下发 Access-Control-Allow-Origin:*——/events 已有本地令牌闸,
	// 放开 CORS 只会邀请任意网页跨域读事件流(审计发现)。Flutter 壳走 dart:io 不受 CORS 约束。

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
				StageID: ev.StageID, OverallPct: ev.OverallPct, StagePct: ev.StagePct,
				FramesDone: ev.FramesDone, FramesTotal: ev.FramesTotal, EventsDone: ev.EventsDone,
				EventsTotal: ev.EventsTotal, CuesDone: ev.CuesDone, CuesTotal: ev.CuesTotal,
				SegmentIndex: ev.SegmentIndex, SegmentCount: ev.SegmentCount, CacheHit: ev.CacheHit,
			}
			data, _ := json.Marshal(out)
			fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		case ev := <-v3ch:
			out := struct {
				Type string `json:"type"`
				v3engine.Event
			}{Type: "v3_job", Event: ev}
			data, _ := json.Marshal(out)
			fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		}
	}
}
