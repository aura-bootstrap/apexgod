// fengshen-engine is the V3 development sidecar.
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

	"fengshen-slicer/internal/build"
	"fengshen-slicer/internal/cardkey"
	"fengshen-slicer/internal/ffmpeg"
	"fengshen-slicer/internal/logfile"
	"fengshen-slicer/internal/v3"
	"fengshen-slicer/internal/v3engine"
	"fengshen-slicer/internal/v3store"
)

const maxRequestBytes = 1 << 20

func main() {
	serve := flag.Bool("serve", false, "run the V3 localhost sidecar")
	port := flag.Int("port", 0, "loopback port (0 selects a free port)")
	headless := flag.Bool("headless", false, "unsupported; use the local task API")
	dataRootFlag := flag.String("data-root", "", "independent V3 data directory")
	appVersionFlag := flag.String("app-version", "3.2.0", "client version sent during generation authorization")
	ffmpeg := flag.String("ffmpeg", "", "explicit local ffmpeg executable")
	ffprobe := flag.String("ffprobe", "", "explicit local ffprobe executable")
	flag.Parse()
	appVersion = strings.TrimSpace(*appVersionFlag)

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
		fmt.Fprintln(os.Stderr, "V3 headless is unsupported; use -serve and the local task API")
		os.Exit(2)
	}
	if !*serve {
		fmt.Fprintln(os.Stderr, "specify -serve")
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
	go srv.startToolChecks()
	go srv.startV3Recovery()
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

var appVersion string

type server struct {
	exeDir     string
	dataRoot   string
	injected   v3.Toolchain
	repository *v3.Repository
	hub        *eventHub
	toolMu     sync.RWMutex
	toolStatus v3.ToolStatus
	runner     *ffmpeg.Runner
	token      string
	unlock     func()
	closeOnce  sync.Once

	mu       sync.Mutex
	closing  bool
	v3Runs   map[string]context.CancelFunc
	v3WG     sync.WaitGroup
	guard    *cardkey.Guard
	v3Config *cardkey.V3ConfigCache
	v3Store  *v3store.Store
	v3       *v3engine.Engine
	v3Err    error
}

func newServer(exeDir, dataRoot string, injected v3.Toolchain) (*server, error) {
	if err := os.MkdirAll(dataRoot, 0o700); err != nil {
		return nil, err
	}
	unlock, err := acquireLock(filepath.Join(dataRoot, "app.lock"))
	if err != nil {
		return nil, fmt.Errorf("another V3 development sidecar is already running: %w", err)
	}
	repository, err := v3.OpenRepository(v3.RepositoryDataPath(dataRoot))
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
		exeDir: exeDir, dataRoot: dataRoot, injected: injected, repository: repository,
		hub: newEventHub(), toolStatus: v3.ToolStatus{Checking: true, Message: "checking local ffmpeg/ffprobe"},
		runner: ffmpeg.NewRunner(filepath.Join(exeDir, "bin")), unlock: unlock,
		v3Runs: make(map[string]context.CancelFunc), guard: cardkey.NewGuard(dataRoot), v3Store: store,
	}
	developmentKey := strings.TrimSpace(build.DevelopmentKey)
	if override := strings.TrimSpace(os.Getenv("FENGSHEN_DEVELOPMENT_KEY")); override != "" {
		developmentKey = override
	}
	developmentGuard, err := cardkey.NewDevelopmentGuard(dataRoot, developmentKey)
	if err != nil {
		_ = store.Close()
		unlock()
		return nil, err
	}
	s.v3Config = cardkey.OpenV3ConfigCache(developmentGuard, filepath.Join(dataRoot, "server-config.json"))
	s.v3 = &v3engine.Engine{
		Store: store, Guard: s.v3Config, Development: repository,
		Converter:     &localVideoConverter{exeDir: exeDir, injected: injected},
		ClientVersion: appVersion, PollInterval: time.Second,
	}
	s.v3.OnEvent = s.hub.publishV3
	s.v3.API, s.v3Err = newGenerationClient()
	if logger, err := logfile.Open(dataRoot); err == nil {
		s.hub.logf = logger
	}
	return s, nil
}

func (s *server) close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closing = true
		for _, cancel := range s.v3Runs {
			cancel()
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
	mux.HandleFunc("GET /api/tools", s.handleTools)
	mux.HandleFunc("GET /api/generation/status", s.handleGenerationStatus)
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
	mux.HandleFunc("POST /api/tasks", s.handleTaskCreate)
	mux.HandleFunc("GET /api/tasks", s.handleTasksList)
	mux.HandleFunc("GET /api/tasks/latest", s.handleTaskLatest)
	mux.HandleFunc("GET /api/tasks/next-name", s.handleTaskNextName)
	mux.HandleFunc("GET /api/tasks/{id}", s.handleTaskDetail)
	mux.HandleFunc("POST /api/tasks/{id}/run", s.handleTaskRun)
	mux.HandleFunc("POST /api/tasks/{id}/cancel", s.handleTaskCancel)
	mux.HandleFunc("POST /api/tasks/{id}/stop", s.handleTaskCancel)
	mux.HandleFunc("POST /api/tasks/{id}/download", s.handleTaskDownload)
	mux.HandleFunc("GET /api/tasks/{id}/artifacts", s.handleTaskArtifacts)
	mux.HandleFunc("DELETE /api/tasks/{id}", s.handleTaskDelete)
	mux.HandleFunc("GET /api/run/state", s.handleRunState)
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

type eventHub struct {
	mu      sync.Mutex
	clients map[chan v3engine.Event]struct{}
	logf    *logfile.Logger
}

func newEventHub() *eventHub {
	return &eventHub{clients: make(map[chan v3engine.Event]struct{})}
}

func (h *eventHub) publishV3(event v3engine.Event) {
	if h.logf != nil && event.Error != nil {
		h.logf.Write("error", event.Error.Message)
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
	events := make(chan v3engine.Event, 128)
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
