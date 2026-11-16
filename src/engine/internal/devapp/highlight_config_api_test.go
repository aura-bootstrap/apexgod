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

	"fengshen-slicer/engine/internal/dev/config"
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
	saved, set, err := s.highlightManager().Save(context.Background(), highlight.DefaultConfig(), key)
	if err != nil || !set {
		t.Fatalf("save highlight config: set=%v err=%v", set, err)
	}
	return saved
}

// API 只读密钥状态:明文写入归模型中心,请求携带密钥一律拒绝,响应与磁盘都不得
// 出现密钥或其前缀。
func TestHighlightConfigAPIKeyStatusAndLeakGuard(t *testing.T) {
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
	if initial.APIKeySet || initial.APIKey != "" || initial.Config.ModelExecution != "center" || initial.Config.ScoreRoute != "center" {
		t.Fatalf("default response: %+v", initial)
	}

	for _, tc := range []struct {
		body string
		code int
	}{
		{`{"config":{},"api_key":"sk-super-secret"}`, http.StatusUnprocessableEntity},
		{`{"config":{"scoring":{"model":"ep-test-model"}}}`, http.StatusBadRequest},
		{`{"config":{"local_vision":{"enabled":true}}}`, http.StatusBadRequest},
		{`{"config":{},"local_vision_api_key":"sk-vision-super-secret"}`, http.StatusBadRequest},
	} {
		w := httptest.NewRecorder()
		s.routes().ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/highlight-config", strings.NewReader(tc.body)))
		if w.Code != tc.code {
			t.Fatalf("%s: %d %s", tc.body, w.Code, w.Body.String())
		}
		for _, forbidden := range []string{"sk-super-secret", "sk-super", "sk-vision-super-secret"} {
			if strings.Contains(w.Body.String(), forbidden) {
				t.Fatalf("response leaked key or prefix: %s", w.Body.String())
			}
		}
	}

	// 历史修订只能由管理器登记(模型中心之外的唯一写入面),API 随后只读其状态。
	seeded, set, err := s.highlightManager().Save(context.Background(), highlight.DefaultConfig(), "sk-super-secret")
	if err != nil || !set || seeded.SecretRevision == "" {
		t.Fatalf("seed revision: set=%v err=%v", set, err)
	}
	status := httptest.NewRecorder()
	s.routes().ServeHTTP(status, httptest.NewRequest(http.MethodGet, "/api/highlight-config", nil))
	var saved highlightConfigEnvelope
	if err := json.Unmarshal(status.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if status.Code != http.StatusOK || !saved.APIKeySet || saved.APIKey != "" || saved.Config.Version != 1 ||
		saved.Config.SecretRevision != seeded.SecretRevision || saved.ConfigRef == nil || saved.ConfigRef.SHA256 != saved.Config.Ref().SHA256 {
		t.Fatalf("saved response: %d %+v", status.Code, saved)
	}

	saved.Config.Local.SceneThreshold = 0.42
	blankBody, _ := json.Marshal(highlightConfigEnvelope{Config: saved.Config})
	blank := httptest.NewRecorder()
	s.routes().ServeHTTP(blank, httptest.NewRequest(http.MethodPut, "/api/highlight-config", strings.NewReader(string(blankBody))))
	var retained highlightConfigEnvelope
	if err := json.Unmarshal(blank.Body.Bytes(), &retained); err != nil {
		t.Fatal(err)
	}
	if blank.Code != http.StatusOK || retained.Config.Version != 2 || retained.Config.SecretRevision != seeded.SecretRevision ||
		!retained.APIKeySet || retained.APIKey != "" || retained.Config.Local.SceneThreshold != 0.42 {
		t.Fatalf("blank key update: %d %+v", blank.Code, retained)
	}

	invalid := retained.Config
	invalid.Local.SceneThreshold = 0
	invalidBody, _ := json.Marshal(highlightConfigEnvelope{Config: invalid, APIKey: "sk-should-not-be-written"})
	rejected := httptest.NewRecorder()
	s.routes().ServeHTTP(rejected, httptest.NewRequest(http.MethodPut, "/api/highlight-config", strings.NewReader(string(invalidBody))))
	if rejected.Code != http.StatusUnprocessableEntity || strings.Contains(rejected.Body.String(), "sk-should-not-be-written") {
		t.Fatalf("invalid save: %d %s", rejected.Code, rejected.Body.String())
	}
	current, _, err := s.highlightManager().Load(context.Background())
	if err != nil || current.Version != 2 || current.SecretRevision != seeded.SecretRevision || current.Local.SceneThreshold != 0.42 {
		t.Fatalf("failed save partially updated config: %+v err=%v", current, err)
	}
	disk, err := os.ReadFile(s.highlightManager().Path())
	if err != nil {
		t.Fatal(err)
	}
	// 磁盘不得出现任何密钥字段或明文;响应只允许出现掩码后的空 api_key 字段。
	for _, forbidden := range []string{"sk-super-secret", "sk-vision-super-secret", "sk-should-not-be-written", "api_key", "SecretARN", "SecretVersionID"} {
		if strings.Contains(string(disk), forbidden) {
			t.Fatalf("secret material %q leaked to disk", forbidden)
		}
	}
	for _, forbidden := range []string{"sk-super-secret", "sk-vision-super-secret", "sk-should-not-be-written", "SecretARN", "SecretVersionID"} {
		if strings.Contains(status.Body.String(), forbidden) || strings.Contains(blank.Body.String(), forbidden) {
			t.Fatalf("secret material %q leaked", forbidden)
		}
	}
}

func TestHighlightTaskCreateGatesAndFixedSnapshot(t *testing.T) {
	s, policy, _ := centerCreateFixture(t)
	post := func(body string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		s.routes().ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(body)))
		return recorder
	}
	// 中心契约闸门先于输入门禁:带 model_execution 的请求必须先过身份与策略引用,
	// 因此输入类用例都要携带合法策略引用,才能走到各自的门禁。
	withRef := func(extra map[string]any) string {
		body := map[string]any{"task_mode": "highlight", "model_execution": "center", "export_policy_ref": policy.PolicyRef}
		for key, value := range extra {
			body[key] = value
		}
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"unknown mode", `{"task_mode":"future"}`, "未知任务模式"},
		{"master", withRef(map[string]any{"master_file": "missing.mp4", "src_dir": "x", "target": 1}), "不支持自定义母版"},
		{"target", withRef(map[string]any{"src_dir": "x", "target": 0}), "1..9999"},
		{"input", withRef(map[string]any{"target": 1}), "剧集目录或显式剧集文件"},
		{"legacy identity", `{"task_mode":"highlight","model_execution":"cloud","src_dir":"x","target":1}`, "执行和导出字段仅适用于显式中心高光任务"},
		{"missing policy ref", `{"task_mode":"highlight","model_execution":"center","src_dir":"x","target":1}`, "中心高光任务需要有效的导出策略引用"},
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

	saved, err := s.highlightManager().LoadPublic()
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(s.exeDir, "episodes")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	createBody, _ := json.Marshal(map[string]any{
		"task_mode": "highlight", "model_execution": "center", "name": "高光任务",
		"src_dir": src, "episode_regex": `第(\d+)集`, "target": 3, "run_now": false,
		"export_policy_ref": policy.PolicyRef,
	})
	created := post(string(createBody))
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	task, err := s.taskDB.GetTask(1)
	if err != nil {
		t.Fatal(err)
	}
	if task.Mode != store.TaskModeHighlight || task.Target != 3 || task.MasterFile != "" {
		t.Fatalf("task: %+v", task)
	}
	if strings.Contains(task.ParamsJSON, "api_key") || strings.Contains(task.ParamsJSON, "sk-") {
		t.Fatalf("unsafe snapshot: %s", task.ParamsJSON)
	}
	frozen := decodeCenterSnapshot(t, task.ParamsJSON)
	if frozen.Export.PolicyRef != policy.PolicyRef || frozen.Analysis != saved.Analysis {
		t.Fatalf("frozen contract: %+v", frozen)
	}
	fromSnapshot, err := cfgFromTask(task)
	if err != nil || len(fromSnapshot.Highlight) == 0 {
		t.Fatalf("snapshot restore: %+v err=%v", fromSnapshot.Highlight, err)
	}

	// 全局调参推进版本后,已冻结任务快照逐字节不变。
	edited := saved
	edited.Analysis.MinHighlightScore = 0.42
	editBody, _ := json.Marshal(highlightConfigEnvelope{Config: edited})
	if w := putHighlightPatch(s, string(editBody)); w.Code != http.StatusOK {
		t.Fatalf("global edit: %d %s", w.Code, w.Body.String())
	}
	taskAfter, err := s.taskDB.GetTask(1)
	if err != nil || taskAfter.ParamsJSON != task.ParamsJSON {
		t.Fatalf("global edit rewrote task snapshot: %v", err)
	}
	centerRaw, err := config.CenterHighlightExecutionFromTask(taskAfter.ParamsJSON)
	if err != nil || centerRaw == nil {
		t.Fatalf("center contract lost: %v", err)
	}
	if _, err := highlight.DecodeFrozenCenterExecution(centerRaw); err != nil {
		t.Fatalf("冻结中心契约应仍可启动: %v", err)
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
