package core_test

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"testing"

	redimo "github.com/aura-studio/redimo/v2"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
)

const (
	// 模型直连五字段已从下发面删除,DefaultHighlightConfig 不再带它们。历史快照仍带
	// 只读历史 wire,故这些用例必须显式种入历史值,不能依赖默认值。
	legacyHighlightProvider = core.HighlightProviderVolcano
	legacyHighlightBaseURL  = "https://ark.cn-beijing.volces.com/api/v3"
	legacyHighlightModel    = "doubao-vision-pro-32k"
)

// legacyCloudHighlightConfig 是断代删除前签发的云端直连档位,只用于历史快照用例。
func legacyCloudHighlightConfig() core.HighlightConfig {
	cfg := core.DefaultHighlightConfig()
	cfg.Provider = legacyHighlightProvider
	cfg.BaseURL = legacyHighlightBaseURL
	cfg.Model = legacyHighlightModel
	cfg.TimeoutSec = 120
	return cfg
}

// seedHighlightParamsVersion 把带 scoring 的历史档位以原始字节种进 params 库。
// 新写入面已拒绝这五个字段,历史档位只能像线上那样绕过 completeParamsPayload 种入,
// 由 highlightConfigFromDomain 的 scoring 只读分支解析。
func seedHighlightParamsVersion(t *testing.T, s *core.Server, cfg core.HighlightConfig, version int64) core.HighlightConfigVersion {
	t.Helper()
	domain := mustHighlightDomain(t, cfg)
	domain["scoring"] = map[string]any{
		"provider": cfg.Provider, "base_url": cfg.BaseURL, "model": cfg.Model,
		"timeout_sec": cfg.TimeoutSec, "vision_enabled": cfg.VisionEnabled,
	}
	payload := mustJSON(t, map[string]any{"highlight": domain})
	cli := redimo.NewClient(s.DB).Table(s.TableRedimo).StronglyConsistent()
	if _, err := cli.SET("fengshen-slicer:params:current", core.MarshalStoredParams(version, payload)); err != nil {
		t.Fatal(err)
	}
	if _, err := cli.SET("fengshen-slicer:params:hist:"+strconv.FormatInt(version, 10),
		core.MarshalStoredParamsHist(version, payload, s.Now().Unix(), "legacy-cloud")); err != nil {
		t.Fatal(err)
	}
	saved, err := s.GetHighlightConfig(context.Background(), version)
	if err != nil {
		t.Fatalf("读取种入的历史档位 version=%d: %v", version, err)
	}
	return saved
}

// mustHighlightDomain 构造统一 payload 里的 highlight 域。
func mustHighlightDomain(t *testing.T, cfg core.HighlightConfig) map[string]any {
	t.Helper()
	domain, err := core.HighlightParamsDomain(cfg, core.DraftHighlightExportPolicy())
	if err != nil {
		t.Fatal(err)
	}
	return domain
}

func highlightParamsPayload(t *testing.T, cfg core.HighlightConfig) json.RawMessage {
	t.Helper()
	return mustJSON(t, map[string]any{"highlight": mustHighlightDomain(t, cfg)})
}

func saveHighlightConfig(t *testing.T, s *core.Server, cfg core.HighlightConfig, base int64) core.HighlightConfigVersion {
	t.Helper()
	version, err := s.PutParams(context.Background(), highlightParamsPayload(t, cfg), "root", base)
	if err != nil {
		t.Fatalf("保存高光配置 base=%d: %v", base, err)
	}
	saved, err := s.GetHighlightConfig(context.Background(), version)
	if err != nil {
		t.Fatalf("读取高光配置 version=%d: %v", version, err)
	}
	return saved
}

