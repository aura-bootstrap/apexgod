package devapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/dev/highlight"
	"fengshen-slicer/engine/internal/dev/store"
)

func newHighlightTestServer(t *testing.T) *server {
	t.Helper()
	root := t.TempDir()
	secrets := highlight.NewMemorySecretStore()
	s := &server{
		exeDir: root, dataRoot: root, cfgPath: filepath.Join(root, "config.json"),
		hub: newEventHub(), highlightSecrets: secrets,
	}
	s.highlightConfig = highlight.NewConfigManager(root, secrets)
	s.initTaskDB()
	if !s.taskMode {
		t.Fatal("task database unavailable")
	}
	t.Cleanup(func() { s.taskDB.Close() })
	return s
}

func saveHighlightTestConfig(t *testing.T, s *server, key string) highlight.Config {
	t.Helper()
	config := highlight.DefaultConfig()
	config.Scoring.Model = "ep-test-model"
	saved, set, err := s.highlightManager().Save(context.Background(), config, key)
	if err != nil || !set {
		t.Fatalf("save highlight config: set=%v err=%v", set, err)
	}
	return saved
}

// writeHistoricalHighlightArchive 直接落盘历史档案并登记凭据。执行身份收敛后保存
// 入口只产出渠道常量档,历史云端档的回归改为构造快照,不再经保存入口。
func writeHistoricalHighlightArchive(t *testing.T, s *server, public highlight.Config, key string) highlight.Config {
	t.Helper()
	if key != "" {
		if err := s.highlightSecrets.Put(context.Background(), public.SecretRevision, []byte(key)); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := json.Marshal(public)
	if err != nil {
		t.Fatal(err)
	}
	seedHighlightConfigJSON(t, s, raw)
	return public
}

func TestHighlightConfigAPIKeyLifecycleAndLeakGuard(t *testing.T) {
	s := &server{dataRoot: t.TempDir(), hub: newEventHub(), highlightSecrets: highlight.NewMemorySecretStore()}
	s.highlightConfig = highlight.NewConfigManager(s.dataRoot, s.highlightSecrets)

	get := httptest.NewRecorder()
	s.routes().ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/highlight-config", nil))
	if get.Code != http.StatusOK {
		t.Fatalf("GET default: %d %s", get.Code, get.Body.String())
	}
	var initial highlightConfigEnvelope
	if err := json.Unmarshal(get.Body.Bytes(), &initial); err != nil {
		t.Fatal(err)
	}
	if initial.APIKeySet || initial.APIKey != "" || initial.Config.Scoring.Provider != highlight.ProviderLocal {
		t.Fatalf("default response: %+v", initial)
	}
	initial.Config.Scoring.Model = "ep-test-model"
	initial.Config.LocalVision.Enabled = true
	initial.Config.LocalVision.Model = "qwen2.5vl:7b"
	body, _ := json.Marshal(highlightConfigEnvelope{Config: initial.Config, APIKey: "sk-super-secret", LocalVisionAPIKey: "sk-vision-super-secret"})
	put := httptest.NewRecorder()
	saveHistoricalHighlightForTest(t, s, put, body)
	if put.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", put.Code, put.Body.String())
	}
	if strings.Contains(put.Body.String(), "sk-super-secret") || strings.Contains(put.Body.String(), "sk-super") || strings.Contains(put.Body.String(), "sk-vision-super-secret") {
		t.Fatalf("response leaked key or prefix: %s", put.Body.String())
	}
	var saved highlightConfigEnvelope
	if err := json.Unmarshal(put.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if !saved.APIKeySet || !saved.LocalVisionAPIKeySet || saved.APIKey != "" || saved.LocalVisionAPIKey != "" || saved.Config.Version != 1 || saved.Config.SecretRevision == "" || saved.Config.LocalVision.SecretRevision == "" || saved.ConfigRef == nil || saved.ConfigRef.SHA256 != saved.Config.Ref().SHA256 {
		t.Fatalf("saved response: %+v", saved)
	}
	oldRevision := saved.Config.SecretRevision
	oldVisionRevision := saved.Config.LocalVision.SecretRevision

	saved.Config.Scoring.Model = "ep-next-model"
	blankBody, _ := json.Marshal(highlightConfigEnvelope{Config: saved.Config, APIKey: ""})
	blank := httptest.NewRecorder()
	saveHistoricalHighlightForTest(t, s, blank, blankBody)
	var retained highlightConfigEnvelope
	if err := json.Unmarshal(blank.Body.Bytes(), &retained); err != nil {
		t.Fatal(err)
	}
	if blank.Code != http.StatusOK || retained.Config.Version != 2 || retained.Config.SecretRevision != oldRevision || retained.Config.LocalVision.SecretRevision != oldVisionRevision || !retained.LocalVisionAPIKeySet || retained.APIKey != "" || retained.LocalVisionAPIKey != "" {
		t.Fatalf("blank key update: %d %+v", blank.Code, retained)
	}

	invalid := retained.Config
	invalid.Scoring.Provider = highlight.ProviderDeepSeek
	invalid.Scoring.BaseURL = highlight.DeepSeekBaseURL
	invalid.Scoring.Model = "deepseek-chat"
	invalid.Scoring.VisionEnabled = true
	invalidBody, _ := json.Marshal(highlightConfigEnvelope{Config: invalid, APIKey: "sk-should-not-be-written"})
	rejected := httptest.NewRecorder()
	saveHistoricalHighlightForTest(t, s, rejected, invalidBody)
	if rejected.Code != http.StatusUnprocessableEntity || strings.Contains(rejected.Body.String(), "sk-should-not-be-written") {
		t.Fatalf("invalid save: %d %s", rejected.Code, rejected.Body.String())
	}
	current, _, err := s.highlightManager().Load(context.Background())
	if err != nil || current.Version != 2 || current.SecretRevision != oldRevision || current.Scoring.Provider != highlight.ProviderLocal {
		t.Fatalf("failed save partially updated config: %+v err=%v", current, err)
	}
	disk, err := os.ReadFile(s.highlightManager().Path())
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"sk-super-secret", "sk-vision-super-secret", "sk-should-not-be-written", "api_key", "SecretARN", "SecretVersionID"} {
		if strings.Contains(string(disk), forbidden) || strings.Contains(put.Body.String(), forbidden) && forbidden != "api_key" {
			t.Fatalf("secret material %q leaked", forbidden)
		}
	}
}

