package devapp

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/highlight"
)

const devCenterPolicyRef = `{"kind":"highlight_export","version":7,"sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`

func TestDevCenterCreateContractRejectsBeforeLegacyAndSideEffects(t *testing.T) {
	base := `"task_mode":"highlight","src_dir":"episodes","target":1,"model_execution":"center"`
	for _, tc := range []struct {
		name, body, code string
		status           int
	}{
		{"duration zero", `{` + base + `,"export_duration_sec":0,"export_policy_ref":` + devCenterPolicyRef + `}`, "highlight_export_duration_invalid", 422},
		{"duration fractional", `{` + base + `,"export_duration_sec":37.5,"export_policy_ref":` + devCenterPolicyRef + `}`, "highlight_export_duration_invalid", 422},
		{"invalid target", `{` + strings.Replace(base, `"target":1`, `"target":0`, 1) + `,"export_policy_ref":` + devCenterPolicyRef + `}`, "", 422},
		{"missing policy ref", `{` + base + `}`, "request_invalid", 422},
		{"invalid policy ref", `{` + base + `,"export_policy_ref":{}}`, "request_invalid", 422},
		{"invalid policy kind", `{` + base + `,"export_policy_ref":` + strings.Replace(devCenterPolicyRef, "highlight_export", "candidate", 1) + `}`, "request_invalid", 422},
		{"invalid policy version", `{` + base + `,"export_policy_ref":` + strings.Replace(devCenterPolicyRef, `"version":7`, `"version":0`, 1) + `}`, "request_invalid", 422},
		{"invalid policy hash", `{` + base + `,"export_policy_ref":` + strings.ReplaceAll(devCenterPolicyRef, "aaaa", "zzzz") + `}`, "request_invalid", 422},
		{"unknown field", `{` + base + `,"export_policy_ref":` + devCenterPolicyRef + `,"url":"https://invalid.example"}`, "request_invalid", 400},
		{"nested unknown", `{` + base + `,"export_policy_ref":` + strings.Replace(devCenterPolicyRef, `"kind":`, `"secret":"private","kind":`, 1) + `}`, "request_invalid", 400},
		{"duplicate execution", `{` + base + `,"model_execution":"local"}`, "request_invalid", 400},
		{"duplicate nested", `{` + base + `,"export_policy_ref":` + strings.Replace(devCenterPolicyRef, `"version":7`, `"version":7,"version":8`, 1) + `}`, "request_invalid", 400},
		{"wrong case", `{` + strings.Replace(base, "model_execution", "Model_Execution", 1) + `}`, "request_invalid", 400},
		{"wrong nested case", `{` + base + `,"export_policy_ref":` + strings.Replace(devCenterPolicyRef, "kind", "Kind", 1) + `}`, "request_invalid", 400},
		{"trailing JSON", `{` + base + `} {}`, "request_invalid", 400},
		{"null execution", `{"model_execution":null}`, "request_invalid", 400},
		{"unknown execution", `{"model_execution":"future"}`, "request_invalid", 422},
		{"explicit local", `{"model_execution":"local"}`, "request_invalid", 422},
		{"explicit cloud", `{"model_execution":"cloud"}`, "request_invalid", 422},
		{"explicit empty execution", `{"model_execution":""}`, "request_invalid", 422},
		{"standard center", `{"src_dir":"episodes","episode_regex":"([0-9]+)","model_execution":"center","export_policy_ref":` + devCenterPolicyRef + `}`, "request_invalid", 422},
		{"legacy highlight duration", `{"task_mode":"highlight","src_dir":"episodes","target":1,"export_duration_sec":37}`, "request_invalid", 422},
		{"standard duration", `{"src_dir":"episodes","episode_regex":"([0-9]+)","export_duration_sec":37}`, "request_invalid", 422},
		{"legacy policy", `{"export_policy_ref":` + devCenterPolicyRef + `}`, "request_invalid", 422},
		{"null policy", `{` + base + `,"export_policy_ref":null}`, "request_invalid", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newHighlightTestServer(t)
			// Decode-stage admission must not even construct the legacy config/secret manager.
			s.highlightConfig, s.highlightSecrets = nil, nil
			rr := httptest.NewRecorder()
			s.handleV2TaskCreate(rr, httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(tc.body)))
			if rr.Code != tc.status || (tc.code != "" && !strings.Contains(rr.Body.String(), `"code":"`+tc.code+`"`)) {
				t.Errorf("response = %d %s; want %d %s", rr.Code, rr.Body.String(), tc.status, tc.code)
			}
			assertDevCreateNoEffects(t, s)
		})
	}
}

