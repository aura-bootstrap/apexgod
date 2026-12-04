package userapp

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

	"fengshen-slicer/engine/internal/shared/sysinfo"
	"fengshen-slicer/engine/internal/user/cardkey"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/engine"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/user/store"
)

type prefetchedVerifier struct {
	delegate engine.Verifier
	core     *config.CoreProfile
	version  int64
}

func (v *prefetchedVerifier) Fetch(context.Context, json.RawMessage) (*config.CoreProfile, int64, error) {
	return v.core, v.version, nil
}

func (v *prefetchedVerifier) Check(ctx context.Context) error {
	return v.delegate.Check(ctx)
}

func (v *prefetchedVerifier) zeroize(local *config.Config) {
	if v.core == nil {
		return
	}
	merged := config.MergeCore(local, v.core)
	merged.ZeroizeCore()
	local.Concurrency = config.ConcurrencyCfg{}
	*v.core = config.CoreProfile{}
	v.core = nil
}

// taskRunState 隔离每个并发任务的取消、进度与并发上限。
type taskRunState struct {
	cancel      context.CancelFunc
	stage       string
	done        int
	total       int
	stopped     bool
	taskWorkers int
	// versionWorkers 引擎出片阶段实际上报的生效版本并发(EvStage.Workers);
	// 0=引擎尚未上报(扫描/母带阶段),运行页徽章显示占位而非配置值。
	versionWorkers int
}

func (s *server) canStartTaskLocked(taskID int64, limit int) bool {
	if _, exists := s.runs[taskID]; exists {
		return false
	}
	if limit < 1 || len(s.runs) >= limit {
		return false
	}
	for _, run := range s.runs {
		if len(s.runs) >= run.taskWorkers {
			return false
		}
	}
	return true
}

// taskRoot 任务工作区根目录(exeDir 相对)。
func (s *server) taskRoot() string { return filepath.Join(s.exeDir, "workspace", "tasks") }

