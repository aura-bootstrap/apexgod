package devapp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/internal/dev/highlight"
)

func putHighlightConfigForTest(t *testing.T, s *server, patch string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/highlight-config", strings.NewReader(patch)))
	return w
}

func getHighlightConfigForTest(t *testing.T, s *server) highlightConfigEnvelope {
	t.Helper()
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/highlight-config", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET highlight config: %d %s", w.Code, w.Body.String())
	}
	var envelope highlightConfigEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope
}

// TestHighlightPutIdentityIsChannelConstant 守护执行身份是渠道代码常量：链、
// 特征 schema 与提示词版本都不接受请求改写——非法枚举与合法的批处理链一样被拒。
// 执行位置与路由由管理器强制为中心：请求携带历史 local/cloud 值不会改写身份,
// 落盘结果恒为内置中心常量。
func TestHighlightPutIdentityIsChannelConstant(t *testing.T) {
	s := newHighlightTestServer(t)
	saveHighlightTestConfig(t, s, "sk-enum-test")
	for _, patch := range []string{
		`{"config":{"analysis_chain":"unknown_chain"}}`,
		`{"config":{"analysis_chain":"AUDIO_TEXT_V1"}}`,
		`{"config":{"analysis_chain":"audio_text_v1","audio_feature_schema":"audio_features_v2"}}`,
		`{"config":{"analysis_chain":"audio_text_v1","audio_feature_schema":""}}`,
		`{"config":{"analysis_chain":"audio_text_v1","audio_feature_schema":"audio_features_v1","prompt_version":"audio_text_prompt_v1"}}`,
		`{"config":{"prompt_version":"audio_text_prompt_v2"}}`,
	} {
		w := putHighlightConfigForTest(t, s, patch)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "custom_model_url_disabled") {
			t.Fatalf("%s: %d %s", patch, w.Code, w.Body.String())
		}
	}
	w := putHighlightConfigForTest(t, s, `{"config":{"model_execution":"cloud","score_route":"direct"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("历史执行身份请求未被收敛: %d %s", w.Code, w.Body.String())
	}
	loaded, err := s.highlightManager().LoadPublic()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []highlight.Config{getHighlightConfigForTest(t, s).Config, loaded} {
		if c.AnalysisChain != string(domain.AnalysisChainAudioTextStreamV1) || c.AudioFeatureSchema != domain.AudioFeatureSchemaV1 ||
			c.PromptVersion != domain.AudioTextPromptV1 || c.ModelExecution != string(domain.ModelExecutionCenter) || c.ScoreRoute != string(domain.ScoreRouteCenter) {
			t.Fatalf("执行身份被请求改写: %+v", c)
		}
	}
}

// TestHighlightPutExportEditNormalizesDefault 验证导出域经 PUT 编辑后落盘，
// 且 default 归一到 max（镜像管理版保存语义）；非法导出范围被拒绝。
func TestHighlightPutExportEditNormalizesDefault(t *testing.T) {
	s := newHighlightTestServer(t)
	saveHighlightTestConfig(t, s, "sk-export-edit")
	w := putHighlightConfigForTest(t, s, `{"config":{"export":{"export_duration_seconds":{"min":5,"max":30,"default":12}}}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("export edit: %d %s", w.Code, w.Body.String())
	}
	current := getHighlightConfigForTest(t, s)
	if current.Config.Export == nil || current.Config.Export.ExportDurationSeconds != (domain.ExportDurationSeconds{Min: 5, Max: 30, Default: 30}) {
		t.Fatalf("导出域未归一 default=max: %+v", current.Config.Export)
	}
	loaded, err := s.highlightManager().LoadPublic()
	if err != nil || loaded.Export == nil || loaded.Export.ExportDurationSeconds.Default != 30 {
		t.Fatalf("磁盘导出域未归一: %+v %v", loaded.Export, err)
	}
	for _, patch := range []string{
		`{"config":{"export":{"export_duration_seconds":{"min":2,"max":30,"default":30}}}}`,
		`{"config":{"export":{"export_duration_seconds":{"min":5,"max":901,"default":901}}}}`,
	} {
		w := putHighlightConfigForTest(t, s, patch)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "export.export_duration_seconds") {
			t.Fatalf("invalid export admitted: %d %s", w.Code, w.Body.String())
		}
	}
}
