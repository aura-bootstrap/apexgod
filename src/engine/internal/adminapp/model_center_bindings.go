package adminapp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	integration "fengshen-slicer/engine/modelclient"
)

// Optional interface preserves the existing read-only status/dependency mocks.
type modelCenterBindingsManager interface {
	Bindings(context.Context) (integration.BindingSnapshot, error)
	PutBinding(context.Context, string, integration.BindingSelection) (integration.BindingSnapshot, error)
	DeleteBinding(context.Context, string, uint64) (integration.BindingSnapshot, error)
}

func modelCenterBindingError(w http.ResponseWriter, err error) {
	var remote *integration.BindingHTTPError
	if errors.As(err, &remote) {
		status := remote.Status
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		code := "center_binding_request_failed"
		switch remote.Code {
		case "center_binding_stale", "center_binding_invalid", "center_binding_store_unavailable", "center_request_invalid", "center_request_too_large", "center_session_expired", "center_session_denied":
			code = remote.Code
		}
		message := "本机中心绑定请求未完成，请检查状态后重试"
		if status == 409 {
			message = "本机绑定或盘点已变化，请刷新后明确重试"
		}
		modelCenterError(w, status, code, message)
		return
	}
	modelCenterReadError(w, err)
}
func (s *server) handleModelCenterBindings(w http.ResponseWriter, r *http.Request) {
	const root = "/api/model-center/bindings"
	w.Header().Set("Cache-Control", "no-store")
	scene := ""
	if r.URL.Path != root {
		scene = strings.TrimPrefix(r.URL.Path, root+"/")
		if _, ok := integration.RuntimeScene(scene); !ok || r.URL.RawPath != "" {
			modelCenterError(w, 400, "request_invalid", "本机场景无效")
			return
		}
	}
	allow := "GET"
	valid := r.Method == http.MethodGet
	if scene != "" {
		allow = "PUT, DELETE"
		valid = r.Method == http.MethodPut || r.Method == http.MethodDelete
	}
	if !valid {
		w.Header().Set("Allow", allow)
		modelCenterError(w, 405, "method_not_allowed", "请求方法不支持")
		return
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		modelCenterError(w, 400, "request_invalid", "绑定接口不接受查询参数")
		return
	}
	defer r.Body.Close()
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, integration.BindingBodyLimit))
	if err != nil {
		modelCenterError(w, 413, "request_invalid", "请求超过64KiB或无法读取")
		return
	}
	var selection integration.BindingSelection
	var revision uint64
	switch r.Method {
	case http.MethodGet:
		if len(raw) != 0 {
			modelCenterError(w, 400, "request_invalid", "读取绑定不接受请求体")
			return
		}
	case http.MethodPut:
		selection, err = integration.DecodeBindingSelection(raw, scene)
	case http.MethodDelete:
		revision, err = integration.DecodeBindingDelete(raw)
	}
	if err != nil {
		modelCenterError(w, 400, "request_invalid", "绑定字段、组成或版本无效")
		return
	}
	client, err := s.modelCenter()
	if err != nil {
		modelCenterBindingError(w, err)
		return
	}
	manager, ok := client.(modelCenterBindingsManager)
	if !ok {
		modelCenterBindingError(w, errors.New("center_bindings_unavailable"))
		return
	}
	var snapshot integration.BindingSnapshot
	switch r.Method {
	case http.MethodGet:
		snapshot, err = manager.Bindings(r.Context())
	case http.MethodPut:
		snapshot, err = manager.PutBinding(r.Context(), scene, selection)
	case http.MethodDelete:
		snapshot, err = manager.DeleteBinding(r.Context(), scene, revision)
	}
	if err != nil {
		modelCenterBindingError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}
