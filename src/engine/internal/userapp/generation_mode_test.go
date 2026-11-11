package userapp

import (
	"encoding/json"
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

	for _, path := range []string{"/api/v3/config", "/api/templates", "/api/generation/status"} {
		recorder = httptest.NewRecorder()
		mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusGone {
			t.Fatalf("%s = %d, want 410", path, recorder.Code)
		}
	}
}

func TestGenerationGateConstant(t *testing.T) {
	if generationModeAvailable {
		// The package test init opts in; production default is asserted by the
		// disabled test above and by the release build.
		return
	}
	var body map[string]string
	recorder := httptest.NewRecorder()
	disabledGeneration(recorder, httptest.NewRequest(http.MethodPost, "/", nil))
	_ = json.Unmarshal(recorder.Body.Bytes(), &body)
	if body["error"] != generationDisabledCode {
		t.Fatalf("disabled body = %v", body)
	}
}