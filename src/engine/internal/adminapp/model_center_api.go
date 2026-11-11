package adminapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	integration "fengshen-slicer/engine/modelclient"
)

// The same client must survive open, status and dependency requests: its trusted
// process identity cache is intentionally in-memory and must not be recreated.
type modelCenterClient interface {
	Inspect(context.Context) (integration.Status, error)
	EnsureRunning(context.Context) (integration.Status, error)
	Dependencies(context.Context) (integration.DependencySnapshot, error)
}

func (s *server) modelCenter() (modelCenterClient, error) {
	s.modelCenterOnce.Do(func() {
		if s.modelCenterClient == nil {
			s.modelCenterClient, s.modelCenterErr = integration.NewFromEnv()
		}
	})
	return s.modelCenterClient, s.modelCenterErr
}

// Read-only seams for request-scoped dependency projections. Neither starts the
// center nor performs the first binary hash; callers share one snapshot per SSE.
func (s *server) modelCenterSnapshot(ctx context.Context) (integration.DependencySnapshot, error) {
	c, err := s.modelCenter()
	if err != nil {
		return integration.DependencySnapshot{}, err
	}
	return c.Dependencies(ctx)
}

func (s *server) modelCenterStatus(ctx context.Context) (integration.Status, error) {
	c, err := s.modelCenter()
	if err != nil {
		return integration.Status{ProcessState: "unknown", IdentityState: "unconfirmed", HealthState: "unknown", ObservedAt: time.Now().UTC()}, err
	}
	return c.Inspect(ctx)
}

func (s *server) registerModelCenterRoutes(mux *http.ServeMux) {
	// Unqualified patterns let handlers reject HEAD as well as other methods.
	mux.HandleFunc("/api/model-center/status", s.handleModelCenterStatus)
	mux.HandleFunc("/api/model-center/open", s.handleModelCenterOpen)
	mux.HandleFunc("/api/model-center/capabilities", s.handleModelCapabilities)
	mux.HandleFunc("/api/model-center/dashboard", s.handleModelCenterDashboard)
	mux.HandleFunc("/api/model-center/report", s.handleModelCenterReport)
	mux.HandleFunc("/api/model-center/model-files", s.handleModelCenterFiles)
	mux.HandleFunc("/api/model-center/bindings", s.handleModelCenterBindings)
	mux.HandleFunc("/api/model-center/bindings/", s.handleModelCenterBindings)
	mux.HandleFunc("/api/model-center/scan", s.handleModelCenterScan)
	mux.HandleFunc("/api/model-center/operation", s.handleModelCenterOperation)
}

// Optional capability keeps existing status/dependency clients compatible.
type modelCenterDashboardReader interface {
	Dashboard(context.Context) (integration.Dashboard, error)
	ModelFiles(context.Context, string, string, string) (integration.FilesPage, error)
}

