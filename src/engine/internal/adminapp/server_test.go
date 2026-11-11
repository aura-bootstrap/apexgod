package adminapp

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func testEngine(t *testing.T, upstream http.Handler) (*server, *httptest.Server) {
	t.Helper()
	remote := httptest.NewServer(upstream)
	t.Cleanup(remote.Close)
	s, err := newServer(remote.URL, remote.Client())
	if err != nil {
		t.Fatal(err)
	}
	local := httptest.NewServer(s.routes())
	t.Cleanup(local.Close)
	return s, local
}

func localRequest(t *testing.T, s *server, local *httptest.Server, method, path, token string, body any) *http.Response {
	t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = strings.NewReader(string(encoded))
	}
	req, err := http.NewRequest(method, local.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Fengshen-Token", s.localToken)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := local.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func envelope(message string) string {
	encoded, _ := json.Marshal(map[string]any{"ok": true, "message": message})
	return string(encoded)
}

func loginLocal(t *testing.T, s *server, local *httptest.Server) string {
	t.Helper()
	res := localRequest(t, s, local, http.MethodPost, "/admin/login", "", map[string]string{"username": "root", "password": "secret"})
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d: %s", res.StatusCode, body)
	}
	var response struct {
		Message string `json:"message"`
	}
	var message remoteSession
	if json.Unmarshal(body, &response) != nil || json.Unmarshal([]byte(response.Message), &message) != nil || message.Token == "" {
		t.Fatalf("invalid local login response: %s", body)
	}
	if message.Remember != "" || strings.Contains(string(body), "remote-session") || strings.Contains(string(body), "remember-1") {
		t.Fatalf("remote credentials leaked to Flutter: %s", body)
	}
	return message.Token
}

func TestLocalHandshakeAndEngineOnlyDependency(t *testing.T) {
	s, local := testEngine(t, http.NotFoundHandler())
	req, _ := http.NewRequest(http.MethodGet, local.URL+"/api/health", nil)
	res, err := local.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing local token status = %d", res.StatusCode)
	}
	res = localRequest(t, s, local, http.MethodPost, "/api/deps/check", "", map[string]string{"mode": "traditional"})
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	text := string(body)
	if !strings.Contains(text, `"id":"engine"`) || !strings.Contains(text, "event: done") {
		t.Fatalf("unexpected dependency stream: %s", text)
	}
}

func TestAllAdminRoutesForwardThroughEngine(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	s, local := testEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/admin/login" {
			_, _ = io.WriteString(w, envelope(`{"token":"remote-session","username":"root","role":"root","remember_token":"remember-1"}`))
			return
		}
		mu.Lock()
		paths = append(paths, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer remote-session" {
			t.Errorf("missing upstream session on %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, envelope(`{"cards":[],"next_cursor":""}`))
	}))
	localSession := loginLocal(t, s, local)
	cases := []struct{ method, path string }{
		{http.MethodGet, "/admin/cards?status=bound&limit=50"},
		{http.MethodGet, "/admin/cards/key"},
		{http.MethodPost, "/admin/cards/generate"},
		{http.MethodPost, "/admin/cards/key/ban"},
		{http.MethodGet, "/admin/params?track=v2"},
		{http.MethodPut, "/admin/params?track=v3"},
		{http.MethodGet, "/admin/params/system?track=v3"},
		{http.MethodPut, "/admin/params/system?track=v3"},
		{http.MethodPut, "/admin/params/provider-key?track=v3"},
		{http.MethodGet, "/admin/params/templates?track=v3&page=1"},
		{http.MethodPut, "/admin/params/templates/id?track=v3"},
		{http.MethodPost, "/admin/params/templates/id/delete?track=v3"},
		{http.MethodGet, "/admin/params/history?track=v3"},
		{http.MethodGet, "/admin/params/history/2?track=v2"},
		{http.MethodPost, "/admin/params/rollback?track=v3"},
		{http.MethodGet, "/admin/params/locks?track=v3"},
		{http.MethodPost, "/admin/params/locks?track=v3"},
		{http.MethodGet, "/admin/params/locks/1?track=v3"},
		{http.MethodPost, "/admin/params/locks/1/delete?track=v3"},
		{http.MethodGet, "/admin/audit?card_key=key"},
		{http.MethodGet, "/admin/me"},
		{http.MethodPost, "/admin/password"},
		{http.MethodGet, "/admin/users"},
		{http.MethodPost, "/admin/users"},
		{http.MethodPost, "/admin/users/alice/status"},
		{http.MethodPost, "/admin/users/alice/password"},
		{http.MethodPost, "/admin/users/alice/delete"},
	}
	for _, tc := range cases {
		res := localRequest(t, s, local, tc.method, tc.path, localSession, map[string]any{"payload": map[string]any{}})
		if res.StatusCode != http.StatusOK {
			t.Errorf("%s status = %d", tc.path, res.StatusCode)
		}
		res.Body.Close()
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != len(cases) {
		t.Fatalf("forwarded %d routes, want %d", len(paths), len(cases))
	}
}

