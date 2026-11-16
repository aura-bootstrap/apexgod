package highlight

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
	integration "fengshen-slicer/engine/modelclient"
)

func centerConfigFixture(t *testing.T) FrozenCenterExecution {
	t.Helper()
	policy := domain.DraftExportPolicy()
	_, hash, err := domain.CanonicalExportPolicy(policy)
	if err != nil {
		t.Fatal(err)
	}
	return FrozenCenterExecution{Schema: 2, AnalysisChain: "audio_text_stream_v1", AudioFeatureSchema: domain.AudioFeatureSchemaV1, PromptVersion: domain.AudioTextPromptV1, ModelExecution: "center", ScoreRoute: "center", Analysis: StreamAnalysisDefaults(), Media: CenterMediaConfig{SubtitleEnabled: true, SceneThreshold: 0.3}, Bindings: []CenterExecutionBinding{
		{Binding: integration.ExecutionBindingRef{Scene: "highlight.transcribe", Revision: 2, SHA256: strings.Repeat("ab", 32)}, Component: integration.ExecutionComponentRef{ID: "whisper-stream", Version: "v1", ManifestSHA256: strings.Repeat("cd", 32), Protocol: "fengshen.whispercpp.stream/v1"}},
		{Binding: integration.ExecutionBindingRef{Scene: "highlight.score", Revision: 3, SHA256: strings.Repeat("ef", 32)}, Component: integration.ExecutionComponentRef{ID: "llama-runtime", Version: "v1", ManifestSHA256: strings.Repeat("cd", 32), Protocol: "llama.cpp.server.http/b12182"}},
	}, Export: domain.FrozenExport{DurationSec: 60, Policy: policy, PolicyRef: domain.ExportPolicyRef{Kind: "highlight_export", Version: 4, SHA256: hash}}}
}

func TestCenterConfigContractIsSoleExecutionIdentity(t *testing.T) {
	frozen := centerConfigFixture(t)
	raw, err := MarshalFrozenCenterExecution(frozen)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := DecodeFrozenCenterExecution(raw)
	if err != nil || !reflect.DeepEqual(restored, frozen) {
		t.Fatalf("round trip: %+v %v", restored, err)
	}
	for _, field := range []string{"base_url", "secret_revision", "token", "cli_path", "model_path", "transcript_cache_dir", "config_ref"} {
		if strings.Contains(string(raw), field) {
			t.Fatalf("private field in schema2: %s", field)
		}
	}
	config := localTestConfig()
	config.Version = 1
	config.CenterExecution = &frozen
	if err := config.Validate(); err != nil {
		t.Fatalf("中心执行档被拒: %v", err)
	}
	// 中心链不索取本机秘密:推理凭据由模型中心自己持有,无秘密存储也能保存与冻结。
	manager := NewConfigManager(t.TempDir(), nil)
	saved, set, err := manager.Save(context.Background(), config, "")
	if err != nil || set || saved.SecretRevision != "" {
		t.Fatalf("中心档索取了本机秘密: %+v set=%t err=%v", saved, set, err)
	}
	if _, err := manager.Snapshot(context.Background()); err != nil {
		t.Fatalf("中心档无秘密存储不可冻结: %v", err)
	}
	encoded, _ := json.Marshal(config)
	var decoded Config
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.CenterExecution == nil || !reflect.DeepEqual(*decoded.CenterExecution, frozen) {
		t.Fatal("config lost center contract")
	}
	badEmbedded := strings.Replace(string(encoded), `"scene":"highlight.score"`, `"scene":"highlight.score","weights_path":"private"`, 1)
	if err := json.Unmarshal([]byte(badEmbedded), &decoded); err == nil {
		t.Fatal("embedded contract silently dropped a private field")
	}
	if err := decoded.Validate(); err != nil {
		t.Fatalf("restored center config rejected: %v", err)
	}
	for _, identity := range []struct{ execution, route string }{
		{"local", "loopback"}, {"cloud", "highlight_api"}, {"cloud", "direct"},
		{"center", "loopback"}, {"local", "center"}, {"", ""},
	} {
		old := DefaultConfig()
		old.Version = 1
		old.ModelExecution, old.ScoreRoute = identity.execution, identity.route
		if err := old.Validate(); err == nil {
			t.Fatalf("非中心身份被接受: %+v", identity)
		}
	}
}

