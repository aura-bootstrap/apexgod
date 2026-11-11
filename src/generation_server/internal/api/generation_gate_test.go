package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"fengshen-slicer/generation_server/contracts"
)

func TestGenerationDisabledRejectsWrites(t *testing.T) {
	server := &Server{}
	server.SetGenerationDisabled(true)
	for _, target := range []struct{ method, path string }{
		{http.MethodPost, "/v1/jobs"},
		{http.MethodPost, "/v1/image-uploads"},
		{http.MethodPost, "/v1/jobs/job_0123456789abcdef0123456789abcdef/cancel"},
	} {
		recorder := httptest.NewRecorder()
		server.ServeHTTP(recorder, httptest.NewRequest(target.method, target.path, strings.NewReader(`{}`)))
		if recorder.Code != http.StatusGone {
			t.Fatalf("%s %s = %d, want 410", target.method, target.path, recorder.Code)
		}
		if !strings.Contains(recorder.Body.String(), string(contracts.CodeGenerationDisabled)) {
			t.Fatalf("%s %s body = %s", target.method, target.path, recorder.Body.String())
		}
	}
}
