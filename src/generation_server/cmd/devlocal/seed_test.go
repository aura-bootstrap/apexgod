package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"fengshen-slicer/generation_server/testsupport"
)

func TestSeedBillingInitializesEmptyConfiguration(t *testing.T) {
	upstreams := testsupport.NewUpstreams(t, sandboxDeepSeekKey, sandboxMiniMaxKey)
	var mu sync.Mutex
	calls := make(map[string]int)
	billing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.RequestURI()
		mu.Lock()
		calls[key]++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/admin/login" {
			_ = json.NewEncoder(w).Encode(adminResponse{OK: true, Message: `{"token":"sandbox-session"}`})
			return
		}
		if r.Header.Get("Authorization") != "Bearer sandbox-session" {
			t.Errorf("请求缺少沙盒会话: %s", key)
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(adminResponse{Code: "UNAUTHORIZED"})
			return
		}
		if key == http.MethodGet+" /admin/params?track=v3" {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(adminResponse{Code: "NO_PARAMS"})
			return
		}
		_ = json.NewEncoder(w).Encode(adminResponse{OK: true, ParamVersion: 1})
	}))
	defer billing.Close()

	if err := seedBilling(context.Background(), billing.URL, "qweasdzx", upstreams); err != nil {
		t.Fatalf("初始化空配置: %v", err)
	}
	for key, want := range map[string]int{
		"POST /admin/login":                       1,
		"GET /admin/params?track=v3":              1,
		"PUT /admin/params?track=v3":              1,
		"PUT /admin/params/system?track=v3":       1,
		"PUT /admin/params/provider-key?track=v3": 2,
	} {
		mu.Lock()
		got := calls[key]
		mu.Unlock()
		if got != want {
			t.Errorf("%s 调用 %d 次,期望 %d", key, got, want)
		}
	}
}
