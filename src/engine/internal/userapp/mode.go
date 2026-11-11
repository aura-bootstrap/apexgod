package userapp

// 单程序双模式：传统模式(原 V2 切片链)与 AI模式(原 V3 生成链)共用同一引擎进程、
// 同一端口、同一本地令牌。引擎按「当前工作模式」路由冲突路径(/api/config、/api/tasks
// 等)，两套子系统(V2 tasks.db@exeDir、V3 v3_jobs.db@v3-data)同时在线但数据根分轨，
// 授权 guard 与日志共享于 exeDir(cardkey 一机一密、双轨共列)。模式切换是进程内状态
// 翻转：停掉离模式未完结链、翻转路由分发、按需推进目标模式的 ffmpeg 就绪与 V3 恢复，
// 不重启进程、不重建窗口(需求 1.1/1.2/1.3)。

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"fengshen-slicer/engine/internal/user/store"
)

const (
	modeTraditional = "traditional"
	modeAI          = "ai"
)

// generationModeAvailable is the single compatibility switch for the retired
// V3 generation mode. It stays false in this release; enabling it in a future
// build restores the existing handlers without a storage or protocol change.
var generationModeAvailable = false

const generationDisabledCode = "generation_mode_disabled"

func disabledGeneration(w http.ResponseWriter, _ *http.Request) {
	writeErr(w, http.StatusGone, generationDisabledCode)
}

// initialMode 由 main() 依 -mode 旗标/持久化值设定；newServer 读取作为首启模式。
// 未设定(测试直接 newServer)时默认 AI，与既有 V3 生产构造行为一致。
var initialMode = modeAI

// activeMode 返回当前工作模式。显式设过(生产/切换后)以显式值为准；
// 未显式设过时按子系统在场回退(有 V3 → AI，否则 → 传统)，保持既有单模式测试语义。
func (s *server) activeMode() string {
	s.modeMu.RLock()
	m := s.mode
	s.modeMu.RUnlock()
	if m == modeTraditional || m == modeAI {
		return m
	}
	if s.productionV3() {
		return modeAI
	}
	return modeTraditional
}

// aiActive 运行时判定：冲突路径与 ffmpeg 状态机据此分发到 V3(AI)或 V2(传统)实现。
func (s *server) aiActive() bool { return s.activeMode() == modeAI }

func (s *server) setMode(m string) {
	s.modeMu.Lock()
	s.mode = m
	s.modeMu.Unlock()
}

// byMode 构造按当前模式分发的 handler：AI 走 ai，传统走 v2。
func (s *server) byMode(ai, v2 http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.aiActive() {
			ai(w, r)
			return
		}
		v2(w, r)
	}
}

// traditionalOnly 只在传统模式放行 V2 专属路径；AI 模式返回 404(等价旧 routesV3 不挂载)。
func (s *server) traditionalOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.aiActive() {
			writeErr(w, http.StatusNotFound, "该端点仅传统模式可用")
			return
		}
		h(w, r)
	}
}

