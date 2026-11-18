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

// 历史云端档(含已删 scoring/local_vision 子域)在严格嵌套读取器下整体不可解码:
// 读取即 fail-closed 备份原文件,任何保存/运行请求都不得基于该档继续,也不得泄漏密钥。
func TestURLPolicyHistoricalCloudArchiveFailsClosed(t *testing.T) {
	s := newHighlightTestServer(t)
	raw := historicalHighlightArchive(t, 9, "historical-cloud-revision")
	if err := s.highlightSecrets.Put(context.Background(), "historical-cloud-revision", []byte("old-cloud-key")); err != nil {
		t.Fatal(err)
	}
	seedHighlightConfigJSON(t, s, raw)
	if _, err := s.highlightManager().LoadPublic(); err == nil {
		t.Fatal("含已删子域的历史档不得被读取")
	}
	if _, err := s.highlightManager().Snapshot(context.Background()); err == nil {
		t.Fatal("历史云端档不得产出可运行快照")
	}
	for _, patch := range []string{
		`{"config":{"local":{"scene_threshold":0.42}}}`,
		`{"api_key":"new-cloud-key"}`,
	} {
		w := putHighlightPatch(s, patch)
		if w.Code == http.StatusOK {
			t.Fatalf("%s: 基于不可读历史档的保存被接受: %d %s", patch, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "new-cloud-key") || strings.Contains(w.Body.String(), "old-cloud-key") {
			t.Fatal("拒绝响应泄漏密钥材料")
		}
	}
	// 外层读取器对不可解码 highlight 域的行为是备份原文件并回落默认:
	// 原字节进入 .bak-* 备份,运行态 highlight 域不再携带已删子域。
	backups, err := filepath.Glob(s.highlightManager().Path() + ".bak-*")
	if err != nil || len(backups) == 0 {
		t.Fatalf("非法历史档未留下备份: %v %v", backups, err)
	}
	backupData, err := os.ReadFile(backups[0])
	if err != nil || !bytes.Contains(backupData, []byte(`"scoring"`)) {
		t.Fatalf("备份未保留历史档原字节: %v", err)
	}
	// 非法档持续不可读,LoadLocalWithReport 每次都报错;直接读磁盘字节确认未删子域仍在原文件、运行态不会消费。
	disk, err := os.ReadFile(s.highlightManager().Path())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(disk, []byte(`"scoring"`)) {
		t.Fatalf("历史档被静默改写: %s", disk)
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
	disk, err := os.ReadFile(s.highlightManager().Path())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(disk, raw) && !bytes.Contains(disk, []byte(`"scoring"`)) {
		t.Fatalf("copy 门禁后历史档被静默收敛: %s", disk)
	}
}

func TestURLPolicyNewKeyCannotChangeProtectedFields(t *testing.T) {
	s := newHighlightTestServer(t)
	if _, _, err := s.highlightManager().Save(context.Background(), highlight.DefaultConfig(), "sk-existing-center"); err != nil {
		t.Fatal(err)
	}
	before := readHighlightConfigJSON(t, s)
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