func TestHighlightImmutableConfigAndDirectAddressing(t *testing.T) {
	recorder := &highlightOperationRecorder{}
	s := testutil.NewServerWithAPIOptions(t, recorder.record)

	v1 := seedHighlightParamsVersion(t, s, legacyCloudHighlightConfig(), 1)
	if v1.Version != 1 || len(v1.SHA256) != 64 {
		t.Fatalf("unexpected first version: %+v", v1)
	}

	updated := legacyCloudHighlightConfig()
	updated.MinHighlightScore = 0.75
	v2 := seedHighlightParamsVersion(t, s, updated, 2)
	if v2.Version != 2 || v2.SHA256 == v1.SHA256 {
		t.Fatalf("second immutable version is invalid: %+v", v2)
	}
	if _, err := s.PutParams(context.Background(), highlightParamsPayload(t, updated), "root", 0); err == nil || !strings.Contains(err.Error(), core.CodeConflict) {
		t.Fatalf("stale base_version must conflict: %v", err)
	}

	recorder.reset()
	old, err := s.GetHighlightConfig(context.Background(), 1)
	if err != nil || old.Version != 1 || old.SHA256 != v1.SHA256 || old.Config.MinHighlightScore != 0.70 {
		t.Fatalf("current edit changed an old version: old=%+v err=%v", old, err)
	}
	history, err := s.ParamsHistory(context.Background())
	if err != nil || len(history) != 2 || history[0].Version != 2 || history[1].Version != 1 {
		t.Fatalf("highlight history is not direct and immutable: history=%+v err=%v", history, err)
	}
	if recorder.count("Scan") != 0 || recorder.count("GetItem") == 0 {
		t.Fatalf("highlight reads must use direct keys without Scan: Scan=%d GetItem=%d", recorder.count("Scan"), recorder.count("GetItem"))
	}

	if _, err := s.GetHighlightConfig(context.Background(), 99); err == nil || !strings.Contains(err.Error(), core.HighlightConfigNotFound) {
		t.Fatalf("missing version must fail closed: %v", err)
	}
	if _, err := s.GetHighlightConfig(context.Background(), -1); err == nil || !strings.Contains(err.Error(), core.CodeBadRequest) {
		t.Fatalf("negative version must be rejected: %v", err)
	}
}

