package devapp

// 中心高光导出策略端点回归(tasks 2.5-2.10):策略唯一来源是本机 config.json
// highlight.export;首用自动初始化、版本单调、哈希稳定、全程零远端。

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlightapi"
	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/config/configfixture"
	"fengshen-slicer/engine/internal/dev/highlight"
	integration "fengshen-slicer/engine/modelclient"
)

func saveCenterPolicyConfig(t *testing.T, s *server, export *highlight.ExportConfig) highlight.Config {
	t.Helper()
	cfg := highlight.DefaultConfig()
	cfg.Export = export
	saved, _, err := s.highlightManager().Save(context.Background(), cfg, "")
	if err != nil {
		t.Fatalf("save highlight config: %v", err)
	}
	return saved
}

func getCenterExportPolicy(t *testing.T, s *server) (highlightapi.ExportPolicyResolveResponse, *httptest.ResponseRecorder) {
	t.Helper()
	w := centerAPIRequest(s.routes(), "GET", "/api/highlight-export-policy", "")
	var got highlightapi.ExportPolicyResolveResponse
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
	}
	return got, w
}

func TestCenterExportPolicyLocalBounds(t *testing.T) {
	s := newHighlightTestServer(t)
	// 首次读取自动保存出厂默认配置,同时解除后续 Snapshot 的未保存门禁。
	initialized, w := getCenterExportPolicy(t, s)
	if w.Code != http.StatusOK || initialized.PolicyRef.Version != 1 || initialized.Policy != domain.DraftExportPolicy() {
		t.Fatalf("first use initialization: %d %+v %s", w.Code, initialized, w.Body.String())
	}
	if _, err := s.highlightManager().Snapshot(context.Background()); err != nil {
		t.Fatalf("initialized snapshot: %v", err)
	}
	initializedAgain, _ := getCenterExportPolicy(t, s)
	if initializedAgain.PolicyRef != initialized.PolicyRef {
		t.Fatalf("repeated read must not create a version: %+v vs %+v", initializedAgain.PolicyRef, initialized.PolicyRef)
	}

	bounds := domain.ExportDurationSeconds{Min: 3, Max: 15, Default: 15}
	saved := saveCenterPolicyConfig(t, s, &highlight.ExportConfig{ExportDurationSeconds: bounds})
	got, w := getCenterExportPolicy(t, s)
	if w.Code != http.StatusOK {
		t.Fatalf("saved config: %d %s", w.Code, w.Body.String())
	}
	if got.Policy.Schema != 1 || got.Policy.ExportDurationSeconds != bounds {
		t.Fatalf("policy bounds: %+v", got.Policy)
	}
	if got.PolicyRef.Kind != "highlight_export" || got.PolicyRef.Version != saved.Version || got.Validate() != nil {
		t.Fatalf("policy ref: %+v", got.PolicyRef)
	}
	// sha256 稳定:无保存的重复读取逐字节一致。
	again, _ := getCenterExportPolicy(t, s)
	if again.PolicyRef != got.PolicyRef || again.Policy != got.Policy {
		t.Fatalf("unstable policy: %+v vs %+v", again, got)
	}

	// nil export → 出厂草稿 3/60/60。
	s2 := newHighlightTestServer(t)
	saveCenterPolicyConfig(t, s2, nil)
	draft, w2 := getCenterExportPolicy(t, s2)
	if w2.Code != http.StatusOK || draft.Policy != domain.DraftExportPolicy() || draft.Validate() != nil {
		t.Fatalf("nil export draft: %d %+v", w2.Code, draft)
	}
}

func TestCenterExportPolicyInitializesExistingUnsavedConfig(t *testing.T) {
	s := newHighlightTestServer(t)
	existing := highlight.DefaultConfig()
	existing.Media.SceneThreshold = 0.42
	raw, err := json.Marshal(existing)
	if err != nil {
		t.Fatal(err)
	}
	seedHighlightConfigJSON(t, s, raw)
	policy, w := getCenterExportPolicy(t, s)
	if w.Code != http.StatusOK || policy.PolicyRef.Version != 1 {
		t.Fatalf("existing config initialization: %d %+v %s", w.Code, policy, w.Body.String())
	}
	got, err := s.highlightManager().LoadPublic()
	if err != nil || got.Version != 1 || got.Media.SceneThreshold != 0.42 {
		t.Fatalf("existing config changed: %+v err=%v", got, err)
	}
}

