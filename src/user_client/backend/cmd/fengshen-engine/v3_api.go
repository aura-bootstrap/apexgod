package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/internal/cardkey"
	"fengshen-slicer/internal/ffmpeg"
	"fengshen-slicer/internal/generationapi"
	"fengshen-slicer/internal/v3engine"
	"fengshen-slicer/internal/v3store"
)

const (
	v3DataRootEnv         = "FENGSHEN_V3_DATA_ROOT"
	v3DatabaseFileEnv     = "FENGSHEN_V3_DB_FILENAME"
	generationURLEnv      = "FENGSHEN_GENERATION_URL"
	generationInsecureEnv = "FENGSHEN_GENERATION_ALLOW_INSECURE"
)

type localVideoConverter struct{ runner *ffmpeg.Runner }

func (c *localVideoConverter) Convert(ctx context.Context, sourcePath, partPath, outputResolution string) error {
	heights := map[string]int{"720P": 720, "1080P": 1080, "2K": 1440, "4K": 2160}
	height, ok := heights[outputResolution]
	if !ok || c.runner == nil {
		return errors.New("local output resolution is unsupported")
	}
	_, _, source := c.runner.Snapshot()
	if source == "" {
		return errors.New("ffmpeg is not ready")
	}
	scale := fmt.Sprintf(`scale=if(gt(iw\,ih)\,-2\,%d):if(gt(iw\,ih)\,%d\,-2)`, height, height)
	return c.runner.Run(ctx, []string{
		"-y", "-i", sourcePath, "-map", "0:v:0", "-map", "0:a:0?", "-vf", scale,
		"-c:v", "libx264", "-preset", "medium", "-crf", "18", "-pix_fmt", "yuv420p",
		"-c:a", "copy", "-movflags", "+faststart", "-f", "mp4", partPath,
	}, partPath+".ffmpeg.log")
}

func resolveV3DataRoot(exeDir string) string {
	if root := strings.TrimSpace(os.Getenv(v3DataRootEnv)); root != "" {
		return root
	}
	return filepath.Join(exeDir, "v3-data")
}

func (s *server) initProductionV3() {
	root := s.v3DataRoot
	if root == "" {
		root = resolveV3DataRoot(s.exeDir)
		s.v3DataRoot = root
	}
	store, err := v3store.Open(v3store.Options{Root: root, Filename: strings.TrimSpace(os.Getenv(v3DatabaseFileEnv))})
	if err != nil {
		s.v3Err = fmt.Errorf("V3 独立任务库打开失败: %w", err)
		return
	}
	s.v3Store = store
	s.v3Config = cardkey.OpenV3ConfigCache(s.guard, filepath.Join(root, "config.json"))
	s.v3Templates = cardkey.OpenV3TemplateCache(s.guard, filepath.Join(root, "templates.json"))
	var api *generationapi.Client
	endpoint := strings.TrimSpace(os.Getenv(generationURLEnv))
	api, err = generationapi.NewClient(endpoint)
	if err == nil {
		parsed, parseErr := url.Parse(endpoint)
		if parseErr == nil && os.Getenv(generationInsecureEnv) == "1" &&
			(parsed.Hostname() == "127.0.0.1" || parsed.Hostname() == "localhost" || parsed.Hostname() == "::1") {
			api.AllowInsecure = true
		}
	}
	s.v3 = &v3engine.Engine{
		Store: store, API: api, Guard: s.v3Config, Templates: s.v3Templates,
		Converter: &localVideoConverter{runner: s.runner}, ClientVersion: appVersion, PollInterval: time.Second,
	}
	s.v3.OnEvent = func(event v3engine.Event) { s.hub.publishV3(event) }
	if err != nil {
		s.v3Err = err
	}
}

func (s *server) productionV3() bool { return s.v3 != nil || s.v3Store != nil || s.v3Err != nil }

func (s *server) handleGenerationStatus(w http.ResponseWriter, r *http.Request) {
	connected := false
	available := false
	if s.v3 != nil && s.v3.API != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		health, err := s.v3.API.Health(ctx)
		cancel()
		if err == nil {
			connected = true
			available = health.FaceDetection.Ready && health.FaceDetection.Engine == "opencv_haar"
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{
		"connected": connected, "face_detection_available": available,
	})
}

