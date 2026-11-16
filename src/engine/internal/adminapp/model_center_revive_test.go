package adminapp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"fengshen-slicer/engine/internal/shared/centerproc"
	integration "fengshen-slicer/engine/modelclient"
)

// TestModelCenterOpenRevivesOnTransientFailure 中心探测瞬时失败时,open 经
// ensureCenter 按 PID 检查机制(env 地址分支延时重试)恢复后确认,不再直接 503。
func TestModelCenterOpenRevivesOnTransientFailure(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer upstream.Close()
	t.Setenv(integration.BaseURLEnv, upstream.URL)
	s := &server{centerMgr: centerproc.NewManager("admin", t.TempDir(), "", "")}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/model-center/open", strings.NewReader("{}"))
	s.handleModelCenterOpen(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("open after revive: got %d body %s", rec.Code, rec.Body.String())
	}
}