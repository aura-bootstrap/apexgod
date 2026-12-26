package shim

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/aura-bootstrap/apexgod_model_center/internal/componentprotocol"
	"github.com/aura-bootstrap/apexgod_model_center/internal/cpucount"
)

const (
	llamaMaxRequest  = 4 << 20
	llamaMaxResponse = 8 << 20
	llamaLogMaxBytes = 8 << 20
)

// llamaLogWriter tees llama-server stderr into a size-capped rolling file so
// inference failures stay diagnosable. It must never stop draining: if the file
// cannot be written it silently discards, otherwise a full stderr pipe would
// stall llama-server.
type llamaLogWriter struct {
	mu   sync.Mutex
	path string
	file *os.File
	size int64
	dead bool
}

func newLlamaLogWriter(dir string) *llamaLogWriter {
	return &llamaLogWriter{path: filepath.Join(dir, "llama-server.log")}
}

func (w *llamaLogWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.dead = true
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

func (w *llamaLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.dead {
		return len(p), nil
	}
	if w.file == nil {
		f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			w.dead = true
			return len(p), nil
		}
		if st, err := f.Stat(); err == nil {
			w.size = st.Size()
		}
		w.file = f
	}
	if w.size+int64(len(p)) > llamaLogMaxBytes {
		_ = w.file.Close()
		_ = os.Rename(w.path, w.path+".prev")
		f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			w.dead = true
			return len(p), nil
		}
		w.file = f
		w.size = 0
	}
	n, err := w.file.Write(p)
	if err != nil {
		w.dead = true
		return len(p), nil
	}
	w.size += int64(n)
	return len(p), nil
}

func (s *Server) startLlama(w http.ResponseWriter, r *http.Request) {
	if !s.requireMode(w, ModeLlama) {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, componentprotocol.MaxControlJSON))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, componentprotocol.Fail("component_too_large"))
		return
	}
	req, err := componentprotocol.DecodeLlamaStart(body)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, componentprotocol.Fail("component_request"))
		return
	}
	if !ordinaryFile(req.Model) || req.Vision && !ordinaryFile(req.MMProj) {
		writeError(w, http.StatusUnprocessableEntity, componentprotocol.Fail("component_request"))
		return
	}
	s.llamaMu.Lock()
	defer s.llamaMu.Unlock()
	if s.llamaStarted {
		writeError(w, http.StatusConflict, componentprotocol.Fail("component_conflict"))
		return
	}
	child, cancel, base, err := s.launchLlama(req, 999)
	if err != nil && !errors.Is(err, errLlamaPort) {
		// Full GPU offload did not become healthy; retry once entirely on CPU.
		child, cancel, base, err = s.launchLlama(req, 0)
	}
	// dialect-hook:dialect-llama-cpu-relaunch
	if err == nil && dialectLlamaGPUOffloadIgnored(s) {
		// CPU-only llama-server ignored --n-gpu-layers 999 and started with 4 GPU-budget threads.
		// Relaunch with explicit CPU offload (0) and the measured optimal CPU thread budget.
		cancel()
		_ = child.Close()
		if s.llamaLogDone != nil {
			<-s.llamaLogDone
			s.llamaLogDone = nil
		}
		dialectLlamaTaps.Delete(s)
		child, cancel, base, err = s.launchLlama(req, 0)
	}
	// dialect-hook:end:dialect-llama-cpu-relaunch
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, errLlamaPort) {
			status = http.StatusServiceUnavailable
		}
		writeError(w, status, componentprotocol.Fail("component_failed"))
		return
	}
	s.llamaChild, s.llamaCancel, s.llamaBase, s.llamaStarted = child, cancel, base, true
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready", "protocol": componentprotocol.LlamaHTTPv1})
}

// dialect-hook:dialect-llama-cpu-tap-helpers
const dialectLlamaCPUPreferredThreads = 16

type dialectLlamaStderrTap struct {
	mu         sync.Mutex
	buf        []byte
	gpuIgnored bool
}

func (t *dialectLlamaStderrTap) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > 16384 {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-8192:]...)
	}
	if bytes.Contains(t.buf, []byte("--gpu-layers option will be ignored")) || bytes.Contains(t.buf, []byte("compiled without GPU support")) {
		t.gpuIgnored = true
	}
	return len(p), nil
}

func (t *dialectLlamaStderrTap) ignored() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.gpuIgnored
}

var dialectLlamaTaps sync.Map

