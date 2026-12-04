package devapp

// 任务体系:创建/运行(续跑)/查询/删除 + 状态机与计数落库。
// 任务 = 项目信息(目录/剧集/命名) + 参数快照 + 运行状态;
// 引擎单例,同一时刻只运行一个任务,运行即断点续跑。
// 队列:运行请求在引擎忙时入队(status=queued),一轮结束后自动调度下一个;
// 手动停止(暂停)的任务出队为 stopped,不随队列自动运行。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/engine"
	"fengshen-slicer/engine/internal/dev/highlight"
	"fengshen-slicer/engine/internal/dev/paramlock"
	"fengshen-slicer/engine/internal/dev/store"
)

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

func taskWorkerLimit(c config.ConcurrencyCfg) int {
	if c.AutomaticConcurrency.Enabled {
		return 1 // 本地自动并发算法的任务并发恒为 1
	}
	return c.TaskScheduling.WorkerCount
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

type devTaskCreateRequest struct {
	Name              string                  `json:"name"`
	SrcDir            string                  `json:"src_dir"`
	EpisodeRegex      string                  `json:"episode_regex"`
	EpisodeFiles      []string                `json:"episode_files"`
	MasterFile        string                  `json:"master_file"`
	OutDir            string                  `json:"out_dir"`
	OutName           string                  `json:"out_name"`
	Target            int                     `json:"target"`
	RunNow            bool                    `json:"run_now"`
	TaskMode          string                  `json:"task_mode"`
	ModelExecution    string                  `json:"model_execution"`
	ExportDurationSec json.RawMessage         `json:"export_duration_sec"`
	ExportPolicyRef   *domain.ExportPolicyRef `json:"export_policy_ref"`
	Subtitle          *config.SubtitleOverlay `json:"subtitle"`
}

func decodeDevTaskCreate(w http.ResponseWriter, r *http.Request, req *devTaskCreateRequest) bool {
	var captured bytes.Buffer
	err := json.NewDecoder(io.TeeReader(io.LimitReader(r.Body, maxRequestBytes+1), &captured)).Decode(req)
	if captured.Len() > maxRequestBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, "请求体超过 1 MiB")
		return false
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "请求解析失败")
		return false
	}
	// Only explicit new contract fields opt in to strict decoding. Historical
	// requests keep their unknown-field and trailing-data behavior.
	raw := captured.Bytes()
	var fields map[string]json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(raw))
	_ = decoder.Decode(&fields)
	hasCenterContract, hasSubtitle := false, false
	for key := range fields {
		if strings.EqualFold(key, "model_execution") || strings.EqualFold(key, "export_duration_sec") || strings.EqualFold(key, "export_policy_ref") {
			hasCenterContract = true
		}
		if strings.EqualFold(key, "subtitle") {
			hasSubtitle = true
		}
	}
	if !hasCenterContract && !hasSubtitle {
		return true
	}
	if _, err := io.Copy(&captured, io.LimitReader(r.Body, int64(maxRequestBytes-captured.Len()+1))); err != nil || captured.Len() > maxRequestBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, "中心请求体过大或无法读取")
		return false
	}
	if domain.DecodeCenterJSON(captured.Bytes(), req) != nil || !devTaskCreateExactFields(fields) {
		modelCenterError(w, http.StatusBadRequest, "request_invalid", "字幕或中心契约包含重复、空值、未知字段或多余 JSON")
		return false
	}
	if !hasCenterContract {
		return true
	}
	if req.ModelExecution != "center" {
		modelCenterError(w, http.StatusUnprocessableEntity, "request_invalid", "执行和导出字段仅适用于显式中心高光任务")
		return false
	}
	if req.TaskMode != "highlight" {
		// 传统任务只冻结音色绑定;导出时长与策略引用是高光专属契约。
		if len(req.ExportDurationSec) > 0 || req.ExportPolicyRef != nil {
			modelCenterError(w, http.StatusUnprocessableEntity, "request_invalid", "导出字段仅适用于显式中心高光任务")
			return false
		}
		return true
	}
	if len(req.ExportDurationSec) > 0 {
		var seconds int
		if json.Unmarshal(req.ExportDurationSec, &seconds) != nil || seconds < 1 || seconds > 900 {
			modelCenterError(w, http.StatusUnprocessableEntity, "highlight_export_duration_invalid", "导出时长须为 1..900 的整数秒；策略范围尚未校验")
			return false
		}
	}
	if req.ExportPolicyRef == nil || req.ExportPolicyRef.Validate() != nil {
		modelCenterError(w, http.StatusUnprocessableEntity, "request_invalid", "中心高光任务需要有效的导出策略引用")
		return false
	}
	return true
}