func TestCenterExportPolicyVersionAndHash(t *testing.T) {
	s := newHighlightTestServer(t)
	bounds := &highlight.ExportConfig{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 15, Default: 15}}
	saveCenterPolicyConfig(t, s, bounds)
	first, _ := getCenterExportPolicy(t, s)
	// 同内容再保存:Version++ → 旧 ref 失效,但策略内容哈希不变。
	saveCenterPolicyConfig(t, s, bounds)
	second, _ := getCenterExportPolicy(t, s)
	if second.PolicyRef.Version <= first.PolicyRef.Version {
		t.Fatalf("version not monotonic: %d → %d", first.PolicyRef.Version, second.PolicyRef.Version)
	}
	if second.PolicyRef.SHA256 != first.PolicyRef.SHA256 {
		t.Fatalf("hash changed without content change: %s → %s", first.PolicyRef.SHA256, second.PolicyRef.SHA256)
	}
	if second.PolicyRef == first.PolicyRef {
		t.Fatal("旧 ref 必须随版本失效")
	}
	// 改区间:策略内容与哈希随之变化。
	saveCenterPolicyConfig(t, s, &highlight.ExportConfig{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 20, Default: 20}})
	third, _ := getCenterExportPolicy(t, s)
	if third.Policy.ExportDurationSeconds.Max != 20 || third.PolicyRef.SHA256 == second.PolicyRef.SHA256 || third.Validate() != nil {
		t.Fatalf("changed bounds: %+v", third)
	}
}

// 配置界面回环:PUT /api/highlight-config(UI 保存)→ GET 策略 → 创建 ref 匹配
// → 冻结快照逐字段一致。开发版没有服务器基,界面保存值即唯一真值,两种执行
// 模式(跳过评分/完整评分)的分析调参都必须原样进入冻结契约。
func TestCenterPolicyConfigUILoop(t *testing.T) {
	for _, skipScoring := range []bool{false, true} {
		t.Run(map[bool]string{false: "full_scoring", true: "direct_cut"}[skipScoring], func(t *testing.T) {
			s, _, _ := centerCreateFixture(t)
			public, err := s.highlightManager().LoadPublic()
			if err != nil {
				t.Fatal(err)
			}
			bounds := domain.ExportDurationSeconds{Min: 3, Max: 20, Default: 20}
			public.Export = &highlight.ExportConfig{ExportDurationSeconds: bounds}
			public.HighlightAnalysisCfg.Quality.MinHighlightScore = 0.42
			public.HighlightAnalysisCfg.Quality.MinCompletenessScore = 0.37
			public.HighlightAnalysisCfg.Stream.StreamWindowSec = 45
			public.HighlightAnalysisCfg.Stream.StreamStepSec = 3
			public.HighlightAnalysisCfg.Quality.ScoringSelectionDisabled = skipScoring
			body, err := json.Marshal(highlightConfigEnvelope{Config: public})
			if err != nil {
				t.Fatal(err)
			}
			if w := centerAPIRequest(s.routes(), "PUT", "/api/highlight-config", string(body)); w.Code != http.StatusOK {
				t.Fatalf("UI save: %d %s", w.Code, w.Body.String())
			}
			saved, err := s.highlightManager().LoadPublic()
			if err != nil {
				t.Fatal(err)
			}
			if saved.HighlightAnalysisCfg != public.HighlightAnalysisCfg || saved.Export == nil || saved.Export.ExportDurationSeconds != bounds {
				t.Fatalf("UI 保存值未落本机配置: %+v", saved)
			}

			policy, w := getCenterExportPolicy(t, s)
			if w.Code != http.StatusOK || policy.Policy.ExportDurationSeconds != bounds || policy.PolicyRef.Version != saved.Version {
				t.Fatalf("policy after UI save: %d %+v", w.Code, policy)
			}
			if w := centerCreateRequest(s, policy.PolicyRef, ""); w.Code != 201 {
				t.Fatalf("create: %d %s", w.Code, w.Body.String())
			}
			tasks, err := s.taskDB.ListTasks(0)
			if err != nil || len(tasks) != 1 {
				t.Fatalf("tasks=%v err=%v", tasks, err)
			}
			frozen := decodeCenterSnapshot(t, tasks[0].ParamsJSON)
			if frozen.Export.Policy != policy.Policy || frozen.Export.PolicyRef != policy.PolicyRef {
				t.Fatalf("冻结策略与界面签发不一致: %+v vs %+v", frozen.Export, policy)
			}
			if frozen.Export.DurationSec != bounds.Default || frozen.ExportOverride == nil || *frozen.ExportOverride != bounds {
				t.Fatalf("冻结导出区间未取界面值: %+v", frozen.Export)
			}
			if frozen.Analysis != saved.HighlightAnalysisCfg {
				t.Fatalf("冻结分析调参未取界面值:\n got %+v\nwant %+v", frozen.Analysis, saved.HighlightAnalysisCfg)
			}
			if frozen.Analysis.Quality.ScoringSelectionDisabled != skipScoring {
				t.Fatalf("执行模式开关丢失: %+v", frozen.Analysis)
			}

			// 界面再保存(须先重新读取,乐观并发)→ 版本推进,旧 ref 必须 409。
			reread, err := s.highlightManager().LoadPublic()
			if err != nil {
				t.Fatal(err)
			}
			body, err = json.Marshal(highlightConfigEnvelope{Config: reread})
			if err != nil {
				t.Fatal(err)
			}
			if w := centerAPIRequest(s.routes(), "PUT", "/api/highlight-config", string(body)); w.Code != http.StatusOK {
				t.Fatalf("second UI save: %d %s", w.Code, w.Body.String())
			}
			stale := centerCreateRequest(s, policy.PolicyRef, "")
			if stale.Code != http.StatusConflict || !strings.Contains(stale.Body.String(), "highlight_export_policy_changed") {
				t.Fatalf("stale ref: %d %s", stale.Code, stale.Body.String())
			}
			if tasks, err := s.taskDB.ListTasks(0); err != nil || len(tasks) != 1 {
				t.Fatalf("409 不得写入新任务: tasks=%v err=%v", tasks, err)
			}
		})
	}
}

