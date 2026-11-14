package devapp

// 单程序双模式:传统模式(原 V2 切片链)与 AI模式(原 V3 生成链)共用同一引擎进程、
// 同一端口、同一本地令牌。引擎按「当前工作模式」路由冲突路径(/api/tasks、/api/run/state
// 等),两套子系统同时在线但数据根分轨(V2 根=exeDir:config.json/tasks.db/workspace;
// AI 根=dataRoot=exeDir/v3:模板/授权/v3_jobs.db)。模式切换是进程内状态翻转:停掉离模式
// 未完结链、翻转路由分发、按需推进目标模式就绪(AI=V3 工具自检+恢复;传统=V2 ffmpeg
// 流水线),不重启进程、不重建窗口(需求 1.1/1.2/1.3)。

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"fengshen-slicer/engine/internal/dev/engine"
	"fengshen-slicer/engine/internal/dev/store"
)

const (
	modeTraditional = "traditional"
	modeAI          = "ai"
)

// initialMode 由 main() 依 -mode 旗标设定;newServer 读取作为首启模式(缺省切片)。
// 未设定(测试直接构造 &server{})时按子系统在场回退(见 activeMode)。
var initialMode = modeTraditional

// activeMode 返回当前工作模式。显式设过(生产/切换后)以显式值为准;
// 未显式设过时按 V3 子系统在场回退(V3 恒在线 → AI),保持既有单模式测试语义。
func (s *server) activeMode() string {
	s.modeMu.RLock()
	m := s.mode
	s.modeMu.RUnlock()
	if m == modeTraditional || m == modeAI {
		return m
	}
	if s.v3 != nil {
		return modeAI
	}
	return modeTraditional
}

// aiActive 运行时判定:冲突路径据此分发到 V3(AI)或 V2(传统)实现。
func (s *server) aiActive() bool { return s.activeMode() == modeAI }

func (s *server) setMode(m string) {
	s.modeMu.Lock()
	s.mode = m
	s.modeMu.Unlock()
}

// byMode 构造按当前模式分发的 handler:AI 走 ai,传统走 v2。
func (s *server) byMode(ai, v2 http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.aiActive() {
			ai(w, r)
			return
		}
		v2(w, r)
	}
}

// traditionalOnly 只在传统模式放行 V2 专属路径;AI 模式返回 404(等价旧 V3 sidecar 不挂载)。
func (s *server) traditionalOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.aiActive() {
			writeErr(w, http.StatusNotFound, "该端点仅传统模式可用")
			return
		}
		h(w, r)
	}
}

