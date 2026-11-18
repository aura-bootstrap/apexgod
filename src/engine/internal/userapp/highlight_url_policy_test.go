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
	"testing"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/secret"
	"fengshen-slicer/engine/internal/user/config"
)

func putHighlightPatch(s *server, patch string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.handlePutHighlightConfig(w, httptest.NewRequest(http.MethodPut, "/api/highlight-config", strings.NewReader(patch)))
	return w
}

func readHighlightConfigJSON(t *testing.T, s *server) []byte {
	t.Helper()
	raw, err := os.ReadFile(s.highlightManager().Path())
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// seedHistoricalCloudHighlight 构造一份身份仍为 cloud/highlight_api 的历史执行档。
// 执行身份收敛后保存入口只产出 center 档,历史身份只能由磁盘构造,不经任何保存路径。
func seedHistoricalCloudHighlight(t *testing.T, s *server, version int64, revision string) config.HighlightConfig {
	t.Helper()
	historical := config.DefaultHighlightConfig()
	historical.Version = version
	historical.ModelExecution, historical.ScoreRoute = "cloud", "highlight_api"
	historical.SecretRevision = revision
	seedHighlightModel(t, s.highlightManager(), historical)
	return historical
}

func TestURLPolicySaveProtection(t *testing.T) {
	s := newHighlightTaskTestServer(t)
	saved, set, err := s.highlightManager().Save(context.Background(), config.DefaultHighlightConfig(), "sk-existing-center")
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
	// 本机媒体设置的唯一真值源是 config.json highlight.local,高光配置入口只放调参项。
	w := putHighlightPatch(s, `{"config":{"quality":{"min_highlight_score":0.75}}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("unrelated partial save: %d %s", w.Code, w.Body.String())
	}
	var envelope highlightConfigEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Config.Quality.MinHighlightScore != 0.75 || envelope.Config.SecretRevision != saved.SecretRevision ||
		!envelope.APIKeySet || envelope.APIKey != "" || envelope.Config.Version != saved.Version+1 ||
		envelope.ConfigRef == nil || envelope.ConfigRef.SHA256 != envelope.Config.Ref().SHA256 {
		t.Fatalf("partial save: %+v", envelope)
	}
	// 执行身份是代码常量:请求写 cloud/highlight_api 也被管理器收敛,不存在请求驱动的翻档。
	w = putHighlightPatch(s, `{"config":{"model_execution":"cloud","score_route":"highlight_api"}}`)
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
	s := newHighlightTaskTestServer(t)
	w := httptest.NewRecorder()
	s.handleTaskCreate(w, httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(`{"task_mode":"highlight","src_dir":"episodes","episode_regex":"(.*)","target":1,"params_json":"old snapshot"}`)))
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
	s := newHighlightTaskTestServer(t)
	historical := seedHistoricalCloudHighlight(t, s, 9, "historical-cloud-revision")
	// 历史修订在密钥存储里真实存在:收敛后能否运行只取决于身份,不取决于密钥缺失。
	if err := s.highlightSecrets.Put(context.Background(), "historical-cloud-revision", []byte("old-cloud-key")); err != nil {
		t.Fatal(err)
	}
	raw := readHighlightConfigJSON(t, s)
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
	if err != nil || current.ModelExecution != historical.ModelExecution || current.ScoreRoute != historical.ScoreRoute ||
		current.Version != 9 || current.SecretRevision != "historical-cloud-revision" {
		t.Fatalf("历史云端档被读取改写: %+v %v", current, err)
	}
	// 历史身份不可运行:快照闸门拒绝,但档案字节保持原样可查。
	if _, err := s.highlightManager().Snapshot(context.Background()); err == nil {
		t.Fatal("历史云端档不得产出可运行快照")
	}
	if after := readHighlightConfigJSON(t, s); !bytes.Equal(after, raw) {
		t.Fatal("快照闸门改写了历史云端档")
	}
	// 显式修订是唯一出路:身份收敛到内置常量,秘密修订原样保留。
	w := putHighlightPatch(s, `{"config":{"quality":{"min_highlight_score":0.75}}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("显式修订: %d %s", w.Code, w.Body.String())
	}
	var envelope highlightConfigEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Config.Version != 10 || envelope.Config.ModelExecution != "center" || envelope.Config.ScoreRoute != "center" ||
		envelope.Config.AnalysisChain != config.DefaultHighlightConfig().AnalysisChain ||
		envelope.Config.Quality.MinHighlightScore != 0.75 || envelope.Config.SecretRevision != "historical-cloud-revision" {
		t.Fatalf("显式修订未收敛到渠道常量: %+v", envelope.Config)
	}
	after := readHighlightConfigJSON(t, s)
	for _, gone := range []string{`"cloud"`, `"highlight_api"`, `"scoring"`, `"local_vision"`} {
		if bytes.Contains(after, []byte(gone)) {
			t.Fatalf("显式修订后仍残留历史身份或已删子域: %s", gone)
		}
	}
	if _, err := s.highlightManager().Snapshot(context.Background()); err != nil {
		t.Fatalf("显式修订后应可运行: %v", err)
	}
}

func TestURLPolicyCopyCannotSupplySnapshot(t *testing.T) {
	s := newHighlightTaskTestServer(t)
	seedHistoricalCloudHighlight(t, s, 3, "")
	raw := readHighlightConfigJSON(t, s)
	for _, runNow := range []bool{false, true} {
		body, _ := json.Marshal(map[string]any{"task_mode": "highlight", "src_dir": "episodes", "target": 1, "run_now": runNow, "params_json": `{"model_execution":"cloud"}`, "highlight_execution": map[string]string{"model_execution": "cloud"}})
		w := httptest.NewRecorder()
		s.handleTaskCreate(w, httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(string(body))))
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
	s := newHighlightTaskTestServer(t)
	seedHistoricalCloudHighlight(t, s, 1, "historical-cloud-revision")
	if err := s.highlightSecrets.Put(context.Background(), "historical-cloud-revision", []byte("old-cloud-key")); err != nil {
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
	s := newHighlightTaskTestServer(t)
	if os.PathSeparator == '\\' {
		s.highlightSecrets = secret.NewSecretStore(filepath.Join(s.exeDir, "highlight-secrets"))
		s.highlightConfig = config.NewHighlightConfigManager(s.exeDir, s.highlightSecrets)
	}
	ctx := context.Background()
	saved, set, err := s.highlightManager().Save(ctx, config.DefaultHighlightConfig(), "sk-center-plaintext")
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
	disk := readHighlightConfigJSON(t, s)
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

// 历史云端档的秘密只由中心管理:PUT 既不能提交明文 key,也不能改写 secret_revision;
// 无关的部分保存不得触碰秘密,任何拒绝都不得改写磁盘字节。
// 补丁一律用原始 JSON——信封的 secret_revision 带 omitempty,序列化空修订会整键消失,
// 与「未改动」不可区分,只有显式字节才能表达清空/注入意图。
func TestURLPolicyHistoricalSecretBytesAreImmutable(t *testing.T) {
	for _, tc := range []struct {
		name  string
		patch string
		code  int
	}{
		{"cannot submit plaintext key", `{"api_key":"new-cloud-key"}`, http.StatusUnprocessableEntity},
		{"cannot inject revision", `{"config":{"secret_revision":"injected-revision"}}`, http.StatusUnprocessableEntity},
		{"cannot clear revision", `{"config":{"secret_revision":""}}`, http.StatusUnprocessableEntity},
		{"unrelated partial save keeps secret", `{"config":{"quality":{"min_highlight_score":0.75}}}`, http.StatusOK},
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
			seedHistoricalCloudHighlight(t, s, 4, "another-secret")
			raw := readHighlightConfigJSON(t, s)
			w := putHighlightPatch(s, tc.patch)
			if w.Code != tc.code {
				t.Fatalf("save: %d %s", w.Code, w.Body.String())
			}
			if tc.code != http.StatusOK {
				if !strings.Contains(w.Body.String(), "custom_model_url_disabled") {
					t.Fatalf("拒绝原因不是中心收敛闸: %s", w.Body.String())
				}
				if after := readHighlightConfigJSON(t, s); !bytes.Equal(raw, after) {
					t.Fatal("拒绝保存改写了历史云端档")
				}
			} else {
				if after := readHighlightConfigJSON(t, s); bytes.Equal(raw, after) {
					t.Fatal("允许保存未落盘")
				}
				saved, err := s.highlightManager().LoadPublic()
				if err != nil {
					t.Fatal(err)
				}
				if saved.SecretRevision != "another-secret" {
					t.Fatalf("部分保存改写了修订: %q", saved.SecretRevision)
				}
				if saved.ModelExecution != "center" || saved.ScoreRoute != "center" {
					t.Fatalf("历史身份未收敛为中心: %+v", saved)
				}
				if saved.Quality.MinHighlightScore != 0.75 {
					t.Fatalf("部分保存未生效: %+v", saved.HighlightAnalysisCfg)
				}
				var envelope highlightConfigEnvelope
				if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
					t.Fatal(err)
				}
				if envelope.APIKey != "" || !envelope.APIKeySet {
					t.Fatalf("响应泄露明文或丢掉修订状态: %+v", envelope)
				}
			}
			plain, err := s.highlightSecrets.Get(ctx, "another-secret")
			if err != nil || string(plain) != "another-secret-key" {
				t.Fatalf("本机秘密被改写: %v", err)
			}
			clear(plain)
			for _, forbidden := range []string{"another-secret-key", "new-cloud-key", "SecretARN", "SecretVersionID"} {
				if strings.Contains(w.Body.String(), forbidden) {
					t.Fatalf("secret material %q leaked", forbidden)
				}
			}
		})
	}
}

func TestHighlightServerConfigReadsAuthorizationCoreNotLocalModel(t *testing.T) {
	s := newHighlightTaskTestServer(t)
	local := config.DefaultHighlightConfig()
	local.Quality.MaxHighlightsPerEpisode = 3
	local.Export = &config.HighlightExportCfg{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 60, Default: 60}}
	seedHighlightModel(t, s.highlightManager(), local)
	before := readHighlightConfigJSON(t, s)

	core := config.DefaultCoreProfile()
	core.Highlight.Quality.MinHighlightsPerEpisode = 1
	core.Highlight.Quality.MaxHighlightsPerEpisode = 20
	core.Highlight.Quality.ScoringSelectionDisabled = true
	core.Highlight.Export = &config.HighlightExportCfg{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 20, Default: 20}}
	reads := 0
	s.highlightServerReader = func(_ context.Context, info json.RawMessage) (*config.CoreProfile, error) {
		reads++
		var taskInfo map[string]any
		if err := json.Unmarshal(info, &taskInfo); err != nil || taskInfo["band"] != true || taskInfo["target"] != float64(1) || taskInfo["task_mode"] != "highlight" {
			t.Fatalf("授权参数预览 task_info 错误: %s err=%v", info, err)
		}
		return core, nil
	}
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/highlight-server-config", nil))
	if w.Code != http.StatusOK || reads != 1 {
		t.Fatalf("GET: %d reads=%d %s", w.Code, reads, w.Body.String())
	}
	var got config.HighlightCfg
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Quality.MaxHighlightsPerEpisode != 20 || !got.Quality.ScoringSelectionDisabled || got.Export == nil || got.Export.ExportDurationSeconds.Max != 20 {
		t.Fatalf("未原路径返回服务器高光域: %+v", got)
	}
	if bytes.Contains(w.Body.Bytes(), []byte(`"version"`)) || bytes.Contains(w.Body.Bytes(), []byte(`"secret_revision"`)) || !bytes.Equal(before, readHighlightConfigJSON(t, s)) {
		t.Fatalf("服务器视图混入或改写本机模型配置: %s", w.Body.String())
	}
}
