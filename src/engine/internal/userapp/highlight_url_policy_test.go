package userapp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"fengshen-slicer/generation_server/highlight/secret"
	"testing"

	"fengshen-slicer/engine/internal/user/config"
)

func TestURLPolicySaveProtection(t *testing.T) {
	s := newHighlightTaskTestServer(t)
	original := config.DefaultHighlightConfig()
	original.Version = 8
	original.Scoring.BaseURL = "http://127.0.0.1:12345/noncanonical/"
	original.SecretRevision = "missing-secret"
	raw, _ := json.Marshal(original)
	if err := os.WriteFile(s.highlightManager().Path(), raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, patch := range []string{
		`{"config":{"scoring":{"model":"new"}}}`,
		`{"config":{"scoring":{"base_url":"http://127.0.0.1:5555/v1"}}}`,
		`{"config":{"scoring":{"timeout_sec":30}}}`,
		`{"config":{"model_execution":"cloud"}}`,
		`{"config":{"local_vision":{"enabled":true}}}`,
		`{"api_key":"secret-new"}`, `{"local_vision_api_key":"vision-new"}`,
		`{"config":{"secret_revision":""}}`,
		`{"config":{"secret_revision":"injected-revision"}}`,
		`{"config":{"local_vision":{"secret_revision":"injected-vision"}}}`,
	} {
		w := httptest.NewRecorder()
		s.handlePutHighlightConfig(w, httptest.NewRequest(http.MethodPut, "/api/highlight-config", strings.NewReader(patch)))
		if w.Code != 422 || !strings.Contains(w.Body.String(), "custom_model_url_disabled") {
			t.Fatalf("%s: %d %s", patch, w.Code, w.Body.String())
		}
		after, _ := os.ReadFile(s.highlightManager().Path())
		if string(after) != string(raw) {
			t.Fatal("rejected save changed public config")
		}
	}
	w := httptest.NewRecorder()
	s.handlePutHighlightConfig(w, httptest.NewRequest(http.MethodPut, "/api/highlight-config", strings.NewReader(`{"config":{"local":{"subtitle_enabled":false}}}`)))
	if w.Code != 200 {
		t.Fatalf("unrelated partial save: %d %s", w.Code, w.Body.String())
	}
	var saved highlightConfigEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Config.Scoring != original.Scoring || saved.Config.SecretRevision != original.SecretRevision || saved.Config.LocalVision != original.LocalVision {
		t.Fatal("hidden config changed")
	}
}

func TestURLPolicyCreationGate(t *testing.T) {
	s := newHighlightTaskTestServer(t)
	w := httptest.NewRecorder()
	s.handleTaskCreate(w, httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(`{"task_mode":"highlight","src_dir":"episodes","episode_regex":"(.*)","target":1,"params_json":"old snapshot"}`)))
	if w.Code != 422 || !strings.Contains(w.Body.String(), "center_inference_unavailable") || !strings.Contains(w.Body.String(), "中心本期仅提供盘点") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if n, _ := s.taskDB.CountTasks(); n != 0 {
		t.Fatal("blocked creation wrote task")
	}
	if _, err := os.Stat(s.taskRoot()); !os.IsNotExist(err) {
		t.Fatalf("blocked creation made workspace: %v", err)
	}
}

// Historical fixtures exercise secret/snapshot compatibility below the disabled API.
func saveHistoricalHighlightForTest(t *testing.T, s *server, w *httptest.ResponseRecorder, body []byte) {
	t.Helper()
	var request highlightConfigEnvelope
	if err := json.Unmarshal(body, &request); err != nil {
		t.Fatal(err)
	}
	saved, set, visionSet, err := s.highlightManager().SaveWithKeys(context.Background(), request.Config, request.APIKey, request.LocalVisionAPIKey)
	if err != nil {
		writeHighlightConfigError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, maskHighlightConfig(saved, set, visionSet))
}

func TestURLPolicySupportedCloudAndHistoricalEndpoint(t *testing.T) {
	s := newHighlightTaskTestServer(t)
	original := config.DefaultHighlightConfig()
	original.Version = 9
	original.ModelExecution, original.ScoreRoute = "cloud", "highlight_api"
	original.Scoring.Provider, original.Scoring.Model = "volcano", "ep-existing"
	original.Scoring.BaseURL = "https://historical.invalid/custom/"
	// A hidden malformed vision group must neither block nor be normalized by a cloud save.
	original.LocalVision.BaseURL, original.LocalVision.TimeoutSec = "historical-invalid", 0
	raw, _ := json.Marshal(original)
	if err := os.WriteFile(s.highlightManager().Path(), raw, 0600); err != nil {
		t.Fatal(err)
	}
	patch := `{"config":{"scoring":{"model":"ep-updated","timeout_sec":37}}}`
	w := httptest.NewRecorder()
	s.handlePutHighlightConfig(w, httptest.NewRequest(http.MethodPut, "/api/highlight-config", strings.NewReader(patch)))
	if w.Code != 200 {
		t.Fatalf("cloud update: %d %s", w.Code, w.Body.String())
	}
	current, err := s.highlightManager().LoadPublic()
	if err != nil || current.Scoring.Model != "ep-updated" || current.Scoring.TimeoutSec != 37 || current.Scoring.BaseURL != original.Scoring.BaseURL || current.LocalVision != original.LocalVision {
		t.Fatalf("cloud history changed: %+v %v", current, err)
	}
	before, _ := os.ReadFile(s.highlightManager().Path())
	for _, patch := range []string{`{"config":{"scoring":{"base_url":"https://arbitrary.invalid/v1"}}}`, `{"config":{"model_execution":"local","score_route":"loopback","scoring":{"provider":"local"}}}`, `{"config":{"local_vision":{"model":"new"}}}`, `{"local_vision_api_key":"new-secret"}`} {
		w = httptest.NewRecorder()
		s.handlePutHighlightConfig(w, httptest.NewRequest(http.MethodPut, "/api/highlight-config", strings.NewReader(patch)))
		if w.Code != 422 || !strings.Contains(w.Body.String(), "custom_model_url_disabled") {
			t.Fatalf("cloud protection: %d %s", w.Code, w.Body.String())
		}
		after, _ := os.ReadFile(s.highlightManager().Path())
		if string(after) != string(before) {
			t.Fatal("rejection changed config")
		}
	}
}

