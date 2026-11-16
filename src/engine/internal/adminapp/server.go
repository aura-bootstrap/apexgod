package adminapp

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"fengshen-slicer/engine/internal/shared/centerproc"
	"fengshen-slicer/engine/internal/shared/sysusage"
)

const (
	productionUpstream = "https://ovxd6uvmeuto2icxuqtzjzrbpe0qmudq.lambda-url.ap-east-1.on.aws"
	maxRequestBytes    = 8 << 20
)

type httpClient interface {
	Do(*http.Request) (*http.Response, error)
}

type session struct {
	mu       sync.Mutex
	id       string
	token    string
	remember string
	username string
	role     string
	configs  map[string]int
}

func (s *session) remoteToken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token
}

func (s *session) rememberToken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.remember
}

type server struct {
	modelCenterOnce sync.Once
	modelCenterClient modelCenterClient
	modelCenterErr error
	centerMgr     *centerproc.Manager
	upstream      *url.URL
	client        httpClient
	localToken    string
	rememberStore rememberStore

	mu       sync.Mutex
	sessions map[string]*session
	current  *session

	usageMu sync.Mutex
	usage   *sysusage.Sampler
}

func resolveUpstream(getenv func(string) string) (string, error) {
	if !strings.EqualFold(strings.TrimSpace(getenv("FENGSHEN_SLICER_RUNTIME")), "test") {
		return productionUpstream, nil
	}
	raw := strings.TrimSpace(getenv("FENGSHEN_CARDKEY_URL"))
	if raw == "" {
		raw = "http://127.0.0.1:18090"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("invalid sandbox billing URL")
	}
	if !u.IsAbs() || !isLoopback(u.Hostname()) {
		return "", fmt.Errorf("sandbox billing URL must use a loopback host")
	}
	return strings.TrimRight(raw, "/"), nil
}

func isLoopback(host string) bool {
	return strings.EqualFold(host, "localhost") || host == "127.0.0.1" || host == "::1"
}

func newServer(rawUpstream string, client httpClient) (*server, error) {
	u, err := url.Parse(strings.TrimRight(rawUpstream, "/"))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid upstream URL")
	}
	token, err := randomToken()
	if err != nil {
		return nil, err
	}
	if client == nil {
		client = &http.Client{Timeout: 45 * time.Second}
	}
	return &server{
		upstream: u, client: client, localToken: token,
		rememberStore: &memoryRememberStore{}, sessions: make(map[string]*session),
	}, nil
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	s.registerModelCenterRoutes(mux)
	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("GET /api/resource-usage", s.handleResourceUsage)
	mux.HandleFunc("POST /api/deps/check", s.depsCheck)
	mux.HandleFunc("/admin/", s.admin)
	return s.authenticate(mux)
}

func (s *server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		provided := r.Header.Get("X-Fengshen-Token")
		if subtle.ConstantTimeCompare([]byte(provided), []byte(s.localToken)) != 1 {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "本地引擎握手无效")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "engine": "admin", "ready": true})
}

func (s *server) depsCheck(w http.ResponseWriter, r *http.Request) {
	serveModelCenterDeps(w, r, s.modelCenterDepsEnv())
}

func (s *server) admin(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBytes))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "BAD_REQUEST", "请求体过大")
		return
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/admin/login":
		s.sessionLogin(w, r, body)
		return
	case r.Method == http.MethodPost && r.URL.Path == "/admin/renew":
		s.sessionResume(w, r)
		return
	case r.Method == http.MethodPost && r.URL.Path == "/admin/logout":
		s.sessionLogout(w, r, body)
		return
	}
	bearer := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	entry := s.sessionFor(bearer)
	if entry == nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "会话失效，请重新登录")
		return
	}
	if s.configConflict(r, body, entry) {
		s.respondConfigConflict(w, r, entry)
		return
	}
	responseBody, status, header, err := s.forward(r.Context(), r, body, entry.remoteToken())
	if err != nil {
		writeError(w, http.StatusBadGateway, "NETWORK", "管理服务器连接失败: "+err.Error())
		return
	}
	if status == http.StatusUnauthorized && entry.rememberToken() != "" {
		renewed, transient := s.renewSession(r.Context(), entry)
		if renewed {
			responseBody, status, header, err = s.forward(r.Context(), r, body, entry.remoteToken())
			if err != nil {
				writeError(w, http.StatusBadGateway, "NETWORK", "管理服务器连接失败: "+err.Error())
				return
			}
		} else if transient {
			writeError(w, http.StatusBadGateway, "NETWORK", "会话续期暂时失败，请稍后重试")
			return
		}
	}
	if status == http.StatusConflict && isConfigWrite(r) {
		s.respondConfigConflict(w, r, entry)
		return
	}
	if status == http.StatusOK {
		s.trackConfig(r, responseBody, entry)
	}
	copyHeaders(w.Header(), header)
	w.WriteHeader(status)
	_, _ = w.Write(responseBody)
}

