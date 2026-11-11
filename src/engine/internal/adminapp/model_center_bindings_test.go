package adminapp

import (
	"context"
	"net/http"
	"strings"
	"testing"

	integration "fengshen-slicer/engine/modelclient"
)

type adminBindingFake struct {
	centerAPIFake
	calls int
	err   error
}

func (f *adminBindingFake) Bindings(context.Context) (integration.BindingSnapshot, error) {
	f.calls++
	return integration.BindingSnapshot{SchemaVersion: 1, Bindings: map[string]integration.BindingView{}}, f.err
}
func (f *adminBindingFake) PutBinding(context.Context, string, integration.BindingSelection) (integration.BindingSnapshot, error) {
	return f.Bindings(context.Background())
}
func (f *adminBindingFake) DeleteBinding(context.Context, string, uint64) (integration.BindingSnapshot, error) {
	return f.Bindings(context.Background())
}
func TestAdminBindingsStrictProxy(t *testing.T) {
	f := &adminBindingFake{}
	h := centerAPIMux(&server{modelCenterClient: f})
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/api/model-center/bindings", "", 200},
		{"HEAD", "/api/model-center/bindings", "", 405},
		{"POST", "/api/model-center/bindings", "{}", 405},
		{"GET", "/api/model-center/bindings?", "", 400},
		{"GET", "/api/model-center/bindings", "{}", 400},
		{"GET", "/api/model-center/bindings/highlight.score", "", 405},
		{"DELETE", "/api/model-center/bindings/unknown", `{"expected_revision":0}`, 400},
		{"DELETE", "/api/model-center/bindings/highlight.score", `{"expected_revision":0,"expected_revision":1}`, 400},
		{"DELETE", "/api/model-center/bindings/highlight.score", `{"expected_revision":null}`, 400},
		{"DELETE", "/api/model-center/bindings/highlight.score", `{"expected_revision":-1}`, 400},
		{"PUT", "/api/model-center/bindings/highlight.score", "{" + strings.Repeat(" ", 65536) + "}", 413},
		{"DELETE", "/api/model-center/bindings/highlight.score", `{"expected_revision":0}`, 200},
	} {
		w := centerAPIRequest(h, tc.method, tc.path, tc.body)
		if w.Code != tc.status {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
	if f.calls != 2 {
		t.Fatal("invalid request reached client", f.calls)
	}
}

type adminRuntimeCapabilityFake struct {
	centerAPIFake
	queries int
}

func (f *adminRuntimeCapabilityFake) RuntimeCapabilities(context.Context) (integration.RuntimeCapabilities, error) {
	f.queries++
	return integration.RuntimeCapabilities{Schema: 1, Capabilities: []integration.RuntimeCapability{{Scene: "highlight.score", State: integration.CapabilityAvailable}}}, nil
}
func TestAdminRuntimeCapabilitiesMetadata(t *testing.T) {
	f := &adminRuntimeCapabilityFake{}
	w := centerAPIRequest(centerAPIMux(&server{modelCenterClient: f}), "GET", "/api/model-center/capabilities", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"center_runtime_query_supported":true`) || !strings.Contains(w.Body.String(), `"state":"available"`) || strings.Contains(w.Body.String(), `"center_inference_available":true`) || strings.Contains(w.Body.String(), "inventory-only") || f.queries != 1 || f.open.Load() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestAdminBindingsConflict(t *testing.T) {
	f := &adminBindingFake{err: &integration.BindingHTTPError{Status: 409, Code: "center_binding_stale"}}
	w := centerAPIRequest(centerAPIMux(&server{modelCenterClient: f}), http.MethodDelete, "/api/model-center/bindings/highlight.score", `{"expected_revision":2}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "center_binding_stale") || f.calls != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
}