func dialectLlamaGPUOffloadIgnored(s *Server) bool {
	if v, ok := dialectLlamaTaps.Load(s); ok {
		if tap, ok := v.(*dialectLlamaStderrTap); ok {
			return tap.ignored()
		}
	}
	return false
}

func launchLlamaThreadCount(gpuLayers int) int {
	if gpuLayers > 0 {
		return llamaThreads(true)
	}
	if dialectLlamaCPUPreferredThreads > 0 {
		return dialectLlamaCPUPreferredThreads
	}
	return cpucount.Physical()
}

// dialect-hook:end:dialect-llama-cpu-tap-helpers
var errLlamaPort = errors.New("shim: no llama port")

// launchLlama starts one llama-server with the requested GPU layer count and
// waits for health. The caller owns the returned child on success; on failure
// the child is already closed and cancelled.
func (s *Server) launchLlama(req componentprotocol.LlamaStartRequest, gpuLayers int) (Child, context.CancelFunc, string, error) {
	port, err := freeLlamaPort()
	if err != nil {
		return nil, nil, "", errLlamaPort
	}
	args := []string{
		"--host", "127.0.0.1", "--offline", "--no-webui", "--no-warmup",
		// llama-server divides --ctx-size across --parallel slots (n_ctx_slot =
		// ctx/parallel), so ctx must scale with slots to keep 16384 tokens per
		// candidate; total KV stays ctx-sized regardless of slot count. 16384 per
		// slot still covers split statement prompts plus the 4096-token output
		// cap, while halving KV memory so 8GB GPUs can share VRAM with whisper
		// and NVENC instead of spilling to CPU.
		"--parallel", "4", "--ctx-size", "65536", "--n-gpu-layers", strconv.Itoa(gpuLayers),
		"--threads", strconv.Itoa(launchLlamaThreadCount(gpuLayers)), "--no-mmproj-offload", "--model", req.Model,
	}
	if req.Vision {
		args = append(args, "--mmproj", req.MMProj)
	} else {
		args = append(args, "--no-mmproj")
	}
	args = append(args, "--port", strconv.Itoa(port))
	ctx, cancel := context.WithCancel(context.Background())
	child, err := s.startChild(ctx, s.cfg.Target, args, Limits{In: 1, Out: 16 << 20, Err: 16 << 20, Buffer: 4 << 20})
	if err != nil {
		cancel()
		return nil, nil, "", err
	}
	go func() { _, _ = io.Copy(io.Discard, child.Stdout()) }()
	logWriter := newLlamaLogWriter(s.cfg.WorkRoot)
	// dialect-hook:dialect-llama-cpu-tap-create
	dialectTap := &dialectLlamaStderrTap{}
	dialectLlamaTaps.Store(s, dialectTap)
	// dialect-hook:end:dialect-llama-cpu-tap-create
	logDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.MultiWriter(logWriter, dialectTap), child.Stderr())
		_ = logWriter.Close()
		close(logDone)
	}()
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	if err := waitLlamaHealth(ctx, base); err != nil {
		_ = child.Close()
		cancel()
		<-logDone
		return nil, nil, "", err
	}
	s.llamaLogDone = logDone
	return child, cancel, base, nil
}

func (s *Server) stopLlama(w http.ResponseWriter, r *http.Request) {
	if !s.requireMode(w, ModeLlama) {
		return
	}
	s.closeLlama()
	writeJSON(w, http.StatusOK, map[string]string{"status": "stopped"})
}

// Extra Vulkan host threads contend with submission; CPU fallback uses all physical cores.
func llamaThreads(gpu bool) int {
	if gpu {
		return 4
	}
	return cpucount.Physical()
}

func (s *Server) closeLlama() {
	s.llamaMu.Lock()
	defer s.llamaMu.Unlock()
	if s.llamaCancel != nil {
		s.llamaCancel()
		s.llamaCancel = nil
	}
	if s.llamaChild != nil {
		_ = s.llamaChild.Close()
		s.llamaChild = nil
	}
	if s.llamaLogDone != nil {
		<-s.llamaLogDone
		s.llamaLogDone = nil
	}
	s.llamaBase, s.llamaStarted = "", false
	// dialect-hook:dialect-llama-tap-cleanup-on-close
	dialectLlamaTaps.Delete(s)
	// dialect-hook:end:dialect-llama-tap-cleanup-on-close
}