type remoteSession struct {
	Token    string `json:"token"`
	Username string `json:"username"`
	Role     string `json:"role"`
	Remember string `json:"remember_token"`
}

func decodeRemoteSession(body []byte) (remoteSession, error) {
	var envelope struct {
		Message string `json:"message"`
	}
	var message remoteSession
	if json.Unmarshal(body, &envelope) != nil || json.Unmarshal([]byte(envelope.Message), &message) != nil || message.Token == "" {
		return remoteSession{}, fmt.Errorf("invalid session response")
	}
	return message, nil
}

func (s *server) sessionLogin(w http.ResponseWriter, r *http.Request, body []byte) {
	responseBody, status, header, err := s.forward(r.Context(), r, body, "")
	if err != nil {
		writeError(w, http.StatusBadGateway, "NETWORK", "管理服务器连接失败: "+err.Error())
		return
	}
	if status != http.StatusOK {
		copyHeaders(w.Header(), header)
		w.WriteHeader(status)
		_, _ = w.Write(responseBody)
		return
	}
	message, err := decodeRemoteSession(responseBody)
	if err != nil {
		writeError(w, http.StatusBadGateway, "BAD_RESPONSE", "管理服务器会话响应无效")
		return
	}
	entry, err := s.installSession(message)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "SESSION", "本地会话创建失败")
		return
	}
	writeLocalSession(w, entry)
}

func (s *server) sessionResume(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	current := s.current
	s.mu.Unlock()
	remember := ""
	if current != nil {
		remember = current.rememberToken()
	} else {
		var err error
		remember, err = s.rememberStore.Load()
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "没有可恢复的会话")
			return
		}
	}
	if remember == "" {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "没有可恢复的会话")
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, s.upstream.String()+"/admin/renew", nil)
	if err != nil {
		writeError(w, http.StatusBadGateway, "NETWORK", "会话恢复失败")
		return
	}
	req.Header.Set("Authorization", "Bearer "+remember)
	res, err := s.client.Do(req)
	if err != nil {
		writeError(w, http.StatusBadGateway, "NETWORK", "会话恢复连接失败: "+err.Error())
		return
	}
	defer res.Body.Close()
	responseBody, err := io.ReadAll(res.Body)
	if err != nil {
		writeError(w, http.StatusBadGateway, "NETWORK", "会话恢复响应读取失败")
		return
	}
	if res.StatusCode != http.StatusOK {
		if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
			_ = s.rememberStore.Clear()
		}
		copyHeaders(w.Header(), res.Header)
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(responseBody)
		return
	}
	message, err := decodeRemoteSession(responseBody)
	if err != nil {
		writeError(w, http.StatusBadGateway, "BAD_RESPONSE", "管理服务器会话响应无效")
		return
	}
	entry, err := s.installSession(message)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "SESSION", "本地会话创建失败")
		return
	}
	writeLocalSession(w, entry)
}

func (s *server) installSession(message remoteSession) (*session, error) {
	localID, err := randomToken()
	if err != nil {
		return nil, err
	}
	entry := &session{
		id: localID, token: message.Token, remember: message.Remember,
		username: message.Username, role: message.Role, configs: make(map[string]int),
	}
	s.mu.Lock()
	if s.current != nil {
		delete(s.sessions, s.current.id)
	}
	s.current = entry
	s.sessions[entry.id] = entry
	s.mu.Unlock()
	if entry.remember != "" {
		_ = s.rememberStore.Save(entry.remember)
	}
	return entry, nil
}

