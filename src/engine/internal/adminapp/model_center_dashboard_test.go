package adminapp

import (
	"context"
	"encoding/json"
	"errors"
	integration "fengshen-slicer/engine/modelclient"
	"net/http/httptest"
	"strings"
	"testing"
)

type dashboardAPIFake struct {
	centerAPIFake
	dashboard                 integration.Dashboard
	page                      integration.FilesPage
	dashboardCalls, fileCalls int
	inventory, model, cursor  string
}

func (f *dashboardAPIFake) Dashboard(context.Context) (integration.Dashboard, error) {
	f.dashboardCalls++
	return f.dashboard, f.err
}
func (f *dashboardAPIFake) ModelFiles(_ context.Context, i, m, c string) (integration.FilesPage, error) {
	f.fileCalls++
	f.inventory, f.model, f.cursor = i, m, c
	return f.page, f.err
}
func TestModelCenterDashboardRequestsAndForwarding(t *testing.T) {
	f := &dashboardAPIFake{dashboard: integration.Dashboard{Schema: 1, InstanceID: "instance", Build: "build", State: json.RawMessage(`{"catalog":[]}`), Inventory: json.RawMessage(`null`), LastCompleteInventory: json.RawMessage(`null`), Components: json.RawMessage(`[]`)}, page: integration.FilesPage{Schema: 1, InstanceID: "instance", Build: "build", Files: json.RawMessage(`[{"id":"file"}]`), NextCursor: "next"}}
	h := centerAPIMux(&server{modelCenterClient: f})
	base := "/api/model-center/model-files?inventory_id=" + strings.Repeat("a", 32) + "&model_id=seed-vc&cursor=page-1"
	for _, tc := range []struct {
		method, path string
		code         int
	}{
		{"HEAD", "/api/model-center/dashboard", 405}, {"POST", "/api/model-center/dashboard", 405}, {"GET", "/api/model-center/dashboard?", 400}, {"GET", "/api/model-center/dashboard?url=x", 400},
		{"HEAD", base, 405}, {"POST", base, 405}, {"GET", "/api/model-center/model-files", 400}, {"GET", base + "&limit=200", 400}, {"GET", base + "&model_id=other", 400}, {"GET", base + "&cursor=other", 400}, {"GET", base + "%2Fescape", 400}, {"GET", "/api/model-center/model-files?inventory_id=bad&model_id=seed-vc", 400},
	} {
		w := centerAPIRequest(h, tc.method, tc.path, "")
		if w.Code != tc.code {
			t.Error(tc, w.Code, w.Body.String())
		}
	}
	if f.dashboardCalls != 0 || f.fileCalls != 0 {
		t.Fatal("invalid requests reached client")
	}
	for _, tc := range []struct {
		path  string
		value any
	}{{"/api/model-center/dashboard", f.dashboard}, {base, f.page}} {
		w := centerAPIRequest(h, "GET", tc.path, "")
		want, _ := json.Marshal(tc.value)
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != string(want) || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Code, w.Body.String(), string(want))
		}
	}
	if f.inventory != strings.Repeat("a", 32) || f.model != "seed-vc" || f.cursor != "page-1" || f.dashboardCalls != 1 || f.fileCalls != 1 || f.open.Load() != 0 || f.inspect.Load() != 0 || f.snapshots.Load() != 0 {
		t.Fatal("wrong forwarding or process launch", f)
	}
	f.err = errors.New("OS failure C:/private/token-secret")
	for _, path := range []string{"/api/model-center/dashboard", base} {
		w := centerAPIRequest(h, "GET", path, "")
		if w.Code != 503 || strings.Contains(w.Body.String(), "private") || !strings.Contains(w.Body.String(), "center_unavailable") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if f.open.Load() != 0 {
		t.Fatal("failure started center")
	}
	old := &centerAPIFake{}
	w := centerAPIRequest(centerAPIMux(&server{modelCenterClient: old}), "GET", "/api/model-center/dashboard", "")
	if w.Code != 503 || old.open.Load() != 0 {
		t.Fatal("optional capability failure", w.Code)
	}
}

type reportAPIFake struct {
	centerAPIFake
	report integration.Report
	calls  int
}

func (f *reportAPIFake) Report(context.Context) (integration.Report, error) {
	f.calls++
	return f.report, f.err
}
func TestModelCenterReportForwardsWithoutLocalDiscovery(t *testing.T) {
	f := &reportAPIFake{report: integration.Report{Dashboard: integration.Dashboard{Schema: 1, InstanceID: "center-owned"}, Models: json.RawMessage(`[{"id":"local-text","exists":null}]`), Summary: integration.ModelSummary{Total: 1, Unknown: 1}}}
	h := centerAPIMux(&server{modelCenterClient: f})
	for _, tc := range []struct {
		method, path string
		code         int
	}{
		{"POST", "/api/model-center/report", 405}, {"HEAD", "/api/model-center/report", 405},
		{"GET", "/api/model-center/report?path=W:/", 400}, {"GET", "/api/model-center/report?", 400},
	} {
		if w := centerAPIRequest(h, tc.method, tc.path, ""); w.Code != tc.code {
			t.Fatal(tc, w.Code)
		}
	}
	if f.calls != 0 {
		t.Fatal("invalid request forwarded")
	}
	w := centerAPIRequest(h, "GET", "/api/model-center/report", "")
	want, _ := json.Marshal(f.report)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != string(want) || f.calls != 1 || f.open.Load() != 0 || f.snapshots.Load() != 0 || f.inspect.Load() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	f.err = errors.New("private filesystem error W:/secret")
	w = centerAPIRequest(h, "GET", "/api/model-center/report", "")
	if w.Code != 503 || strings.Contains(w.Body.String(), "secret") {
		t.Fatal(w.Code, w.Body.String())
	}
	auth := (&server{localToken: "private", modelCenterClient: f}).routes()
	if w := centerAPIRequest(auth, "GET", "/api/model-center/report", ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
}

func TestModelCenterDashboardInheritsAuthentication(t *testing.T) {
	f := &dashboardAPIFake{}
	h := (&server{localToken: "private", modelCenterClient: f}).routes()
	for _, path := range []string{"/api/model-center/dashboard", "/api/model-center/model-files?inventory_id=" + strings.Repeat("a", 32) + "&model_id=seed-vc"} {
		if w := centerAPIRequest(h, "GET", path, ""); w.Code != 401 {
			t.Fatal(path, w.Code)
		}
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("X-Fengshen-Token", "private")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	if f.dashboardCalls != 1 || f.fileCalls != 1 || f.open.Load() != 0 {
		t.Fatal("authentication bypass or launch")
	}
}