func (s *server) requireV3Store() bool { return s.v3Store != nil && s.v3 != nil }

func (s *server) v3Unavailable(w http.ResponseWriter) bool {
	if s.requireV3Store() && s.v3Err == nil {
		return false
	}
	message := "V3 引擎未配置或不可用"
	if s.v3Err != nil {
		message += ": " + s.v3Err.Error()
	}
	writeErr(w, http.StatusServiceUnavailable, message)
	return true
}

func (s *server) routesV3() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/config", s.handleV3Config)
	mux.HandleFunc("GET /api/v3/config", s.handleV3Config)
	mux.HandleFunc("GET /api/templates", s.handleV3Templates)
	mux.HandleFunc("GET /api/templates/{id}", s.handleV3TemplateDetail)
	mux.HandleFunc("PUT /api/config", func(w http.ResponseWriter, _ *http.Request) {
		writeErr(w, http.StatusGone, "V3 配置由授权服务下发，不能写入 V2 配置")
	})
	mux.HandleFunc("POST /api/scan/files", s.handleScanFiles)
	mux.HandleFunc("POST /api/run", s.handleRun)
	mux.HandleFunc("POST /api/stop", s.handleV3StopAll)
	mux.HandleFunc("GET /api/run/state", s.handleV3RunState)
	mux.HandleFunc("GET /api/generation/status", s.handleGenerationStatus)
	mux.HandleFunc("POST /api/tasks", s.handleV3TaskCreate)
	mux.HandleFunc("GET /api/tasks", s.handleV3TasksList)
	mux.HandleFunc("GET /api/tasks/latest", s.handleV3TaskLatest)
	mux.HandleFunc("GET /api/tasks/{id}", s.handleV3TaskDetail)
	mux.HandleFunc("POST /api/tasks/{id}/run", s.handleV3TaskRun)
	mux.HandleFunc("POST /api/tasks/{id}/stop", s.handleV3TaskStop)
	mux.HandleFunc("POST /api/tasks/{id}/download", s.handleV3TaskDownload)
	mux.HandleFunc("DELETE /api/tasks/{id}", s.handleV3TaskDelete)
	mux.HandleFunc("GET /api/ffmpeg/status", s.handleFFStatus)
	mux.HandleFunc("POST /api/ffmpeg/download", s.handleFFDownload)
	mux.HandleFunc("POST /api/ffmpeg/recheck", s.handleFFRecheck)
	mux.HandleFunc("GET /api/cardkey/status", s.handleCardkeyStatus)
	mux.HandleFunc("POST /api/cardkey/reconcile", s.handleCardkeyReconcile)
	mux.HandleFunc("POST /api/cardkey/activate", s.handleCardkeyActivate)
	mux.HandleFunc("POST /api/cardkey/deactivate", s.handleCardkeyDeactivate)
	mux.HandleFunc("GET /events", s.hub.handleSSE)
	return mux
}

func (s *server) handleV3Config(w http.ResponseWriter, r *http.Request) {
	if s.guard == nil || s.v3Config == nil {
		writeErr(w, http.StatusServiceUnavailable, "V3 授权未配置")
		return
	}
	refresh := true
	if raw := r.URL.Query().Get("refresh"); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "refresh 须为 true 或 false")
			return
		}
		refresh = parsed
	}
	config, ref, err := s.v3Config.Get(r.Context(), appVersion, refresh)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": cardkey.Hint(err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"config": config, "config_ref": ref})
}

func (s *server) handleV3Templates(w http.ResponseWriter, r *http.Request) {
	if s.guard == nil || s.v3Config == nil || s.v3Templates == nil {
		writeErr(w, http.StatusServiceUnavailable, "V3 授权未配置")
		return
	}
	config, ref, err := s.v3Config.Get(r.Context(), appVersion, false)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": cardkey.Hint(err)})
		return
	}
	templates, err := s.v3Templates.Summaries(r.Context(), appVersion, config, ref)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": cardkey.Hint(err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": templates, "config_ref": ref})
}

