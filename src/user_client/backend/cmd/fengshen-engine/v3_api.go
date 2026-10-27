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
	generationrenderer "fengshen-slicer/generation_server/renderer"
	"fengshen-slicer/generation_server/sliceplan"
	"fengshen-slicer/internal/cardkey"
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

type localV3Renderer struct {
	server       *server
	readyTimeout time.Duration
	pollInterval time.Duration
}

func (r localV3Renderer) Render(ctx context.Context, plan *sliceplan.Plan, inputs map[string]string, output string, limits sliceplan.Limits) error {
	timeout := r.readyTimeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	poll := r.pollInterval
	if poll <= 0 {
		poll = 100 * time.Millisecond
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		r.server.ffMu.Lock()
		phase := r.server.ffPhase
		r.server.ffMu.Unlock()
		if phase == ffReady {
			ffmpegPath, ffprobePath, _ := r.server.runner.Snapshot()
			if ffmpegPath != "" && ffprobePath != "" {
				shared := generationrenderer.Renderer{FFmpegPath: ffmpegPath, FFprobePath: ffprobePath}
				err := shared.Render(ctx, plan, inputs, output, limits)
				if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
					return &v3engine.TemporaryRendererError{Err: err}
				}
				return err
			}
		}
		if phase == ffFailed {
			return &v3engine.TemporaryRendererError{}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return &v3engine.TemporaryRendererError{}
		case <-ticker.C:
		}
	}
}

func (s *server) initProductionV3() {
	root := strings.TrimSpace(os.Getenv(v3DataRootEnv))
	if root == "" {
		root = filepath.Join(s.exeDir, "v3-data")
	}
	s.v3DataRoot = root
	store, err := v3store.Open(v3store.Options{Root: root, Filename: strings.TrimSpace(os.Getenv(v3DatabaseFileEnv))})
	if err != nil {
		s.v3Err = fmt.Errorf("V3 独立任务库打开失败: %w", err)
		return
	}
	s.v3Store = store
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
		Store: store, API: api, Guard: s.guard, ClientVersion: appVersion,
		Renderer: localV3Renderer{server: s}, PollInterval: time.Second,
	}
	s.v3.OnEvent = func(event v3engine.Event) { s.hub.publishV3(event) }
	if err != nil {
		s.v3Err = err
	}
}

func (s *server) productionV3() bool { return s.v3 != nil || s.v3Store != nil || s.v3Err != nil }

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
	mux.HandleFunc("PUT /api/config", func(w http.ResponseWriter, _ *http.Request) {
		writeErr(w, http.StatusGone, "V3 配置由授权服务下发，不能写入 V2 配置")
	})
	mux.HandleFunc("POST /api/scan/files", s.handleScanFiles)
	mux.HandleFunc("POST /api/run", s.handleRun)
	mux.HandleFunc("POST /api/stop", s.handleV3StopAll)
	mux.HandleFunc("GET /api/run/state", s.handleV3RunState)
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
	if s.guard == nil {
		writeErr(w, http.StatusServiceUnavailable, "V3 授权未配置")
		return
	}
	config, ref, err := s.guard.FetchV3(r.Context(), appVersion)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": cardkey.Hint(err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"config": config, "config_ref": ref})
}

type v3CreateRequest struct {
	Name      string                  `json:"name"`
	Input     json.RawMessage         `json:"input"`
	Materials []v3store.LocalMaterial `json:"materials"`
	OutputDir string                  `json:"output_dir"`
	RunNow    *bool                   `json:"run_now"`
}

func decodeV3Create(r *http.Request) (*v3CreateRequest, error) {
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	var request v3CreateRequest
	if err := decoder.Decode(&request); err != nil {
		return nil, errors.New("V3 创建请求必须符合通用 input/materials 合同")
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("V3 创建请求只能包含一个 JSON 对象")
	}
	if len(request.Input) == 0 {
		return nil, errors.New("V3 input 不能为空，必须包含 prompt/resolution/duration_seconds/ratio")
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
	job, err := s.v3.Create(r.Context(), v3engine.CreateRequest{
		Name: request.Name, Input: request.Input, Materials: request.Materials, OutputDir: request.OutputDir, RunRequested: runNow,
	})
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
	renderFailures := 0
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
		var temporaryRender *v3engine.TemporaryRendererError
		if errors.As(err, &temporaryRender) {
			renderFailures++
			if renderFailures >= 3 {
				failure := &contracts.JobError{Code: string(contracts.CodeTemporarilyUnavailable)}
				if markErr := s.v3Store.MarkNeedsReview(context.Background(), localID, failure); markErr == nil {
					if current, getErr := s.v3Store.Get(context.Background(), localID); getErr == nil {
						s.hub.publishV3(v3engine.Event{Type: "job", JobID: localID, Job: current})
					}
				}
				return
			}
		} else {
			renderFailures = 0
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
