package devapp

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/dev/ffmpeg"
)

func TestDiagAPIValidation(t *testing.T) {
	root := t.TempDir()
	s := &server{runner: ffmpeg.NewRunner(filepath.Join(root, "bin")), hub: newEventHub()}

	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/diag", strings.NewReader(body))
		s.routes().ServeHTTP(rec, req)
		return rec
	}

	if rec := post(`{"master_path":`); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid JSON code=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := post(`{"master_path":"a"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing output path code=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := post(`{"master_path":"missing-master.mp4","output_path":"missing-output.mp4"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing files code=%d body=%s", rec.Code, rec.Body.String())
	} else if !strings.Contains(rec.Body.String(), "读取母带文件") {
		t.Fatalf("missing file error lacks stage: %s", rec.Body.String())
	}

	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/diag", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/diag code=%d, want 405", rec.Code)
	}
}