func (s *server) handleV3TemplateDetail(w http.ResponseWriter, r *http.Request) {
	if s.guard == nil || s.v3Config == nil || s.v3Templates == nil {
		writeErr(w, http.StatusServiceUnavailable, "V3 授权未配置")
		return
	}
	_, ref, err := s.v3Config.Get(r.Context(), appVersion, false)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": cardkey.Hint(err)})
		return
	}
	template, err := s.v3Templates.Detail(r.Context(), appVersion, r.PathValue("id"), ref)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": cardkey.Hint(err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"template": template})
}

func decodeV3Create(r *http.Request) (*v3engine.PortraitVideoDraft, error) {
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	var request v3engine.PortraitVideoDraft
	if err := decoder.Decode(&request); err != nil {
		return nil, errors.New("V3 创建请求必须符合截图模板草稿合同")
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("V3 创建请求只能包含一个 JSON 对象")
	}
	if strings.TrimSpace(request.LocalImagePath) == "" || strings.TrimSpace(request.ImageSHA256) == "" ||
		strings.TrimSpace(request.TemplateID) == "" || request.TemplateVersion <= 0 {
		return nil, errors.New("V3 草稿必须包含本地图片、图片 SHA-256 和模板 ID/版本")
	}
	if strings.TrimSpace(request.OutputDir) == "" {
		return nil, errors.New("output_dir 不能为空")
	}
	return &request, nil
}

func (s *server) handleV3TaskCreate(w http.ResponseWriter, r *http.Request) {
	if s.v3Unavailable(w) {
		return
	}
	request, err := decodeV3Create(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	runNow := request.RunNow == nil || *request.RunNow
	job, err := s.v3.Create(r.Context(), *request)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, cardkey.Hint(err))
		return
	}
	if runNow {
		if err := s.startV3Job(job.ID); err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"task": job})
}

func (s *server) startV3Job(localID string) error {
	if !s.requireV3Store() {
		return errors.New("V3 任务库不可用")
	}
	if s.v3Err != nil {
		return s.v3Err
	}
	job, err := s.v3Store.Get(context.Background(), localID)
	if err != nil {
		return err
	}
	if !job.RunRequested {
		return errors.New("V3 任务尚未请求运行")
	}
	s.mu.Lock()
	if s.v3Runs == nil {
		s.v3Runs = make(map[string]context.CancelFunc)
	}
	if _, exists := s.v3Runs[localID]; exists {
		s.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.v3Runs[localID] = cancel
	s.mu.Unlock()
	go s.runV3Job(ctx, localID)
	return nil
}

func (s *server) finishV3Job(localID string) {
	s.mu.Lock()
	delete(s.v3Runs, localID)
	s.mu.Unlock()
	job, err := s.v3Store.Get(context.Background(), localID)
	if err == nil && job.RunRequested && job.DownloadRequested && job.RemoteStatus == contracts.JobSucceeded && job.Status.Active() {
		_ = s.startV3Job(localID)
	}
}

func (s *server) runV3Job(ctx context.Context, localID string) {
	defer s.finishV3Job(localID)
	backoff := time.Second
	for {
		err := s.v3.Run(ctx, localID)
		if ctx.Err() != nil {
			return
		}
		job, getErr := s.v3Store.Get(context.Background(), localID)
		if getErr != nil || !job.Status.Active() && !job.CreateUnknown {
			return
		}
		if err == nil {
			return
		}
		// Active/unknown-create jobs retain their persisted identity. Only the
		// same idempotency record is retried; server needs_review stops above.
		s.hub.publishV3(v3engine.Event{Type: "job", JobID: localID, Job: job})
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if backoff < 30*time.Second {
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
		}
	}
}

func (s *server) startV3Recovery() {
	if !s.requireV3Store() || s.v3Err != nil {
		return
	}
	jobs, err := s.v3Store.RecoveryJobs(context.Background())
	if err != nil {
		s.logWarn("V3 恢复任务读取失败")
		return
	}
	for _, job := range jobs {
		_ = s.startV3Job(job.ID)
	}
}

func parseSequence(value string) int64 {
	sequence, _ := strconv.ParseInt(value, 10, 64)
	return sequence
}

func (s *server) handleV3TasksList(w http.ResponseWriter, r *http.Request) {
	if s.v3Store == nil {
		writeErr(w, http.StatusServiceUnavailable, "V3 任务库不可用")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	page, err := s.v3Store.List(r.Context(), limit, parseSequence(r.URL.Query().Get("before_id")), parseSequence(r.URL.Query().Get("after_id")))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "V3 任务列表读取失败")
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *server) handleV3TaskDetail(w http.ResponseWriter, r *http.Request) {
	if s.v3Store == nil {
		writeErr(w, http.StatusServiceUnavailable, "V3 任务库不可用")
		return
	}
	job, err := s.v3Store.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "V3 任务不存在")
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *server) handleV3TaskLatest(w http.ResponseWriter, r *http.Request) {
	if s.v3Store == nil {
		writeErr(w, http.StatusServiceUnavailable, "V3 任务库不可用")
		return
	}
	job, err := s.v3Store.Latest(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "V3 任务读取失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": job})
}