func TestSessionLoginAndEngineSideRenewal(t *testing.T) {
	var mu sync.Mutex
	businessCalls := 0
	renewCalls := 0
	s, local := testEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/admin/login":
			_, _ = io.WriteString(w, envelope(`{"token":"old","username":"root","role":"root","remember_token":"remember-1"}`))
		case "/admin/cards":
			businessCalls++
			if r.Header.Get("Authorization") == "Bearer old" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"ok":false,"code":"UNAUTHORIZED","message":"expired"}`)
				return
			}
			if r.Header.Get("Authorization") != "Bearer new" {
				t.Errorf("renewed authorization = %q", r.Header.Get("Authorization"))
			}
			_, _ = io.WriteString(w, envelope(`{"cards":[]}`))
		case "/admin/renew":
			renewCalls++
			if r.Header.Get("Authorization") != "Bearer remember-1" {
				t.Errorf("remember authorization = %q", r.Header.Get("Authorization"))
			}
			_, _ = io.WriteString(w, envelope(`{"token":"new","username":"root","role":"root","remember_token":"remember-2"}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	res := localRequest(t, s, local, http.MethodPost, "/admin/login", "", map[string]string{"username": "root", "password": "secret"})
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || strings.Contains(string(body), `"old"`) || strings.Contains(string(body), "remember-1") {
		t.Fatalf("login leaked remote credentials: %s", body)
	}
	var response struct{ Message string }
	var localSession remoteSession
	_ = json.Unmarshal(body, &response)
	_ = json.Unmarshal([]byte(response.Message), &localSession)
	res = localRequest(t, s, local, http.MethodGet, "/admin/cards", localSession.Token, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || businessCalls != 2 || renewCalls != 1 {
		t.Fatalf("status=%d business=%d renew=%d", res.StatusCode, businessCalls, renewCalls)
	}
	if res.Header.Get("X-Fengshen-Session") != "" || res.Header.Get("X-Fengshen-Remember") != "" {
		t.Fatalf("renewal leaked headers = %#v", res.Header)
	}
	remember, _ := s.rememberStore.Load()
	if remember != "remember-2" {
		t.Fatalf("stored remember token = %q", remember)
	}
}

func TestRememberedSessionSurvivesEngineRestartAndLogoutClearsIt(t *testing.T) {
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/admin/login":
			_, _ = io.WriteString(w, envelope(`{"token":"remote-1","username":"root","role":"root","remember_token":"remember-1"}`))
		case "/admin/renew":
			if r.Header.Get("Authorization") != "Bearer remember-1" {
				t.Errorf("resume authorization = %q", r.Header.Get("Authorization"))
			}
			_, _ = io.WriteString(w, envelope(`{"token":"remote-2","username":"root","role":"root","remember_token":"remember-2"}`))
		case "/admin/logout":
			_, _ = io.WriteString(w, envelope(""))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer remote.Close()
	store := &memoryRememberStore{}
	first, _ := newServer(remote.URL, remote.Client())
	first.rememberStore = store
	local1 := httptest.NewServer(first.routes())
	loginLocal(t, first, local1)
	local1.Close()

	second, _ := newServer(remote.URL, remote.Client())
	second.rememberStore = store
	local2 := httptest.NewServer(second.routes())
	defer local2.Close()
	res := localRequest(t, second, local2, http.MethodPost, "/admin/renew", "", nil)
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || strings.Contains(string(body), "remember-2") {
		t.Fatalf("resume status=%d body=%s", res.StatusCode, body)
	}
	var response struct{ Message string }
	var localSession remoteSession
	_ = json.Unmarshal(body, &response)
	_ = json.Unmarshal([]byte(response.Message), &localSession)
	res = localRequest(t, second, local2, http.MethodPost, "/admin/logout", localSession.Token, nil)
	res.Body.Close()
	remember, _ := store.Load()
	if remember != "" {
		t.Fatalf("remember token survived logout: %q", remember)
	}
}

func TestConfigConflictReturnsLatestSnapshotWithoutFlutterRecovery(t *testing.T) {
	upstreamCalls := 0
	putCalls := 0
	s, local := testEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
		if r.URL.Path == "/admin/login" {
			_, _ = io.WriteString(w, envelope(`{"token":"remote-session","username":"root","role":"root","remember_token":"remember-1"}`))
			return
		}
		if r.Method == http.MethodPut {
			putCalls++
		}
		_, _ = fmt.Fprintf(w, `{"ok":true,"message":"{\"marker\":\"latest\"}","param_version":%d}`, upstreamCalls+4)
	}))
	localSession := loginLocal(t, s, local)
	res := localRequest(t, s, local, http.MethodGet, "/admin/params?track=v3", localSession, nil)
	res.Body.Close()
	res = localRequest(t, s, local, http.MethodPut, "/admin/params?track=v3", localSession, map[string]any{"payload": map[string]any{}, "base_version": 1})
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	var conflict struct {
		Code          string `json:"code"`
		LatestPayload string `json:"latest_payload"`
		Version       int    `json:"param_version"`
	}
	_ = json.Unmarshal(body, &conflict)
	if res.StatusCode != http.StatusConflict || putCalls != 0 || conflict.Code != "CONFLICT" || !strings.Contains(conflict.LatestPayload, "latest") || conflict.Version == 0 {
		t.Fatalf("status=%d put=%d body=%s", res.StatusCode, putCalls, body)
	}
}

func TestResolveUpstreamSandboxGate(t *testing.T) {
	env := map[string]string{"FENGSHEN_SLICER_RUNTIME": "test"}
	getenv := func(key string) string { return env[key] }
	got, err := resolveUpstream(getenv)
	if err != nil || got != "http://127.0.0.1:18090" {
		t.Fatalf("default sandbox = %q, %v", got, err)
	}
	env["FENGSHEN_CARDKEY_URL"] = "https://example.invalid"
	if _, err := resolveUpstream(getenv); err == nil {
		t.Fatal("non-loopback sandbox upstream was accepted")
	}
}