// unifiedRoutes 单端口同时注册两套路由：共享端点(ffmpeg/cardkey/license/fonts/
// scan-files/run/events)挂一份；冲突端点按模式分发；V2 专属端点仅传统模式放行；
// V3 专属端点(templates/generation/v3-config/download)恒挂(AI 模式语义)。
func (s *server) unifiedRoutes() http.Handler {
	mux := http.NewServeMux()
	s.registerModelCenterRoutes(mux)
	ai := func(h http.HandlerFunc) http.HandlerFunc {
		if generationModeAvailable {
			return h
		}
		return disabledGeneration
	}

	// —— 共享端点(两模式同一实现) ——
	mux.HandleFunc("GET /api/ffmpeg/status", s.handleFFStatus)
	mux.HandleFunc("POST /api/ffmpeg/download", s.handleFFDownload)
	mux.HandleFunc("POST /api/ffmpeg/recheck", s.handleFFRecheck)
	mux.HandleFunc("GET /api/license", s.handleLicense)
	mux.HandleFunc("GET /api/fonts", s.handleFonts)
	mux.HandleFunc("POST /api/scan/files", s.handleScanFiles)
	mux.HandleFunc("POST /api/run", s.handleRun)
	mux.HandleFunc("GET /api/cardkey/status", s.handleCardkeyStatus)
	mux.HandleFunc("POST /api/cardkey/reconcile", s.handleCardkeyReconcile)
	mux.HandleFunc("POST /api/cardkey/activate", s.handleCardkeyActivate)
	mux.HandleFunc("POST /api/cardkey/deactivate", s.handleCardkeyDeactivate)
	mux.HandleFunc("GET /events", s.hub.handleSSE)

	// —— 冲突端点(按当前模式分发) ——
	v3PutConfigGone := func(w http.ResponseWriter, _ *http.Request) {
		writeErr(w, http.StatusGone, "V3 配置由授权服务下发，不能写入 V2 配置")
	}
	mux.HandleFunc("GET /api/config", s.byMode(ai(s.handleV3Config), s.handleGetConfig))
	mux.HandleFunc("PUT /api/config", s.byMode(v3PutConfigGone, s.handlePutConfig))
	mux.HandleFunc("POST /api/stop", s.byMode(ai(s.handleV3StopAll), s.handleStop))
	mux.HandleFunc("GET /api/run/state", s.byMode(ai(s.handleV3RunState), s.handleRunState))
	mux.HandleFunc("POST /api/tasks", s.byMode(ai(s.handleV3TaskCreate), s.handleTaskCreate))
	mux.HandleFunc("GET /api/tasks", s.byMode(ai(s.handleV3TasksList), s.handleTasksList))
	mux.HandleFunc("GET /api/tasks/latest", s.byMode(ai(s.handleV3TaskLatest), s.handleTaskLatest))
	mux.HandleFunc("GET /api/tasks/{id}", s.byMode(ai(s.handleV3TaskDetail), s.handleTaskDetail))
	mux.HandleFunc("POST /api/tasks/{id}/run", s.byMode(ai(s.handleV3TaskRun), s.handleTaskRun))
	mux.HandleFunc("POST /api/tasks/{id}/stop", s.byMode(ai(s.handleV3TaskStop), s.handleTaskStop))
	mux.HandleFunc("DELETE /api/tasks/{id}", s.byMode(ai(s.handleV3TaskDelete), s.handleTaskDelete))

	// —— V2 专属端点(仅传统模式放行，AI 模式 404) ——
	mux.HandleFunc("GET /api/config/history", s.traditionalOnly(s.handleConfigHistory))
	mux.HandleFunc("GET /api/config/history/{version}", s.traditionalOnly(s.handleConfigHistoryGet))
	mux.HandleFunc("POST /api/scan", s.traditionalOnly(s.handleScan))
	mux.HandleFunc("POST /api/scan/preview", s.traditionalOnly(s.handleScanPreview))
	mux.HandleFunc("POST /api/scan/smart", s.traditionalOnly(s.handleSmartScan))
	mux.HandleFunc("/api/highlight-export-policy", s.traditionalOnly(s.handleHighlightExportPolicy))
	mux.HandleFunc("GET /api/highlight-config", s.traditionalOnly(s.handleGetHighlightConfig))
	mux.HandleFunc("POST /api/highlight-config/cloud", s.traditionalOnly(s.handleResolveHighlightCloudConfig))
	mux.HandleFunc("PUT /api/highlight-config", s.traditionalOnly(s.handlePutHighlightConfig))

	// —— V3 专属端点(AI 模式语义；传统模式调用亦安全落到 V3 子系统) ——
	mux.HandleFunc("GET /api/v3/config", ai(s.handleV3Config))
	mux.HandleFunc("GET /api/templates", ai(s.handleV3Templates))
	mux.HandleFunc("GET /api/templates/{id}", ai(s.handleV3TemplateDetail))
	mux.HandleFunc("GET /api/generation/status", ai(s.handleGenerationStatus))
	mux.HandleFunc("POST /api/tasks/{id}/download", ai(s.handleV3TaskDownload))

	// —— 工作模式控制(单程序双模式切换入口) ——
	mux.HandleFunc("GET /api/mode", s.handleGetMode)
	mux.HandleFunc("POST /api/mode", s.handleSetMode)
	// 依赖检查:两模式都可达(不包 traditionalOnly),经当前唯一引擎进程内并发探测(需求 3.5)。
	mux.HandleFunc("POST /api/deps/check", s.handleDepsCheck)

	return mux
}

func (s *server) handleGetMode(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"mode": s.activeMode()})
}

// handleSetMode POST /api/mode {mode:"traditional"|"ai"} —— 进程内切换工作模式。
// 既有切换门禁(运行中任务/队列)由客户端在切换前把关(需求 4.1)；引擎侧负责停掉
// 离模式未完结链、翻转路由、按需推进目标模式就绪，不重启进程。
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
	if target == modeAI && !generationModeAvailable {
		disabledGeneration(w, r)
		return
	}
	s.switchMode(target)
	writeJSON(w, http.StatusOK, map[string]string{"mode": s.activeMode()})
}

// switchMode 翻转当前模式：停离模式链 → 设模式 → 推进目标模式就绪。幂等。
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

// stopV2Chains 停止传统模式未完结链(取消运行任务 + 清空队列)，与 handleStop 同语义。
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

// stopV3Chains 停止 AI模式未完结链(取消活动 V3 任务)，与 handleV3StopAll 同语义。
func (s *server) stopV3Chains() {
	if !s.requireV3Store() || s.v3Err != nil {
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

// ensureModeReady 推进目标模式的 ffmpeg 就绪与(首次)AI 恢复；ffmpeg 就绪为两模式共享，
// 已就绪则不重复下载。
func (s *server) ensureModeReady(target string) {
	s.ffMu.Lock()
	ready := s.ffPhase == ffReady
	s.ffMu.Unlock()
	if target == modeAI {
		if !ready {
			go s.ffPipelineV3(0)
		}
		s.v3RecoverOnce.Do(func() { go s.startV3Recovery() })
		return
	}
	if !ready {
		go s.ffPipeline(0)
	}
}