func TestHighlightAdminSaveDropsModelDirectFields(t *testing.T) {
	s := testutil.NewServer(t)
	ctx := context.Background()
	cfg := legacyCloudHighlightConfig()
	cfg.BaseURL = "http://127.0.0.1:11434/historical/v1"
	seedHighlightParamsVersion(t, s, cfg, 1)
	before, err := s.GetHighlightConfig(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	// 新写入面不再接受模型直连字段:scoring 子域与 analysis 夹带五个历史 wire 名都必须拒。
	for _, payload := range []string{
		`{"highlight":{"analysis_chain":"audio_text_stream_v1","audio_feature_schema":"audio_features_v1","scoring":{"provider":"volcano","model":"updated-model","timeout_sec":42}}}`,
		`{"highlight":{"analysis_chain":"audio_text_stream_v1","audio_feature_schema":"audio_features_v1","analysis":{"provider":"volcano"}}}`,
	} {
		if _, err := s.PutParams(ctx, json.RawMessage(payload), "root", 1); err == nil {
			t.Fatalf("模型直连字段被接受: %s", payload)
		}
	}
	version, err := s.PutParams(ctx, highlightParamsPayload(t, core.DefaultHighlightConfig()), "root", 1)
	if err != nil {
		t.Fatalf("统一保存失败: %v", err)
	}
	saved, err := s.GetHighlightConfig(ctx, version)
	if err != nil || saved.Version != 2 || saved.Config.Provider != "" || saved.Config.BaseURL != "" ||
		saved.Config.Model != "" || saved.Config.TimeoutSec != 0 || saved.Config.VisionEnabled {
		t.Fatalf("新档位仍带模型直连字段: %+v err=%v", saved, err)
	}
	after, err := s.GetHighlightConfig(ctx, 1)
	if err != nil || after.SHA256 != before.SHA256 || after.Config != before.Config {
		t.Fatalf("new save rewrote old config history: %+v err=%v", after, err)
	}
	current, err := s.GetHighlightConfig(ctx, 0)
	if err != nil || current.Version != 2 || current.SHA256 != saved.SHA256 {
		t.Fatal("rejected save changed current configuration")
	}
}

func TestHighlightConfigConcurrentCAS(t *testing.T) {
	s := testutil.NewServer(t)
	saveHighlightConfig(t, s, core.DefaultHighlightConfig(), 0)
	first := core.DefaultHighlightConfig()
	first.MinHighlightScore = 0.71
	second := core.DefaultHighlightConfig()
	second.MinHighlightScore = 0.72
	type result struct {
		version int64
		err     error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for _, cfg := range []core.HighlightConfig{first, second} {
		payload := highlightParamsPayload(t, cfg)
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			version, err := s.PutParams(context.Background(), payload, "concurrent-admin", 1)
			results <- result{version: version, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	succeeded, conflicted := 0, 0
	for result := range results {
		switch {
		case result.err == nil && result.version == 2:
			succeeded++
		case result.err != nil && (strings.Contains(result.err.Error(), core.CodeConflict) ||
			strings.Contains(result.err.Error(), core.CodeServerBusy)):
			// 并发败者可能先过 baseVersion 检查再输掉 SETCAS,此时返回 SERVER_BUSY 而非 CONFLICT。
			conflicted++
		default:
			t.Errorf("并发 CAS 结果错误: %+v", result)
		}
	}
	if succeeded != 1 || conflicted != 1 {
		t.Fatalf("同 baseVersion 并发写入必须一成一冲突: success=%d conflict=%d", succeeded, conflicted)
	}
	current, err := s.GetHighlightConfig(context.Background(), 0)
	if err != nil || current.Version != 2 {
		t.Fatalf("CAS 后 current 错误: current=%+v err=%v", current, err)
	}
	history, err := s.ParamsHistory(context.Background())
	if err != nil || len(history) != 2 {
		t.Fatalf("CAS 冲突不得产生额外历史: history=%+v err=%v", history, err)
	}
}

func TestHighlightAdminHTTPPermissionCASAndValidation(t *testing.T) {
	s := testutil.NewServer(t)
	testutil.SeedUser(t, s, "root", "test-root-password", core.RoleRoot)
	token := testutil.LoginToken(t, s, "root", "test-root-password")
	callAdmin := func(method, path string, body any, auth string) core.Resp {
		t.Helper()
		var raw []byte
		if body != nil {
			raw = mustJSON(t, body)
		}
		return s.HandleRequest(context.Background(), core.Request{Method: method, Path: path, Body: raw, SourceIP: "10.91.0.1", AuthHeader: auth})
	}

	unauthorized := callAdmin("GET", "/admin/params", nil, "")
	if unauthorized.OK || unauthorized.Code != core.CodeUnauthorized {
		t.Fatalf("highlight admin route requires a session: %+v", unauthorized)
	}
	bearer := "Bearer " + token
	putHighlight := func(domain map[string]any, base int64) core.Resp {
		t.Helper()
		return callAdmin("PUT", "/admin/params", map[string]any{"payload": map[string]any{"highlight": domain}, "base_version": base}, bearer)
	}
	newDomain := func() map[string]any {
		t.Helper()
		return mustHighlightDomain(t, core.DefaultHighlightConfig())
	}
	created := putHighlight(newDomain(), 0)
	if !created.OK || created.ParamVersion != 1 {
		t.Fatalf("create highlight config over HTTP: %+v", created)
	}
	createdProjection, err := s.GetHighlightConfig(context.Background(), created.ParamVersion)
	if err != nil {
		t.Fatal(err)
	}
	if createdProjection.Config.AnalysisChain != core.HighlightAnalysisChainAudioTextStreamV1 ||
		createdProjection.Config.AudioFeatureSchema != core.HighlightAudioFeatureSchemaV1 ||
		createdProjection.Config.Provider != "" || createdProjection.Config.BaseURL != "" ||
		createdProjection.Config.Model != "" || createdProjection.Config.TimeoutSec != 0 || createdProjection.Config.VisionEnabled {
		t.Fatalf("管理接口新音频文本投影错误: %+v", createdProjection.Config)
	}
	conflict := putHighlight(newDomain(), 0)
	if conflict.OK || conflict.Code != core.CodeConflict {
		t.Fatalf("stale HTTP base_version must conflict: %+v", conflict)
	}
	invalid := putHighlight(map[string]any{"api_key": "must-not-be-accepted"}, 1)
	if invalid.OK || invalid.Code != core.CodeBadRequest {
		t.Fatalf("unknown/secret config fields must be rejected: %+v", invalid)
	}
	currentBase := func() int64 {
		t.Helper()
		current, err := s.GetHighlightConfig(context.Background(), 0)
		if err != nil {
			t.Fatal(err)
		}
		return current.Version
	}
	for _, test := range []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"legacy chain", func(domain map[string]any) {
			domain["analysis_chain"] = "legacy_contact_sheet_v1"
		}},
		{"cloud vision", func(domain map[string]any) { domain["analysis"].(map[string]any)["vision_enabled"] = true }},
		{"scoring subdomain", func(domain map[string]any) { domain["scoring"] = map[string]any{"vision_enabled": true} }},
		{"local vision", func(domain map[string]any) { domain["analysis"].(map[string]any)["local_vision_enabled"] = true }},
		{"local subdomain", func(domain map[string]any) { domain["local"] = map[string]any{"vision_enabled": true} }},
	} {
		domain := newDomain()
		test.mutate(domain)
		response := putHighlight(domain, currentBase())
		if response.OK || response.Code != core.CodeBadRequest {
			t.Errorf("%s 必须在管理写入边界拒绝: %+v", test.name, response)
		}
	}
	// 补全语义不是拒绝面:缺身份字段由已存当前线补回,陈旧 schema 由保存唯一改写点收敛。
	for _, test := range []struct {
		name   string
		mutate func(map[string]any)
		want   func(core.HighlightConfig) bool
	}{
		{"missing chain", func(domain map[string]any) { delete(domain, "analysis_chain") },
			func(cfg core.HighlightConfig) bool {
				return cfg.AnalysisChain == core.HighlightAnalysisChainAudioTextStreamV1
			}},
		{"stale schema", func(domain map[string]any) { domain["audio_feature_schema"] = "audio_features_v2" },
			func(cfg core.HighlightConfig) bool {
				return cfg.AudioFeatureSchema == core.HighlightAudioFeatureSchemaV1
			}},
	} {
		domain := newDomain()
		test.mutate(domain)
		response := putHighlight(domain, currentBase())
		if !response.OK {
			t.Fatalf("%s 应被补全/收敛后接受: %+v", test.name, response)
		}
		saved, err := s.GetHighlightConfig(context.Background(), response.ParamVersion)
		if err != nil || !test.want(saved.Config) {
			t.Fatalf("%s 补全/收敛结果错误: %+v %v", test.name, saved, err)
		}
	}
	// 秘密材料永不进入 payload:管理 GET 响应不得出现 api_key 一类键。
	wire, _ := json.Marshal(callAdmin("GET", "/admin/params", nil, bearer))
	if strings.Contains(string(wire), "api_key") {
		t.Fatalf("admin GET leaked secret-shaped field: %s", wire)
	}
	history := callAdmin("GET", "/admin/params/history", nil, bearer)
	if !history.OK || !strings.Contains(history.Message, `"version":1`) {
		t.Fatalf("highlight history route failed: %+v", history)
	}
	detail := callAdmin("GET", "/admin/params/history/1", nil, bearer)
	if !detail.OK || detail.ParamVersion != 1 {
		t.Fatalf("highlight history detail route failed: %+v", detail)
	}
}