func TestCenterExportPolicyPreviewGuards(t *testing.T) {
	s := newHighlightTestServer(t)
	saveCenterPolicyConfig(t, s, nil)
	for _, c := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/api/highlight-export-policy", 200},
		{"HEAD", "/api/highlight-export-policy", 405},
		{"POST", "/api/highlight-export-policy", 405},
		{"GET", "/api/highlight-export-policy?x=1", 400},
		{"GET", "/api/highlight-export-policy?", 400},
	} {
		if w := centerAPIRequest(s.routes(), c.method, c.path, ""); w.Code != c.status {
			t.Fatalf("%s %s: %d %s", c.method, c.path, w.Code, w.Body.String())
		}
	}
	s.setMode(modeAI)
	if w := centerAPIRequest(s.routes(), "GET", "/api/highlight-export-policy", ""); w.Code != 404 {
		t.Fatalf("AI mode: %d", w.Code)
	}
}

func TestCenterExportPolicyZeroRemote(t *testing.T) {
	var hits atomic.Int32
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer probe.Close()
	t.Setenv(integration.BaseURLEnv, probe.URL)

	s := newHighlightTestServer(t)
	saveCenterPolicyConfig(t, s, nil)
	if _, w := getCenterExportPolicy(t, s); w.Code != http.StatusOK {
		t.Fatalf("policy preview: %d %s", w.Code, w.Body.String())
	}
	if s.modelCenterClient != nil {
		t.Fatal("策略预览不得构造模型中心客户端")
	}

	// 创建期音色读取同样零远端:本地授权 + 本地参数库。
	grantLocalAuthForTest(t, s, s.dataRoot)
	if _, err := s.saveParams([]byte(paramsPayload(t, 900))); err != nil {
		t.Fatal(err)
	}
	info := withClientVer(map[string]any{"band": true, "target": 1, "task_mode": "highlight", "task_id": "zero-remote"})
	timbre, err := s.readCenterTimbre(context.Background(), info)
	if err != nil {
		t.Fatalf("local timbre read: %v", err)
	}
	if want := centerTimbreSelection(configfixture.FullConfig().Dedup); timbre != want {
		t.Fatalf("音色选择须与本地参数库一致: got %+v want %+v", timbre, want)
	}
	if hits.Load() != 0 {
		t.Fatalf("策略/音色链路出现远端调用: hits=%d", hits.Load())
	}
}

