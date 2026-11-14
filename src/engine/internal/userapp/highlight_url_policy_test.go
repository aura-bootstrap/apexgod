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

	"fengshen-slicer/engine/highlight/secret"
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

func TestURLPolicyHistoricalCloudArchiveIsReadOnlyUntilExplicitRevision(t *testing.T) {
	s := newHighlightTaskTestServer(t)
	original := config.DefaultHighlightConfig()
	original.Version = 9
	original.ModelExecution, original.ScoreRoute = "cloud", "highlight_api"
	original.Scoring.Provider, original.Scoring.Model = "volcano", "ep-existing"
	original.Scoring.BaseURL = "https://historical.invalid/custom/"
	// 隐藏的畸形视觉组既不得阻断读取,也不得被读取归一化。
	original.LocalVision.BaseURL, original.LocalVision.TimeoutSec = "historical-invalid", 0
	raw, _ := json.Marshal(original)
	if err := os.WriteFile(s.highlightManager().Path(), raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, patch := range []string{
		`{"config":{"scoring":{"model":"ep-updated","timeout_sec":37}}}`,
		`{"config":{"scoring":{"base_url":"https://arbitrary.invalid/v1"}}}`,
		`{"config":{"local_vision":{"model":"new"}}}`,
		`{"config":{"analysis_chain":"audio_text_v1"}}`,
		`{"api_key":"new-cloud-key"}`,
		`{"local_vision_api_key":"new-secret"}`,
	} {
		w := httptest.NewRecorder()
		s.handlePutHighlightConfig(w, httptest.NewRequest(http.MethodPut, "/api/highlight-config", strings.NewReader(patch)))
		if w.Code != 422 || !strings.Contains(w.Body.String(), "custom_model_url_disabled") {
			t.Fatalf("%s: %d %s", patch, w.Code, w.Body.String())
		}
		after, _ := os.ReadFile(s.highlightManager().Path())
		if string(after) != string(raw) {
			t.Fatal("拒绝保存改写了历史云端档")
		}
	}
	current, err := s.highlightManager().LoadPublic()
	if err != nil || current.Scoring != original.Scoring || current.LocalVision != original.LocalVision || current.ModelExecution != "cloud" || current.ScoreRoute != "highlight_api" {
		t.Fatalf("历史云端档被读取改写: %+v %v", current, err)
	}
	// 显式修订是唯一出路:身份翻到内置常量,scoring 与视觉开关回到代码默认。
	w := httptest.NewRecorder()
	s.handlePutHighlightConfig(w, httptest.NewRequest(http.MethodPut, "/api/highlight-config", strings.NewReader(`{"config":{"model_execution":"local","score_route":"loopback"}}`)))
	if w.Code != 200 {
		t.Fatalf("显式修订: %d %s", w.Code, w.Body.String())
	}
	var saved highlightConfigEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	defaults := config.DefaultHighlightConfig()
	// 端点身份与视觉开关回到渠道默认,云端秘密修订被丢弃;模型名是调参项,保留。
	if saved.Config.Version != original.Version+1 || saved.Config.ModelExecution != "local" || saved.Config.ScoreRoute != "loopback" ||
		saved.Config.AnalysisChain != defaults.AnalysisChain || saved.Config.LocalVision != defaults.LocalVision ||
		saved.Config.Scoring.Provider != defaults.Scoring.Provider || saved.Config.Scoring.BaseURL != defaults.Scoring.BaseURL ||
		saved.Config.Scoring.VisionEnabled || saved.Config.SecretRevision != "" ||
		saved.Config.Scoring.Model != original.Scoring.Model {
		t.Fatalf("显式修订未收敛到渠道常量: %+v", saved.Config)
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

func TestURLPolicyCloudSecretsStayServerManaged(t *testing.T) {
	for _, tc := range []struct {
		name, nextRevision, key string
		changeProvider          bool
	}{
		{"cloud switch without local key", "", "", true},
		{"cloud switch cannot submit key", "", "new-cloud-key", true},
		{"cloud switch cannot inject revision", "another-secret", "", true},
		{"same provider cannot inject revision", "another-secret", "", false},
		{"unrelated save stays read only", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newHighlightTaskTestServer(t)
			s.highlightSecrets = secret.NewMemorySecretStore()
			if os.PathSeparator == '\\' {
				s.highlightSecrets = secret.NewSecretStore(filepath.Join(s.exeDir, "highlight-secrets"))
			}
			s.highlightConfig = config.NewHighlightConfigManager(s.exeDir, s.highlightSecrets)
			ctx := context.Background()
			if err := s.highlightSecrets.Put(ctx, "another-secret", []byte("another-secret-key")); err != nil {
				t.Fatal(err)
			}
			old := config.DefaultHighlightConfig()
			old.Version = 4
			old.ModelExecution, old.ScoreRoute = "cloud", "highlight_api"
			old.Scoring = config.HighlightScoringCfg{Provider: "volcano", BaseURL: "https://historical.invalid/custom/", Model: "ep-existing", TimeoutSec: 120}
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
			if w.Code != 422 || !strings.Contains(w.Body.String(), "custom_model_url_disabled") {
				t.Fatalf("save: %d %s", w.Code, w.Body.String())
			}
			after, err := os.ReadFile(s.highlightManager().Path())
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("拒绝保存改写了历史云端档: %v", err)
			}
			plain, err := s.highlightSecrets.Get(ctx, "another-secret")
			if err != nil || string(plain) != "another-secret-key" {
				t.Fatalf("本机秘密被改写: %v", err)
			}
			clear(plain)
		})
	}
}