func (s *Server) llamaProxyHealth(w http.ResponseWriter, r *http.Request) {
	if !s.requireMode(w, ModeLlama) {
		return
	}
	s.llamaMu.Lock()
	base, started := s.llamaBase, s.llamaStarted
	s.llamaMu.Unlock()
	if !started {
		writeError(w, http.StatusServiceUnavailable, componentprotocol.Fail("component_failed"))
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, base+"/health", nil)
	if err != nil {
		writeError(w, http.StatusBadGateway, componentprotocol.Fail("component_failed"))
		return
	}
	resp, err := llamaUpstreamClient().Do(req)
	if err != nil {
		writeError(w, http.StatusBadGateway, componentprotocol.Fail("component_failed"))
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(body) > 4096 {
		writeError(w, http.StatusBadGateway, componentprotocol.Fail("component_failed"))
		return
	}
	writeJSON(w, resp.StatusCode, json.RawMessage(body))
}

func (s *Server) llamaProxyChat(w http.ResponseWriter, r *http.Request) {
	if !s.requireMode(w, ModeLlama) {
		return
	}
	s.llamaMu.Lock()
	base, started := s.llamaBase, s.llamaStarted
	s.llamaMu.Unlock()
	if !started {
		writeError(w, http.StatusServiceUnavailable, componentprotocol.Fail("component_failed"))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, llamaMaxRequest))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, componentprotocol.Fail("component_too_large"))
		return
	}
	// dialect-hook:dialect-llama-rewrite-slot0
	if bytes.Contains(body, []byte("dialect_rewrite/v1")) {
		var payload map[string]json.RawMessage
		if jsonErr := json.Unmarshal(body, &payload); jsonErr == nil && payload != nil {
			payload["id_slot"] = json.RawMessage("0")
			if patched, marshalErr := json.Marshal(payload); marshalErr == nil && len(patched) <= llamaMaxRequest {
				body = patched
			}
		}
	}
	// dialect-hook:end:dialect-llama-rewrite-slot0
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, base+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		writeError(w, http.StatusBadGateway, componentprotocol.Fail("component_failed"))
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := llamaUpstreamClient().Do(req)
	if err != nil {
		writeError(w, http.StatusBadGateway, componentprotocol.Fail("component_failed"))
		return
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, llamaMaxResponse+1))
	if err != nil || len(payload) > llamaMaxResponse {
		writeError(w, http.StatusBadGateway, componentprotocol.Fail("component_failed"))
		return
	}
	if contentType := resp.Header.Get("Content-Type"); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(payload)
}

// llamaProxyFixture is compiled in production but only registered when the
// test-only Config flag is set. It gives adapter tests a side channel to the
// fake upstream without exposing arbitrary paths.
func (s *Server) llamaProxyFixture(w http.ResponseWriter, r *http.Request) {
	s.llamaMu.Lock()
	base, started := s.llamaBase, s.llamaStarted
	s.llamaMu.Unlock()
	if !started {
		writeError(w, http.StatusServiceUnavailable, componentprotocol.Fail("component_failed"))
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, base+r.URL.Path, nil)
	if err != nil {
		writeError(w, http.StatusBadGateway, componentprotocol.Fail("component_failed"))
		return
	}
	resp, err := llamaUpstreamClient().Do(req)
	if err != nil {
		writeError(w, http.StatusBadGateway, componentprotocol.Fail("component_failed"))
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(body)
}

func freeLlamaPort() (int, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	if port == 11434 {
		return 0, errors.New("shim: reserved llama port")
	}
	return port, nil
}

func waitLlamaHealth(ctx context.Context, base string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		hc, stop := context.WithTimeout(ctx, time.Second)
		req, err := http.NewRequestWithContext(hc, http.MethodGet, base+"/health", nil)
		if err == nil {
			resp, err := llamaUpstreamClient().Do(req)
			ready := false
			if err == nil {
				data, readErr := io.ReadAll(io.LimitReader(resp.Body, 4097))
				resp.Body.Close()
				var health struct {
					Status string `json:"status"`
				}
				ready = readErr == nil && len(data) <= 4096 && resp.StatusCode == http.StatusOK && json.Unmarshal(data, &health) == nil && health.Status == "ok"
			}
			stop()
			if ready {
				return nil
			}
		} else {
			stop()
		}
		select {
		case <-ctx.Done():
			return errors.New("shim: llama load failed")
		case <-ticker.C:
		}
	}
}

var llamaUpstream = &http.Client{
	Transport: &http.Transport{
		Proxy:                  nil,
		DisableKeepAlives:      false,
		ForceAttemptHTTP2:      false,
		MaxResponseHeaderBytes: 32 << 10,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func llamaUpstreamClient() *http.Client { return llamaUpstream }