func (s *server) handleV3TaskRun(w http.ResponseWriter, r *http.Request) {
	if s.v3Unavailable(w) {
		return
	}
	job, err := s.v3Store.RequestRun(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusConflict, "V3 任务不存在或当前不能运行")
		return
	}
	if err := s.startV3Job(job.ID); err != nil {
		writeErr(w, http.StatusConflict, "V3 任务无法启动")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"task_id": job.ID, "status": job.Status})
}

func (s *server) handleV3TaskStop(w http.ResponseWriter, r *http.Request) {
	if s.v3Unavailable(w) {
		return
	}
	job, err := s.v3.Cancel(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusConflict, "V3 任务当前不能安全取消")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": job})
}

func (s *server) handleV3TaskDownload(w http.ResponseWriter, r *http.Request) {
	if s.v3Unavailable(w) {
		return
	}
	job, err := s.v3Store.RequestDownload(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusConflict, "V3 产物尚未就绪或已全部交付")
		return
	}
	if err := s.startV3Job(job.ID); err != nil {
		writeErr(w, http.StatusConflict, "V3 产物恢复失败")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"task": job})
}

func (s *server) handleV3TaskDelete(w http.ResponseWriter, r *http.Request) {
	if s.v3Store == nil {
		writeErr(w, http.StatusServiceUnavailable, "V3 任务库不可用")
		return
	}
	id := r.PathValue("id")
	s.mu.Lock()
	_, running := s.v3Runs[id]
	s.mu.Unlock()
	if running {
		writeErr(w, http.StatusConflict, "V3 任务正在运行")
		return
	}
	if err := s.v3Store.Delete(r.Context(), id); err != nil {
		writeErr(w, http.StatusConflict, "活动或待核查 V3 任务不能删除")
		return
	}
	if s.v3 != nil {
		_ = os.RemoveAll(filepath.Join(s.v3Store.WorkRoot(), "jobs", id))
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *server) handleV3StopAll(w http.ResponseWriter, r *http.Request) {
	if s.v3Unavailable(w) {
		return
	}
	jobs, err := s.v3Store.RecoveryJobs(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "V3 活动任务读取失败")
		return
	}
	for _, job := range jobs {
		_, _ = s.v3.Cancel(r.Context(), job.ID)
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "stopping"})
}

func (s *server) handleV3RunState(w http.ResponseWriter, r *http.Request) {
	if s.v3Store == nil {
		writeErr(w, http.StatusServiceUnavailable, "V3 任务库不可用")
		return
	}
	s.mu.Lock()
	active := make([]string, 0, len(s.v3Runs))
	for id := range s.v3Runs {
		active = append(active, id)
	}
	running := len(s.v3Runs) > 0
	s.mu.Unlock()
	jobs, _ := s.v3Store.RecoveryJobs(r.Context())
	queued := 0
	for _, job := range jobs {
		if job.Status == "queued" {
			queued++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"running": running, "active_task_ids": active, "queued": queued,
		"done": 0, "total": 0, "stage": "generation", "task_id": "",
	})
}