// centerCreateFixture 与用户版同构,两处本地化接缝:策略来自已保存的本机
// highlight.export(无远端签发方),音色走本地授权+本地参数库(dev 默认开具名
// 例外:四个场景绑定齐备)。默认链 audio_text_stream_v1 → whisper-stream。
func centerCreateFixture(t *testing.T) (*server, highlightapi.ExportPolicyResolveResponse, integration.RuntimeCapabilities) {
	t.Helper()
	s := newHighlightTestServer(t)
	saveCenterPolicyConfig(t, s, &highlight.ExportConfig{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 60, Default: 60}})
	grantLocalAuthForTest(t, s, s.dataRoot)
	if _, err := s.saveParams([]byte(paramsPayload(t, 900))); err != nil {
		t.Fatal(err)
	}
	policy, w := getCenterExportPolicy(t, s)
	if w.Code != http.StatusOK {
		t.Fatalf("fixture policy: %d %s", w.Code, w.Body.String())
	}
	caps := integration.RuntimeCapabilities{Schema: 1}
	for _, v := range []struct{ scene, component, protocol string }{
		{"highlight.transcribe", "whisper-stream", domain.CenterWhisperStreamProtocol},
		{"highlight.score", "llama-runtime", domain.CenterLlamaProtocol},
		{"timbre.separate", "demucs-runner", domain.CenterDemucsCLIProtocol},
		{"timbre.convert", "seedvc-runner", domain.CenterSeedVCCLIProtocol},
	} {
		caps.Capabilities = append(caps.Capabilities, integration.RuntimeCapability{Scene: v.scene, State: integration.CapabilityAvailable, Binding: &integration.ExecutionBindingRef{Scene: v.scene, Revision: 1, SHA256: strings.Repeat("ab", 32)}, Component: &integration.ExecutionComponentRef{ID: v.component, Version: "v1", ManifestSHA256: strings.Repeat("cd", 32), Protocol: v.protocol}})
	}
	vadEnabled := false
	caps.Capabilities[0].VADEnabled = &vadEnabled
	s.centerCapabilitiesReader = func(context.Context) (integration.RuntimeCapabilities, error) { return caps, nil }
	return s, policy, caps
}

func centerCreateRequest(s *server, ref domain.ExportPolicyRef, extra string) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(ref)
	body := `{"task_mode":"highlight","model_execution":"center","src_dir":"episodes","target":1,"export_policy_ref":` + string(raw) + extra + `}`
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("POST", "/api/tasks", strings.NewReader(body)))
	return w
}

func assertCenterNoWrites(t *testing.T, s *server) {
	t.Helper()
	if count, err := s.taskDB.CountTasks(); err != nil || count != 0 {
		t.Fatalf("tasks=%d err=%v", count, err)
	}
	if _, err := os.Stat(s.taskRoot()); !os.IsNotExist(err) {
		t.Fatalf("work root written: %v", err)
	}
}

func decodeCenterSnapshot(t *testing.T, paramsJSON string) highlight.FrozenCenterExecution {
	t.Helper()
	raw, err := config.CenterHighlightExecutionFromTask(paramsJSON)
	if err != nil || raw == nil {
		t.Fatalf("center snapshot missing: %v", err)
	}
	frozen, err := highlight.DecodeFrozenCenterExecution(raw)
	if err != nil {
		t.Fatalf("center snapshot invalid: %v", err)
	}
	return frozen
}

func TestCenterCreateDirectoryOnlyClearsLegacyEpisodeRegex(t *testing.T) {
	s, resolved, _ := centerCreateFixture(t)
	cfg, err := s.loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.EpisodeRegex = `^第(\d+)集\.mp4$`
	if err := cfg.Save(s.cfgPath); err != nil {
		t.Fatal(err)
	}
	w := centerCreateRequest(s, resolved.PolicyRef, "")
	if w.Code != 201 {
		t.Fatalf("目录-only 高光创建失败: %d %s", w.Code, w.Body.String())
	}
	tasks, _ := s.taskDB.ListTasks(0)
	if len(tasks) != 1 || tasks[0].EpisodeRegex != "" {
		t.Fatalf("普通正则泄漏进目录-only 高光任务: %+v", tasks)
	}
}