func writeLocalSession(w http.ResponseWriter, entry *session) {
	message, _ := json.Marshal(map[string]string{
		"token": entry.id, "username": entry.username, "role": entry.role, "remember_token": "",
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": string(message)})
}

func (s *server) sessionLogout(w http.ResponseWriter, r *http.Request, body []byte) {
	bearer := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	entry := s.sessionFor(bearer)
	if entry != nil && r.URL.Query().Get("revoke") != "false" {
		_, _, _, _ = s.forward(r.Context(), r, body, entry.remoteToken())
	}
	s.mu.Lock()
	s.sessions = make(map[string]*session)
	s.current = nil
	s.mu.Unlock()
	_ = s.rememberStore.Clear()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": ""})
}

func (s *server) sessionFor(id string) *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[id]
}

func (s *server) renewSession(ctx context.Context, entry *session) (bool, bool) {
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.remember == "" {
		return false, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.upstream.String()+"/admin/renew", nil)
	if err != nil {
		return false, true
	}
	req.Header.Set("Authorization", "Bearer "+entry.remember)
	res, err := s.client.Do(req)
	if err != nil {
		return false, true
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return false, true
	}
	if res.StatusCode != http.StatusOK {
		return false, res.StatusCode != http.StatusUnauthorized && res.StatusCode != http.StatusForbidden
	}
	message, err := decodeRemoteSession(body)
	if err != nil {
		return false, true
	}
	entry.token = message.Token
	entry.remember = message.Remember
	entry.username = message.Username
	entry.role = message.Role
	if entry.remember != "" {
		_ = s.rememberStore.Save(entry.remember)
	}
	return true, false
}

func (s *server) forward(ctx context.Context, incoming *http.Request, body []byte, token string) ([]byte, int, http.Header, error) {
	target := *s.upstream
	target.Path = incoming.URL.Path
	target.RawQuery = incoming.URL.RawQuery
	req, err := http.NewRequestWithContext(ctx, incoming.Method, target.String(), bytes.NewReader(body))
	if err != nil {
		return nil, 0, nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := s.client.Do(req)
	if err != nil {
		return nil, 0, nil, err
	}
	defer res.Body.Close()
	responseBody, err := io.ReadAll(res.Body)
	return responseBody, res.StatusCode, res.Header.Clone(), err
}

func isConfigWrite(r *http.Request) bool {
	return r.Method == http.MethodPut && r.URL.Path == "/admin/params" && (r.URL.Query().Get("track") == "v2" || r.URL.Query().Get("track") == "v3")
}

func (s *server) configConflict(r *http.Request, body []byte, entry *session) bool {
	if !isConfigWrite(r) {
		return false
	}
	var payload struct {
		BaseVersion *int `json:"base_version"`
	}
	if json.Unmarshal(body, &payload) != nil || payload.BaseVersion == nil {
		return false
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	current, ok := entry.configs[r.URL.Query().Get("track")]
	return ok && current != *payload.BaseVersion
}

func (s *server) respondConfigConflict(w http.ResponseWriter, r *http.Request, entry *session) {
	get := r.Clone(r.Context())
	get.Method = http.MethodGet
	get.URL.Path = "/admin/params"
	body, status, _, err := s.forward(r.Context(), get, nil, entry.remoteToken())
	if err == nil && status == http.StatusOK {
		s.trackConfig(get, body, entry)
		var latest struct {
			Message        string         `json:"message"`
			Version        int            `json:"param_version"`
			ProviderStatus map[string]any `json:"provider_secret_status"`
		}
		if json.Unmarshal(body, &latest) == nil {
			writeJSON(w, http.StatusConflict, map[string]any{
				"ok": false, "code": "CONFLICT", "message": "参数已被他人修改，已加载最新版本",
				"latest_payload": latest.Message, "param_version": latest.Version,
				"provider_secret_status": latest.ProviderStatus,
			})
			return
		}
	}
	writeError(w, http.StatusConflict, "CONFLICT", "参数已被他人修改，最新版本加载失败")
}

func (s *server) trackConfig(r *http.Request, responseBody []byte, entry *session) {
	track := r.URL.Query().Get("track")
	if track != "v2" && track != "v3" {
		return
	}
	if !((r.Method == http.MethodGet || r.Method == http.MethodPut) && r.URL.Path == "/admin/params") && !(r.Method == http.MethodPost && r.URL.Path == "/admin/params/rollback") {
		return
	}
	var envelope struct {
		Version int `json:"param_version"`
	}
	if json.Unmarshal(responseBody, &envelope) != nil {
		return
	}
	entry.mu.Lock()
	entry.configs[track] = envelope.Version
	entry.mu.Unlock()
}

func copyHeaders(destination, source http.Header) {
	for _, key := range []string{"Content-Type", "Cache-Control"} {
		if value := source.Get(key); value != "" {
			destination.Set(key, value)
		}
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"ok": false, "code": code, "message": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
