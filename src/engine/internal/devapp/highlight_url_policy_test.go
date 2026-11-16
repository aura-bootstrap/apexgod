package devapp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/dev/highlight"
)

// historicalHighlightArchive 构造一份已删子域仍在盘上的历史云端档。执行身份收敛
// 后保存入口只产出 center 档,历史档只能由磁盘字节构造,不经任何保存路径。
func historicalHighlightArchive(t *testing.T, version int, revision string) []byte {
	t.Helper()
	raw, err := json.Marshal(highlight.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatal(err)
	}
	object["version"], _ = json.Marshal(version)
	object["model_execution"] = json.RawMessage(`"cloud"`)
	object["score_route"] = json.RawMessage(`"direct"`)
	object["secret_revision"], _ = json.Marshal(revision)
	object["scoring"] = json.RawMessage(`{"provider":"volcano","base_url":"https://historical.invalid/custom","model":"ep-existing","timeout_sec":120}`)
	// 隐藏的畸形视觉组既不得阻断读取,也不得被读取归一化。
	object["local_vision"] = json.RawMessage(`{"enabled":true,"base_url":"historical-invalid","model":"qwen2.5vl:7b","timeout_sec":0}`)
	archived, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	return archived
}

func putHighlightPatch(s *server, patch string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.handlePutHighlightConfig(w, httptest.NewRequest(http.MethodPut, "/api/highlight-config", strings.NewReader(patch)))
	return w
}

func TestURLPolicySaveProtection(t *testing.T) {
	s := newHighlightTestServer(t)
	original := highlight.DefaultConfig()
	saved, set, err := s.highlightManager().Save(context.Background(), original, "sk-existing-center")
	if err != nil || !set || saved.SecretRevision == "" {
		t.Fatalf("seed center config: set=%v err=%v", set, err)
	}
	raw := readHighlightConfigJSON(t, s)
	// 已删子域与本机模型路径不再是合法请求键:严格解码直接 400,不进策略判定。
	for _, patch := range []string{
		`{"config":{"scoring":{"model":"new"}}}`,
		`{"config":{"scoring":{"base_url":"http://127.0.0.1:5555/v1"}}}`,
		`{"config":{"scoring":{"timeout_sec":30}}}`,
		`{"config":{"local_vision":{"enabled":true}}}`,
		`{"config":{"local_vision":{"secret_revision":"injected-vision"}}}`,
		`{"local_vision_api_key":"vision-new"}`,
		`{"config":{"local":{"whisper_cli_path":"W:\\private\\whisper.exe"}}}`,
		`{"config":{"local":{"vad_model_path":"W:\\private\\vad.bin"}}}`,
	} {
		w := putHighlightPatch(s, patch)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "高光配置解析失败") {
			t.Fatalf("%s: %d %s", patch, w.Code, w.Body.String())
		}
		if after := readHighlightConfigJSON(t, s); !bytes.Equal(after, raw) {
			t.Fatal("rejected save changed public config")
		}
	}
	// 密钥、秘密修订与渠道常量(链/特征 schema/提示词版本)不接受请求改写。
	for _, patch := range []string{
		`{"api_key":"secret-new"}`,
		`{"config":{"secret_revision":""}}`,
		`{"config":{"secret_revision":"injected-revision"}}`,
		`{"config":{"analysis_chain":"legacy_contact_sheet_v1"}}`,
		`{"config":{"audio_feature_schema":"other_schema"}}`,
		`{"config":{"prompt_version":"other_prompt"}}`,
	} {
		w := putHighlightPatch(s, patch)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "custom_model_url_disabled") {
			t.Fatalf("%s: %d %s", patch, w.Code, w.Body.String())
		}
		if after := readHighlightConfigJSON(t, s); !bytes.Equal(after, raw) {
			t.Fatal("rejected save changed public config")
		}
	}
	w := putHighlightPatch(s, `{"config":{"local":{"subtitle_enabled":false}}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("unrelated partial save: %d %s", w.Code, w.Body.String())
	}
	var envelope highlightConfigEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Config.Local.SubtitleEnabled || envelope.Config.Local.SceneThreshold != saved.Local.SceneThreshold ||
		envelope.Config.SecretRevision != saved.SecretRevision || !envelope.APIKeySet || envelope.APIKey != "" ||
		envelope.Config.Version != saved.Version+1 || envelope.ConfigRef == nil || envelope.ConfigRef.SHA256 != envelope.Config.Ref().SHA256 {
		t.Fatalf("partial save: %+v", envelope)
	}
	// 执行身份是代码常量:请求写 cloud/direct 也被管理器收敛,不存在请求驱动的翻档。
	w = putHighlightPatch(s, `{"config":{"model_execution":"cloud","score_route":"direct"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("identity patch: %d %s", w.Code, w.Body.String())
	}
	envelope = highlightConfigEnvelope{}
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Config.ModelExecution != "center" || envelope.Config.ScoreRoute != "center" {
		t.Fatalf("identity not converged: %+v", envelope.Config)
	}
	// 纯空白密钥等同空密钥:不轮换修订,也不把任何密钥材料写进公开档。
	w = putHighlightPatch(s, `{"api_key":" \t "}`)
	if w.Code != http.StatusOK {
		t.Fatalf("whitespace key: %d %s", w.Code, w.Body.String())
	}
	envelope = highlightConfigEnvelope{}
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Config.SecretRevision != saved.SecretRevision || !envelope.APIKeySet || envelope.APIKey != "" {
		t.Fatalf("whitespace key rotated revision: %+v", envelope)
	}
}

func TestURLPolicyCreationGate(t *testing.T) {
	s := newHighlightTestServer(t)
	w := httptest.NewRecorder()
	s.handleV2TaskCreate(w, httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(`{"task_mode":"highlight","src_dir":"episodes","episode_regex":"(.*)","target":1,"params_json":"old snapshot"}`)))
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "request_invalid") || !strings.Contains(w.Body.String(), "中心执行位置") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if n, _ := s.taskDB.CountTasks(); n != 0 {
		t.Fatal("blocked creation wrote task")
	}
	if _, err := os.Stat(s.taskRoot()); !os.IsNotExist(err) {
		t.Fatalf("blocked creation made workspace: %v", err)
	}
}

