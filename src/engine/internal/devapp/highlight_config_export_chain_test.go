package devapp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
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

// TestHighlightPutChainAndSchemaEnumValidation 守护 PUT 对 analysis_chain /
// audio_feature_schema 的枚举值域校验（选项同管理版）：仅改链（分析数值不变）
// 也必须经过校验，非法链/特征 schema 被 422 拒绝。
func TestHighlightPutChainAndSchemaEnumValidation(t *testing.T) {
	s := newHighlightTestServer(t)
	saveHighlightTestConfig(t, s, "sk-enum-test")
	for _, tc := range []struct {
		name  string
		patch string
		field string
	}{
		{"unknown chain", `{"config":{"analysis_chain":"unknown_chain"}}`, "analysis_chain"},
		{"uppercase chain", `{"config":{"analysis_chain":"AUDIO_TEXT_V1"}}`, "analysis_chain"},
		{"unknown schema", `{"config":{"analysis_chain":"audio_text_v1","audio_feature_schema":"audio_features_v2"}}`, "analysis_chain"},
		{"empty schema on audio text", `{"config":{"analysis_chain":"audio_text_v1","audio_feature_schema":""}}`, "analysis_chain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := putHighlightConfigForTest(t, s, tc.patch)
			if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), tc.field) {
				t.Fatalf("invalid enum admitted: %d %s", w.Code, w.Body.String())
			}
		})
	}
	// 合法链 + 特征 schema 通过（批处理链切换）。
	w := putHighlightConfigForTest(t, s, `{"config":{"analysis_chain":"audio_text_v1","audio_feature_schema":"audio_features_v1","prompt_version":"audio_text_prompt_v1"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("valid chain rejected: %d %s", w.Code, w.Body.String())
	}
}

// TestHighlightPutLocalChainEditPersists 验证本地→本地链编辑落盘（管理版同
// 语义）：云端配置仍冻结链字段，本地配置可编辑并持久化。
func TestHighlightPutLocalChainEditPersists(t *testing.T) {
	s := newHighlightTestServer(t)
	saveHighlightTestConfig(t, s, "sk-chain-edit")
	w := putHighlightConfigForTest(t, s, `{"config":{"analysis_chain":"audio_text_v1"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("local chain edit: %d %s", w.Code, w.Body.String())
	}
	current := getHighlightConfigForTest(t, s)
	if current.Config.AnalysisChain != string(domain.AnalysisChainAudioTextV1) {
		t.Fatalf("链编辑未持久化: %+v", current.Config.AnalysisChain)
	}
	loaded, err := s.highlightManager().LoadPublic()
	if err != nil || loaded.AnalysisChain != string(domain.AnalysisChainAudioTextV1) {
		t.Fatalf("磁盘链身份不符: %+v %v", loaded.AnalysisChain, err)
	}
	// 切回流式链同样落盘。
	w = putHighlightConfigForTest(t, s, `{"config":{"analysis_chain":"audio_text_stream_v1"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("stream chain edit: %d %s", w.Code, w.Body.String())
	}
	if got := getHighlightConfigForTest(t, s).Config.AnalysisChain; got != string(domain.AnalysisChainAudioTextStreamV1) {
		t.Fatalf("流式链编辑未持久化: %s", got)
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
		`{"config":{"export":{"export_duration_seconds":{"min":5,"max":61,"default":61}}}}`,
	} {
		w := putHighlightConfigForTest(t, s, patch)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "export.export_duration_seconds") {
			t.Fatalf("invalid export admitted: %d %s", w.Code, w.Body.String())
		}
	}
}
