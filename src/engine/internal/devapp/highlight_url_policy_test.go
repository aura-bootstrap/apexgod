package devapp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/dev/highlight"
)

func TestURLPolicySaveProtection(t *testing.T) {
	s := newHighlightTestServer(t)
	original := highlight.DefaultConfig()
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
	s := newHighlightTestServer(t)
	w := httptest.NewRecorder()
	s.handleV2TaskCreate(w, httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(`{"task_mode":"highlight","src_dir":"episodes","episode_regex":"(.*)","target":1,"params_json":"old snapshot"}`)))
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
	s := newHighlightTestServer(t)
	original := highlight.DefaultConfig()
	original.Version = 9
	original.ModelExecution, original.ScoreRoute = "cloud", "direct"
	original.Scoring.Provider, original.Scoring.Model = "volcano", "ep-existing"
	original.Scoring.BaseURL = "https://historical.invalid/custom"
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
	if err != nil || current.Scoring != original.Scoring || current.LocalVision != original.LocalVision || current.ModelExecution != "cloud" || current.ScoreRoute != "direct" {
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
	defaults := highlight.DefaultConfig()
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
	s := newHighlightTestServer(t)
	public := highlight.DefaultConfig()
	public.SecretRevision, public.LocalVision.SecretRevision = "unavailable-secret", "unavailable-vision"
	raw, _ := json.Marshal(public)
	if err := os.WriteFile(s.highlightManager().Path(), raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, runNow := range []bool{false, true} {
		body, _ := json.Marshal(map[string]any{"task_mode": "highlight", "src_dir": "episodes", "target": 1, "run_now": runNow, "params_json": `{"model_execution":"cloud"}`, "highlight_execution": map[string]string{"model_execution": "cloud"}})
		w := httptest.NewRecorder()
		s.handleV2TaskCreate(w, httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(string(body))))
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

func TestURLPolicyCloudNewKeyCannotChangeProtectedFields(t *testing.T) {
	s := newHighlightTestServer(t)
	old := highlight.DefaultConfig()
	old.Version = 1
	old.ModelExecution, old.ScoreRoute = "cloud", "direct"
	old.Scoring = highlight.ScoringConfig{Provider: "volcano", BaseURL: highlight.VolcanoBaseURL, Model: "ep-existing", TimeoutSec: 120}
	old.SecretRevision = "historical-cloud-revision"
	if err := s.highlightSecrets.Put(context.Background(), old.SecretRevision, []byte("old-cloud-key")); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(old)
	if err := os.WriteFile(s.highlightManager().Path(), before, 0600); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*highlight.Config){
		"vision enabled":  func(c *highlight.Config) { c.LocalVision.Enabled = true },
		"vision endpoint": func(c *highlight.Config) { c.LocalVision.BaseURL = "http://127.0.0.1:5555/v1" },
		"vision model":    func(c *highlight.Config) { c.LocalVision.Model = "new-vision" },
		"vision revision": func(c *highlight.Config) { c.LocalVision.SecretRevision = "another-secret" },
		"local route":     func(c *highlight.Config) { c.ModelExecution, c.ScoreRoute = "local", "loopback" },
		"analysis chain":  func(c *highlight.Config) { c.AnalysisChain = "audio_text_v1" },
		"custom endpoint": func(c *highlight.Config) { c.Scoring.BaseURL = "https://arbitrary.invalid/v1" },
	} {
		t.Run(name, func(t *testing.T) {
			next := old
			next.Scoring.Provider, next.Scoring.Model, next.SecretRevision = "deepseek", "deepseek-chat", ""
			mutate(&next)
			body, _ := json.Marshal(highlightConfigEnvelope{Config: next, APIKey: "new-cloud-key"})
			w := httptest.NewRecorder()
			s.routes().ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/highlight-config", bytes.NewReader(body)))
			if w.Code != 422 || !strings.Contains(w.Body.String(), "custom_model_url_disabled") {
				t.Fatalf("protected field accepted: %d %s", w.Code, w.Body.String())
			}
			after, _ := os.ReadFile(s.highlightManager().Path())
			if !bytes.Equal(before, after) {
				t.Fatal("rejection rewrote config")
			}
		})
	}
}

// Exercise the actual routed handler, public file and immutable secret store,
// not the historical fixture save helper or the policy predicate alone.
func TestURLPolicyCloudProviderSecretLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name, provider, endpoint, key, revision string
	}{
		{"UI cleared revision", "deepseek", "historical", "new-cloud-key", ""},
		{"retained revision", "deepseek", "historical", "new-cloud-key", "old"},
		{"canonical endpoint", "deepseek", highlight.DeepSeekBaseURL, "new-cloud-key", ""},
		{"switch without key", "deepseek", "historical", "", ""},
		{"switch cannot reuse old key", "deepseek", "historical", "", "old"},
		{"whitespace is not new key", "deepseek", "historical", " \t ", ""},
		{"same provider retains key", "volcano", "historical", "", "old"},
		{"same provider rotates key", "volcano", "historical", "new-cloud-key", "old"},
		{"injected stored revision", "deepseek", "historical", "new-cloud-key", "another-secret"},
		{"injected missing revision", "deepseek", "historical", "new-cloud-key", "unknown-secret"},
		{"same provider cannot clear revision", "volcano", "historical", "new-cloud-key", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newHighlightTestServer(t)
			// Use the production encrypted file store on Windows; the shared memory
			// store keeps this handler regression runnable on other platforms too.
			if os.PathSeparator == '\\' {
				s.highlightSecrets = highlight.NewSecretStore(filepath.Join(s.dataRoot, "highlight-secrets"))
				s.highlightConfig = highlight.NewConfigManager(s.dataRoot, s.highlightSecrets)
			}
			ctx := context.Background()
			original := highlight.DefaultConfig()
			original.Version = 1
			original.ModelExecution, original.ScoreRoute = "cloud", "direct"
			original.Scoring = highlight.ScoringConfig{Provider: "volcano", BaseURL: "https://historical.invalid/custom", Model: "ep-existing", TimeoutSec: 120}
			original.SecretRevision = "historical-cloud-revision"
			if err := s.highlightSecrets.Put(ctx, original.SecretRevision, []byte("old-cloud-key")); err != nil {
				t.Fatal(err)
			}
			if err := s.highlightSecrets.Put(ctx, "another-secret", []byte("unrelated-key")); err != nil {
				t.Fatal(err)
			}
			before, err := json.Marshal(original)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(s.highlightManager().Path(), before, 0600); err != nil {
				t.Fatal(err)
			}
			historyRef := original.Ref()
			createBody, _ := json.Marshal(map[string]any{"task_mode": "highlight", "src_dir": s.exeDir, "episode_regex": "(.*)", "target": 1, "run_now": false})
			created := httptest.NewRecorder()
			s.routes().ServeHTTP(created, httptest.NewRequest(http.MethodPost, "/api/tasks", bytes.NewReader(createBody)))
			if created.Code != http.StatusCreated {
				t.Fatalf("create historical task: %d %s", created.Code, created.Body.String())
			}
			historicalTask, err := s.taskDB.GetTask(1)
			if err != nil {
				t.Fatal(err)
			}
			next := original
			next.Scoring.Provider, next.Scoring.Model = tc.provider, "deepseek-chat"
			if tc.endpoint != "historical" {
				next.Scoring.BaseURL = tc.endpoint
			}
			next.SecretRevision = tc.revision
			if tc.revision == "old" {
				next.SecretRevision = original.SecretRevision
			}
			body, _ := json.Marshal(highlightConfigEnvelope{Config: next, APIKey: tc.key})
			w := httptest.NewRecorder()
			s.routes().ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/highlight-config", bytes.NewReader(body)))
			if w.Code != 422 || !strings.Contains(w.Body.String(), "custom_model_url_disabled") {
				t.Fatalf("save: %d %s", w.Code, w.Body.String())
			}
			after, err := os.ReadFile(s.highlightManager().Path())
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("rejected save changed public file: %v", err)
			}
			taskAfter, err := s.taskDB.GetTask(1)
			if err != nil || taskAfter.ParamsJSON != historicalTask.ParamsJSON {
				t.Fatalf("save rewrote historical task snapshot: %v", err)
			}
			frozen, err := cfgFromTask(taskAfter)
			if err != nil || frozen.Highlight == nil || !reflect.DeepEqual(*frozen.Highlight, original) || frozen.Highlight.Ref() != historyRef {
				t.Fatalf("old task config/ref changed: %v", err)
			}
			plain, err := s.highlightManager().ResolveSecret(ctx, *frozen.Highlight)
			if err != nil || string(plain) != "old-cloud-key" || original.Ref() != historyRef {
				t.Fatalf("old snapshot/key changed: %v", err)
			}
			clear(plain)
			for _, secret := range []string{"old-cloud-key", "new-cloud-key", "unrelated-key"} {
				if bytes.Contains(after, []byte(secret)) || strings.Contains(w.Body.String(), secret) {
					t.Fatal("plaintext leaked into public config/response")
				}
			}
		})
	}
}