func (s *server) dashboardReader() (modelCenterDashboardReader, error) {
	c, err := s.modelCenter()
	if err != nil {
		return nil, err
	}
	reader, ok := c.(modelCenterDashboardReader)
	if !ok {
		return nil, errors.New("center_dashboard_unavailable")
	}
	return reader, nil
}
func modelCenterReadError(w http.ResponseWriter, err error) {
	code, message := modelCenterDiagnostic(err)
	modelCenterError(w, http.StatusServiceUnavailable, code, message)
}
func (s *server) handleModelCenterReport(w http.ResponseWriter, r *http.Request) {
	if !modelCenterRequest(w, r, http.MethodGet) {
		return
	}
	client, err := s.modelCenter()
	if err != nil {
		modelCenterReadError(w, err)
		return
	}
	reader, ok := client.(interface {
		Report(context.Context) (integration.Report, error)
	})
	if !ok {
		modelCenterReadError(w, errors.New("center_report_unavailable"))
		return
	}
	value, err := reader.Report(r.Context())
	if err != nil {
		modelCenterReadError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}

func (s *server) handleModelCenterDashboard(w http.ResponseWriter, r *http.Request) {
	if !modelCenterRequest(w, r, http.MethodGet) {
		return
	}
	reader, err := s.dashboardReader()
	if err != nil {
		modelCenterReadError(w, err)
		return
	}
	value, err := reader.Dashboard(r.Context())
	if err != nil {
		modelCenterReadError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}
func (s *server) handleModelCenterFiles(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		modelCenterError(w, http.StatusMethodNotAllowed, "method_not_allowed", "请求方法不支持")
		return
	}
	inventory, model, cursor, err := integration.ParseFilesQuery(r.URL)
	if err != nil {
		modelCenterError(w, http.StatusBadRequest, "request_invalid", "模型文件分页参数无效")
		return
	}
	reader, err := s.dashboardReader()
	if err != nil {
		modelCenterReadError(w, err)
		return
	}
	value, err := reader.ModelFiles(r.Context(), inventory, model, cursor)
	if err != nil {
		modelCenterReadError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}

// modelCenterOperationReader is implemented by the external-center client; the
// optional type assertion keeps older fakes in tests working.
type modelCenterOperationReader interface {
	StartScan(context.Context) (integration.Operation, error)
	Operation(context.Context, string) (integration.Operation, error)
}

func (s *server) operationReader() (modelCenterOperationReader, error) {
	client, err := s.modelCenter()
	if err != nil {
		return nil, err
	}
	reader, ok := client.(modelCenterOperationReader)
	if !ok {
		return nil, errors.New("center_operations_unavailable")
	}
	return reader, nil
}

// handleModelCenterScan starts a center-side rescan. The admin client polls
// /api/model-center/operation until the job stops running.
func (s *server) handleModelCenterScan(w http.ResponseWriter, r *http.Request) {
	if !modelCenterRequest(w, r, http.MethodPost) {
		return
	}
	reader, err := s.operationReader()
	if err != nil {
		modelCenterReadError(w, err)
		return
	}
	operation, err := reader.StartScan(r.Context())
	if err != nil {
		modelCenterReadError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, operation)
}

func (s *server) handleModelCenterOperation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		modelCenterError(w, http.StatusMethodNotAllowed, "method_not_allowed", "请求方法不支持")
		return
	}
	query := r.URL.Query()
	if len(query) != 1 || len(query["id"]) != 1 {
		modelCenterError(w, http.StatusBadRequest, "request_invalid", "操作查询只接受一个 id 参数")
		return
	}
	reader, err := s.operationReader()
	if err != nil {
		modelCenterReadError(w, err)
		return
	}
	operation, err := reader.Operation(r.Context(), query.Get("id"))
	if err != nil {
		modelCenterReadError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, operation)
}

func (s *server) handleModelCapabilities(w http.ResponseWriter, r *http.Request) {
	if !modelCenterRequest(w, r, http.MethodGet) {
		return
	}
	client, err := s.modelCenter()
	reader, ok := client.(interface {
		RuntimeCapabilities(context.Context) (integration.RuntimeCapabilities, error)
	})
	if err == nil && ok {
		value, readErr := reader.RuntimeCapabilities(r.Context())
		if readErr != nil {
			modelCenterReadError(w, readErr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"custom_url_model_configurable":  false,
			"center_runtime_query_supported": true,
			"runtime_capabilities":           value,
			"reason":                         "运行能力仅表示可尝试执行，实际推理证据独立返回；管理版不发起模型推理。",
		})
		return
	}
	if err != nil {
		modelCenterReadError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"custom_url_model_configurable":  false,
		"center_runtime_query_supported": false,
		"center_inference_available":     false,
		"reason":                         "当前连接不支持运行能力查询，推理状态未验证；不会自动切换到云端。",
	})
}

func modelCenterRequest(w http.ResponseWriter, r *http.Request, method string) bool {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != method {
		w.Header().Set("Allow", method)
		modelCenterError(w, http.StatusMethodNotAllowed, "method_not_allowed", "请求方法不支持")
		return false
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		modelCenterError(w, http.StatusBadRequest, "request_invalid", "中心接口不接受 URL、路径或查询参数")
		return false
	}
	return true
}

func modelCenterError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