func TestCenterCreateFreeze(t *testing.T) {
	for _, c := range []struct {
		extra   string
		seconds int
	}{{"", 60}, {`,"export_duration_sec":37`, 37}} {
		t.Run(c.extra, func(t *testing.T) {
			s, resolved, _ := centerCreateFixture(t)
			w := centerCreateRequest(s, resolved.PolicyRef, c.extra)
			if w.Code != 201 {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			tasks, _ := s.taskDB.ListTasks(0)
			frozen := decodeCenterSnapshot(t, tasks[0].ParamsJSON)
			if frozen.Export.DurationSec != c.seconds || frozen.Export.PolicyRef != resolved.PolicyRef || frozen.VADEnabled {
				t.Fatalf("frozen=%+v", frozen)
			}
			if frozen.Schema != 2 || frozen.ModelExecution != "center" || frozen.ScoreRoute != "center" || len(frozen.Bindings) != 4 {
				t.Fatalf("schema2 contract: %+v", frozen)
			}
			cfg, err := cfgFromTask(&tasks[0])
			if err != nil {
				t.Fatalf("created center task cannot restore runtime config: %v", err)
			}
			var media struct {
				Media config.CenterMediaProjection `json:"media"`
			}
			if err := json.Unmarshal(cfg.Highlight, &media); err != nil {
				t.Fatalf("restored media projection: %v", err)
			}
			if cfg.SrcDir != tasks[0].SrcDir || cfg.OutDir != tasks[0].OutDir || media.Media.SubtitleEnabled != frozen.Media.SubtitleEnabled || media.Media.SceneThreshold != frozen.Media.SceneThreshold {
				t.Fatal("restored center task lost frozen media or task fields")
			}
			if cfg.Env != (config.EnvCfg{}) {
				t.Fatal("restored center task introduced legacy env")
			}
			for _, secret := range []string{"api_key", "http://", "https://", "whisper_cli_path", "whisper_model_path", "vad_model_path"} {
				if strings.Contains(tasks[0].ParamsJSON, secret) {
					t.Fatalf("snapshot contains %s", secret)
				}
			}
			var object map[string]json.RawMessage
			if err := json.Unmarshal([]byte(tasks[0].ParamsJSON), &object); err != nil {
				t.Fatal(err)
			}
			for _, forbidden := range []string{"highlight", "env"} {
				if _, exists := object[forbidden]; exists {
					t.Fatalf("snapshot carries legacy %s block", forbidden)
				}
			}
			// 策略再保存(Version++)不得改写已冻结快照。
			saveCenterPolicyConfig(t, s, &highlight.ExportConfig{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 60, Default: 60}})
			again := decodeCenterSnapshot(t, tasks[0].ParamsJSON)
			if again.Export != frozen.Export {
				t.Fatal("frozen policy rewritten")
			}
		})
	}
}

func TestCenterCreatedTaskStartReachesRuntimeGates(t *testing.T) {
	s, policy, _ := centerCreateFixture(t)
	if w := centerCreateRequest(s, policy.PolicyRef, ""); w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	tasks, err := s.taskDB.ListTasks(0)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks=%v err=%v", tasks, err)
	}
	s.ffMu.Lock()
	s.ffPhase = ffChecking
	s.ffMu.Unlock()
	before := tasks[0].ParamsJSON
	if err := s.startTaskRun(&tasks[0]); !errors.Is(err, errFFmpegNotReady) {
		t.Fatalf("created center task failed before runtime gate: %v", err)
	}
	tk, err := s.taskDB.GetTask(tasks[0].ID)
	if err != nil || tk.ParamsJSON != before || tk.Status != tasks[0].Status {
		t.Fatal("rejected start rewrote frozen task")
	}
	tasks[0].Mode = "standard"
	if _, err := cfgFromTask(&tasks[0]); err == nil {
		t.Fatal("center snapshot restored under another task mode")
	}
}