// encoding/json accepts case-insensitive struct fields; this contract does not.
func devTaskCreateExactFields(fields map[string]json.RawMessage) bool {
	for key, raw := range fields {
		switch key {
		case "name", "src_dir", "episode_regex", "episode_files", "master_file", "out_dir", "out_name", "target", "run_now", "task_mode", "model_execution", "export_duration_sec", "subtitle":
		case "export_policy_ref":
			var ref map[string]json.RawMessage
			if json.Unmarshal(raw, &ref) != nil {
				return false
			}
			for field := range ref {
				if field != "kind" && field != "version" && field != "sha256" {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

// handleV2TaskCreate POST /api/tasks {name,src_dir,episode_regex,episode_files[],out_dir,out_name,target,run_now}
// 用当前全局配置做参数快照,任务字段覆盖快照对应项(target>0 时覆盖生成目标数)。
func (s *server) handleV2TaskCreate(w http.ResponseWriter, r *http.Request) {
	if !s.taskMode {
		writeErr(w, http.StatusServiceUnavailable, "任务功能不可用(任务库打开失败)")
		return
	}
	var req devTaskCreateRequest
	if !decodeDevTaskCreate(w, r, &req) {
		return
	}
	mode, err := store.ParseTaskMode(req.TaskMode)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	mf := strings.TrimSpace(req.MasterFile)
	if mode == store.TaskModeHighlight {
		// 所有高光输入门禁均在 loadConfig、数据库写入和模型调用之前完成。
		if mf != "" {
			writeErr(w, http.StatusUnprocessableEntity, "高光切片不支持自定义母版")
			return
		}
		if req.Target < 1 || req.Target > 9999 {
			writeErr(w, http.StatusUnprocessableEntity, "期望成片总数须为 1..9999")
			return
		}
		if strings.TrimSpace(req.SrcDir) == "" {
			if len(req.EpisodeFiles) == 0 || strings.TrimSpace(req.EpisodeFiles[0]) == "" {
				writeErr(w, http.StatusUnprocessableEntity, "高光切片需要剧集目录或显式剧集文件")
				return
			}
			req.SrcDir = filepath.Dir(req.EpisodeFiles[0])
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

	var centerExecution *highlight.FrozenCenterExecution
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
	if mode == store.TaskModeHighlight && validationCfg.EpisodeRegex == "" {
		validationCfg.EpisodeRegex = `^(.*)$`
	}
	if errs := validationCfg.Validate(); len(errs) > 0 {
		writeErr(w, http.StatusUnprocessableEntity, fmt.Sprintf("配置校验失败: %v", errs))
		return
	}
	// 传统任务的音色分离/转换一律经中心:显式请求中心执行时先冻结绑定,再落快照。
	// 与用户版同一请求驱动契约;未显式请求的历史任务在引擎侧 fail-closed。
	var centerTimbre *highlight.FrozenCenterTimbre
	if mode != store.TaskModeHighlight && req.ModelExecution == "center" {
		var ok bool
		centerTimbre, ok = s.prepareCenterTimbre(w, r, cfg)
		if !ok {
			return
		}
	}
	// 快照只含本地投影(与用户版同构):七域参数运行时从本地参数库取,绝不落快照。
	// 高光执行策略仅高光任务固化(来自 dataRoot highlightManager,不进参数库);
	// 标准任务不得携带全局 config.json 的 highlight 域,先清空再按需固化。
	// 中心高光任务固化 schema2 冻结契约,不走旧 highlight 块。
	var executionRaw json.RawMessage
	if mode == store.TaskModeHighlight && centerExecution == nil {
		execution, snapshotErr := s.highlightManager().Snapshot(r.Context())
		if snapshotErr != nil {
			writeHighlightConfigError(w, snapshotErr)
			return
		}
		raw, marshalErr := json.Marshal(execution)
		if marshalErr != nil {
			writeErr(w, http.StatusInternalServerError, "高光执行快照序列化失败: "+marshalErr.Error())
			return
		}
		executionRaw = raw
	}
	snapshotCfg := *cfg
	snapshotCfg.Highlight = nil
	snap, snapErr := config.MarshalLocal(&snapshotCfg)
	if snapErr == nil && mode == store.TaskModeHighlight && centerExecution == nil {
		snap, snapErr = config.WithHighlightExecution(snap, executionRaw)
	}
	if snapErr == nil {
		snap, snapErr = config.WithTaskMode(snap, string(mode))
	}
	if snapErr != nil {
		writeErr(w, http.StatusInternalServerError, "任务快照生成失败: "+snapErr.Error())
		return
	}
	if centerExecution != nil {
		// The legacy highlight block carries executable/cache/weight paths. Schema2
		// freezes its media allowlist separately and must not persist that block.
		var object map[string]json.RawMessage
		if snapErr = json.Unmarshal(snap, &object); snapErr == nil {
			delete(object, "highlight")
			delete(object, "env") // Installer URLs and executable locations are not execution identity.
			snap, snapErr = json.Marshal(object)
		}
		if snapErr == nil {
			var encoded []byte
			encoded, snapErr = highlight.MarshalFrozenCenterExecution(*centerExecution)
			if snapErr == nil {
				snap, snapErr = config.WithHighlightCenterExecution(snap, encoded)
			}
		}
		if snapErr != nil {
			modelCenterError(w, http.StatusUnprocessableEntity, "highlight_center_execution_invalid", "中心高光快照无效")
			return
		}
	}
	if centerTimbre != nil {
		var encoded []byte
		encoded, snapErr = highlight.MarshalFrozenCenterTimbre(*centerTimbre)
		if snapErr == nil {
			snap, snapErr = config.WithCenterTimbre(snap, encoded)
		}
		if snapErr != nil {
			modelCenterError(w, http.StatusUnprocessableEntity, "center_timbre_invalid", "中心音色快照无效")
			return
		}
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

// handleV2TaskRun POST /api/tasks/{id}/run — 运行=断点续跑(已完成版本不重做)。
// 引擎忙时不报错,改为入队(status=queued),一轮结束后自动逐个运行。
func (s *server) handleV2TaskRun(w http.ResponseWriter, r *http.Request) {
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

// cfgFromTask 从任务快照还原运行配置。
// 旧全量快照(顶层七域齐全)按旧语义直用,不取参数库;新版快照只含本地投影,
// 七域参数由 startTaskRun 在运行时从本地参数库取回 MergeCore。
func cfgFromTask(tk *store.Task) (*config.Config, error) {
	cfg := config.DefaultLocal()
	if tk.ParamsJSON != "" {
		raw := config.StripRemovedEnvFields([]byte(tk.ParamsJSON))
		if config.LooksLikeLegacyFull(raw) {
			cfg = config.Default()
			if err := config.RequireFullSchema(raw); err != nil {
				return nil, fmt.Errorf("任务 %d 快照损坏: %v", tk.ID, err)
			}
			if err := config.DecodeStrict(raw, cfg); err != nil {
				return nil, fmt.Errorf("任务 %d 快照损坏: %v", tk.ID, err)
			}
		} else if centerRaw, cerr := config.CenterHighlightExecutionFromTask(tk.ParamsJSON); cerr != nil {
			return nil, fmt.Errorf("任务 %d 快照损坏: %v", tk.ID, cerr)
		} else if centerRaw != nil {
			if tk.Mode != store.TaskModeHighlight {
				return nil, fmt.Errorf("任务 %d 中心快照与模式不一致", tk.ID)
			}
			local, err := config.DecodeCenterTaskLocal(raw)
			if err != nil {
				return nil, fmt.Errorf("任务 %d 快照损坏: %v", tk.ID, err)
			}
			cfg = local
		} else {
			if _, terr := config.CenterTimbreFromTask(tk.ParamsJSON); terr != nil {
				return nil, fmt.Errorf("任务 %d 快照损坏: %v", tk.ID, terr)
			}
			var object map[string]json.RawMessage
			if err := json.Unmarshal(raw, &object); err != nil {
				return nil, fmt.Errorf("任务 %d 快照损坏: %v", tk.ID, err)
			}
			delete(object, "center_timbre")
			localRaw, merr := json.Marshal(object)
			if merr != nil {
				return nil, fmt.Errorf("任务 %d 快照损坏: %v", tk.ID, merr)
			}
			local, err := config.DecodeLocal(localRaw)
			if err != nil {
				return nil, fmt.Errorf("任务 %d 快照损坏: %v", tk.ID, err)
			}
			exec, err := config.HighlightExecutionFromTask(tk.ParamsJSON)
			if err != nil {
				return nil, fmt.Errorf("任务 %d 快照损坏: %v", tk.ID, err)
			}
			local.Highlight = exec
			cfg = local
		}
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
	return cfg, nil
}

// errEngineBusy 当前任务并发槽已满(调用方据此入队而非报错)。
var errEngineBusy = errors.New("任务并发槽已满")

// errFFmpegNotReady ffmpeg 未就绪(状态机未 ready;自动调度据此保持排队等待就绪事件)。
var errFFmpegNotReady = errors.New("ffmpeg 未就绪")

func (s *server) startTaskRun(tk *store.Task) error {
	mode, err := store.ParseTaskMode(string(tk.Mode))
	if err != nil {
		return fmt.Errorf("任务 %d 模式无效: %v", tk.ID, err)
	}
	if tk.ParamsJSON != "" {
		snapshotMode, present, err := config.SnapshotTaskMode([]byte(tk.ParamsJSON))
		if err != nil {
			return fmt.Errorf("任务 %d 模式快照损坏: %v", tk.ID, err)
		}
		if present && snapshotMode != string(mode) {
			return fmt.Errorf("任务 %d 模式列与参数快照不一致", tk.ID)
		}
	}
	cfg, err := cfgFromTask(tk)
	if err != nil {
		return err
	}
	validationCfg := *cfg
	if mode == store.TaskModeHighlight && validationCfg.EpisodeRegex == "" {
		validationCfg.EpisodeRegex = `^(.*)$`
	}
	if errs := validationCfg.Validate(); len(errs) > 0 {
		return fmt.Errorf("任务 %d 快照配置校验失败: %v", tk.ID, errs)
	}
	// 中心高光任务走 schema2 冻结契约:启动期严格校验,不进旧链秘密探针。
	centerTask := false
	if mode == store.TaskModeHighlight {
		centerRaw, cerr := config.CenterHighlightExecutionFromTask(tk.ParamsJSON)
		if cerr != nil {
			return fmt.Errorf("任务 %d 高光执行快照损坏: %w", tk.ID, cerr)
		}
		centerTask = centerRaw != nil
		if centerTask {
			if _, derr := highlight.DecodeFrozenCenterExecution(centerRaw); derr != nil {
				return fmt.Errorf("任务 %d 中心执行快照无效: %w", tk.ID, derr)
			}
		} else if err := s.validateHighlightTaskStart(cfg); err != nil {
			return err
		}
	}
	// 传统任务的中心音色契约:启动期严格解码冻结绑定。需要模型却没有绑定的任务
	// 由引擎侧 ProcessWithModels fail-closed,不回落 sidecar、不静默降级 DSP。
	var centerTimbre *highlight.FrozenCenterTimbre
	if mode != store.TaskModeHighlight {
		timbreRaw, terr := config.CenterTimbreFromTask(tk.ParamsJSON)
		if terr != nil {
			return fmt.Errorf("任务 %d 音色执行快照损坏: %w", tk.ID, terr)
		}
		if timbreRaw != nil {
			frozen, derr := highlight.DecodeFrozenCenterTimbre(timbreRaw)
			if derr != nil {
				return fmt.Errorf("任务 %d 中心音色快照无效: %w", tk.ID, derr)
			}
			centerTimbre = &frozen
		}
	}
	// 参数库版本与现行配置比对:创建后配置又有保存则提示。
	// 非 legacy 任务按运行时锁定的参数版本执行;只有旧全量快照保留原快照语义。
	if tk.ParamVersion > 0 {
		if latest, verr := s.taskDB.LatestConfigVersion(); verr == nil && latest > tk.ParamVersion {
			s.hub.publish(engine.Event{Type: engine.EvLog,
				Msg: fmt.Sprintf("任务 #%d 创建于参数库 v%d,当前已保存到 v%d;本次按运行时锁定的参数版本出片,历史全量快照任务除外",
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

	// 本地参数库取参数(与用户版同构,只是参数来源在本地):授权闸 → 取参数 → MergeCore
	// → 校验 → 取并发。旧全量快照自带参数,跳过本段以保持旧任务行为逐字不变。
	var vf engine.Verifier
	var taskInfo json.RawMessage
	legacySnapshot := false
	if tk.ParamsJSON != "" {
		legacySnapshot = config.LooksLikeLegacyFull([]byte(tk.ParamsJSON))
	}
	if !legacySnapshot {
		if err := s.localAuthReady(context.Background()); err != nil {
			return fmt.Errorf("本地授权校验未通过: %v", err)
		}
		// 上报口径与用户版一致:六开关(双色带+四文字层)任一开启即 band=true
		info := map[string]any{
			"band": cfg.Overlay.TopBand.Enabled || cfg.Overlay.BottomBand.Enabled ||
				cfg.Overlay.Title.TopEnabled || cfg.Overlay.ScrollingText.TopEnabled ||
				cfg.Overlay.ScrollingText.BottomEnabled || cfg.Overlay.Title.BottomEnabled,
			"target": tk.Target,
		}
		if appVersion != "" {
			info["ver"] = appVersion
		}
		clientVer := paramlock.ClientVersionFrom(info)
		taskInfo, _ = json.Marshal(info)
		core, version, err := s.paramsForClient(clientVer)
		if err != nil {
			return fmt.Errorf("任务 %d 本地参数下发失败: %v", tk.ID, err)
		}
		// 空核门禁只拦截损坏或手工写入的空参数包;空参数库会回退管理版完整默认。
		if core.SecretEmpty() {
			*core = config.CoreProfile{}
			return fmt.Errorf("任务 %d 本地参数库尚无执行参数(内置空核): 请先在配置页保存完整参数", tk.ID)
		}
		merged := config.MergeCore(cfg, core)
		if errs := merged.Validate(); len(errs) > 0 {
			merged.ZeroizeCore()
			*core = config.CoreProfile{}
			return fmt.Errorf("任务 %d 本地参数校验失败: %v", tk.ID, errs)
		}
		cfg.Concurrency = merged.Concurrency
		vf = &localParamsVerifier{check: s.localAuthReady, core: core, version: version}
		s.logInfo(fmt.Sprintf("本地参数库下发: param_version=%d client=%s", version, clientVer))
		if mode == store.TaskModeHighlight {
			// 高光链就地用合并态运行(秘方域在 cfg 自身上):旧链传 vf=nil,
			// 中心链传本地 verifier 做授权与音色一致性校验;两者结束后都由调用方清零。
			cfg = merged
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	taskWorkers := taskWorkerLimit(cfg.Concurrency)
	s.mu.Lock()
	if !s.canStartTaskLocked(tk.ID, taskWorkers) {
		s.mu.Unlock()
		cancel()
		if prefetched, ok := vf.(*localParamsVerifier); ok {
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
		taskWorkers: taskWorkers,
	}
	s.mu.Unlock()
	if err := s.taskDB.SetStatus(tk.ID, store.TaskRunning); err != nil {
		s.mu.Lock()
		delete(s.runs, tk.ID)
		s.mu.Unlock()
		cancel()
		if prefetched, ok := vf.(*localParamsVerifier); ok {
			prefetched.zeroize(cfg)
		}
		return err
	}

	events := make(chan engine.Event, 256)
	go s.consume(events, tk.ID)
	go func() {
		var runErr error
		if mode == store.TaskModeHighlight {
			run := func(out chan<- engine.Event) error {
				return s.runHighlightTask(ctx, tk, cfg, vf, taskInfo, out)
			}
			if centerTask {
				runErr = runCenterTaskToCompletion(events, run)
			} else {
				runErr = run(events)
			}
			if prefetched, ok := vf.(*localParamsVerifier); ok {
				prefetched.zeroize(cfg)
			}
			// 高光链就地用合并态运行,秘方域在 cfg 自身上,zeroize 只清投影副本
			cfg.ZeroizeCore()
		} else if centerTimbre != nil {
			runErr = runCenterTaskToCompletion(events, func(inner chan<- engine.Event) error {
				return s.runCenterTimbreTask(ctx, tk, cfg, vf, taskInfo, inner, *centerTimbre)
			})
		} else {
			runErr = engine.Run(ctx, cfg, s.runner, tk.WorkDir, fmt.Sprint(tk.ID), vf, taskInfo, events)
		}
		if runErr != nil {
			events <- engine.Event{Type: engine.EvError, Msg: taskRunErrorMessage(mode, runErr)}
		}
	}()
	return nil
}

// startNextQueued 连续填满可用任务槽;调度锁避免多个完成回调重复领取同一排队任务。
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
func (s *server) handleV2TasksList(w http.ResponseWriter, r *http.Request) {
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

func (s *server) handleV2TaskDetail(w http.ResponseWriter, r *http.Request) {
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

// handleV2TaskLatest GET /api/tasks/latest — 最近运行的任务(无则 null)。
func (s *server) handleV2TaskLatest(w http.ResponseWriter, r *http.Request) {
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

func (s *server) handleV2TaskDelete(w http.ResponseWriter, r *http.Request) {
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
