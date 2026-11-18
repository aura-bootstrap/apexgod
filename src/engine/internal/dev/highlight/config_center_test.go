package highlight

import (
	"context"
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
		"analysis":  func(s *FrozenCenterExecution) { s.Analysis.Window.CandidateTargetSec = 0 },
		"stream":    func(s *FrozenCenterExecution) { s.Analysis.Stream.StreamWindowSec = 0 },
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