func TestCenterCreateTimbreFromLocalParams(t *testing.T) {
	// dev 音色默认开(具名例外):缺 timbre 绑定→503,齐备→201 四绑定。
	s, policy, caps := centerCreateFixture(t)
	caps.Capabilities = caps.Capabilities[:2]
	s.centerCapabilitiesReader = func(context.Context) (integration.RuntimeCapabilities, error) { return caps, nil }
	if w := centerCreateRequest(s, policy.PolicyRef, ""); w.Code != 503 || !strings.Contains(w.Body.String(), "center_binding_missing") {
		t.Fatalf("missing timbre admitted: %d %s", w.Code, w.Body.String())
	}
	assertCenterNoWrites(t, s)
	s, policy, caps = centerCreateFixture(t)
	if w := centerCreateRequest(s, policy.PolicyRef, ""); w.Code != 201 {
		t.Fatalf("complete timbre rejected: %d %s", w.Code, w.Body.String())
	}
	tasks, _ := s.taskDB.ListTasks(0)
	frozen := decodeCenterSnapshot(t, tasks[0].ParamsJSON)
	if !frozen.Timbre.Separate || !frozen.Timbre.Convert || len(frozen.Bindings) != 4 {
		t.Fatalf("frozen=%+v", frozen)
	}
	// 关闭音色(本地参数库覆盖)→仅转写+评分两绑定。
	s, policy, _ = centerCreateFixture(t)
	s.centerTimbreReader = func(context.Context, json.RawMessage) (domain.CenterTimbreConfig, error) {
		return domain.CenterTimbreConfig{}, nil
	}
	if w := centerCreateRequest(s, policy.PolicyRef, ""); w.Code != 201 {
		t.Fatalf("disabled timbre rejected: %d %s", w.Code, w.Body.String())
	}
	tasks, _ = s.taskDB.ListTasks(0)
	frozen = decodeCenterSnapshot(t, tasks[0].ParamsJSON)
	if frozen.Timbre.Separate || frozen.Timbre.Convert || len(frozen.Bindings) != 2 {
		t.Fatalf("frozen=%+v", frozen)
	}
}

func TestCenterCreateTimbreAuthorizationFailsClosed(t *testing.T) {
	s, policy, _ := centerCreateFixture(t)
	s.developmentKey = "" // 清除本地授权:音色读取必须 fail-closed,不得落任务。
	if w := centerCreateRequest(s, policy.PolicyRef, ""); w.Code != 403 || !strings.Contains(w.Body.String(), "highlight_authorization_required") {
		t.Fatalf("missing authorization admitted: %d %s", w.Code, w.Body.String())
	}
	assertCenterNoWrites(t, s)
	cfg := configfixture.FullConfig().Dedup
	cfg.AudioTimbre.Enabled = false
	cfg.VoiceConversion.Enabled = true
	if centerTimbreSelection(cfg) != (domain.CenterTimbreConfig{}) {
		t.Fatal("disabled AI required bindings")
	}
	cfg.AudioTimbre.Enabled = true
	if centerTimbreSelection(cfg) != (domain.CenterTimbreConfig{Separate: true, Convert: true}) {
		t.Fatal("conversion did not require separation")
	}
}