func TestHighlightTaskCreateGatesAndFixedSnapshot(t *testing.T) {
	s := newHighlightTestServer(t)
	post := func(body string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		s.routes().ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(body)))
		return recorder
	}
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"unknown mode", `{"task_mode":"future"}`, "未知任务模式"},
		{"master", `{"task_mode":"highlight","master_file":"missing.mp4","src_dir":"x","target":1}`, "不支持自定义母版"},
		{"target", `{"task_mode":"highlight","src_dir":"x","target":0}`, "1..9999"},
		{"input", `{"task_mode":"highlight","target":1}`, "剧集目录或显式剧集文件"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := post(tc.body)
			if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), tc.want) {
				t.Fatalf("response=%d %s", response.Code, response.Body.String())
			}
			if count, _ := s.taskDB.CountTasks(); count != 0 {
				t.Fatalf("invalid request wrote %d tasks", count)
			}
		})
	}

	cloud := highlight.DefaultConfig()
	cloud.Version = 1
	cloud.ModelExecution, cloud.ScoreRoute = "cloud", "direct"
	cloud.Scoring.Provider, cloud.Scoring.BaseURL, cloud.Scoring.Model = highlight.ProviderVolcano, highlight.VolcanoBaseURL, "ep-test-model"
	cloud.SecretRevision = "historical-task-revision"
	saved := writeHistoricalHighlightArchive(t, s, cloud, "sk-task-old-secret")
	src := filepath.Join(s.exeDir, "episodes")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	request := map[string]any{
		"task_mode": "highlight", "name": "高光任务", "src_dir": src,
		"episode_regex": `第(\d+)集`, "target": 3, "run_now": false,
	}
	body, _ := json.Marshal(request)
	created := post(string(body))
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	if strings.Contains(created.Body.String(), "sk-task-old-secret") {
		t.Fatal("create response leaked key")
	}
	task, err := s.taskDB.GetTask(1)
	if err != nil {
		t.Fatal(err)
	}
	if task.Mode != store.TaskModeHighlight || task.Target != 3 || task.MasterFile != "" {
		t.Fatalf("task: %+v", task)
	}
	if strings.Contains(task.ParamsJSON, "sk-task-old-secret") || strings.Contains(task.ParamsJSON, "api_key") || !strings.Contains(task.ParamsJSON, saved.SecretRevision) {
		t.Fatalf("unsafe/incomplete snapshot: %s", task.ParamsJSON)
	}
	fromSnapshot, err := cfgFromTask(task)
	if err != nil || len(fromSnapshot.Highlight) == 0 {
		t.Fatalf("snapshot restore: %+v err=%v", fromSnapshot.Highlight, err)
	}
	frozenExec := snapshotHighlightConfig(t, fromSnapshot)
	if frozenExec.Version != saved.Version {
		t.Fatalf("snapshot restore version: %+v", frozenExec)
	}

	updated := saved
	updated.Version++
	updated.Scoring.Model = "ep-global-new"
	updated.SecretRevision = "historical-global-revision"
	writeHistoricalHighlightArchive(t, s, updated, "sk-global-new-secret")
	fromSnapshot, err = cfgFromTask(task)
	if err != nil {
		t.Fatal(err)
	}
	frozenExec = snapshotHighlightConfig(t, fromSnapshot)
	if frozenExec.Scoring.Model != "ep-test-model" || frozenExec.SecretRevision != saved.SecretRevision {
		t.Fatalf("global edit changed task: %+v", frozenExec)
	}
	if err := s.validateHighlightTaskStart(fromSnapshot); err != nil {
		t.Fatalf("fixed old revision should remain usable: %v", err)
	}

	standardBody, _ := json.Marshal(map[string]any{
		"name": "普通", "src_dir": src, "episode_regex": `第(\d+)集`, "target": 2,
	})
	standard := post(string(standardBody))
	if standard.Code != http.StatusCreated {
		t.Fatalf("standard create: %d %s", standard.Code, standard.Body.String())
	}
	standardTask, err := s.taskDB.GetTask(2)
	if err != nil || standardTask.Mode != store.TaskModeStandard || strings.Contains(standardTask.ParamsJSON, `"highlight"`) {
		t.Fatalf("standard snapshot polluted: %+v err=%v", standardTask, err)
	}
}

func TestHighlightRunStateActualPlanZeroAndAnalysis(t *testing.T) {
	s := &server{runs: map[int64]*taskRunState{}, hub: newEventHub()}
	s.runs[7] = &taskRunState{stage: "highlight_score", total: 0}
	recorder := httptest.NewRecorder()
	s.handleV2RunState(recorder, httptest.NewRequest(http.MethodGet, "/api/run/state", nil))
	var analysis map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &analysis); err != nil {
		t.Fatal(err)
	}
	if analysis["actual_plan_total"] != nil || analysis["total"] != float64(0) {
		t.Fatalf("analysis state: %v", analysis)
	}
	zero := 0
	s.runs[7].actualPlanTotal = &zero
	recorder = httptest.NewRecorder()
	s.handleV2RunState(recorder, httptest.NewRequest(http.MethodGet, "/api/run/state", nil))
	var completed map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &completed); err != nil {
		t.Fatal(err)
	}
	if completed["actual_plan_total"] != float64(0) || completed["total"] != float64(0) {
		t.Fatalf("zero plan state: %v", completed)
	}
}