func TestCenterConfigRejectsIncompleteIdentity(t *testing.T) {
	for name, mutate := range map[string]func(*FrozenCenterExecution){
		"schema":    func(s *FrozenCenterExecution) { s.Schema = 1 },
		"route":     func(s *FrozenCenterExecution) { s.ScoreRoute = "direct" },
		"chain":     func(s *FrozenCenterExecution) { s.AudioFeatureSchema = "" },
		"policy":    func(s *FrozenCenterExecution) { s.Export.Policy = domain.ExportPolicy{} },
		"ref":       func(s *FrozenCenterExecution) { s.Export.PolicyRef = domain.ExportPolicyRef{} },
		"hash":      func(s *FrozenCenterExecution) { s.Export.PolicyRef.SHA256 = strings.Repeat("00", 32) },
		"duration":  func(s *FrozenCenterExecution) { s.Export.DurationSec = 121 },
		"binding":   func(s *FrozenCenterExecution) { s.Bindings = s.Bindings[:1] },
		"component": func(s *FrozenCenterExecution) { s.Bindings[0].Component.ManifestSHA256 = "" },
		"protocol":  func(s *FrozenCenterExecution) { s.Bindings[0].Component.Protocol = "batch/v1" },
		"vision":    func(s *FrozenCenterExecution) { s.VisionEnabled = true },
		"analysis":  func(s *FrozenCenterExecution) { s.Analysis.CandidateTargetSec = 0 },
		"stream":    func(s *FrozenCenterExecution) { s.Analysis.StreamWindowSec = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			s := centerConfigFixture(t)
			mutate(&s)
			if err := s.Validate(); err == nil {
				t.Fatal("invalid contract accepted")
			}
		})
	}
	raw, _ := MarshalFrozenCenterExecution(centerConfigFixture(t))
	for _, bad := range []string{string(raw) + ` {}`, strings.Replace(string(raw), `"schema":2`, `"schema":2,"token":"private"`, 1), strings.Replace(string(raw), `"schema":2`, `"schema":2,"schema":2`, 1), `null`} {
		if _, err := DecodeFrozenCenterExecution([]byte(bad)); err == nil {
			t.Fatal("invalid center JSON accepted")
		}
	}
}

const oldDevelopmentHighlightGolden = `{"version":3,"local":{"subtitle_enabled":true,"transcript_cache_dir":"highlight-cache","whisper_cli_path":"","whisper_model_path":"","vad_model_path":"","whisper_threads":4,"scene_threshold":0.3},"analysis":{"min_highlight_score":0.7,"min_completeness_score":0.8,"candidate_min_sec":20,"candidate_target_sec":60,"candidate_max_sec":120,"long_shot_step_sec":30,"min_candidate_start_gap_sec":20,"statement_pause_sec":0.6,"max_context_expansion_sec":8,"max_event_duration_sec":136,"max_lead_sec":0.12,"max_trail_sec":0.2,"min_mean_word_probability":0.5,"min_boundary_word_probability":0.35,"duplicate_overlap_ratio":0.5,"min_highlights_per_episode":1,"max_highlights_per_episode":3,"candidate_workers":2},"scoring":{"provider":"local","base_url":"http://127.0.0.1:11434/v1","model":"qwen2.5:3b","timeout_sec":120,"vision_enabled":false},"secret_revision":"","analysis_chain":"audio_text_v1","audio_feature_schema":"audio_features_v1","prompt_version":"audio_text_prompt_v1","model_execution":"local","score_route":"loopback","local_vision":{"enabled":false,"base_url":"http://127.0.0.1:11434/v1","model":"","timeout_sec":120,"secret_revision":""}}`

func TestCenterFieldOmittedFromOldConfigBytesAndHash(t *testing.T) {
	// 历史配置夹具直接取自 golden 字节（升级前保存的 audio_text_v1 配置），
	// 不与当前默认值函数耦合：默认值对齐管理版后，旧配置的 canonical 字节与
	// 公开 Ref() 哈希仍须逐字不变。已删子域只存在于只读线型里。
	var archived legacyArchiveWire
	if err := json.Unmarshal([]byte(oldDevelopmentHighlightGolden), &archived); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(archived)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != oldDevelopmentHighlightGolden {
		t.Fatalf("old bytes changed: %s", raw)
	}
	canonical := strings.Replace(oldDevelopmentHighlightGolden, `"transcript_cache_dir":"highlight-cache"`, `"transcript_cache_dir":""`, 1)
	digest := sha256.Sum256([]byte(canonical))
	if archived.Ref().SHA256 != hex.EncodeToString(digest[:]) {
		t.Fatal("old public hash changed")
	}
	if strings.Contains(string(raw), "center_execution") {
		t.Fatal("nil center field changed old canonical bytes")
	}
	var object map[string]json.RawMessage
	_ = json.Unmarshal(raw, &object)
	if _, ok := object["schema"]; ok {
		t.Fatal("schema2 leaked into old config")
	}
	// 投影到当前 schema 后旧档不再可运行,但历史身份字面量原样保留。
	live := archived.live()
	if live.ModelExecution != "local" || live.ScoreRoute != "loopback" {
		t.Fatalf("投影改写了历史身份: %+v", live)
	}
	if err := live.Validate(); err == nil {
		t.Fatal("历史 local 音频文本档投影后仍可运行")
	}
}