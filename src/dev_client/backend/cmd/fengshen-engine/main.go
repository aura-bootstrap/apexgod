// fengshen-engine is the V3-only offline development sidecar.
// It serves localhost HTTP+SSE and never reads or migrates V2 data.
package main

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

	"fengshen-slicer/internal/logfile"
	"fengshen-slicer/internal/v3"
)

const maxRequestBytes = 1 << 20

func main() {
	serve := flag.Bool("serve", false, "run the V3 localhost sidecar")
	port := flag.Int("port", 0, "loopback port (0 selects a free port)")
	headless := flag.Bool("headless", false, "run one offline V3 fake job")
	dataRootFlag := flag.String("data-root", "", "independent V3 data directory")
	imagePath := flag.String("image", "", "headless local PNG or JPEG image")
	templateID := flag.String("template-id", "", "headless local template id")
	templateVersion := flag.Int64("template-version", 0, "headless local template version")
	ffmpeg := flag.String("ffmpeg", "", "explicit local ffmpeg executable for tool inspection only")
	ffprobe := flag.String("ffprobe", "", "explicit local ffprobe executable for tool inspection only")
	flag.Parse()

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
	injected := v3.Toolchain{FFmpegPath: *ffmpeg, FFprobePath: *ffprobe}
	if *headless {
		if err := runHeadless(exeDir, dataRoot, injected, *imagePath, *templateID, *templateVersion); err != nil {
			fmt.Fprintln(os.Stderr, "V3 headless failed:", err)
			os.Exit(1)
		}
		return
	}
	if !*serve {
		fmt.Fprintln(os.Stderr, "specify -serve or -headless")
		os.Exit(2)
	}
	srv, err := newServer(exeDir, dataRoot, injected)
	if err != nil {
		fmt.Fprintln(os.Stderr, "V3 startup failed:", err)
		os.Exit(1)
	}
	defer srv.close()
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
	stdinClosed := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		close(stdinClosed)
	}()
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

func runHeadless(exeDir, dataRoot string, injected v3.Toolchain, imagePath, templateID string, templateVersion int64) error {
	srv, err := newServer(exeDir, dataRoot, injected)
	if err != nil {
		return err
	}
	defer srv.close()
	previous := srv.orchestrator.OnEvent
	srv.orchestrator.OnEvent = func(event v3.Event) {
		if previous != nil {
			previous(event)
		}
		if event.Message != "" {
			fmt.Printf("[%s] %s\n", event.Time.Format("15:04:05"), event.Message)
		}
	}
	cfg, err := srv.configs.Load()
	if err != nil {
		return err
	}
	selected := cfg.Templates[0]
	if templateID != "" || templateVersion != 0 {
		if templateID == "" || templateVersion == 0 {
			return errors.New("template-id and template-version must be supplied together")
		}
		selected, err = cfg.Template(templateID, templateVersion)
		if err != nil {
			return err
		}
	}
	request := v3.CreateJobRequest{
		Name: "V3 offline fake headless", ImagePath: imagePath,
		TemplateID: selected.ID, TemplateVersion: selected.Version,
		Resolution: cfg.Generation.Resolution, DurationSeconds: cfg.Generation.DurationSeconds, Ratio: cfg.Generation.Ratio,
	}
	job, err := srv.createJob(request, true)
	if err != nil {
		return err
	}
	<-srv.orchestrator.Done(job.ID)
	job, err = srv.jobs.Get(job.ID)
	if err != nil {
		return err
	}
	if job.Status != "succeeded" {
		if job.LastError != nil {
			return fmt.Errorf("%s: %s", job.LastError.Code, job.LastError.Message)
		}
		return fmt.Errorf("job ended with status %s", job.Status)
	}
	for _, artifact := range job.Artifacts {
		fmt.Println("DELIVERY=" + artifact.DeliveryPath)
	}
	return nil
}

type server struct {
	exeDir       string
	dataRoot     string
	injected     v3.Toolchain
	configs      *v3.ConfigStore
	jobs         *v3.JobStore
	artifacts    *v3.ArtifactManager
	orchestrator *v3.Orchestrator
	hub          *eventHub
	toolStatus   v3.ToolStatus
	token        string
	unlock       func()
	closeOnce    sync.Once
}

