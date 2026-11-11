package userapp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	integration "fengshen-slicer/engine/modelclient"
)

type centerAPIFake struct {
	inspect, open, snapshots atomic.Int32
	state                    integration.Status
	err                      error
}

func (f *centerAPIFake) RuntimeCapabilities(context.Context) (integration.RuntimeCapabilities, error) {
	return integration.RuntimeCapabilities{Schema: 1}, f.err
}

func (f *centerAPIFake) Inspect(context.Context) (integration.Status, error) {
	f.inspect.Add(1)
	return f.state, f.err
}
func (f *centerAPIFake) EnsureRunning(context.Context) (integration.Status, error) {
	f.open.Add(1)
	return f.state, f.err
}
func (f *centerAPIFake) Dependencies(context.Context) (integration.DependencySnapshot, error) {
	f.snapshots.Add(1)
	return integration.DependencySnapshot{Schema: 1}, f.err
}
func centerAPIMux(s *server) http.Handler {
	mux := http.NewServeMux()
	s.registerModelCenterRoutes(mux)
	return mux
}
func centerAPIRequest(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}
func centerReady() integration.Status {
	return integration.Status{Installed: true, ProcessState: "running", IdentityState: "confirmed", HealthState: "ready", UIAssetsReady: true, InstanceID: "instance", URL: "http://127.0.0.1:18120/"}
}

func TestModelCenterAPIStrictRequests(t *testing.T) {
	f := &centerAPIFake{state: centerReady()}
	h := centerAPIMux(&server{modelCenterClient: f})
	for _, tc := range []struct {
		method, path, body string
		code               int
	}{
		{"GET", "/api/model-center/open", "{}", 405},
		{"HEAD", "/api/model-center/status", "", 405},
		{"PUT", "/api/model-center/status", "", 405},
		{"POST", "/api/model-center/capabilities", "{}", 405},
		{"POST", "/api/model-center/open?url=http://example.com", "{}", 400},
		{"POST", "/api/model-center/open", "", 400},
		{"POST", "/api/model-center/open", "null", 400},
		{"POST", "/api/model-center/open", "[]", 400},
		{"POST", "/api/model-center/open", "{\"url\":\"http://example.com\"}", 400},
		{"POST", "/api/model-center/open", "{\"path\":\"C:/evil.exe\"}", 400},
		{"POST", "/api/model-center/open", "{} {}", 400},
		{"POST", "/api/model-center/open", "{} garbage", 400},
		{"POST", "/api/model-center/open", "{" + strings.Repeat(" ", 8192) + "}", 413},
	} {
		w := centerAPIRequest(h, tc.method, tc.path, tc.body)
		if w.Code != tc.code {
			t.Errorf("%s %s %q: got %d want %d", tc.method, tc.path, tc.body[:min(len(tc.body), 80)], w.Code, tc.code)
		}
		if tc.code == 405 && w.Header().Get("Allow") == "" {
			t.Error("missing Allow")
		}
	}
	if f.open.Load() != 0 || f.inspect.Load() != 0 {
		t.Fatal("invalid request touched integration")
	}
}