// 策略阶段拒绝(配置未保存→无合法策略来源):中心准入允许构造本地配置管理器,
// 但不得落任务、建工作根或写全局配置。创建成功路径见 TestCenterCreate*。
func TestDevCenterCreatePolicyStageRejectsUnsavedConfig(t *testing.T) {
	base := `"task_mode":"highlight","src_dir":"episodes","target":1,"model_execution":"center"`
	for _, tc := range []struct{ name, body string }{
		{"valid without duration", `{` + base + `,"export_policy_ref":` + devCenterPolicyRef + `}`},
		{"valid duration", `{` + base + `,"export_duration_sec":37,"export_policy_ref":` + devCenterPolicyRef + `}`},
		{"run now still rejected", `{` + base + `,"run_now":true,"export_policy_ref":` + devCenterPolicyRef + `}`},
		{"minimum duration", `{` + base + `,"export_duration_sec":1,"export_policy_ref":` + devCenterPolicyRef + `}`},
		{"maximum duration", `{` + base + `,"export_duration_sec":900,"export_policy_ref":` + devCenterPolicyRef + `}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newHighlightTestServer(t)
			rr := httptest.NewRecorder()
			s.handleV2TaskCreate(rr, httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(tc.body)))
			if rr.Code != 503 || !strings.Contains(rr.Body.String(), `"code":"highlight_export_policy_missing"`) {
				t.Errorf("response = %d %s; want 503 highlight_export_policy_missing", rr.Code, rr.Body.String())
			}
			if count, err := s.taskDB.CountTasks(); err != nil || count != 0 {
				t.Errorf("task count = %d, err = %v", count, err)
			}
			if _, err := os.Stat(s.taskRoot()); !os.IsNotExist(err) {
				t.Errorf("work root created: %v", err)
			}
			if _, err := os.Stat(s.cfgPath); !os.IsNotExist(err) {
				t.Errorf("global config created: %v", err)
			}
		})
	}
}

func assertDevCreateNoEffects(t *testing.T, s *server) {
	t.Helper()
	if count, err := s.taskDB.CountTasks(); err != nil || count != 0 {
		t.Errorf("task count = %d, err = %v", count, err)
	}
	if _, err := os.Stat(s.taskRoot()); !os.IsNotExist(err) {
		t.Errorf("work root created: %v", err)
	}
	if s.highlightConfig != nil || s.highlightSecrets != nil {
		t.Error("entered legacy config/secret path")
	}
	if _, err := os.Stat(s.cfgPath); !os.IsNotExist(err) {
		t.Errorf("global config created: %v", err)
	}
}

func TestDevCenterCreateInvalidTypes(t *testing.T) {
	for _, field := range []string{"export_duration_sec", "model_execution", "export_policy_ref"} {
		values := []string{`null`, `true`, `[]`, `{}`, `"37"`, `0`, `-1`, `901`, `37.5`, `37.0`, `1e1`}
		for _, value := range values {
			if field == "model_execution" && value == `"37"` {
				continue
			}
			t.Run(field+"="+value, func(t *testing.T) {
				request := map[string]json.RawMessage{
					"task_mode": json.RawMessage(`"highlight"`), "src_dir": json.RawMessage(`"episodes"`), "target": json.RawMessage(`1`),
					"model_execution": json.RawMessage(`"center"`), "export_policy_ref": json.RawMessage(devCenterPolicyRef),
				}
				request[field] = json.RawMessage(value)
				body, _ := json.Marshal(request)
				s := newHighlightTestServer(t)
				s.highlightConfig, s.highlightSecrets = nil, nil
				rr := httptest.NewRecorder()
				s.handleV2TaskCreate(rr, httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(string(body))))
				if rr.Code != 400 && rr.Code != 422 {
					t.Errorf("invalid type admitted: %d %s", rr.Code, rr.Body.String())
				}
				assertDevCreateNoEffects(t, s)
			})
		}
	}
}

func TestDevCenterCreateRejectsOversizeBeforeDecoding(t *testing.T) {
	for _, body := range []string{
		`{"model_execution":"center","name":"` + strings.Repeat("x", maxRequestBytes) + `"}`,
		`{"name":"` + strings.Repeat("x", maxRequestBytes) + `","model_execution":"center"}`,
	} {
		s := newHighlightTestServer(t)
		s.highlightConfig, s.highlightSecrets = nil, nil
		rr := httptest.NewRecorder()
		reader := strings.NewReader(body)
		s.handleV2TaskCreate(rr, httptest.NewRequest(http.MethodPost, "/api/tasks", reader))
		if rr.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("response = %d %s; want 413", rr.Code, rr.Body.String())
		}
		if consumed := int64(len(body)) - int64(reader.Len()); consumed > maxRequestBytes+1 {
			t.Errorf("read %d bytes before enforcing size cap", consumed)
		}
		assertDevCreateNoEffects(t, s)
	}
}

func TestDevCenterStartSkipsSecretManagerAndLegacyFailsClosed(t *testing.T) {
	for name, snapshot := range map[string]highlight.Config{
		"center identity": {ModelExecution: "center", ScoreRoute: "center"},
		"schema2 wrapper": {CenterExecution: &highlight.FrozenCenterExecution{}},
	} {
		t.Run(name, func(t *testing.T) {
			snapshotRaw, marshalErr := json.Marshal(snapshot)
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			s := &server{}
			if err := s.validateHighlightTaskStart(&config.Config{Highlight: snapshotRaw}); err != nil {
				t.Errorf("中心执行档被启动闸门拒绝: %v", err)
			}
			if s.highlightConfig != nil || s.highlightSecrets != nil {
				t.Error("center start entered legacy secret manager")
			}
		})
	}
	// 历史直连/云端档与不完整身份一律 fail-closed,同样不触碰秘密管理器。
	for name, snapshot := range map[string]highlight.Config{
		"local loopback":   {ModelExecution: "local", ScoreRoute: "loopback"},
		"cloud direct":     {ModelExecution: "cloud", ScoreRoute: "direct"},
		"cloud highlight":  {ModelExecution: "cloud", ScoreRoute: "highlight_api"},
		"execution only":   {ModelExecution: "center"},
		"route only":       {ScoreRoute: "center"},
		"missing identity": {},
	} {
		t.Run(name, func(t *testing.T) {
			snapshotRaw, marshalErr := json.Marshal(snapshot)
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			s := &server{}
			err := s.validateHighlightTaskStart(&config.Config{Highlight: snapshotRaw})
			if !errors.Is(err, ErrHighlightLegacySnapshotUnsupported) {
				t.Errorf("got %v; want explicit legacy-unsupported error", err)
			}
			if s.highlightConfig != nil || s.highlightSecrets != nil {
				t.Error("legacy start entered secret manager")
			}
		})
	}
}

func TestDevLegacyCreateSnapshotGolden(t *testing.T) {
	s := newHighlightTestServer(t)
	// Keep historical unknown fields and trailing data semantics for requests
	// without any center/export fields, as well as the exact stored snapshot.
	for _, body := range []string{
		`{"name":"legacy","src_dir":"episodes","episode_regex":"([0-9]+)","target":2}`,
		`{"name":"legacy","src_dir":"episodes","episode_regex":"([0-9]+)","target":2,"old_unknown":true} {}`,
	} {
		rr := httptest.NewRecorder()
		s.handleV2TaskCreate(rr, httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(body)))
		if rr.Code != 201 {
			t.Fatalf("legacy create: %d %s", rr.Code, rr.Body.String())
		}
	}
	first, _ := s.taskDB.GetTask(1)
	second, _ := s.taskDB.GetTask(2)
	if first.ParamsJSON != second.ParamsJSON {
		t.Fatal("historical decoding changed snapshot bytes")
	}
	// 快照固化 task_mode 印记(启动期列/快照交叉校验用),属预期字节变更。
	if mode, present, err := config.SnapshotTaskMode([]byte(first.ParamsJSON)); err != nil || !present || mode != "standard" {
		t.Fatalf("task_mode stamp: %q present=%v err=%v", mode, present, err)
	}
	// 2026-11-19 出厂模板融合关闭;并发属秘方投影外字段,不进入该创建快照。
	// 旧创建请求产生的新快照使用 subtitle.processing.mode;既有历史快照字节不回写。
	var snapshot struct {
		Subtitle map[string]json.RawMessage `json:"subtitle"`
	}
	if err := json.Unmarshal([]byte(first.ParamsJSON), &snapshot); err != nil {
		t.Fatal(err)
	}
	if _, present := snapshot.Subtitle["mode"]; present {
		t.Fatal("新任务快照不得写 subtitle.mode 根字段")
	}
	var processing struct {
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal(snapshot.Subtitle["processing"], &processing); err != nil || processing.Mode != "off" {
		t.Fatalf("新任务快照 subtitle.processing.mode = %q, err=%v", processing.Mode, err)
	}
	const wantSHA256 = "ee546c55338be825720e509c7f41f95afa054a981fbe03e16e876eb3ae180d73"
	if hash := fmt.Sprintf("%x", sha256.Sum256([]byte(first.ParamsJSON))); hash != wantSHA256 {
		t.Fatalf("legacy snapshot hash = %s; want %s\nsnapshot=%s", hash, wantSHA256, first.ParamsJSON)
	}
}
