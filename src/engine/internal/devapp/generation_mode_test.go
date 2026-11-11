package devapp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func init() {
	// Legacy AI suites are the explicit compatibility opt-in; the disabled-mode
	// tests below flip the switch off for their own lifetime.
	generationModeAvailable = true
}

func withGenerationDisabled(t *testing.T) {
	t.Helper()
	previous := generationModeAvailable
	generationModeAvailable = false
	t.Cleanup(func() { generationModeAvailable = previous })
}

func TestGenerationModeDisabled(t *testing.T) {
	withGenerationDisabled(t)
	s := &server{}
	s.setMode(modeAI)
	mux := s.unifiedRoutes()

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/mode", strings.NewReader(`{"mode":"ai"}`))
	mux.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusGone || !strings.Contains(recorder.Body.String(), generationDisabledCode) {
		t.Fatalf("mode switch ai = %d %s", recorder.Code, recorder.Body.String())
	}

	for _, target := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/tasks"},
		{http.MethodPut, "/api/generation-config"},
		{http.MethodPut, "/api/highlight-config"},
		{http.MethodGet, "/api/templates"},
		{http.MethodPost, "/api/tasks/1/download"},
	} {
		recorder = httptest.NewRecorder()
		mux.ServeHTTP(recorder, httptest.NewRequest(target.method, target.path, strings.NewReader(`{}`)))
		if recorder.Code != http.StatusGone {
			t.Fatalf("%s %s = %d, want 410", target.method, target.path, recorder.Code)
		}
	}
}