func TestURLPolicyCopyCannotSupplySnapshot(t *testing.T) {
	s := newHighlightTaskTestServer(t)
	public := config.DefaultHighlightConfig()
	public.SecretRevision, public.LocalVision.SecretRevision = "unavailable-secret", "unavailable-vision"
	raw, _ := json.Marshal(public)
	if err := os.WriteFile(s.highlightManager().Path(), raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, runNow := range []bool{false, true} {
		body, _ := json.Marshal(map[string]any{"task_mode": "highlight", "src_dir": "episodes", "target": 1, "run_now": runNow, "params_json": `{"model_execution":"cloud"}`, "highlight_execution": map[string]string{"model_execution": "cloud"}})
		w := httptest.NewRecorder()
		s.handleTaskCreate(w, httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(string(body))))
		if w.Code != 422 || !strings.Contains(w.Body.String(), "center_inference_unavailable") {
			t.Fatalf("copy bypass: %d %s", w.Code, w.Body.String())
		}
	}
	if n, _ := s.taskDB.CountTasks(); n != 0 {
		t.Fatal("copy created task")
	}
	after, _ := os.ReadFile(s.highlightManager().Path())
	if string(after) != string(raw) {
		t.Fatal("gate migrated public config")
	}
	cap := CurrentModelCapabilities()
	if cap.CustomURLModelConfigurable || cap.CenterInferenceAvailable {
		t.Fatal("capabilities must remain disabled")
	}
}

func TestURLPolicyCloudProviderServerManagedSecrets(t *testing.T) {
	for _, tc := range []struct {
		name, oldRevision, nextRevision, key string
		changeProvider                       bool
		want                                 int
	}{
		{"cloud switch without local key", "", "", "", true, 200},
		{"cloud switch cannot submit key", "", "", "new-cloud-key", true, 422},
		{"cloud switch cannot inject revision", "", "another-secret", "", true, 422},
		{"same provider cannot inject revision", "", "another-secret", "", false, 422},
		{"historical reference cannot follow provider", "historical-secret", "historical-secret", "", true, 422},
		{"historical reference cannot be cleared", "historical-secret", "", "", true, 422},
		{"unrelated save retains historical reference", "historical-secret", "historical-secret", "", false, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newHighlightTaskTestServer(t)
			s.highlightSecrets = secret.NewMemorySecretStore()
			if os.PathSeparator == '\\' {
				s.highlightSecrets = secret.NewSecretStore(filepath.Join(s.exeDir, "highlight-secrets"))
			}
			s.highlightConfig = config.NewHighlightConfigManager(s.exeDir, s.highlightSecrets)
			ctx := context.Background()
			for _, revision := range []string{"historical-secret", "another-secret"} {
				if err := s.highlightSecrets.Put(ctx, revision, []byte(revision+"-key")); err != nil {
					t.Fatal(err)
				}
			}
			old := config.DefaultHighlightConfig()
			old.Version = 4
			old.ModelExecution, old.ScoreRoute = "cloud", "highlight_api"
			old.Scoring = config.HighlightScoringCfg{Provider: "volcano", BaseURL: "https://historical.invalid/custom/", Model: "ep-existing", TimeoutSec: 120}
			old.SecretRevision = tc.oldRevision
			before, _ := json.Marshal(old)
			if err := os.WriteFile(s.highlightManager().Path(), before, 0600); err != nil {
				t.Fatal(err)
			}
			next := old
			next.Local.SubtitleEnabled = !old.Local.SubtitleEnabled
			next.SecretRevision = tc.nextRevision
			if tc.changeProvider {
				next.Scoring.Provider, next.Scoring.Model = "deepseek", "deepseek-chat"
			}
			body, _ := json.Marshal(highlightConfigEnvelope{Config: next, APIKey: tc.key})
			w := httptest.NewRecorder()
			s.routes().ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/highlight-config", bytes.NewReader(body)))
			if w.Code != tc.want {
				t.Fatalf("save: %d %s", w.Code, w.Body.String())
			}
			after, err := os.ReadFile(s.highlightManager().Path())
			if err != nil {
				t.Fatal(err)
			}
			if tc.want != 200 {
				if !bytes.Equal(before, after) {
					t.Fatal("rejection rewrote historical config")
				}
			} else {
				var saved highlightConfigEnvelope
				if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
					t.Fatal(err)
				}
				if saved.Config.Version != old.Version+1 || saved.Config.Scoring != next.Scoring || saved.Config.SecretRevision != old.SecretRevision || saved.Config.LocalVision != old.LocalVision {
					t.Fatalf("cloud save changed protected history: %+v", saved)
				}
			}
			plain, err := s.highlightSecrets.Get(ctx, "historical-secret")
			if err != nil || string(plain) != "historical-secret-key" {
				t.Fatalf("historical secret changed: %v", err)
			}
			clear(plain)
		})
	}
}
