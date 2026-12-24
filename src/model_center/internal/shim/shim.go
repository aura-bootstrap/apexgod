// Package shim adapts legacy local component processes to a bounded loopback
// HTTP/WS contract. It is the only place that still speaks stdio/CLI to them.
package shim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/aura-bootstrap/apexgod_model_center/internal/componentprotocol"
	"github.com/aura-bootstrap/apexgod_model_center/internal/pidland"
	"github.com/aura-bootstrap/apexgod_model_center/internal/upstream/facehaar"
)

const (
	ModeWhisperStream = "whisper-stream"
	ModeWhisperBatch  = "whisper-batch"
	ModeTimbre        = "timbre"
	ModeHaar          = "haar"
	ModeLlama         = "llama"
	// dialect-hook:core-shim-mode-const
	ModeDialect = "dialect"

// dialect-hook:end:core-shim-mode-const
)

type Config struct {
	Mode       string
	Target     string
	WorkRoot   string
	FrontalXML string
	ProfileXML string
	StartChild StartChild // test injection only

	// PidRoots are the exact PID landing roots forwarded by the center. The shim
	// cannot rederive channel roots from its stripped environment, so the center
	// passes them explicitly. Empty disables component PID registration.
	PidRoots []string

	// TestLlamaControl proxies /fixture/* to the fake upstream. Tests only.
	TestLlamaControl bool
}

type Server struct {
	cfg        Config
	startChild StartChild
	detector   *facehaar.Detector

	mu     sync.Mutex
	jobs   map[string]*job
	active *job
	closed bool

	streamMu     sync.Mutex
	streamWorker *streamWorker
	streamCtx    context.Context
	streamCancel context.CancelFunc

	llamaMu      sync.Mutex
	llamaChild   Child
	llamaCancel  context.CancelFunc
	llamaBase    string
	llamaStarted bool
	llamaLogDone chan struct{}
	// dialect-hook:core-shim-struct-fields
	dialectMu      sync.Mutex
	dialectChild   Child
	dialectCancel  context.CancelFunc
	dialectBase    string
	dialectStarted bool
	dialectLogDone chan struct{}
	// dialect-hook:end:core-shim-struct-fields
}

func New(cfg Config) (*Server, error) {
	switch cfg.Mode {
	case ModeWhisperStream, ModeWhisperBatch, ModeTimbre, ModeHaar, ModeLlama, ModeDialect:
	default:
		return nil, errors.New("shim_mode_invalid")
	}
	if !filepath.IsAbs(cfg.WorkRoot) {
		return nil, errors.New("shim_workroot_invalid")
	}
	if err := os.MkdirAll(cfg.WorkRoot, 0700); err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, startChild: cfg.StartChild, jobs: map[string]*job{}}
	if cfg.Mode == ModeWhisperStream {
		s.streamCtx, s.streamCancel = context.WithCancel(context.Background())
	}
	if s.startChild == nil {
		s.startChild = processLauncher()
	}
	if len(cfg.PidRoots) > 0 {
		s.startChild = recordChildren(s.startChild, pidland.FromRoots(cfg.PidRoots), cfg.Mode)
	}
	if cfg.Mode != ModeHaar {
		if !ordinaryFile(cfg.Target) || !strings.EqualFold(filepath.Ext(cfg.Target), ".exe") {
			return nil, errors.New("shim_target_invalid")
		}
	}
	if cfg.Mode == ModeHaar {
		frontal, err := readBounded(cfg.FrontalXML, facehaar.MaxImageBytes)
		if err != nil {
			return nil, fmt.Errorf("shim_haar_invalid: %w", err)
		}
		profile, err := readBounded(cfg.ProfileXML, facehaar.MaxImageBytes)
		if err != nil {
			return nil, fmt.Errorf("shim_haar_invalid: %w", err)
		}
		detector, err := facehaar.New(frontal, profile)
		if err != nil {
			return nil, fmt.Errorf("shim_haar_invalid: %w", err)
		}
		s.detector = detector
	}
	return s, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("GET /v1/stream", s.stream)
	mux.HandleFunc("POST /v1/jobs", s.submitJob)
	mux.HandleFunc("GET /v1/jobs/{id}", s.jobSnapshot)
	mux.HandleFunc("POST /v1/jobs/{id}/cancel", s.cancelJob)
	mux.HandleFunc("GET /v1/jobs/{id}/events", s.jobEvents)
	mux.HandleFunc("GET /v1/jobs/{id}/artifacts/{name}", s.jobArtifact)
	mux.HandleFunc("POST /v1/face/classify", s.classify)
	mux.HandleFunc("POST /v1/llama/start", s.startLlama)
	mux.HandleFunc("POST /v1/llama/stop", s.stopLlama)
	mux.HandleFunc("GET /health", s.llamaProxyHealth)
	mux.HandleFunc("POST /v1/chat/completions", s.llamaProxyChat)
	// dialect-hook:core-shim-routes
	mux.HandleFunc("POST /v1/dialect/start", s.startDialect)
	mux.HandleFunc("POST /v1/dialect/stop", s.stopDialect)
	mux.HandleFunc("GET /v1/dialect/health", s.dialectProxyHealth)
	mux.HandleFunc("POST /v1/dialect/convert", s.dialectProxyConvert)
	// dialect-hook:end:core-shim-routes
	if s.cfg.TestLlamaControl {
		mux.HandleFunc("GET /fixture/", s.llamaProxyFixture)
		mux.HandleFunc("POST /fixture/", s.llamaProxyFixture)
	}
	return mux
}

func (s *Server) Close() error {
	s.streamMu.Lock()
	s.mu.Lock()
	s.closed = true
	active := s.active
	jobs := make([]*job, 0, len(s.jobs))
	for _, j := range s.jobs {
		jobs = append(jobs, j)
	}
	s.mu.Unlock()
	worker := s.streamWorker
	s.streamWorker = nil
	cancelStream := s.streamCancel
	s.streamMu.Unlock()
	if cancelStream != nil {
		cancelStream()
	}
	if worker != nil {
		_ = worker.Close()
	}
	if active != nil {
		active.cancel()
	}
	s.closeLlama()
	// dialect-hook:core-shim-close
	s.closeDialect()
	// dialect-hook:end:core-shim-close
	for _, j := range jobs {
		<-j.done
		_ = os.RemoveAll(j.dir)
	}
	return nil
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready", "mode": s.cfg.Mode})
}

func (s *Server) requireMode(w http.ResponseWriter, modes ...string) bool {
	for _, mode := range modes {
		if s.cfg.Mode == mode {
			return true
		}
	}
	writeError(w, http.StatusNotFound, componentprotocol.Fail("component_not_found"))
	return false
}

func ordinaryFile(p string) bool {
	if !filepath.IsAbs(p) {
		return false
	}
	st, err := os.Lstat(p)
	return err == nil && st.Mode().IsRegular() && st.Mode()&os.ModeSymlink == 0 && st.Size() > 0
}

func ordinaryDir(p string) bool {
	if !filepath.IsAbs(p) {
		return false
	}
	st, err := os.Lstat(p)
	return err == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0
}

func readBounded(p string, max int64) ([]byte, error) {
	if !ordinaryFile(p) {
		return nil, errors.New("not an ordinary file")
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil || int64(len(b)) > max {
		return nil, errors.New("file exceeds limit")
	}
	return b, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, e *componentprotocol.Error) {
	writeJSON(w, status, e)
}