func newServer(exeDir, dataRoot string, injected v3.Toolchain) (*server, error) {
	if err := os.MkdirAll(dataRoot, 0o700); err != nil {
		return nil, err
	}
	unlock, err := acquireLock(filepath.Join(dataRoot, "app.lock"))
	if err != nil {
		return nil, fmt.Errorf("another V3 development sidecar is already running: %w", err)
	}
	configPath, jobsPath, artifactsRoot := v3.DataPaths(dataRoot)
	configs := v3.OpenConfigStore(configPath)
	if _, err := configs.Load(); err != nil {
		unlock()
		return nil, err
	}
	jobs, err := v3.OpenJobStore(jobsPath)
	if err != nil {
		unlock()
		return nil, err
	}
	status := v3.InspectToolchain(exeDir, injected)
	artifacts := v3.NewArtifactManager(artifactsRoot)
	s := &server{
		exeDir: exeDir, dataRoot: dataRoot, injected: injected,
		configs: configs, jobs: jobs, artifacts: artifacts, hub: newEventHub(), toolStatus: status,
		unlock: unlock,
	}
	s.orchestrator = v3.NewOrchestrator(jobs, artifacts)
	s.orchestrator.OnEvent = s.hub.publish
	if logger, err := logfile.Open(dataRoot); err == nil {
		s.hub.logf = logger
	}
	return s, nil
}

func (s *server) close() {
	s.closeOnce.Do(func() {
		if s.orchestrator != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := s.orchestrator.Shutdown(ctx); err != nil {
				fmt.Fprintln(os.Stderr, "V3 shutdown failed:", err)
			}
			cancel()
		}
		if s.hub != nil && s.hub.logf != nil {
			s.hub.logf.Close()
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
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/config", s.handleGetConfig)
	mux.HandleFunc("PUT /api/config", s.handlePutConfig)
	mux.HandleFunc("GET /api/tools", s.handleTools)
	mux.HandleFunc("POST /api/tasks", s.handleTaskCreate)
	mux.HandleFunc("GET /api/tasks", s.handleTasksList)
	mux.HandleFunc("GET /api/tasks/latest", s.handleTaskLatest)
	mux.HandleFunc("GET /api/tasks/{id}", s.handleTaskDetail)
	mux.HandleFunc("POST /api/tasks/{id}/run", s.handleTaskRun)
	mux.HandleFunc("POST /api/tasks/{id}/cancel", s.handleTaskCancel)
	mux.HandleFunc("GET /api/tasks/{id}/artifacts", s.handleTaskArtifacts)
	mux.HandleFunc("DELETE /api/tasks/{id}", s.handleTaskDelete)
	mux.HandleFunc("GET /events", s.hub.handleSSE)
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
				writeErr(w, http.StatusUnauthorized, "local V3 handshake required")
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.configs.Load()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (s *server) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBytes+1))
	if err != nil || len(data) > maxRequestBytes {
		writeErr(w, http.StatusBadRequest, "invalid or oversized V3 configuration")
		return
	}
	cfg, err := v3.DecodeConfig(data)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if err := s.configs.Save(cfg); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "saved", "config": cfg})
}

type eventHub struct {
	mu      sync.Mutex
	clients map[chan v3.Event]struct{}
	logf    *logfile.Logger
}

func newEventHub() *eventHub {
	return &eventHub{clients: make(map[chan v3.Event]struct{})}
}

func (h *eventHub) publish(event v3.Event) {
	if event.Time.IsZero() {
		event.Time = time.Now().UTC()
	}
	if h.logf != nil && event.Message != "" && (event.Type == "log" || event.Type == "error" || event.Type == "artifact") {
		h.logf.Write(event.Level, event.Message)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for client := range h.clients {
		select {
		case client <- event:
		default:
		}
	}
}

func (h *eventHub) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming is unavailable")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()
	events := make(chan v3.Event, 128)
	h.mu.Lock()
	h.clients[events] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.clients, events)
		h.mu.Unlock()
	}()
	keepAlive := time.NewTicker(15 * time.Second)
	defer keepAlive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepAlive.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case event := <-events:
			data, _ := json.Marshal(event)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		}
	}
}