func TestModelCenterAPISharedClientAndEvidence(t *testing.T) {
	f := &centerAPIFake{state: centerReady()}
	s := &server{modelCenterClient: f}
	h := centerAPIMux(s)
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if c, e := s.modelCenter(); e != nil || c != f {
				t.Error("client not retained")
			}
		}()
	}
	wg.Wait()
	w := centerAPIRequest(h, "GET", "/api/model-center/status", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "http://") || !strings.Contains(w.Body.String(), `"status":"pass"`) {
		t.Fatal(w.Body.String())
	}
	w = centerAPIRequest(h, "POST", "/api/model-center/open", " {} \n")
	var out integration.Status
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.URL != f.state.URL {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err := s.modelCenterSnapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.open.Load() != 1 || f.inspect.Load() != 1 || f.snapshots.Load() != 1 {
		t.Fatal("unexpected calls", f.open.Load(), f.inspect.Load(), f.snapshots.Load())
	}
	w = centerAPIRequest(h, "GET", "/api/model-center/capabilities", "")
	var caps map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &caps) != nil || caps["custom_url_model_configurable"] != false || caps["center_inference_available"] != false {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestModelCenterAPIFailureIsDegradedAndSanitized(t *testing.T) {
	f := &centerAPIFake{err: errors.New("center_unbuilt: C:/private/token-secret")}
	h := centerAPIMux(&server{modelCenterClient: f})
	w := centerAPIRequest(h, "GET", "/api/model-center/status", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"degraded"`) || strings.Contains(w.Body.String(), "token-secret") {
		t.Fatal(w.Body.String())
	}
	if f.open.Load() != 0 {
		t.Fatal("status started center")
	}
	w = centerAPIRequest(h, "POST", "/api/model-center/open", "{}")
	if w.Code != 503 || !strings.Contains(w.Body.String(), "center_unbuilt") || strings.Contains(w.Body.String(), "token-secret") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestModelCenterAPIRootURLBoundary(t *testing.T) {
	for _, raw := range []string{"http://127.0.0.1:18120/", "http://[::1]:18120/"} {
		if got, err := modelCenterRootURL(raw); err != nil || got != raw {
			t.Fatal(raw, got, err)
		}
	}
	for _, raw := range []string{"https://127.0.0.1:18120/", "http://localhost:18120/", "http://192.168.1.1:18120/", "http://127.0.0.1:18120", "http://127.0.0.1:18120/api", "http://token@127.0.0.1:18120/", "http://127.0.0.1:18120/?token=secret", "http://127.0.0.1:18120/#token", "http://127.0.0.1:18120/?", "http://127.0.0.1:018120/", "http://127.0.0.1:0/", "http://[::1%25zone]:18120/"} {
		f := &centerAPIFake{state: centerReady()}
		f.state.URL = raw
		w := centerAPIRequest(centerAPIMux(&server{modelCenterClient: f}), "POST", "/api/model-center/open", "{}")
		if w.Code != 503 || strings.Contains(w.Body.String(), raw) {
			t.Fatal(raw, w.Code, w.Body.String())
		}
	}
	f := &centerAPIFake{state: centerReady()}
	f.state.IdentityState = "unconfirmed"
	if w := centerAPIRequest(centerAPIMux(&server{modelCenterClient: f}), "POST", "/api/model-center/open", "{}"); w.Code != 503 {
		t.Fatal(w.Code)
	}
}

func TestModelCenterAPILocalAuthentication(t *testing.T) {
	f := &centerAPIFake{state: centerReady()}
	s := &server{hub: newEventHub(), modelCenterClient: f}
	h := withLocalToken("local-center-token", s.routes())
	for _, path := range []string{"/api/model-center/status", "/api/model-center/open", "/api/model-center/capabilities"} {
		method, body := "GET", ""
		if strings.HasSuffix(path, "/open") {
			method, body = "POST", "{}"
		}
		if w := centerAPIRequest(h, method, path, body); w.Code != 401 {
			t.Fatal(path, w.Code)
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("X-Fengshen-Token", "local-center-token")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
}

// The external center is never "unbuilt": the client always constructs, and a
// missing service degrades the status instead of failing initialization.
func TestModelCenterAPIUnavailableWithoutService(t *testing.T) {
	t.Setenv(integration.BaseURLEnv, "http://127.0.0.1:1")
	s := &server{}
	c, err := s.modelCenter()
	if err != nil || c == nil {
		t.Fatalf("client must build without a running service: %v", err)
	}
	if again, e := s.modelCenter(); again != c || e != err {
		t.Fatal("initialization result not retained")
	}
	w := centerAPIRequest(centerAPIMux(s), "GET", "/api/model-center/status", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"degraded"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "center_unavailable") {
		t.Fatal(w.Body.String())
	}
}