func TestURLPolicyHistoricalCloudArchiveIsReadOnlyUntilExplicitRevision(t *testing.T) {
	s := newHighlightTestServer(t)
	raw := historicalHighlightArchive(t, 9, "historical-cloud-revision")
	// 历史修订在密钥存储里真实存在:收敛后能否运行只取决于身份,不取决于密钥缺失。
	if err := s.highlightSecrets.Put(context.Background(), "historical-cloud-revision", []byte("old-cloud-key")); err != nil {
		t.Fatal(err)
	}
	seedHighlightConfigJSON(t, s, raw)
	for _, patch := range []string{
		`{"config":{"scoring":{"model":"ep-updated","timeout_sec":37}}}`,
		`{"config":{"local_vision":{"model":"new"}}}`,
		`{"api_key":"new-cloud-key"}`,
		`{"local_vision_api_key":"new-secret"}`,
		`{"config":{"analysis_chain":"audio_text_v1"}}`,
	} {
		w := putHighlightPatch(s, patch)
		if w.Code == http.StatusOK {
			t.Fatalf("%s: 历史档被接受: %d %s", patch, w.Code, w.Body.String())
		}
		if after := readHighlightConfigJSON(t, s); !bytes.Equal(after, raw) {
			t.Fatal("拒绝保存改写了历史云端档")
		}
	}
	current, err := s.highlightManager().LoadPublic()
	if err != nil || current.ModelExecution != "cloud" || current.ScoreRoute != "direct" || current.Version != 9 || current.SecretRevision != "historical-cloud-revision" {
		t.Fatalf("历史云端档被读取改写: %+v %v", current, err)
	}
	// 历史身份不可运行:快照闸门拒绝,但档案字节保持原样可查。
	if _, err := s.highlightManager().Snapshot(context.Background()); err == nil {
		t.Fatal("历史云端档不得产出可运行快照")
	}
	if after := readHighlightConfigJSON(t, s); !bytes.Equal(after, raw) {
		t.Fatal("快照闸门改写了历史云端档")
	}
	// 显式修订是唯一出路:身份收敛到内置常量,已删子域随保存整体离开磁盘。
	w := putHighlightPatch(s, `{"config":{"local":{"scene_threshold":0.42}}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("显式修订: %d %s", w.Code, w.Body.String())
	}
	var envelope highlightConfigEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	defaults := highlight.DefaultConfig()
	if envelope.Config.Version != 10 || envelope.Config.ModelExecution != "center" || envelope.Config.ScoreRoute != "center" ||
		envelope.Config.AnalysisChain != defaults.AnalysisChain || envelope.Config.Local.SceneThreshold != 0.42 ||
		envelope.Config.SecretRevision != "historical-cloud-revision" {
		t.Fatalf("显式修订未收敛到渠道常量: %+v", envelope.Config)
	}
	after := readHighlightConfigJSON(t, s)
	for _, gone := range []string{`"scoring"`, `"local_vision"`, "historical.invalid", "qwen2.5vl"} {
		if bytes.Contains(after, []byte(gone)) {
			t.Fatalf("显式修订后仍残留已删子域: %s", gone)
		}
	}
	if _, err := s.highlightManager().Snapshot(context.Background()); err != nil {
		t.Fatalf("显式修订后应可运行: %v", err)
	}
}

func TestURLPolicyCopyCannotSupplySnapshot(t *testing.T) {
	s := newHighlightTestServer(t)
	raw := historicalHighlightArchive(t, 3, "")
	seedHighlightConfigJSON(t, s, raw)
	for _, runNow := range []bool{false, true} {
		body, _ := json.Marshal(map[string]any{"task_mode": "highlight", "src_dir": "episodes", "target": 1, "run_now": runNow, "params_json": `{"model_execution":"cloud"}`, "highlight_execution": map[string]string{"model_execution": "cloud"}})
		w := httptest.NewRecorder()
		s.handleV2TaskCreate(w, httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(string(body))))
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "request_invalid") {
			t.Fatalf("copy bypass: %d %s", w.Code, w.Body.String())
		}
	}
	if n, _ := s.taskDB.CountTasks(); n != 0 {
		t.Fatal("copy created task")
	}
	if after := readHighlightConfigJSON(t, s); !bytes.Equal(after, raw) {
		t.Fatal("gate migrated public config")
	}
}

func TestURLPolicyNewKeyCannotChangeProtectedFields(t *testing.T) {
	s := newHighlightTestServer(t)
	before := historicalHighlightArchive(t, 1, "historical-cloud-revision")
	if err := s.highlightSecrets.Put(context.Background(), "historical-cloud-revision", []byte("old-cloud-key")); err != nil {
		t.Fatal(err)
	}
	seedHighlightConfigJSON(t, s, before)
	for name, patch := range map[string]string{
		"analysis chain":   `{"config":{"analysis_chain":"audio_text_v1"},"api_key":"new-cloud-key"}`,
		"feature schema":   `{"config":{"audio_feature_schema":"other"},"api_key":"new-cloud-key"}`,
		"prompt version":   `{"config":{"prompt_version":"other"},"api_key":"new-cloud-key"}`,
		"secret revision":  `{"config":{"secret_revision":"another-secret"},"api_key":"new-cloud-key"}`,
		"cleared revision": `{"config":{"secret_revision":""},"api_key":"new-cloud-key"}`,
		"key only":         `{"api_key":"new-cloud-key"}`,
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			s.routes().ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/highlight-config", strings.NewReader(patch)))
			if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "custom_model_url_disabled") {
				t.Fatalf("protected field accepted: %d %s", w.Code, w.Body.String())
			}
			if after := readHighlightConfigJSON(t, s); !bytes.Equal(before, after) {
				t.Fatal("rejection rewrote config")
			}
			if strings.Contains(w.Body.String(), "new-cloud-key") || strings.Contains(w.Body.String(), "old-cloud-key") {
				t.Fatal("rejection leaked key material")
			}
		})
	}
}

// 走真实路由处理器、公开文件与不可变密钥存储:API 只读密钥状态,绝不写入或揭示
// 明文。Windows 上用生产加密文件存储,其他平台用共享内存存储保持可跑。
func TestURLPolicySecretRevisionIsReadOnlyThroughAPI(t *testing.T) {
	s := newHighlightTestServer(t)
	if os.PathSeparator == '\\' {
		s.highlightSecrets = highlight.NewSecretStore(filepath.Join(s.dataRoot, "highlight-secrets"))
		s.highlightConfig = highlight.NewConfigManager(s.dataRoot, s.highlightSecrets)
	}
	ctx := context.Background()
	saved, set, err := s.highlightManager().Save(ctx, highlight.DefaultConfig(), "sk-center-plaintext")
	if err != nil || !set || saved.SecretRevision == "" {
		t.Fatalf("seed: set=%v err=%v", set, err)
	}
	get := httptest.NewRecorder()
	s.routes().ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/highlight-config", nil))
	if get.Code != http.StatusOK {
		t.Fatalf("GET: %d %s", get.Code, get.Body.String())
	}
	var envelope highlightConfigEnvelope
	if err := json.Unmarshal(get.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if !envelope.APIKeySet || envelope.APIKey != "" || envelope.Config.SecretRevision != saved.SecretRevision {
		t.Fatalf("GET status: %+v", envelope)
	}
	rotation := putHighlightPatch(s, `{"api_key":"sk-rotation-attempt"}`)
	if rotation.Code != http.StatusUnprocessableEntity || !strings.Contains(rotation.Body.String(), "custom_model_url_disabled") {
		t.Fatalf("rotation via API: %d %s", rotation.Code, rotation.Body.String())
	}
	blank := putHighlightPatch(s, `{"api_key":""}`)
	if blank.Code != http.StatusOK {
		t.Fatalf("blank key save: %d %s", blank.Code, blank.Body.String())
	}
	for _, body := range []string{get.Body.String(), rotation.Body.String(), blank.Body.String()} {
		if strings.Contains(body, "sk-") {
			t.Fatalf("response leaked key or prefix: %s", body)
		}
	}
	ok, err := s.highlightSecrets.Status(ctx, saved.SecretRevision)
	if err != nil || !ok {
		t.Fatalf("历史修订被 API 删除: ok=%v err=%v", ok, err)
	}
	disk, err := os.ReadFile(s.highlightManager().Path())
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"sk-center-plaintext", "sk-rotation-attempt", "api_key", "SecretARN", "SecretVersionID"} {
		if bytes.Contains(disk, []byte(forbidden)) {
			t.Fatalf("secret material %q leaked to disk", forbidden)
		}
	}
	for _, forbidden := range []string{"sk-center-plaintext", "sk-rotation-attempt", "SecretARN", "SecretVersionID"} {
		if strings.Contains(get.Body.String(), forbidden) {
			t.Fatalf("secret material %q leaked", forbidden)
		}
	}
}