// Only stable diagnostics cross the engine API, never raw OS errors or paths.
func modelCenterDiagnostic(err error) (string, string) {
	if errors.Is(err, integration.ErrUnsupported) {
		return "center_platform_unsupported", "当前平台不支持可信模型中心集成"
	}
	if errors.Is(err, context.Canceled) {
		return "center_start_cancelled", "模型中心请求已取消，可再次尝试"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "center_start_timeout", "模型中心确认超时，可再次尝试"
	}
	for _, item := range []struct{ code, message string }{
		{"center_unbuilt", "缺少受信中心或交付摘要，尚未交付；请完成显式构建"},
		{"center_missing", "模型中心二进制未安装"},
		{"center_port_conflict", "模型中心端口被占用，未连接占用程序"},
		{"center_identity_mismatch", "模型中心身份不匹配，未连接或打开"},
		{"center_identity_unconfirmed", "模型中心身份未确认，请点击打开中心确认"},
		{"center_start_timeout", "模型中心启动确认超时，可再次尝试"},
		{"center_start_failed", "模型中心启动失败，可再次尝试"},
	} {
		if strings.HasPrefix(err.Error(), item.code) {
			return item.code, item.message
		}
	}
	return "center_unavailable", "模型中心未运行或无法确认；请检查交付组件后重试"
}

func (s *server) handleModelCenterStatus(w http.ResponseWriter, r *http.Request) {
	if !modelCenterRequest(w, r, http.MethodGet) {
		return
	}
	state, err := s.modelCenterStatus(r.Context())
	state.URL = "" // Only explicit, healthy open returns a browser target.
	message := "中心在线状态不代表模型推理通过，请查询独立运行能力与推理证据"
	label := "degraded"
	if err != nil {
		state.Reason, message = modelCenterDiagnostic(err)
	} else if state.IdentityState == "confirmed" && state.ProcessState == "running" && (state.HealthState == "ready" || state.HealthState == "healthy") && state.UIAssetsReady {
		label = "pass"
	}
	writeJSON(w, http.StatusOK, struct {
		integration.Status
		Result  string `json:"status"`
		Message string `json:"message"`
	}{state, label, message})
}

func modelCenterRootURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || u.Path != "/" || u.RawPath != "" {
		return "", errors.New("center_identity_mismatch")
	}
	ip := net.ParseIP(u.Hostname())
	port, err := strconv.Atoi(u.Port())
	if err != nil || ip == nil || !ip.IsLoopback() || port < 1 || port > 65535 {
		return "", errors.New("center_identity_mismatch")
	}
	canonical := "http://" + net.JoinHostPort(ip.String(), strconv.Itoa(port)) + "/"
	if raw != canonical {
		return "", errors.New("center_identity_mismatch")
	}
	return canonical, nil
}

func (s *server) handleModelCenterOpen(w http.ResponseWriter, r *http.Request) {
	if !modelCenterRequest(w, r, http.MethodPost) {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
	if err != nil {
		modelCenterError(w, http.StatusRequestEntityTooLarge, "request_invalid", "请求体超过 8192 字节或无法读取")
		return
	}
	body = bytes.TrimSpace(body)
	var request struct{}
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if len(body) == 0 || body[0] != '{' || d.Decode(&request) != nil {
		modelCenterError(w, http.StatusBadRequest, "request_invalid", "打开中心仅接受空 JSON 对象，不接受路径、命令或 URL")
		return
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		modelCenterError(w, http.StatusBadRequest, "request_invalid", "请求须仅包含一个空 JSON 对象")
		return
	}
	c, err := s.modelCenter()
	var state integration.Status
	if err == nil {
		state, err = c.EnsureRunning(r.Context())
	}
	if err == nil {
		if state.IdentityState != "confirmed" || state.ProcessState != "running" || !state.UIAssetsReady || (state.HealthState != "ready" && state.HealthState != "healthy" && state.HealthState != "degraded" && state.HealthState != "read_only") {
			err = errors.New("center_identity_unconfirmed")
		} else {
			// The external center has no built-in web UI and reports no URL; an empty
			// value is a confirmed status. A reported URL is still validated strictly,
			// because a malformed one means the client is talking to the wrong thing.
			if state.URL != "" {
				state.URL, err = modelCenterRootURL(state.URL)
			}
		}
	}
	if err != nil {
		code, message := modelCenterDiagnostic(err)
		modelCenterError(w, http.StatusServiceUnavailable, code, message)
		return
	}
	writeJSON(w, http.StatusOK, state)
}