func TestCenterCreatePolicyConflictAndDurationBounds(t *testing.T) {
	s, p, _ := centerCreateFixture(t)
	old := p.PolicyRef
	old.Version++
	w := centerCreateRequest(s, old, `,"export_duration_sec":37`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "policy_ref") || !strings.Contains(w.Body.String(), "导出策略已变化，请保留输入并明确重试") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	assertCenterNoWrites(t, s)
	// 策略范围外/decode 范围外/非整数秒:逐字同用户版错误。
	for _, c := range []struct {
		extra  string
		status int
		code   string
	}{
		{`,"export_duration_sec":2`, 422, "highlight_export_duration_invalid"},
		{`,"export_duration_sec":61`, 422, "highlight_export_duration_invalid"},
		{`,"export_duration_sec":0`, 422, "highlight_export_duration_invalid"},
		{`,"export_duration_sec":901`, 422, "highlight_export_duration_invalid"},
		{`,"export_duration_sec":37.5`, 422, "highlight_export_duration_invalid"},
		{`,"export_duration_sec":"37"`, 422, "highlight_export_duration_invalid"},
		{`,"export_duration_sec":null`, 400, "request_invalid"},
	} {
		s, p, _ := centerCreateFixture(t)
		w := centerCreateRequest(s, p.PolicyRef, c.extra)
		if w.Code != c.status || !strings.Contains(w.Body.String(), `"code":"`+c.code+`"`) {
			t.Fatalf("%s: %d %s", c.extra, w.Code, w.Body.String())
		}
		assertCenterNoWrites(t, s)
	}
	// 改区间再保存:旧 ref 409,新 ref 放行。
	s, p, _ = centerCreateFixture(t)
	saveCenterPolicyConfig(t, s, &highlight.ExportConfig{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 900, Default: 900}})
	if w := centerCreateRequest(s, p.PolicyRef, ""); w.Code != 409 {
		t.Fatalf("stale ref admitted: %d %s", w.Code, w.Body.String())
	}
	fresh, _ := getCenterExportPolicy(t, s)
	if w := centerCreateRequest(s, fresh.PolicyRef, `,"export_duration_sec":900`); w.Code != 201 {
		t.Fatalf("fresh ref rejected: %d %s", w.Code, w.Body.String())
	}
}

func TestCenterCreateCapabilityGates(t *testing.T) {
	for _, kind := range []string{"missing", "component", "protocol", "binding", "failed", "duplicate", "identity"} {
		t.Run(kind, func(t *testing.T) {
			s, p, caps := centerCreateFixture(t)
			want := "center_binding_missing"
			switch kind {
			case "missing":
				caps.Capabilities = caps.Capabilities[:1]
			case "component":
				caps.Capabilities[0].Component.ID = "whisper-batch"
				want = "center_component_missing"
			case "protocol":
				caps.Capabilities[0].Component.Protocol = "wrong/v1"
				want = "center_protocol_unsupported"
			case "binding":
				caps.Capabilities[0].Binding.Scene = "highlight.score"
				want = "center_binding_stale"
			case "failed":
				caps.Capabilities[0].State = integration.CapabilityFailed
				want = "center_runtime_unavailable"
			case "duplicate":
				caps.Capabilities = append(caps.Capabilities, caps.Capabilities[0])
				want = "center_binding_stale"
			case "identity":
				caps.Schema = 2
				want = "center_identity_unconfirmed"
			}
			s.centerCapabilitiesReader = func(context.Context) (integration.RuntimeCapabilities, error) { return caps, nil }
			w := centerCreateRequest(s, p.PolicyRef, "")
			if w.Code != 503 || !strings.Contains(w.Body.String(), `"code":"`+want+`"`) {
				t.Fatalf("%d %s; want %s", w.Code, w.Body.String(), want)
			}
			assertCenterNoWrites(t, s)
		})
	}
}

// 能力读取失败按错误性质细分:不可达=unavailable,协议/版本错配=identity_mismatch,
// 中心显式错误保留原码;不再一律报 center_identity_unconfirmed。
func TestCenterCreateCapabilitiesErrorDiagnostic(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"transport", errors.New("center_transport_failed"), "center_unavailable"},
		{"protocol", integration.ErrCenterProtocol, "center_identity_mismatch"},
		{"http_status", errors.New("center_http_status_404"), "center_identity_mismatch"},
		{"store", &integration.BindingHTTPError{Status: 503, Code: "center_binding_store_unavailable"}, "center_binding_store_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, _ := centerCreateFixture(t)
			s.centerCapabilitiesReader = func(context.Context) (integration.RuntimeCapabilities, error) {
				return integration.RuntimeCapabilities{}, tc.err
			}
			w := centerCreateRequest(s, p.PolicyRef, "")
			if w.Code != 503 || !strings.Contains(w.Body.String(), `"code":"`+tc.want+`"`) {
				t.Fatalf("%d %s; want %s", w.Code, w.Body.String(), tc.want)
			}
			assertCenterNoWrites(t, s)
		})
	}
}