// unifiedRoutes 单端口同时注册两套路由:
//   - 冲突端点(两模式都定义)按当前模式分发(byMode);
//   - V2 专属端点仅传统模式放行(traditionalOnly),AI 模式 404,保持旧 V3 sidecar 表面;
//   - V3 专属端点(tools/generation/templates/next-name/cancel/download/artifacts)恒挂;
//   - /events 单流承载两模式事件(见 eventHub.handleSSE);/api/mode 为切换入口。
func (s *server) unifiedRoutes() http.Handler {
	mux := http.NewServeMux()
	s.registerModelCenterRoutes(mux)

	// —— 共享:事件流(双通道) ——
	mux.HandleFunc("GET /events", s.hub.handleSSE)

	// —— 冲突端点(按当前模式分发:AI→V3,传统→V2) ——
	mux.HandleFunc("GET /api/run/state", s.byMode(s.handleRunState, s.handleV2RunState))
	mux.HandleFunc("POST /api/tasks", s.byMode(s.handleTaskCreate, s.handleV2TaskCreate))
	mux.HandleFunc("GET /api/tasks", s.byMode(s.handleTasksList, s.handleV2TasksList))
	mux.HandleFunc("GET /api/tasks/latest", s.byMode(s.handleTaskLatest, s.handleV2TaskLatest))
	mux.HandleFunc("GET /api/tasks/{id}", s.byMode(s.handleTaskDetail, s.handleV2TaskDetail))
	mux.HandleFunc("POST /api/tasks/{id}/run", s.byMode(s.handleTaskRun, s.handleV2TaskRun))
	mux.HandleFunc("POST /api/tasks/{id}/stop", s.byMode(s.handleTaskCancel, s.handleTaskStop))
	mux.HandleFunc("DELETE /api/tasks/{id}", s.byMode(s.handleTaskDelete, s.handleV2TaskDelete))

	// —— V3 专属端点(AI 模式语义;恒挂) ——
	mux.HandleFunc("GET /api/tools", s.handleTools)
	mux.HandleFunc("GET /api/generation/status", s.handleGenerationStatus)
	// 开发版本地模型/Provider 配置就地读写(全本地,不经服务端下发;api_key 掩码,见 generation_config_api.go)
	mux.HandleFunc("GET /api/generation-config", s.handleGetGenerationConfig)
	mux.HandleFunc("PUT /api/generation-config", s.handlePutGenerationConfig)
	// 独立高光评分配置：不改变 generation-config 的明文磁盘兼容合约。
	mux.HandleFunc("GET /api/highlight-config", s.handleGetHighlightConfig)
	mux.HandleFunc("PUT /api/highlight-config", s.handlePutHighlightConfig)
	mux.HandleFunc("GET /api/templates", s.handleTemplateList)
	mux.HandleFunc("POST /api/templates", s.handleTemplateCreate)
	mux.HandleFunc("POST /api/templates/import", s.handleTemplateImport)
	mux.HandleFunc("POST /api/templates/paste", s.handleTemplatePaste)
	mux.HandleFunc("GET /api/templates/{id}/history", s.handleTemplateHistory)
	mux.HandleFunc("GET /api/templates/{id}/diff", s.handleTemplateDiff)
	mux.HandleFunc("POST /api/templates/{id}/duplicate", s.handleTemplateDuplicate)
	mux.HandleFunc("PUT /api/templates/{id}/generation", s.handleTemplateGeneration)
	mux.HandleFunc("GET /api/templates/{id}/versions/{version}/export", s.handleTemplateExport)
	mux.HandleFunc("POST /api/templates/{id}/versions/{version}/duplicate", s.handleTemplateDuplicateVersion)
	mux.HandleFunc("POST /api/templates/{id}/versions/{version}/rollback", s.handleTemplateRollback)
	mux.HandleFunc("GET /api/templates/{id}/{version}", s.handleTemplateDetail)
	mux.HandleFunc("PUT /api/templates/{id}", s.handleTemplateUpdate)
	mux.HandleFunc("DELETE /api/templates/{id}", s.handleTemplateDelete)
	mux.HandleFunc("GET /api/tasks/next-name", s.handleTaskNextName)
	mux.HandleFunc("POST /api/tasks/{id}/cancel", s.handleTaskCancel)
	mux.HandleFunc("POST /api/tasks/{id}/download", s.handleTaskDownload)
	mux.HandleFunc("GET /api/tasks/{id}/artifacts", s.handleTaskArtifacts)

	// —— V2 专属端点(仅传统模式放行,AI 模式 404) ——
	mux.HandleFunc("GET /api/config", s.traditionalOnly(s.handleGetConfig))
	mux.HandleFunc("PUT /api/config", s.traditionalOnly(s.handlePutConfig))
	mux.HandleFunc("GET /api/config/history", s.traditionalOnly(s.handleConfigHistory))
	mux.HandleFunc("GET /api/config/history/{version}", s.traditionalOnly(s.handleConfigHistoryGet))
	// 锁定线(只读快照):形状对齐管理版 /admin/params/locks,落点在本机参数库
	mux.HandleFunc("GET /api/config/locks", s.traditionalOnly(s.handleConfigLocks))
	mux.HandleFunc("POST /api/config/locks", s.traditionalOnly(s.handleConfigLockCreate))
	mux.HandleFunc("GET /api/config/locks/{id}", s.traditionalOnly(s.handleConfigLockGet))
	mux.HandleFunc("POST /api/config/locks/{id}/delete", s.traditionalOnly(s.handleConfigLockDelete))
	// 中心高光导出策略预览:本地签发(config.json highlight.export),镜像用户版同名端点。
	mux.HandleFunc("/api/highlight-export-policy", s.traditionalOnly(s.handleHighlightExportPolicy))
	mux.HandleFunc("POST /api/diag", s.traditionalOnly(s.handleDiag))
	mux.HandleFunc("POST /api/scan", s.traditionalOnly(s.handleScan))
	mux.HandleFunc("POST /api/scan/preview", s.traditionalOnly(s.handleScanPreview))
	mux.HandleFunc("POST /api/scan/files", s.traditionalOnly(s.handleScanFiles))
	mux.HandleFunc("POST /api/scan/smart", s.traditionalOnly(s.handleSmartScan))
	mux.HandleFunc("POST /api/run", s.traditionalOnly(s.handleRun))
	mux.HandleFunc("POST /api/stop", s.traditionalOnly(s.handleStop))
	// ffmpeg 就绪状态两模式共用:AI 模式同样需要状态快照与重检(执行前门禁)。
	mux.HandleFunc("GET /api/ffmpeg/status", s.handleFFStatus)
	mux.HandleFunc("GET /api/fonts", s.traditionalOnly(s.handleFonts))
	mux.HandleFunc("POST /api/ffmpeg/recheck", s.handleFFRecheck)

	// —— 工作模式控制(单程序双模式切换入口) ——
	mux.HandleFunc("GET /api/mode", s.handleGetMode)
	mux.HandleFunc("POST /api/mode", s.handleSetMode)

	// —— Phase 3 依赖检查(两模式都可达,故不包 traditionalOnly;SSE 逐项增量回传) ——
	mux.HandleFunc("POST /api/deps/check", s.handleDepsCheck)

	return mux
}

