package shim

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aura-bootstrap/apexgod_model_center/internal/componentprotocol"
)

const dialectMaxRequest = 512 << 10

func (s *Server) startDialect(w http.ResponseWriter, r *http.Request) {
	if !s.requireMode(w, ModeDialect) {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, componentprotocol.MaxControlJSON))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, componentprotocol.Fail("component_too_large"))
		return
	}
	req, err := componentprotocol.DecodeDialectStart(body)
	if err != nil || !ordinaryFile(req.Interpreter) || !ordinaryFile(req.ConfigPath) && req.ConfigPath != "" || !ordinaryDir(req.ModelDir) {
		writeError(w, http.StatusUnprocessableEntity, componentprotocol.Fail("component_request"))
		return
	}
	s.dialectMu.Lock()
	defer s.dialectMu.Unlock()
	if s.dialectStarted {
		writeError(w, http.StatusConflict, componentprotocol.Fail("component_conflict"))
		return
	}
	child, cancel, base, logDone, err := s.launchDialect(req)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, errLlamaPort) {
			status = http.StatusServiceUnavailable
		}
		writeError(w, status, componentprotocol.Fail("component_failed"))
		return
	}
	s.dialectChild, s.dialectCancel, s.dialectBase, s.dialectStarted, s.dialectLogDone = child, cancel, base, true, logDone
	go s.watchDialectChild(child, base)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready", "protocol": componentprotocol.DialectHTTPv1})
}


func (s *Server) watchDialectChild(child Child, base string) {
	go func() {
		_ = child.Wait()
		s.dialectMu.Lock()
		if s.dialectChild == child {
			s.dialectStarted = false
			s.dialectBase = ""
		}
		s.dialectMu.Unlock()
	}()
}

func (s *Server) launchDialect(req componentprotocol.DialectStartRequest) (Child, context.CancelFunc, string, chan struct{}, error) {
	port, err := freeLlamaPort()
	if err != nil {
		return nil, nil, "", nil, errLlamaPort
	}
	args := []string{
		"--host", "127.0.0.1", "--port", strconv.Itoa(port),
		"--interpreter", req.Interpreter, "--engine", req.Engine, "--device", req.Device,
		"--model-dir", req.ModelDir, "--work-dir", s.cfg.WorkRoot,
	}
	if req.ConfigPath != "" {
		args = append(args, "--config", req.ConfigPath)
	}
	keys := make([]string, 0, len(req.ExtraDirs))
	for k := range req.ExtraDirs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "--extra", k+"="+req.ExtraDirs[k])
	}
	ctx, cancel := context.WithCancel(context.Background())
	child, err := s.startChild(ctx, s.cfg.Target, args, Limits{In: 1, Out: 16 << 20, Err: 32 << 20, Buffer: 4 << 20})
	if err != nil {
		cancel()
		return nil, nil, "", nil, err
	}
	go func() { _, _ = io.Copy(io.Discard, child.Stdout()) }()
	logPath := filepath.Join(s.cfg.WorkRoot, "dialect-worker.log")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		_ = child.Close()
		cancel()
		return nil, nil, "", nil, err
	}
	logDone := make(chan struct{})
	var logClose sync.Once
	go func() {
		_, _ = io.Copy(f, io.LimitReader(child.Stderr(), 64<<20))
		logClose.Do(func() { _ = f.Close() })
		close(logDone)
	}()
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	exited := make(chan struct{})
	go func() {
		_ = child.Wait()
		close(exited)
	}()
	waitCtx, cancelWait := context.WithTimeout(ctx, 10*time.Minute)
	defer cancelWait()
	healthErr := make(chan error, 1)
	go func() { healthErr <- waitDialectHealth(waitCtx, base) }()
	select {
	case err = <-healthErr:
	case <-exited:
		err = errors.New("shim: dialect child exited during startup")
	case <-waitCtx.Done():
		err = waitCtx.Err()
	}
	if err != nil {
		_ = child.Close()
		cancel()
		<-logDone
		return nil, nil, "", nil, err
	}
	return child, cancel, base, logDone, nil
}

func waitDialectHealth(ctx context.Context, base string) error {
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/health", nil)
		if err == nil {
			resp, err := llamaUpstreamClient().Do(req)
			if err == nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					return nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *Server) stopDialect(w http.ResponseWriter, r *http.Request) {
	if !s.requireMode(w, ModeDialect) {
		return
	}
	s.closeDialect()
	writeJSON(w, http.StatusOK, map[string]string{"status": "stopped"})
}

func (s *Server) closeDialect() {
	s.dialectMu.Lock()
	defer s.dialectMu.Unlock()
	if s.dialectCancel != nil {
		s.dialectCancel()
		s.dialectCancel = nil
	}
	if s.dialectChild != nil {
		_ = s.dialectChild.Close()
		s.dialectChild = nil
	}
	if s.dialectLogDone != nil {
		<-s.dialectLogDone
		s.dialectLogDone = nil
	}
	s.dialectBase, s.dialectStarted = "", false
}

func (s *Server) dialectProxyHealth(w http.ResponseWriter, r *http.Request) {
	if !s.requireMode(w, ModeDialect) {
		return
	}
	s.dialectMu.Lock()
	base, started := s.dialectBase, s.dialectStarted
	s.dialectMu.Unlock()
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

func (s *Server) dialectProxyConvert(w http.ResponseWriter, r *http.Request) {
	if !s.requireMode(w, ModeDialect) {
		return
	}
	s.dialectMu.Lock()
	base, started := s.dialectBase, s.dialectStarted
	s.dialectMu.Unlock()
	if !started {
		writeError(w, http.StatusServiceUnavailable, componentprotocol.Fail("component_failed"))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, dialectMaxRequest))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, componentprotocol.Fail("component_too_large"))
		return
	}
	var in componentprotocol.DialectConvertRequest
	if componentprotocol.StrictJSON(body, &in) != nil || in.Protocol != componentprotocol.DialectHTTPv1 ||
		!filepath.IsAbs(in.SourcePath) || !strings.EqualFold(filepath.Ext(in.SourcePath), ".wav") || !ordinaryFile(in.SourcePath) ||
		in.ReferencePath != "" && (!filepath.IsAbs(in.ReferencePath) || !strings.EqualFold(filepath.Ext(in.ReferencePath), ".wav") || !ordinaryFile(in.ReferencePath)) ||
		len(in.Segments) == 0 || len(in.Segments) > 128 {
		writeError(w, http.StatusUnprocessableEntity, componentprotocol.Fail("component_request"))
		return
	}
	clean := componentprotocol.DialectConvertRequest{
		Protocol: componentprotocol.DialectHTTPv1, SourcePath: in.SourcePath, ReferencePath: in.ReferencePath,
		Dialect: in.Dialect, Speaker: in.Speaker, Style: in.Style, Segments: in.Segments,
	}
	payloadIn, err := json.Marshal(clean)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, componentprotocol.Fail("component_request"))
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, base+"/v1/convert", bytes.NewReader(payloadIn))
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
	payload, err := io.ReadAll(io.LimitReader(resp.Body, componentprotocol.DialectMaxResponseBytes+1))
	if err != nil || len(payload) > componentprotocol.DialectMaxResponseBytes {
		writeError(w, http.StatusBadGateway, componentprotocol.Fail("component_too_large"))
		return
	}
	if resp.StatusCode != http.StatusOK {
		writeError(w, http.StatusBadGateway, componentprotocol.Fail("component_failed"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}