func TestCenterCreateVADRejectsBeforeWrites(t *testing.T) {
	// dev 渠道身份恒流式(convergeHighlightIdentity),whisper-stream 恒支持 VAD:
	// HTTP 创建链仅 nil 投影拒绝可达;VAD 版本拒绝面在 freeze 层对批处理档验证。
	s, policy, caps := centerCreateFixture(t)
	caps.Capabilities[0].VADEnabled = nil
	s.centerCapabilitiesReader = func(context.Context) (integration.RuntimeCapabilities, error) { return caps, nil }
	w := centerCreateRequest(s, policy.PolicyRef, "")
	if w.Code != 503 || !strings.Contains(w.Body.String(), "center_protocol_unsupported") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	assertCenterNoWrites(t, s)

	public := highlight.DefaultConfig()
	public.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
	public.HighlightAnalysisCfg = highlight.LegacyAnalysisDefaults()
	caps.Capabilities[0].Component.ID = "whisper-batch"
	caps.Capabilities[0].Component.Protocol = domain.CenterWhisperBatchProtocol
	for _, projection := range []string{"true", "nil"} {
		caps.Capabilities[0].VADEnabled = nil
		if projection == "true" {
			enabled := true
			caps.Capabilities[0].VADEnabled = &enabled
		}
		want := "center_protocol_unsupported"
		if projection == "true" {
			want = "center_whisper_vad_unsupported"
		}
		if _, code := freezeCenterHighlight(public, policy, 37, caps, domain.CenterTimbreConfig{}); code != want {
			t.Fatalf("projection %s: code=%q want=%q", projection, code, want)
		}
	}
}

func TestCenterFreezeStreamMediaAndLegacy(t *testing.T) {
	s, p, caps := centerCreateFixture(t)
	public, err := s.highlightManager().LoadPublic()
	if err != nil {
		t.Fatal(err)
	}
	public.Media.SceneThreshold = 0.42
	frozen, code := freezeCenterHighlight(public, p, 37, caps, domain.CenterTimbreConfig{})
	if code != "" || frozen.VADEnabled || len(frozen.Bindings) != 2 {
		t.Fatalf("%s %+v", code, frozen)
	}
	if frozen.Media.SceneThreshold != 0.42 || frozen.Media.SubtitleEnabled != public.Media.SubtitleEnabled {
		t.Fatalf("冻结媒体未取本机值: %+v", frozen.Media)
	}
	// 视觉复核开关是代码常量:本机配置已无独立视觉直连子域,不得再被请求开启。
	if frozen.VisionEnabled {
		t.Fatal("视觉开关必须恒为代码常量 false")
	}
	caps.Capabilities[0].State = integration.CapabilityBusy
	if _, code = freezeCenterHighlight(public, p, 37, caps, domain.CenterTimbreConfig{}); code != "" {
		t.Fatal(code)
	}
	// 批处理链需要 whisper-batch;stream 组件不匹配。
	public.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
	public.HighlightAnalysisCfg = highlight.LegacyAnalysisDefaults()
	if _, code = freezeCenterHighlight(public, p, 37, caps, domain.CenterTimbreConfig{}); code != "center_component_missing" {
		t.Fatal(code)
	}
	caps.Capabilities[0].Component.ID = "whisper-batch"
	caps.Capabilities[0].Component.Protocol = domain.CenterWhisperBatchProtocol
	if _, code = freezeCenterHighlight(public, p, 37, caps, domain.CenterTimbreConfig{}); code != "" {
		t.Fatal(code)
	}
	public.AnalysisChain = "legacy_contact_sheet_v1"
	if _, code = freezeCenterHighlight(public, p, 37, caps, domain.CenterTimbreConfig{}); code != "center_protocol_unsupported" {
		t.Fatal(code)
	}
	public.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
	public.PromptVersion = ""
	if _, code = freezeCenterHighlight(public, p, 37, caps, domain.CenterTimbreConfig{}); code != "center_protocol_unsupported" {
		t.Fatal(code)
	}
}

func TestCenterCreateZeroRemote(t *testing.T) {
	var hits atomic.Int32
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer probe.Close()
	t.Setenv(integration.BaseURLEnv, probe.URL)
	s, policy, _ := centerCreateFixture(t)
	if w := centerCreateRequest(s, policy.PolicyRef, ""); w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	if s.modelCenterClient != nil {
		t.Fatal("创建链构造了模型中心客户端(能力读取走测试缝)")
	}
	if hits.Load() != 0 {
		t.Fatalf("创建链出现远端调用: hits=%d", hits.Load())
	}
}