func (s *server) handleGetMode(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"mode": s.activeMode()})
}

// handleSetMode POST /api/mode {mode:"traditional"|"ai"} —— 进程内切换工作模式。
// 既有切换门禁(运行中任务/队列)由客户端在切换前把关(需求 4.1);引擎侧负责停掉
// 离模式未完结链、翻转路由、按需推进目标模式就绪,不重启进程。
func (s *server) handleSetMode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求解析失败")
		return
	}
	target := strings.TrimSpace(strings.ToLower(req.Mode))
	if target != modeTraditional && target != modeAI {
		writeErr(w, http.StatusBadRequest, "mode 须为 traditional 或 ai")
		return
	}
	s.switchMode(target)
	writeJSON(w, http.StatusOK, map[string]string{"mode": s.activeMode()})
}

// switchMode 翻转当前模式:停离模式链 → 设模式 → 推进目标模式就绪。幂等。
func (s *server) switchMode(target string) {
	if target == s.activeMode() {
		return
	}
	if target == modeTraditional {
		s.stopV3Chains()
	} else {
		s.stopV2Chains()
	}
	s.setMode(target)
	s.ensureModeReady(target)
	s.logInfo("工作模式已切换为: " + modeLabel(target))
}

func modeLabel(m string) string {
	if m == modeAI {
		return "AI模式"
	}
	return "传统模式"
}

func (s *server) logInfo(msg string) {
	s.hub.publish(engine.Event{Type: engine.EvLog, Msg: msg})
}

func (s *server) logWarn(msg string) {
	s.hub.publish(engine.Event{Type: engine.EvLog, Level: engine.LevelWarn, Msg: msg})
}

// stopV2Chains 停止传统模式未完结链(取消运行任务 + 清空队列),与 handleStop 同语义。
func (s *server) stopV2Chains() {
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
	if s.taskMode {
		if queued, err := s.taskDB.ListQueued(); err == nil {
			for _, tk := range queued {
				s.taskDB.SetStatus(tk.ID, store.TaskStopped)
			}
		}
	}
}

// stopV3Chains 停止 AI模式未完结链(取消活动/可恢复 V3 任务)。
func (s *server) stopV3Chains() {
	if err := s.requireV3Store(); err != nil || s.v3Err != nil {
		return
	}
	ctx := context.Background()
	if jobs, err := s.v3Store.RecoveryJobs(ctx); err == nil {
		for _, job := range jobs {
			_, _ = s.v3.Cancel(ctx, job.ID)
		}
	}
	s.mu.Lock()
	for id, cancel := range s.v3Runs {
		if cancel != nil {
			cancel()
		}
		delete(s.v3Runs, id)
	}
	s.mu.Unlock()
}

// ensureModeReady 推进目标模式就绪:AI=V3 工具自检 + 首次恢复;传统=V2 ffmpeg 流水线。
// 两模式共享同一 runner,已就绪则不重复推进(切换不重启进程)。
func (s *server) ensureModeReady(target string) {
	if target == modeAI {
		go s.startToolChecks()
		s.v3RecoverOnce.Do(func() { go s.startV3Recovery() })
		return
	}
	s.ffMu.Lock()
	ready := s.ffPhase == ffReady
	s.ffMu.Unlock()
	if !ready {
		go s.ffPipeline()
	}
}