// initTaskDB 启动时打开任务库并清除旧批次库(批次体系已废弃);
// 失败降级无任务模式(记日志,不崩)。
func (s *server) initTaskDB() {
	if s.runs == nil {
		s.runs = make(map[int64]*taskRunState)
	}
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
	var req taskCreateRequest
	if !decodeTaskCreate(w, r, &req) {
		return
	}
	mode, err := store.ParseTaskMode(req.TaskMode)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	mf := strings.TrimSpace(req.MasterFile)
	if mode == store.TaskModeHighlight {
		if mf != "" {
			writeErr(w, http.StatusUnprocessableEntity, "高光切片不支持自定义母版")
			return
		}
		if req.Target < 1 || req.Target > 9999 {
			writeErr(w, http.StatusUnprocessableEntity, "期望成片总数须为 1..9999")
			return
		}
		if strings.TrimSpace(req.SrcDir) == "" && len(req.EpisodeFiles) > 0 {
			req.SrcDir = filepath.Dir(req.EpisodeFiles[0])
		}
		if strings.TrimSpace(req.SrcDir) == "" {
			writeErr(w, http.StatusUnprocessableEntity, "素材目录为空")
			return
		}
	} else if mf != "" {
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

	var centerExecution *config.FrozenCenterExecution
	if mode == store.TaskModeHighlight {
		if req.ModelExecution != "center" {
			modelCenterError(w, http.StatusUnprocessableEntity, "request_invalid", "高光任务的模型推理只支持中心执行位置")
			return
		}
		var ok bool
		centerExecution, ok = s.prepareCenterHighlight(w, r, req)
		if !ok {
			return
		}
	}
	cfg, err := s.loadConfig()
	if err != nil {
		cfg = config.DefaultLocal()
	}
	cfg.ApplySubtitleOverlay(req.Subtitle)
	// 任务字段覆盖快照;空值不覆盖(手动模式无正则时沿用配置里的有效值)
	cfg.Project = req.Name
	cfg.SrcDir = req.SrcDir
	if strings.TrimSpace(req.EpisodeRegex) != "" {
		cfg.EpisodeRegex = req.EpisodeRegex
	} else if mode == store.TaskModeHighlight && len(req.EpisodeFiles) == 0 {
		cfg.EpisodeRegex = ""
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
	validationCfg := *cfg
	if validationCfg.EpisodeRegex == "" && (mode == store.TaskModeHighlight || len(validationCfg.EpisodeFiles) > 0 || validationCfg.MasterFile != "") {
		// 手动选集、自定义母版和高光目录输入不依赖正则；仅校验阶段使用通配，
		// 不把内部占位规则写回出厂或任务快照。
		validationCfg.EpisodeRegex = `^(.*)$`
	}
	if errs := validationCfg.Validate(); len(errs) > 0 {
		writeErr(w, http.StatusUnprocessableEntity, fmt.Sprintf("配置校验失败: %v", errs))
		return
	}
	var centerTimbre *config.FrozenCenterTimbre
	if mode != store.TaskModeHighlight && req.ModelExecution == "center" {
		var ok bool
		centerTimbre, ok = s.prepareCenterTimbre(w, r, cfg)
		if !ok {
			return
		}
	}
	snap, err := config.MarshalTaskSnapshot(cfg, mode, cfg.VersionsPerProcess)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if centerExecution != nil {
		// MarshalTaskSnapshot 已剥除 highlight.model(本机执行档路径);留下的
		// highlight 块只含 local/analysis/export 本地投影,是运行时「服务器全量+
		// 本地恒胜」叠加的本地来源,必须随快照持久化。env 仍不进快照。
		var object map[string]json.RawMessage
		if err = json.Unmarshal(snap, &object); err == nil {
			delete(object, "env") // Installer URLs and executable locations are not execution identity.
			snap, err = json.Marshal(object)
		}
		var encoded string
		if err == nil {
			encoded, err = config.WithCenterHighlightExecution(string(snap), *centerExecution)
		}
		if err != nil {
			modelCenterError(w, http.StatusUnprocessableEntity, "highlight_center_execution_invalid", "中心高光快照无效")
			return
		}
		snap = []byte(encoded)
	}
	if centerTimbre != nil {
		encoded, err := config.WithCenterTimbre(string(snap), centerTimbre)
		if err != nil {
			modelCenterError(w, 422, "center_timbre_invalid", "中心音色快照无效")
			return
		}
		snap = []byte(encoded)
	}
	filesJSON, _ := json.Marshal(req.EpisodeFiles)

	workRoot := s.taskRoot()
	os.MkdirAll(workRoot, 0o755)
	// 行字段与真实运行配置严格一致(以 cfg 为准回写)
	tk := &store.Task{
		Name: cfg.Project, SrcDir: cfg.SrcDir, EpisodeRegex: cfg.EpisodeRegex,
		EpisodeFiles: string(filesJSON), MasterFile: cfg.MasterFile, OutDir: cfg.OutDir, OutName: cfg.OutName,
		ParamsJSON: string(snap), Target: cfg.VersionsPerProcess, Band: cfg.Overlay.TopBand.Enabled || cfg.Overlay.BottomBand.Enabled,
		Mode: mode,
	}
	// 快照版本印记:记创建时最新配置版本,续跑与现行配置比对提示(0=无历史,不比对)
	if v, verr := s.taskDB.LatestConfigVersion(); verr == nil {
		tk.ParamVersion = v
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
	_, runningThis := s.runs[id]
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

// taskModeFromTask 以任务列和创建快照为准恢复模式，绝不读取当前全局配置。
func taskModeFromTask(tk *store.Task) (store.TaskMode, error) {
	mode, err := store.ParseTaskMode(tk.Mode.String())
	if err != nil {
		return "", err
	}
	if tk.ParamsJSON != "" {
		snapshotMode, err := config.SnapshotTaskMode([]byte(tk.ParamsJSON))
		if err != nil {
			return "", fmt.Errorf("任务 %d 模式快照损坏: %v", tk.ID, err)
		}
		if snapshotMode != mode {
			return "", fmt.Errorf("任务 %d 模式列与参数快照不一致", tk.ID)
		}
	}
	return mode, nil
}

// cfgFromTask 从任务快照还原运行配置。
func cfgFromTask(tk *store.Task) (*config.Config, error) {
	var cfg *config.Config
	if tk.ParamsJSON != "" {
		timbreSnapshot, timbreErr := config.CenterTimbreFromTask(tk.ParamsJSON)
		if timbreErr != nil {
			return nil, fmt.Errorf("任务 %d 快照损坏: %v", tk.ID, timbreErr)
		}
		localJSON := []byte(tk.ParamsJSON)
		if timbreSnapshot != nil {
			mode, err := taskModeFromTask(tk)
			if err != nil || mode == store.TaskModeHighlight {
				return nil, fmt.Errorf("任务 %d 中心音色快照与模式不一致", tk.ID)
			}
			var object map[string]json.RawMessage
			if err := json.Unmarshal(localJSON, &object); err != nil {
				return nil, err
			}
			delete(object, "center_timbre")
			localJSON, _ = json.Marshal(object)
		}
		center, err := config.CenterHighlightExecutionFromTask(tk.ParamsJSON)
		if err == nil {
			if center != nil {
				if tk.Mode != store.TaskModeHighlight {
					return nil, fmt.Errorf("任务 %d 中心快照与模式不一致", tk.ID)
				}
				cfg, err = config.DecodeCenterTaskLocal([]byte(tk.ParamsJSON))
			} else {
				cfg, err = config.DecodeLocal(localJSON)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("任务 %d 快照损坏: %v", tk.ID, err)
		}
	} else {
		// 无快照的旧任务:用本地出厂态(配置 UI 对齐、秘方运行时下发)
		cfg = config.DefaultLocal()
	}
	if tk.OutDir != "" {
		cfg.OutDir = tk.OutDir
	}
	if tk.OutName != "" {
		cfg.OutName = tk.OutName
	}
	if tk.MasterFile != "" {
		cfg.MasterFile = tk.MasterFile
	}
	if strings.TrimSpace(cfg.EpisodeRegex) == "" && (len(cfg.EpisodeFiles) > 0 || cfg.MasterFile != "") {
		cfg.EpisodeRegex = `^(.*)$`
	}
	if strings.TrimSpace(cfg.OutName) == "" {
		cfg.OutName = config.OutNameFromProject(cfg.Project)
	}
	return cfg, nil
}

// taskInfoWithMode 仅给显式高光任务增加模式字段；普通 map 原样返回，
// 保证旧 verify-task 签名覆盖的 task_info 字节不因本功能变化。
func taskInfoWithMode(info map[string]any, mode store.TaskMode) map[string]any {
	if mode == store.TaskModeHighlight {
		info["task_mode"] = store.TaskModeHighlight
	}
	return info
}

// nvencSessionProbeMax 会话余量探测的并发路数,与服务端 consumerNVENCSessionCap
// 口径一致(测满即"余量≥上限",服务端不再收缩)。
const nvencSessionProbeMax = 12

// openclAvailable OpenCL 是否可用(带一次性缓存)。
// 机器能力固定,而探测要真跑一次 ffmpeg(数百毫秒),不必每个任务重复。
func (s *server) openclAvailable() bool {
	s.oclOnce.Do(func() {
		s.oclOK = s.runner.ProbeOpenCL(context.Background())
	})
	return s.oclOK
}

// encoderTier 把启动自检已判定的编码器映射为上报给服务端的档位枚举。
// 服务端据此决定版本并发上限,取代"按 GPU 型号猜 NVENC"(型号是 4090 但
// NVENC 探测不可用时实际走软编,按型号派高并发会让多路软编抢 CPU)。
// ffReady 后 ActualCodec 是纯内存读、无阻塞;空串=未判定,服务端回退型号表。
func encoderTier(r *ffmpeg.Runner, codec string) string {
	return encoderTierFor(r.ActualCodec(codec))
}

// encoderTierFor 实际编码器 → 上报档位枚举的纯映射(空串=未判定)。
func encoderTierFor(actual string) string {
	switch {
	case actual == "":
		return ""
	case !ffmpeg.IsHardwareCodec(actual):
		return "cpu"
	case actual == ffmpeg.MFCodec:
		return "mf"
	default:
		return "nvenc"
	}
}

// errEngineBusy 当前任务并发槽已满(调用方据此入队而非报错)。
var errEngineBusy = errors.New("任务并发槽已满")

// errFFmpegNotReady ffmpeg 未就绪(状态机未 ready;自动调度据此保持排队等待就绪事件)。
var errFFmpegNotReady = errors.New("ffmpeg 未就绪")

func taskRunErrorMessage(mode store.TaskMode, err error) string {
	if mode == store.TaskModeHighlight {
		return highlightErrorMessage(err)
	}
	return err.Error()
}

func (s *server) startTaskRun(tk *store.Task) error {
	mode, err := taskModeFromTask(tk)
	if err != nil {
		return err
	}
	cfg, err := cfgFromTask(tk)
	if err != nil {
		return err
	}
	var centerTimbre *config.FrozenCenterTimbre
	if mode != store.TaskModeHighlight && tk.ParamsJSON != "" {
		centerTimbre, err = config.CenterTimbreFromTask(tk.ParamsJSON)
		if err != nil {
			return err
		}
		if centerTimbre != nil && s.guard == nil {
			return errors.New("center_authorization_required")
		}
	}
	centerTask := false
	if mode == store.TaskModeHighlight {
		snapshot, err := config.CenterHighlightExecutionFromTask(tk.ParamsJSON)
		if err != nil {
			return err
		}
		centerTask = snapshot != nil
		if !centerTask {
			if err := validateHighlightTaskStart(tk.ParamsJSON); err != nil {
				return err
			}
		}
	}
	// 快照版本与现行配置比对:创建后配置又有保存则提示(续跑仍用快照,提示防误导)
	if tk.ParamVersion > 0 {
		if latest, verr := s.taskDB.LatestConfigVersion(); verr == nil && latest > tk.ParamVersion {
			s.hub.publish(engine.Event{Type: engine.EvLog,
				Msg: fmt.Sprintf("任务 #%d 快照为配置 v%d,当前配置已保存到 v%d;本次仍按快照参数出片,要用新配置请重建任务",
					tk.ID, tk.ParamVersion, latest)})
		}
	}

	s.ffMu.Lock()
	phase, ffErr, pct := s.ffPhase, s.ffErr, s.ffPct
	s.ffMu.Unlock()
	if phase != ffReady {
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

	var vf engine.Verifier
	var taskInfo json.RawMessage
	if s.guard != nil {
		if err := s.guard.Check(context.Background()); err != nil {
			return fmt.Errorf("授权校验未通过: %s", cardkey.Hint(err))
		}
		metrics := sysinfo.Collect(context.Background())
		metrics.Encoder = encoderTier(s.runner, cfg.Encoding.Encoder.Codec)
		metrics.OpenCL = s.openclAvailable()
		// NVENC 会话余量:消费卡并发上限会被 Overlay/串流等常驻程序挤占,
		// 任务开跑前(引擎空闲)实测上报,服务端按实时配额收缩版本并发。
		if metrics.Encoder == "nvenc" {
			s.hub.publish(engine.Event{Type: engine.EvLog,
				Msg: "NVENC 会话余量探测中(任务启动前,需 1~3 秒)…"})
			metrics.NVENCSessions = s.runner.ProbeEncodeSessions(
				context.Background(), s.runner.ActualCodec(cfg.Encoding.Encoder.Codec), nvencSessionProbeMax, nil)
			s.hub.publish(engine.Event{Type: engine.EvLog,
				Msg: fmt.Sprintf("NVENC 会话余量探测: 当前可用 %d 路", metrics.NVENCSessions)})
		}
		// 上报口径:六开关(双色带+四文字层)任一开启即 band=true——服务端 band=false 会把
		// 字号/速度区间一并置零,仅开文字层的任务必须报 true,否则托管区间被零化。
		// (store 的 Band 字段保持「是否带色带」原义,仅作展示)
		overlayOn := cfg.Overlay.TopBand.Enabled || cfg.Overlay.BottomBand.Enabled ||
			cfg.Overlay.Title.TopEnabled || cfg.Overlay.ScrollingText.TopEnabled ||
			cfg.Overlay.ScrollingText.BottomEnabled || cfg.Overlay.Title.BottomEnabled
		info := map[string]any{
			"band": overlayOn, "target": tk.Target,
			"hw": sysinfo.TaskInfo(metrics),
		}
		taskInfo = withClientVer(taskInfoWithMode(info, mode))
		s.hub.publish(engine.Event{Type: engine.EvLog, Msg: "授权参数下发请求中…"})
		core, version, err := s.guard.Fetch(context.Background(), taskInfo)
		if err != nil {
			return fmt.Errorf("授权参数下发失败: %s", cardkey.Hint(err))
		}
		merged := config.MergeCore(cfg, core)
		if errs := merged.Validate(); len(errs) > 0 {
			merged.ZeroizeCore()
			*core = config.CoreProfile{}
			return fmt.Errorf("任务 %d 服务端配置校验失败: %v", tk.ID, errs)
		}
		cfg.Concurrency = merged.Concurrency
		vf = &prefetchedVerifier{delegate: s.guard, core: core, version: version}
	} else {
		cfg.Concurrency = config.DefaultConcurrency()
	}

	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	if !s.canStartTaskLocked(tk.ID, cfg.Concurrency.TaskScheduling.WorkerCount) {
		s.mu.Unlock()
		cancel()
		if prefetched, ok := vf.(*prefetchedVerifier); ok {
			prefetched.zeroize(cfg)
		}
		return errEngineBusy
	}
	plannedTotal := tk.Target
	if tk.PlannedTotal != nil {
		plannedTotal = *tk.PlannedTotal
	}
	s.runs[tk.ID] = &taskRunState{
		cancel: cancel, total: plannedTotal,
		taskWorkers: cfg.Concurrency.TaskScheduling.WorkerCount,
	}
	s.mu.Unlock()
	if err := s.taskDB.SetStatus(tk.ID, store.TaskRunning); err != nil {
		s.mu.Lock()
		delete(s.runs, tk.ID)
		s.mu.Unlock()
		cancel()
		if prefetched, ok := vf.(*prefetchedVerifier); ok {
			prefetched.zeroize(cfg)
		}
		return err
	}

	events := make(chan engine.Event, 256)
	go s.consume(events, tk.ID)
	go func() {
		var runErr error
		if centerTimbre != nil {
			runErr = runCenterTaskToCompletion(events, func(inner chan<- engine.Event) error {
				return s.runCenterTimbreTask(ctx, tk, cfg, vf, taskInfo, inner, *centerTimbre)
			})
		} else if centerTask {
			runErr = runCenterTaskToCompletion(events, func(inner chan<- engine.Event) error {
				return s.runHighlightTask(ctx, tk, cfg, vf, taskInfo, inner)
			})
		} else if mode == store.TaskModeHighlight {
			runErr = s.runHighlightTask(ctx, tk, cfg, vf, taskInfo, events)
		} else {
			runErr = engine.Run(ctx, cfg, s.runner, tk.WorkDir, fmt.Sprint(tk.ID), vf, taskInfo, events)
		}
		if runErr != nil {
			events <- engine.Event{Type: engine.EvError, Msg: taskRunErrorMessage(mode, runErr)}
		}
	}()
	return nil
}

// startNextQueued 连续填满服务器允许的任务槽;调度锁避免重复领取同一排队任务。
func (s *server) startNextQueued() {
	if !s.taskMode {
		return
	}
	s.dispatchMu.Lock()
	defer s.dispatchMu.Unlock()
	for {
		tk, err := s.taskDB.NextQueued()
		if err != nil || tk == nil {
			return
		}
		s.hub.publish(engine.Event{Type: engine.EvLog,
			Msg: fmt.Sprintf("队列调度:任务 #%d「%s」开始运行", tk.ID, tk.Name)})
		if err := s.startTaskRun(tk); err != nil {
			if errors.Is(err, errEngineBusy) {
				return
			}
			if errors.Is(err, errFFmpegNotReady) {
				s.hub.publish(engine.Event{Type: engine.EvLog,
					Msg: fmt.Sprintf("任务 #%d「%s」等待 ffmpeg 就绪后自动运行", tk.ID, tk.Name)})
				return
			}
			s.hub.publish(engine.Event{Type: engine.EvLog,
				Msg: fmt.Sprintf("任务 #%d「%s」启动失败(跳过): %v", tk.ID, tk.Name, err)})
			s.taskDB.SetStatus(tk.ID, store.TaskFailed)
			s.hub.publish(engine.Event{Type: engine.EvQueue})
			continue
		}
		s.hub.publish(engine.Event{Type: engine.EvQueue})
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
	run, running := s.runs[id]
	if running {
		run.stopped = true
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
	if run != nil && run.cancel != nil {
		run.cancel()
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
	_, busy := s.runs[id]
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
