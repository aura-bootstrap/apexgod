package devapp

// 传统模式(原 V2 切片链)HTTP 处理器。从 backend_v2 并入单引擎:配置读写与历史、
// 诊断、扫描、字体、运行态与全局停止、事件消费。所有路径经 mode.go 的 unifiedRoutes
// 以 traditionalOnly 挂载(AI 模式 404),数据根锚定 exeDir(config.json/tasks.db/workspace)。
// 与 V3 冲突的处理器名一律加 V2 前缀(handleV2RunState 等);共享底座(writeJSON/writeErr/
// eventHub/server/newServer/main/routes)沿用 dev backend 既有实现,不在此重复定义。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/diag"
	"fengshen-slicer/engine/internal/dev/engine"
	"fengshen-slicer/engine/internal/dev/scan"
	"fengshen-slicer/engine/internal/dev/store"
)

// migrateOutNamePrefix 命名模板迁移:剥除 out_name 里的 {prefix} 占位并落盘。
// {prefix} 是协程调试标记(xx/yy/zz),新产出文件名不再携带;
// 渲染层 RenderOutName 保留 {prefix} 支持,旧任务快照续跑不受影响。
func migrateOutNamePrefix(cfgPath string) {
	cfg, _, err := config.LoadLocalWithReport(cfgPath)
	if err != nil || cfg == nil || !strings.Contains(cfg.OutName, "{prefix}") {
		return
	}
	cfg.OutName = strings.ReplaceAll(cfg.OutName, "{prefix}", "")
	if err := config.SaveLocal(cfgPath, cfg); err == nil {
		fmt.Println("命名模板已迁移:剥除 {prefix} 占位,产出文件名不再带 xx/yy/zz 前缀:", cfg.OutName)
	}
}

// loadConfig 读本地投影:config.json 只存本机可见字段,七域参数在本地参数库。
func (s *server) loadConfig() (*config.Config, error) {
	cfg, rep, err := config.LoadLocalWithReport(s.cfgPath)
	if rep.BackupPath != "" {
		s.logWarn("配置文件无法识别,已备份到 " + rep.BackupPath + ",本次按默认本地配置运行")
	}
	return cfg, err
}

// composedConfig 配置页视图 = 本地投影 + 参数库当前参数(按 MergeCore 本地优先规则合成)。
// 开发版配置页要就地编辑全部参数,故对外仍是完整七域形状,只是落点分成两处。
func (s *server) composedConfig() (*config.Config, error) {
	local, err := s.loadConfig()
	if err != nil {
		local = config.DefaultLocal()
	}
	params, _, err := s.currentParams()
	if err != nil {
		return nil, err
	}
	return config.MergeCore(local, coreFromConfig(params)), nil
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
	cfg, err := s.composedConfig()
	if err != nil {
		// 参数库读失败回退内置默认,与主程序语义一致(不阻断配置页)
		s.logWarn("本地参数库读取失败,配置页按内置默认参数展示: " + err.Error())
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
	// 合并语义:以「本地投影 + 参数库当前参数」的合成配置为底,请求体只覆盖显式提交的字段;
	// 读不到当前配置时回退默认(与 GET 一致)
	cfg, err := s.composedConfig()
	if err != nil {
		cfg = config.Default()
	}
	var submitted map[string]json.RawMessage
	if err := json.Unmarshal(body, &submitted); err != nil || submitted == nil {
		writeErr(w, http.StatusBadRequest, "配置须为 JSON 对象")
		return
	}
	// 可选乐观锁(纯新增):带 base_version 且与参数库当前版本不一致即拒写,
	// 并回传当前合成配置供前端整体接管;不带的旧客户端路径语义逐字不变。
	if raw := r.URL.Query().Get("base_version"); raw != "" {
		base, perr := strconv.ParseInt(raw, 10, 64)
		if perr != nil || base < 0 {
			writeErr(w, http.StatusBadRequest, "base_version 须为非负整数")
			return
		}
		_, version, verr := s.currentParams()
		if verr != nil {
			writeErr(w, http.StatusInternalServerError, "参数库版本读取失败: "+verr.Error())
			return
		}
		if base != version {
			// cfg 此刻仍是未被请求体覆盖的合成视图,即他人已落盘的当前配置。
			writeJSON(w, http.StatusConflict, map[string]any{
				"error": map[string]string{
					"code":    "config_version_conflict",
					"message": "配置已被其他窗口修改，已加载最新版本",
				},
				"current_version": version,
				"config":          cfg,
			})
			return
		}
	}
	complete := true
	for _, domain := range []string{"master", "dedup", "overlay", "encoding", "spec", "concurrency"} {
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
	cfg.ApplySubtitleOverlayFromRequest(body)
	if errs := cfg.ValidateForSave(); len(errs) > 0 {
		msgs := make([]map[string]string, len(errs))
		for i, e := range errs {
			msgs[i] = map[string]string{"field": e.Field, "msg": e.Msg}
		}
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"errors": msgs})
		return
	}
	// 双落点:先写参数库(七域完整 payload,产生新版本),再写本地投影 config.json。
	// 顺序不可颠倒——投影领先参数库会让「使用中」版本与实际出片参数对不上。
	payload, merr := config.MarshalParams(cfg)
	if merr != nil {
		writeErr(w, http.StatusInternalServerError, "参数编码失败: "+merr.Error())
		return
	}
	version, err := s.saveParams(payload)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "参数版本保存失败: "+err.Error())
		return
	}
	if err := config.SaveLocal(s.cfgPath, cfg); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存失败: "+err.Error())
		return
	}
	// version 为纯新增字段:旧客户端只读 status,新客户端据此推进乐观锁基线。
	writeJSON(w, http.StatusOK, map[string]any{"status": "saved", "version": version})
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
// 目录不存在时返回空列表(渲染回落 env.font,再回落系统雅黑)。
func (s *server) handleFonts(w http.ResponseWriter, r *http.Request) {
	fonts := []string{}
	if entries, err := os.ReadDir(assetDirOr(s.fontsDir, s.exeDir, "fonts")); err == nil {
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
						// ev.Stat 出片耗时样本:dev 无 version_stats 表,暂不落库(本地 autoconc 不依赖历史样本)。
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

// handleV2RunState GET /api/run/state — 传统模式运行态快照(V3 版为 handleRunState)。
func (s *server) handleV2RunState(w http.ResponseWriter, r *http.Request) {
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
