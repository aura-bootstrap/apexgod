package runtimeadapter

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/aura-bootstrap/fengshen_model_center/internal/componentclient"
)

func stopCountingServer(t *testing.T, stops *atomic.Int32) *componentclient.Client {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/llama/stop" {
			stops.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"stopped"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(ts.Close)
	client, err := componentclient.New(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestShimSessionCloseStopsLlamaChild(t *testing.T) {
	var stops atomic.Int32
	s := &shimSession{client: stopCountingServer(t, &stops), mode: "llama"}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got := stops.Load(); got != 1 {
		t.Fatalf("llama stop calls = %d, want 1", got)
	}
}

func TestShimSessionCloseSkipsStopForOtherModes(t *testing.T) {
	var stops atomic.Int32
	s := &shimSession{client: stopCountingServer(t, &stops), mode: "whisper-batch"}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got := stops.Load(); got != 0 {
		t.Fatalf("llama stop calls = %d, want 0", got)
	}
}

func TestShimSessionCloseToleratesDeadShim(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	client, err := componentclient.New(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	ts.Close()
	s := &shimSession{client: client, mode: "llama"}
	if err := s.Close(); err != nil {
		t.Fatalf("close with dead shim: %v", err)
	}
}